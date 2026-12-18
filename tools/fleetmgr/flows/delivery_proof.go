package flows

// The proof that a host takes its deliveries, and the removal of the deploy
// keys it no longer needs: the last steps of fleetmgr host enroll and host
// adopt for a host that takes deliveries and still has deploy keys, from the
// time it fetched from the forge. The keys stay until the host is shown to
// take its configuration and secrets from its registry: until then it can
// still fetch from the forge with them. Each part of the removal is skipped
// when it is done, so a run that stopped is finished by the next one.

import (
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/delivery"
	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/engine"
	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/fleetmgr"
	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/secrets"
)

// deregisterWithInput is --deregister-with, the counterpart of
// --register-with, for host enroll and host adopt.
var deregisterWithInput = engine.Input{Name: "deregister-with", Prompt: "Command that deletes a deploy key on the forge", Optional: true,
	Help:    "Run with each public key on stdin, instead of gh or the web page, when a host that takes deliveries loses its deploy keys; mostly for tests",
	Default: func(*engine.Ctx) (string, error) { return "", nil }}

// How long the proof waits for the registry's file, and how often it asks;
// tests shorten them, and proofSleep.
var (
	proofWait  = 20 * time.Minute
	proofPoll  = 30 * time.Second
	proofSleep = func(x *engine.Ctx, d time.Duration) error {
		t := time.NewTimer(d)
		defer t.Stop()
		select {
		case <-x.Context.Done():
			return x.Context.Err()
		case <-t.C:
			return nil
		}
	}
)

// deployKeysRemovalSteps prove that a host takes its deliveries, then remove
// its deploy keys: on the forge, on the host, from its enrollment file and
// from its record, which is pushed and delivered. They follow the check of
// the host, the last of enrollFinishSteps.
var deployKeysRemovalSteps = []engine.Step{
	{
		Title: "Prove {{.host}} takes its deliveries",
		Why: "Its deploy keys go only once it is shown to take its configuration and secrets from its registry: /etc/nixos fetches from its delivery mirror; " +
			"the delivery it took last is the one delivery/{{.host}} names, and, from the registry, the registry's newest file; its syncs took that delivery's commits; " +
			"its sync has no notice; and its fleetmgr-secrets-sync runs without deploy keys. " +
			"At ghcr.io the first file comes a few minutes after the manifest, from the inventory's workflow: until the registry has it, this asks every 30 seconds, for up to 20 minutes. " +
			"Then it syncs the host once and looks again. When something still does not hold, the run stops here, and the keys stay.",
		When: keysToRemove,
		Do:   engine.Func(proveDelivery),
	},
	{
		Title: "Remove {{.host}}'s deploy keys",
		Why: "Asked first. Their registrations on the forge go first, as that is what ends their access, matched by the key itself; then the key files on the host; " +
			"then init makes its enrollment file again, without them, and it is copied here and checked.",
		When: func(x *engine.Ctx) (bool, string) {
			if x.Value("delivery_proven") != "true" && !x.Options.DryRun {
				return false, "its deliveries are not proven"
			}
			return true, ""
		},
		Do: engine.Func(removeDeployKeys),
	},
	{
		Title: "Update its record on host/{{.host}}",
		Why:   "fleetmgr secrets host-enroll updates the record alone, in a commit of its own, host-enroll: {{.host}}, its deploy keys removed.",
		When:  keysRemoved,
		Do:    engine.Func(runHostEnroll),
	},
	{
		Title: "Push host/{{.host}}",
		Why:   "The record is part of the branch {{.host}} takes its secrets from.",
		When: func(x *engine.Ctx) (bool, string) {
			if ok, why := keysRemoved(x); !ok {
				return false, why
			}
			return aheadOfUpstream(x)
		},
		Do: secrets.PushBranch(),
	},
	{
		Title: "Deliver {{.host}} again",
		Why:   "Its secrets branch moved, and it takes only the commit its manifest names: fleetmgr host deliver signs the manifest anew and sends its file.",
		When:  keysRemoved,
		Do:    engine.Func(deliverEnrolled),
	},
}

