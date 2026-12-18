package flows

// Delivery through a registry, for a host being set up or enrolled: given
// --delivery <registry url>, fleetmgr host new and host adopt write
// conf.fleet.delivery.{url,id} into the definition they write, and host
// enroll, whose host the inventory has already, adds it in a file of its own
// beside the definition, delivery.nix. Each publishes the host's branch as
// it does without, enrolls the host's secrets, registers the deploy keys it
// has (a host set up for deliveries makes none), and then runs fleetmgr host
// deliver for it. A registry that takes pushes then
// has its first file before the host looks there; at ghcr.io the inventory's
// workflow pushes it a few minutes later. Without --delivery none of this runs:
// the steps are not even listed.

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/delivery"
	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/engine"
	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/nixedit"
)

// deliveryURLPattern is where a host fetches from as --delivery takes it: a
// registry's oci://<registry>/<repository> in lower case (delivery.ParseOCI
// says more). Nothing a Nix string would have to escape.
const deliveryURLPattern = `^` + delivery.OCIPattern + `$`

// deliveryRegistryInput and deliveryIDInput are --delivery and --delivery-id, for
// host new, host enroll and host adopt.
var (
	deliveryRegistryInput = engine.Input{Name: "delivery", Prompt: "Registry it takes its configuration from", Optional: true, Pattern: deliveryURLPattern,
		Help: "The oci://<registry>/<repository> of a registry: the host takes its configuration and secrets from it, as one file " +
			"encrypted to it, instead of from the forge (conf.fleet.delivery.url), and needs no deploy keys: it makes none, and host enroll and host adopt remove any it has at the end, once it has taken a delivery. " +
			"Without it, the host fetches from the forge as before, with deploy keys made and registered for it"}
	deliveryIDInput = engine.Input{Name: "delivery-id", Prompt: "Its id at the registry", Optional: true, Pattern: `^[0-9a-f]{32}$`,
		Help: "With --delivery: the host's id at the registry, 32 hexadecimal digits; by default a new random one"}
)

