package flows

// The secrets commands that push a host's branch of the secrets repository
// end by delivering that host when it fetches from a registry: its manifest
// names the secrets commit it may take, so until the manifest is signed anew
// the host gets nothing newer, and CI skips it. A host without a registry is
// left as it is, and the step says so.

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/appdirs"
	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/delivery"
	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/engine"
	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/fleetmgr"
	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/secrets"
	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/trust"
)

// inventoryInput is the inventory a secrets command reads to tell whether a
// host whose branch it pushed fetches from a registry.
var inventoryInput = engine.Input{
	Name: "inventory", Prompt: "Inventory", Optional: true,
	Help: "Your inventory, a checkout or the name of the tool's clone, to tell whether a host whose branch is pushed fetches from a registry, " +
		"and to deliver it if so; by default FLEETMGR_FLAKE, then the tool's clone of the inventory whose keys sign the secrets repository",
	Default: func(*engine.Ctx) (string, error) { return os.Getenv("FLEETMGR_FLAKE"), nil },
	Resolve: func(x *engine.Ctx, v string) (string, error) { return fleetmgr.ResolveName(x, "inventory", v) },
}

// deliveryInventory is the inventory to read, as a path, and as deliver is to
// be given it: by name when it has one, so that deliver brings the clone up
// to date first. Without --inventory it is the tool's clone of the
// repository whose keys the secrets repository's commits are checked against,
// which fleetmgr repo add sets to the inventory's. Both are empty when there
// is none.
func deliveryInventory(x *engine.Ctx) (path, arg string) {
	if v := x.Value("inventory"); v != "" {
		if n := x.Value("inventory_name"); n != "" {
			return v, n
		}
		return v, v
	}
	f, err := engine.Silently(x, nil, "git", "-C", x.Value("repo"), "config", "--get", "gpg.ssh.allowedSignersFile")
	state, serr := appdirs.State()
	if err != nil || f == "" || serr != nil {
		return "", ""
	}
	rel, ok := strings.CutPrefix(filepath.Clean(f), filepath.Join(state, "repos")+string(filepath.Separator))
	if !ok {
		return "", ""
	}
	id, ok := strings.CutSuffix(filepath.ToSlash(rel), "/allowed_signers")
	if !ok {
		return "", ""
	}
	clone, err := fleetmgr.ClonePathOfID(id)
	if err != nil || !fileExists(filepath.Join(clone, "flake.nix")) {
		return "", ""
	}
	if n := fleetmgr.NameOf(id); n != "" {
		return clone, n
	}
	return clone, clone
}

// deliverPushedStep delivers the hosts whose branches the command pushed,
// those that fetch from a registry; pushed says which hosts those are, or why
// there are none.
func deliverPushedStep(pushed func(*engine.Ctx) ([]string, string)) engine.Step {
	return engine.Step{
		Title: "Deliver the hosts that fetch from a registry",
		Why: "A host whose conf.fleet.delivery.url is set takes only the secrets commit its manifest names, so fleetmgr host deliver signs the manifest anew " +
			"and uploads the host's bundle. A host without a registry fetches the branch itself, and is left as it is.",
		When: func(x *engine.Ctx) (bool, string) {
			x.Values["deliver_hosts"], x.Values["deliver_inventory"] = "", ""
			hosts, why := pushed(x)
			if len(hosts) == 0 {
				return false, why
			}
			named := strings.Join(hosts, ", ")
			path, arg := deliveryInventory(x)
			if path == "" {
				return false, "no inventory is known to tell whether " + named + " fetches from a registry (--inventory); " +
					"if one does, run fleetmgr host deliver for it now, or it keeps the secrets it has"
			}
			out, err := engine.Silently(x, nil, "nix", deliveryEvalArgs(path)...)
			if err != nil {
				// The step reads it again, shown, and says what is wrong.
				return true, ""
			}
			settings, err := parseDeliverySettings(out)
			if err != nil {
				return true, ""
			}
			var registries []string
			for _, h := range hosts {
				if _, ok := settings[h]; ok {
					registries = append(registries, h)
				}
			}
			if len(registries) == 0 {
				return false, named + " fetches from the forge, not a registry"
			}
			x.Values["deliver_hosts"], x.Values["deliver_inventory"] = strings.Join(registries, " "), arg
			return true, ""
		},
		Do: engine.Func(func(x *engine.Ctx) error {
			hosts, inv := strings.Fields(x.Value("deliver_hosts")), x.Value("deliver_inventory")
			if len(hosts) == 0 {
				pushedHosts, _ := pushed(x)
				path, arg := deliveryInventory(x)
				settings, err := readDeliverySettings(x, path)
				if err != nil {
					return err
				}
				for _, h := range pushedHosts {
					if _, ok := settings[h]; ok {
						hosts = append(hosts, h)
					}
				}
				if len(hosts) == 0 {
					x.UI.OK("none of them fetches from a registry")
					return nil
				}
				inv = arg
			}
			args := append(append([]string{"host", "deliver"}, hosts...), "--flake", inv, "--repo", x.Value("repo"))
			if x.AgreesToAll() {
				args = append(args, "--yes")
			}
			if x.Options.DryRun {
				x.UI.Command("fleetmgr " + strings.Join(args, " "))
				x.UI.Skip("dry run: not run")
				return nil
			}
			_, err := engine.Cmd("fleetmgr", args...).ReadOnly().Interactive().OK("delivered").Run(x)
			return err
		}),
	}
}