// keysToRemove is whether the host has deploy keys left to remove: it takes
// deliveries, and its enrollment file names keys, or it has key files.
func keysToRemove(x *engine.Ctx) (bool, string) {
	switch {
	case !takesDeliveries(x):
		return false, "it fetches from the forge, which needs its deploy keys"
	case x.Value("deploy_key") == "" && x.Value("config_key") == "" && x.Value("has_secrets_key") != "true" && x.Value("has_config_key") != "true":
		return false, "it has no deploy keys"
	}
	if ok, _ := wantSync(x); !ok {
		return false, "not asked to sync it (--sync): its deploy keys stay until a run that syncs it shows that it takes its deliveries"
	}
	return true, ""
}

func keysRemoved(x *engine.Ctx) (bool, string) {
	if x.Value("keys_removed") != "true" && !x.Options.DryRun {
		return false, "its deploy keys were not removed"
	}
	return true, ""
}

// hostDelivery is what the proof reads on the host.
type hostDelivery struct {
	origin       string            // the origin of /etc/nixos
	last         map[string]string // /var/lib/fleet-sync/delivery/last
	accepted     string            // /var/lib/fleet-sync/accepted
	acceptedHost string            // /var/lib/fleet/accepted/host
	notice       string            // the kind of the sync's notice, if any
	keyFiles     []string          // the deploy keys it has files of
	optionalKeys bool              // its fleetmgr-secrets-sync makes deploy keys only when asked
}

// deliveryLookScript prints what the proof reads, one fact a line; the
// delivery record's lines come with "last." before them.
const deliveryLookScript = `set -u
echo "origin=$(sudo -n git -c safe.directory=/etc/nixos -C /etc/nixos remote get-url origin 2>/dev/null)"
sudo -n cat /var/lib/fleet-sync/delivery/last 2>/dev/null | sed 's/^/last./'
echo "accepted=$(sudo -n cat /var/lib/fleet-sync/accepted 2>/dev/null)"
echo "accepted_host=$(sudo -n cat /var/lib/fleet/accepted/host 2>/dev/null)"
echo "notice=$(sudo -n sed -n 's/^kind=//p' /var/lib/fleet-sync/status 2>/dev/null)"
for k in secrets_deploy_key config_deploy_key; do
  if sudo -n test -e /var/lib/fleet/$k || sudo -n test -e /var/lib/fleet/$k.pub; then echo "key_file=$k"; fi
done
fleetmgr-secrets-sync --help 2>&1 | grep -q -e --deploy-keys && echo optional_keys=true || echo optional_keys=false`

// lookAtDelivery reads the host's side of the proof, as support.
func lookAtDelivery(x *engine.Ctx) (hostDelivery, error) {
	s := hostDelivery{last: map[string]string{}}
	res, err := fleetmgr.OnHost(deliveryLookScript).ReadOnly().Quiet().Run(x)
	if err != nil {
		return s, err
	}
	for _, line := range strings.Split(res.Stdout, "\n") {
		k, v, ok := strings.Cut(strings.TrimSpace(line), "=")
		if !ok {
			continue
		}
		switch {
		case strings.HasPrefix(k, "last."):
			s.last[strings.TrimPrefix(k, "last.")] = v
		case k == "origin":
			s.origin = v
		case k == "accepted":
			s.accepted = v
		case k == "accepted_host":
			s.acceptedHost = v
		case k == "notice":
			s.notice = v
		case k == "key_file":
			s.keyFiles = append(s.keyFiles, v)
		case k == "optional_keys":
			s.optionalKeys = v == "true"
		}
	}
	return s, nil
}