// newDeliveryID is a host's id at its registry: 32 random hexadecimal digits.
func newDeliveryID() (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

// deliveryChosen settles the registry and the id this run gives the host, as
// delivery_url and delivery_id: --delivery, and --delivery-id or a new
// random id, made once. Both are empty without --delivery.
func deliveryChosen(x *engine.Ctx) (url, id string, err error) {
	if url = x.Value("delivery"); url == "" {
		return "", "", nil
	}
	if id = x.Value("delivery_id"); id == "" {
		if id = x.Value("delivery-id"); id == "" {
			if id, err = newDeliveryID(); err != nil {
				return "", "", err
			}
		}
	}
	x.Values["delivery_url"], x.Values["delivery_id"] = url, id
	return url, id, nil
}

// withDelivery leaves a step out of the run unless --delivery is given.
func withDelivery(s engine.Step) engine.Step {
	s.Hide = func(x *engine.Ctx) bool { return x.Value("delivery") == "" }
	return s
}

// writtenDeliveryID is an id fleetmgr gives a host at its registry.
var writtenDeliveryID = regexp.MustCompile(`^[0-9a-f]{32}$`)

// writtenDelivery reads the registry and the id from the host's files, if
// they give it one: conf.fleet.delivery's url and id, as plain strings.
func writtenDelivery(files map[string][]byte) (url, id string, ok bool) {
	plain := func(f *nixedit.File, p ...string) string {
		for _, s := range f.Find(append([]string{"conf", "fleet", "delivery"}, p...)) {
			inner, _ := nixedit.Peel(s.Value)
			if s.Kind != nixedit.Exact {
				continue
			}
			if v, err := nixedit.Decode(inner); err == nil {
				if str, isStr := v.(string); isStr {
					return str
				}
			}
		}
		return ""
	}
	for _, name := range keysSorted(files) {
		f, err := nixedit.Parse(files[name])
		if err != nil {
			continue
		}
		if u, i := plain(f, "url"), plain(f, "id"); u != "" && writtenDeliveryID.MatchString(i) {
			return u, i, true
		}
	}
	return "", "", false
}

// hostFolderFiles are the .nix files of a host's folder, by name; none when
// it does not exist.
func hostFolderFiles(dir string) (map[string][]byte, error) {
	entries, err := os.ReadDir(dir)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	files := map[string][]byte{}
	for _, e := range entries {
		if e.Type().IsRegular() && strings.HasSuffix(e.Name(), ".nix") {
			data, err := os.ReadFile(filepath.Join(dir, e.Name()))
			if err != nil {
				return nil, err
			}
			files[e.Name()] = data
		}
	}
	return files, nil
}

// settleWrittenDelivery checks, for a host whose folder an earlier run
// wrote, that --delivery says what its files say, and takes the id from
// them.
func settleWrittenDelivery(x *engine.Ctx, dir string) error {
	given := x.Value("delivery")
	files, err := hostFolderFiles(dir)
	if err != nil {
		return err
	}
	if files == nil && given != "" {
		return fmt.Errorf("%s: no such folder", dir)
	}
	url, id, has := writtenDelivery(files)
	switch {
	case !has && given == "":
	case !has:
		return fmt.Errorf("%s gives the host no registry, and --delivery %s asks for one: run this without --delivery, or add conf.fleet.delivery to its conf.nix by hand", dir, given)
	case given == "":
		return fmt.Errorf("%s gives the host the registry %s: run this again with --delivery %s, as before", dir, url, url)
	case given != url:
		return fmt.Errorf("%s gives the host the registry %s, not %s", dir, url, given)
	case x.Value("delivery-id") != "" && x.Value("delivery-id") != id:
		return fmt.Errorf("%s gives the host the id %s at its registry, not %s", dir, id, x.Value("delivery-id"))
	default:
		x.Values["delivery_url"], x.Values["delivery_id"] = url, id
		x.UI.OK("it takes its configuration from " + url + ", as id " + id)
	}
	// install prep, in the same run, need not ask nix again.
	x.Values["delivery_known"] = "true"
	return nil
}

// deliveryModule is the file host enroll adds to a host's folder: every .nix
// file there is a module of the host (lib/mkHost.nix).
func deliveryModule(host, url, id string) string {
	return "# " + host + " takes its configuration and secrets from this registry, as one file\n" +
		"# encrypted to it, instead of from the forge; written by fleetmgr host enroll.\n" +
		"# Without this file it fetches from the forge again, which needs its deploy\n" +
		"# keys: a host that has none gets them made and registered first.\n" +
		"{ ... }:\n" +
		"{\n" +
		"  conf.fleet.delivery = {\n" +
		"    url = " + nixString(url) + ";\n" +
		"    id = " + nixString(id) + ";\n" +
		"  };\n" +
		"}\n"
}

// enrollDeliverySteps give a host the inventory has a registry, for host
// enroll: delivery.nix beside its definition, committed, pushed and
// published, before its commit to switch to is chosen.
var enrollDeliverySteps = []engine.Step{
	withDelivery(engine.Step{
		Title: "Write {{.host}}'s registry into the inventory",
		Why: "{{.host}} is to take its configuration and secrets from {{.delivery}}. delivery.nix, beside its definition, sets conf.fleet.delivery.url and its id there; " +
			"it is shown first, and committed once it evaluates. A host that has that registry already keeps it. " +
			"The inventory must be clean, level with origin's main, and that commit signed by a key you trust.",
		Required: true,
		Do:       engine.Func(writeEnrollDelivery),
	}),
	withDelivery(engine.Step{
		Title: "Push it",
		Why:   "Puts the commit on origin's main. A push that is not a fast-forward is refused: then someone else pushed first.",
		When: func(x *engine.Ctx) (bool, string) {
			if x.Value("delivery_written") != "true" {
				return false, "nothing was written"
			}
			return adoptAhead(x)
		},
		Do: engine.Func(pushImport),
	}),
	withDelivery(engine.Step{
		Title: "Publish its branch",
		Why:   "{{.host}} fetches its own branch, host/{{.host}}, not main: it takes the change from there, and its first file at the registry is cut from it.",
		When: func(x *engine.Ctx) (bool, string) {
			switch {
			case x.Value("delivery_written") != "true":
				return false, "nothing was written"
			case x.Value("imp_host_branches") != "true":
				return false, "the inventory does not set hostBranches: its hosts fetch main"
			}
			return true, ""
		},
		Do: engine.Func(publishImport),
	}),
}

func writeEnrollDelivery(x *engine.Ctx) error {
	if err := checkInventoryCheckout(x); err != nil {
		return err
	}
	res, err := engine.Cmd("nix", "eval", "--json", "{{.flake}}#fleetLayout").ReadOnly().Quiet().OK("read the inventory's layout").Run(x)
	if err != nil {
		return err
	}
	var l layout
	if err := json.Unmarshal([]byte(res.Stdout), &l); err != nil && !x.Options.DryRun {
		return fmt.Errorf("fleetLayout: %w", err)
	}
	hosts, err := cleanLayoutDir("hosts", l.Hosts)
	if err != nil && !x.Options.DryRun {
		return err
	}
	host, flake := x.Value("host"), x.Value("flake")
	rel := hosts + "/" + host
	x.Values["imp_paths"], x.Values["imp_host_branches"] = rel, fmt.Sprint(l.HostBranches)
	if tracked, _ := engine.Silently(x, nil, "git", "-C", flake, "ls-files", "--", rel+"/default.nix"); tracked == "" && !x.Options.DryRun {
		return fmt.Errorf("%s has no %s/default.nix: host enroll gives a registry to a host the inventory has", flake, rel)
	}
	settings, err := readDeliverySettings(x, flake)
	if err != nil && !x.Options.DryRun {
		return err
	}
	if s, ok := settings[host]; ok {
		if s.URL != x.Value("delivery") {
			return fmt.Errorf("%s takes its configuration from %s already, not %s: change conf.fleet.delivery in %s by hand", host, s.URL, x.Value("delivery"), rel)
		}
		if given := x.Value("delivery-id"); given != "" && given != s.ID {
			return fmt.Errorf("%s has the id %s at %s already, not %s", host, s.ID, s.URL, given)
		}
		x.Values["delivery_url"], x.Values["delivery_id"] = s.URL, s.ID
		x.UI.OK(host + " takes its configuration from " + s.URL + " already, as id " + s.ID)
		return nil
	}
	url, id, err := deliveryChosen(x)
	if err != nil {
		return err
	}
	file := filepath.Join(flake, filepath.FromSlash(rel), "delivery.nix")
	if fileExists(file) {
		return fmt.Errorf("%s exists and gives %s no registry: look at it, and remove it or set conf.fleet.delivery there", file, host)
	}
	doc := deliveryModule(host, url, id)
	x.UI.Text("delivery.nix, as fleetmgr writes it:\n\n" + doc)
	if ok, err := x.Approve("Write " + flake + "/" + rel + "/delivery.nix?"); !ok || err != nil {
		return err
	}
	if x.Options.DryRun {
		x.UI.Skip("dry run: not written")
		return nil
	}
	if err := os.WriteFile(file, []byte(doc), 0o644); err != nil {
		return err
	}
	x.Kept("delivery file", rel+"/delivery.nix in {{.flake}}, not committed: look at it, and run this again to go on from it, or remove it")
	// A git flake sees only what is tracked.
	if _, err := engine.Cmd("git", "-C", "{{.flake}}", "add", "--", rel+"/delivery.nix").Quiet().OK("added it").Run(x); err != nil {
		return err
	}
	after, err := readDeliverySettings(x, flake)
	if s := after[host]; err != nil || s.URL != url || s.ID != id {
		_, _ = engine.Cmd("git", "-C", "{{.flake}}", "reset", "-q", "--", rel+"/delivery.nix").Quiet().ReadOnly().Run(x)
		if err == nil {
			err = errors.New("its configuration does not take the registry from it")
		}
		return fmt.Errorf("%s with delivery.nix: %w; the file stays as it is, for you to look at", host, err)
	}
	x.UI.OK(host + " takes its configuration from " + url + ", as id " + id)
	x.Values["imp_subject"] = "feat(hosts): " + host + " takes its configuration from its registry"
	x.Values["imp_body"] = "Written by fleetmgr host enroll --delivery: " + host + " fetches its configuration and secrets from " + url +
		" as one file encrypted to it, instead of from the forge. Any deploy keys it has stay until it has taken a delivery."
	if _, err := engine.Cmd("git", "-C", "{{.flake}}", "commit", "-q", "-m", "{{.imp_subject}}", "-m", "{{.imp_body}}", "--", rel+"/delivery.nix").
		OK("committed: {{.imp_subject}}").Run(x); err != nil {
		return err
	}
	x.Kept("delivery file", "")
	x.Kept("push import", "the commit “{{.imp_subject}}” in {{.flake}}, not pushed yet (git -C {{.flake}} push origin HEAD:refs/heads/main)")
	x.Values["delivery_written"] = "true"
	return nil
}

// deliverEnrolledStep runs fleetmgr host deliver for the host, once its secrets
// are enrolled and pushed: its manifest, signed, and its first file at the
// registry, which the installer or the host's first sync takes.
var deliverEnrolledStep = withDelivery(engine.Step{
	Title: "Deliver {{.host}} through its registry",
	Why: "fleetmgr host deliver signs {{.host}}'s manifest, the tag delivery/{{.host}}, which names its branch of the inventory and its branch of the secrets, " +
		"and pushes its file, encrypted to its bundle key alone, to {{.delivery}}: from now on that is where it takes them from. At ghcr.io the inventory's workflow pushes the first file a few minutes later. " +
		"Any deploy keys it has stay registered, unused by its sync, until the end of the run.",
	Do: engine.Func(deliverEnrolled),
})

func deliverEnrolled(x *engine.Ctx) error {
	inv := x.Value("flake_given")
	if inv == "" {
		inv = x.Value("flake")
	}
	args := []string{"host", "deliver", x.Value("host"), "--flake", inv, "--repo", x.Value("repo")}
	if x.Options.Yes {
		args = append(args, "--yes")
	}
	if x.Options.DryRun {
		x.UI.Command("fleetmgr " + strings.Join(args, " "))
		x.UI.Skip("dry run: not run")
		return nil
	}
	_, err := engine.Cmd("fleetmgr", args...).ReadOnly().Interactive().OK("delivered").Run(x)
	return err
}