// pushedHostOfKeys is the host whose branch secrets user-keys pushed: none
// when nothing changed, or when the change went to a listed user's own
// branch, which CI delivers to the hosts that list the user.
func pushedHostOfKeys(x *engine.Ctx) ([]string, string) {
	changed := false
	for _, k := range keyKinds {
		if x.Value(k.json) != "" {
			changed = true
		}
	}
	if !changed {
		return nil, "nothing changed"
	}
	if b := secrets.WorkBranch(x); !strings.HasPrefix(b, "host/") {
		return nil, b + " is a user's branch: the inventory's CI delivers it to the hosts that list the user"
	}
	return []string{x.Value("host")}, ""
}

// pushedHost is the host itself, whose branch the command always pushes.
func pushedHost(x *engine.Ctx) ([]string, string) { return []string{x.Value("host")}, "" }

// pushedHostsCommitted are the hosts whose branches a user-enroll or a
// user-retire committed on and pushed.
func pushedHostsCommitted(x *engine.Ctx) ([]string, string) {
	if ok, why := secrets.Pending(x); !ok {
		return nil, why
	}
	hosts := strings.Fields(x.Value("hosts_committed"))
	if len(hosts) == 0 {
		return nil, "no host's branch was pushed"
	}
	return hosts, ""
}

// hostDeliveryStep is host check's look at a host that fetches from a registry:
// the registry's newest version for it, beside what the host last accepted, a
// warning when that version is over 8 MiB, and a note when it still has deploy
// keys. It is left out for a host the
// checkout has no manifest of, delivery/<host>, which every host with a registry
// has once publish or deliver ran: no host without one is looked at, and
// nothing is evaluated.
var hostDeliveryStep = engine.Step{
	Title: "Delivery",
	Why:   "{{.host}} fetches from a registry: its manifest, the newest version there for it, read as anyone may, what the host last accepted, and whether it still has deploy keys, which it does not need.",
	Hide: func(x *engine.Ctx) bool {
		// A fact of this machine's checkout, read without the runner: a
		// check of a host without a registry runs only what it ran before,
		// all of it ssh to the host.
		for _, ref := range []string{"refs/fleet/delivery/", "refs/tags/delivery/"} {
			out, err := exec.CommandContext(x.Context, "git", "-C", x.Value("flake"), "rev-parse", "-q", "--verify", ref+x.Value("host")).Output()
			if err == nil && strings.TrimSpace(string(out)) != "" {
				x.Values["delivery_tag"] = ref + x.Value("host")
				return false
			}
		}
		return true
	},
	Do: engine.Func(checkHostDelivery),
}