// gaps says what does not hold yet of the proof's delivery checks, against
// the manifest tag and the registry's newest version (nil for none): none
// when the host takes its deliveries.
func (s hostDelivery) gaps(host string, tag *delivery.Tag, reg *delivery.OCIVersion) []string {
	var g []string
	m := tag.Manifest
	if s.origin != deliveryMirror {
		g = append(g, "/etc/nixos fetches from "+orNothing(s.origin)+", not from its delivery mirror, "+deliveryMirror)
	}
	signed, err := delivery.ParseTime(s.last["tagger_date"])
	switch {
	case s.last["tagger_date"] == "":
		g = append(g, host+" has taken no delivery yet")
	case err != nil || signed.Before(tag.Tagger):
		g = append(g, "the delivery "+host+" took last was signed "+s.last["tagger_date"]+", before "+delivery.FormatTime(tag.Tagger)+", when delivery/"+host+" was")
	case s.last["source"] == "registry" && (reg == nil || strings.Trim(s.last["etag"], `"`) != strings.TrimPrefix(reg.Layer.Digest, "sha256:")):
		g = append(g, "the file "+host+" took last from the registry is not the registry's newest")
	}
	if s.accepted != m.Config {
		g = append(g, "its configuration is at "+orNothing(s.accepted)+", not at "+m.Config+", the commit delivery/"+host+" names")
	}
	if s.acceptedHost != m.Secrets {
		g = append(g, "its secrets are at "+orNothing(s.acceptedHost)+", not at "+m.Secrets+", the commit delivery/"+host+" names")
	}
	if s.notice != "" {
		g = append(g, "its sync has a notice, "+s.notice+", which fleetmgr host check "+host+" shows")
	}
	return g
}

func orNothing(s string) string {
	if s == "" {
		return "nothing"
	}
	return s
}

// hasFileFor is whether the registry's newest version is under this manifest,
// or a later one: the file the host is to take.
func hasFileFor(reg *delivery.OCIVersion, tag *delivery.Tag) bool {
	return reg != nil && !reg.ManifestTime.Before(tag.Tagger)
}

// manifestTag reads and checks the host's manifest in the inventory, the tag
// delivery/<host>, as host check does.
func manifestTag(x *engine.Ctx) (*delivery.Tag, error) {
	flake, host := x.Value("flake"), x.Value("host")
	ref := ""
	for _, r := range []string{"refs/fleet/delivery/", "refs/tags/delivery/"} {
		if out, err := engine.Silently(x, nil, "git", "-C", flake, "rev-parse", "-q", "--verify", r+host); err == nil && out != "" {
			ref = r + host
			break
		}
	}
	if ref == "" {
		return nil, fmt.Errorf("%s has no manifest of %s, delivery/%s: run fleetmgr host deliver %s", flake, host, host, host)
	}
	r := &deliveryRun{x: x, flake: flake}
	if origin, err := fleetmgr.OriginOf(x, flake); err == nil {
		if p, _, err := fleetmgr.TrustedSigners(origin); err == nil {
			r.signers = p
		}
	}
	if r.signers == "" {
		return nil, errors.New("you keep no copy of the inventory's keys to check delivery/" + host + " against: run fleetmgr trust signers --flake " + flake)
	}
	h := &deliveryHost{name: host}
	if err := r.checkTag(h, ref); err != nil {
		return nil, fmt.Errorf("delivery/%s: %w", host, err)
	}
	return h.tag, nil
}

// registryCurrent is the registry's newest version for the host's id, nil
// when it has none, read anonymously, as the host reads it.
func registryCurrent(x *engine.Ctx, m delivery.Manifest) (*delivery.OCIVersion, error) {
	c, err := delivery.NewRegistry(deliveryHTTP(), m.Store, nil)
	if err != nil {
		return nil, err
	}
	noteRetries(x, c)
	cur, err := c.Current(x.Context, m.ID)
	if err != nil {
		return nil, fmt.Errorf("asking %s: %w", c.Address.Registry, err)
	}
	return cur, nil
}

// proveDelivery runs the proof, and records it as delivery_proven.
func proveDelivery(x *engine.Ctx) error {
	host := x.Value("host")
	if x.Options.DryRun {
		x.UI.Skip("dry run: not looked at")
		return nil
	}
	stay := "the deploy keys stay until " + host + " has taken a delivery: run fleetmgr host enroll " + host + " again"
	s, err := proveTaken(x, stay)
	if err != nil {
		return err
	}
	if !s.optionalKeys {
		return fmt.Errorf("%s's fleetmgr-secrets-sync makes deploy keys whether asked to or not: sync %s to a fleet-manager that runs without deploy keys, then run this again", host, host)
	}
	x.UI.OK(host + " fetches from its delivery mirror, took the delivery delivery/" + host + " names, and its syncs took its commits, with no notice")
	x.UI.OK("its fleetmgr-secrets-sync runs without deploy keys")
	x.Values["delivery_proven"] = "true"
	return nil
}

// proveTaken checks that the host took the delivery its manifest names, and
// the registry's newest file; if not, it waits for the file, syncs the host
// once and looks again. stay is what the run says when it still does not
// hold.
func proveTaken(x *engine.Ctx, stay string) (hostDelivery, error) {
	host := x.Value("host")
	tag, err := manifestTag(x)
	if err != nil {
		return hostDelivery{}, err
	}
	x.UI.OK("delivery/" + host + " was signed " + delivery.FormatTime(tag.Tagger) + ", for configuration " + tag.Manifest.Config + " and secrets " + tag.Manifest.Secrets)
	reg, err := registryCurrent(x, tag.Manifest)
	if err != nil {
		return hostDelivery{}, err
	}
	s, err := lookAtDelivery(x)
	if err != nil {
		return s, err
	}
	gaps := s.gaps(host, tag, reg)
	if len(gaps) == 0 {
		return s, nil
	}
	for _, g := range gaps {
		x.UI.Skip("not yet: " + g)
	}
	if !hasFileFor(reg, tag) {
		if reg, err = waitForFile(x, tag); err != nil {
			return s, fmt.Errorf("%w; %s", err, stay)
		}
	}
	x.UI.Text("Syncing " + host + ", to take its delivery:")
	if err := syncHostOnce(x); err != nil {
		return s, err
	}
	if s, err = lookAtDelivery(x); err != nil {
		return s, err
	}
	if gaps = s.gaps(host, tag, reg); len(gaps) > 0 {
		for _, g := range gaps {
			x.UI.Fail(g)
		}
		return s, errors.New(stay)
	}
	return s, nil
}

// syncHostOnce starts the host's sync as support and waits for it; a sync
// that fails is said, and what it left is for the caller to look at.
func syncHostOnce(x *engine.Ctx) error {
	_, err := fleetmgr.StillRunning(fleetmgr.OnHost("sudo -n systemctl reset-failed config-auto-update 2>/dev/null; sudo -n systemctl start config-auto-update"),
		"the sync", "config-auto-update", "{{.user}}").Run(x)
	if err != nil && x.Context.Err() != nil {
		return err
	}
	if err != nil {
		x.UI.Note("The sync failed (" + err.Error() + "); what it left is looked at below.")
	}
	return nil
}

// waitForFile asks the registry for the host's file under its manifest, or a
// later one, every proofPoll, for up to proofWait, a line each time.
func waitForFile(x *engine.Ctx, tag *delivery.Tag) (*delivery.OCIVersion, error) {
	m := tag.Manifest
	x.UI.Note(fmt.Sprintf("The registry has no file for %s under the manifest signed %s yet; at ghcr.io the inventory's workflow pushes it a few minutes after the manifest. "+
		"Asking every %s, for up to %s.", m.Host, delivery.FormatTime(tag.Tagger), spell(proofPoll), spell(proofWait)))
	for waited := time.Duration(0); waited < proofWait; {
		if err := proofSleep(x, proofPoll); err != nil {
			return nil, err
		}
		waited += proofPoll
		cur, err := registryCurrent(x, m)
		switch {
		case err != nil:
			x.UI.Text(fmt.Sprintf("after %s: %v", spell(waited), err))
		case cur == nil:
			x.UI.Text(fmt.Sprintf("after %s: no version yet", spell(waited)))
		case !hasFileFor(cur, tag):
			x.UI.Text(fmt.Sprintf("after %s: version %d, under the manifest signed %s, an older one", spell(waited), cur.Seq, delivery.FormatTime(cur.ManifestTime)))
		default:
			x.UI.OK(fmt.Sprintf("after %s: version %d, under the manifest signed %s", spell(waited), cur.Seq, delivery.FormatTime(cur.ManifestTime)))
			return cur, nil
		}
	}
	return nil, fmt.Errorf("after %s the registry still has no file for %s under the manifest signed %s: look at the inventory's workflow", spell(proofWait), m.Host, delivery.FormatTime(tag.Tagger))
}