func checkHostDelivery(x *engine.Ctx) error {
	flake, host, ref := x.Value("flake"), x.Value("host"), x.Value("delivery_tag")
	r := &deliveryRun{x: x, flake: flake}
	if origin, err := fleetmgr.OriginOf(x, flake); err == nil {
		if p, _, err := trust.Signers(origin); err == nil {
			r.signers = p
		}
	}
	if r.signers == "" {
		return errors.New("you keep no copy of the inventory's keys to check delivery/" + host + " against: run fleetmgr trust signers --flake " + flake)
	}
	h := &deliveryHost{name: host}
	if err := r.checkTag(h, ref); err != nil {
		return fmt.Errorf("delivery/%s: %w", host, err)
	}
	m := h.tag.Manifest
	when := "good until " + delivery.FormatTime(m.NotAfter)
	if !deliveryNow().Before(m.NotAfter) {
		x.UI.Fail("its manifest ran out at " + delivery.FormatTime(m.NotAfter) + ": run fleetmgr host deliver --renew")
	} else {
		x.UI.OK("its manifest, signed " + delivery.FormatTime(h.tag.Tagger) + ", " + when)
	}
	v, err := registryNewest(x, host, m)
	if err != nil {
		return err
	}
	if v.Size > eightMiB {
		x.UI.Note(fmt.Sprintf("%s's newest version is %d bytes, over 8 MiB: hosts take up to 32 MiB by default, so watch its growth.", host, v.Size))
	}
	res, err := fleetmgr.OnHost(`sudo -n cat /var/lib/fleet-sync/delivery/last 2>/dev/null || echo none
for k in secrets_deploy_key config_deploy_key; do
  if sudo -n test -e /var/lib/fleet/$k; then echo "deploy_key_file=$k"; fi
done`).RunQuiet(x)
	if err != nil {
		return err
	}
	last := map[string]string{}
	var keyFiles []string
	for _, line := range strings.Split(res.Stdout, "\n") {
		k, v, ok := strings.Cut(strings.TrimSpace(line), "=")
		switch {
		case !ok:
		case k == "deploy_key_file":
			keyFiles = append(keyFiles, "/var/lib/fleet/"+v)
		default:
			last[k] = v
		}
	}
	defer func() {
		// Keys left from the time it fetched from the forge: they still work
		// there, and it no longer needs them.
		if len(keyFiles) > 0 {
			x.UI.Note(host + " still has deploy keys (" + strings.Join(keyFiles, ", ") + "), which a host that takes deliveries does not need: " +
				"fleetmgr host enroll " + host + " removes them, and their registrations on the forge, once it shows that " + host + " takes its deliveries.")
		}
	}()
	switch {
	case last["etag"] == "":
		x.UI.Note(host + " has accepted no delivery yet.")
	case strings.Trim(last["etag"], `"`) == v.ETag:
		x.UI.OK(host + " accepted the newest version, good until " + orNotRecorded(last["not_after"]))
	default:
		x.UI.Note(fmt.Sprintf("%s last accepted version %s, good until %s; the registry's newest is %d. Its next sync takes it, if it passes every check.",
			host, orNotRecorded(last["seq"]), orNotRecorded(last["not_after"]), v.Seq))
	}
	return nil
}

// registryNewest reads the manifest under the host's tag at its registry,
// anonymously, as the host does, and shows it: its digest, the age file's
// size, its sequence number and its manifest time. The age file's sha256 is
// the ETag the host records.
func registryNewest(x *engine.Ctx, host string, m delivery.Manifest) (delivery.Version, error) {
	var v delivery.Version
	c, err := delivery.NewRegistry(deliveryHTTP(), m.Store, nil)
	if err != nil {
		return v, err
	}
	noteRetries(x, c)
	x.UI.Command("GET " + c.Address.ManifestURL(m.ID))
	cur, err := c.Current(x.Context, m.ID)
	switch {
	case err != nil:
		return v, fmt.Errorf("asking %s: %w", c.Address.Registry, err)
	case cur == nil:
		return v, fmt.Errorf("%s has no version for %s's id: run fleetmgr host deliver %s", m.Store, host, host)
	}
	x.UI.OK(fmt.Sprintf("the registry's newest version is %d, %d bytes, under a manifest signed at %s; its digest is %s",
		cur.Seq, cur.Layer.Size, delivery.FormatTime(cur.ManifestTime), cur.Digest))
	return delivery.Version{Seq: int(cur.Seq), ETag: strings.TrimPrefix(cur.Layer.Digest, "sha256:"), Size: cur.Layer.Size}, nil
}

// orNotRecorded is a field of a host's delivery record as host check shows
// it, or "not recorded" when the host has not written it.
func orNotRecorded(s string) string {
	if s = strings.TrimSpace(s); s == "" {
		return "not recorded"
	}
	return s
}