// spell writes a wait as people say it: 20 minutes, 30 seconds, 1 minute 30
// seconds.
func spell(d time.Duration) string {
	unit := func(n int, one string) string {
		if n == 1 {
			return "1 " + one
		}
		return strconv.Itoa(n) + " " + one + "s"
	}
	m, sec := int(d/time.Minute), int(d%time.Minute/time.Second)
	switch {
	case m == 0:
		return unit(sec, "second")
	case sec == 0:
		return unit(m, "minute")
	}
	return unit(m, "minute") + " " + unit(sec, "second")
}

// removableKey is a deploy key to remove: the public key, the repository it
// is registered on, and how that repository is named in what is said.
type removableKey struct{ key, remote, what string }

// removeDeployKeys asks, then removes the host's deploy keys: on the forge,
// then the files on the host, then from its enrollment file, which is copied
// here and checked. keys_removed records it.
func removeDeployKeys(x *engine.Ctx) error {
	host := x.Value("host")
	res, err := fleetmgr.OnHost(`for k in secrets_deploy_key config_deploy_key; do sudo -n cat /var/lib/fleet/$k.pub 2>/dev/null | sed "s/^/$k /"; done`).
		ReadOnly().Quiet().Run(x)
	if err != nil {
		return err
	}
	onHost := map[string]string{}
	for _, line := range strings.Split(res.Stdout, "\n") {
		if k, v, ok := strings.Cut(strings.TrimSpace(line), " "); ok {
			onHost[k] = v
		}
	}
	secretsOrigin, _ := engine.Silently(x, nil, "git", "-C", x.Value("repo"), "remote", "get-url", "origin")
	var keys []removableKey
	add := func(key, remote, what string) {
		if key == "" || len(strings.Fields(key)) < 2 {
			return
		}
		for _, k := range keys {
			if k.remote == remote && keyBody(k.key) == keyBody(key) {
				return
			}
		}
		keys = append(keys, removableKey{key, remote, what})
	}
	add(x.Value("deploy_key"), secretsOrigin, "the secrets repository")
	add(onHost["secrets_deploy_key"], secretsOrigin, "the secrets repository")
	// A configuration key is registered only on a configuration repository
	// reached over SSH; on another it has nothing to delete.
	if sshURL(x.Value("config_url")) {
		add(x.Value("config_key"), x.Value("config_url"), "the configuration repository")
		add(onHost["config_deploy_key"], x.Value("config_url"), "the configuration repository")
	}
	var list []string
	for _, k := range keys {
		list = append(list, "  "+keyFingerprint(k.key)+" on "+k.what)
	}
	if len(list) == 0 {
		list = append(list, "  none registered: only the files go")
	}
	x.UI.Text(host + " takes its deliveries, and its deploy keys go:\n" + strings.Join(list, "\n") +
		"\nthen /var/lib/fleet/secrets_deploy_key and config_deploy_key on " + host + ", and they leave its enrollment file and its record.")
	ok, err := x.Approve("Remove " + host + "'s deploy keys?")
	if err != nil {
		return err
	}
	if !ok {
		x.UI.Note("They stay; run this again to remove them.")
		return nil
	}
	for _, k := range keys {
		if err := deregisterKey(x, k); err != nil {
			return err
		}
	}
	if _, err := fleetmgr.OnHost("sudo -n rm -f /var/lib/fleet/secrets_deploy_key /var/lib/fleet/secrets_deploy_key.pub " +
		"/var/lib/fleet/config_deploy_key /var/lib/fleet/config_deploy_key.pub").OK("deleted the key files on " + host).Run(x); err != nil {
		return err
	}
	if _, err := fleetmgr.OnHost("sudo -n fleetmgr-secrets-sync init --state /var/lib/fleet --host {{.host}}").
		OK("made its enrollment file again").Run(x); err != nil {
		return err
	}
	recipient, bundle := x.Value("recipient"), x.Value("bundle_recipient")
	if err := copyEnrollmentWith(x, fleetmgr.OnHost); err != nil {
		return err
	}
	if x.Options.DryRun {
		return nil
	}
	switch {
	case x.Value("deploy_key") != "" || x.Value("config_key") != "":
		return errors.New("the enrollment file from " + host + " still names deploy keys, after init without --deploy-keys: look at /var/lib/fleet on " + host)
	case x.Value("recipient") != recipient || x.Value("bundle_recipient") != bundle:
		return errors.New("the enrollment file from " + host + " names another age key or bundle key than before: look at /var/lib/fleet on " + host + " before going on")
	}
	x.UI.OK("its enrollment file names no deploy keys")
	x.Values["keys_removed"] = "true"
	return nil
}

// deregisterKey deletes a deploy key on the forge: with --deregister-with,
// with gh, matched by the key itself, or on the web page.
func deregisterKey(x *engine.Ctx, k removableKey) error {
	x.Values["key_line"] = k.key
	if cmd := x.Value("deregister-with"); cmd != "" {
		_, err := engine.Cmd("sh", "-c", cmd).StdinFrom("key_line").StdinNote("the public key").OK("deleted it from " + k.what).Run(x)
		return err
	}
	m := githubRemote.FindStringSubmatch(k.remote)
	_, noGh := x.LookPath("gh")
	if noGh == nil && m != nil {
		_, noGh = engine.Silently(x, nil, "gh", "auth", "status")
	}
	if noGh != nil || m == nil {
		x.UI.Note("Delete it on the forge: " + k.what + " → Settings → Deploy keys, the key whose fingerprint is " + keyFingerprint(k.key) +
			" (titled " + x.Value("host") + " when fleetmgr registered it).")
		return engine.WaitFor(x, "Deleted it?")
	}
	keys, err := deployKeys(x, m[1])
	if err != nil {
		return err
	}
	body := keyBody(k.key)
	found := false
	for _, d := range keys {
		if d.Key != body {
			continue
		}
		found = true
		x.Values["key_id"], x.Values["slug"] = strconv.FormatInt(d.ID, 10), m[1]
		if _, err := engine.Cmd("gh", "repo", "deploy-key", "delete", "{{.key_id}}", "--repo", "{{.slug}}").
			OK("deleted " + d.Title + " from " + m[1]).Run(x); err != nil {
			return err
		}
	}
	if !found {
		x.UI.OK(m[1] + " has no such deploy key")
		return nil
	}
	if x.Options.DryRun {
		return nil
	}
	if keys, err = deployKeys(x, m[1]); err != nil {
		return err
	}
	if slices.ContainsFunc(keys, func(d deployKey) bool { return d.Key == body }) {
		return errors.New("GitHub still lists the key on " + m[1])
	}
	return nil
}

// keyBody is a public key's type and key, without its comment, as GitHub
// lists it.
func keyBody(key string) string {
	f := strings.Fields(key)
	if len(f) < 2 {
		return key
	}
	return f[0] + " " + f[1]
}

// keyFingerprint is a public key's SHA256 fingerprint, as ssh-keygen -l and
// GitHub's page show it, or the key itself when it is not one.
func keyFingerprint(key string) string {
	if fp, err := fingerprint(key); err == nil {
		return fp
	}
	return keyBody(key)
}
