package flows

import (
	"bytes"
	"context"
	"encoding/hex"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/delivery"
	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/engine"
	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/ui"
)

// proofHost answers the proof's look at the host with answer(n), n the
// number of syncs run so far, and notes each sync.
type proofHost struct {
	answer func(syncs int) string
	syncs  *int
}

func (h proofHost) Run(ctx context.Context, spec engine.Spec) (engine.Result, error) {
	if spec.Name != "ssh" {
		return engine.Exec{}.Run(ctx, spec)
	}
	script := spec.Args[len(spec.Args)-1]
	switch {
	case strings.Contains(script, "optional_keys"):
		return engine.Result{Stdout: h.answer(*h.syncs)}, nil
	case strings.Contains(script, "systemctl start config-auto-update"):
		*h.syncs++
	}
	return engine.Result{}, nil
}

// states answers with states[n], the last once they run out.
func states(s ...string) func(int) string {
	return func(n int) string { return s[min(n, len(s)-1)] }
}

// proofRun is desk1 delivered to a registry stand-in, for the proof.
type proofRun struct {
	f     *dlFixture
	o     *ociRun
	tag   *delivery.Tag
	etag  string // the registry's newest file's digest, in hex
	syncs int
}

func newProofRun(t *testing.T) *proofRun {
	t.Helper()
	f, o := newOCIRun(t)
	t.Setenv("FLEETMGR_REGISTRY_USERNAME", "maintainer")
	t.Setenv("FLEETMGR_REGISTRY_PASSWORD", "registry-password-1")
	if err := o.deliver(map[string]string{"host": "desk1", "yes": "true"}); err != nil {
		t.Fatalf("%v\n%s", err, f.out)
	}
	t.Setenv("FLEETMGR_REGISTRY_PASSWORD", "")
	p := &proofRun{f: f, o: o, etag: strings.TrimPrefix(o.newest(t).Layer, "sha256:")}
	tag, err := manifestTag(p.ctx(states("")))
	if err != nil {
		t.Fatalf("%v\n%s", err, f.out)
	}
	p.tag = tag
	oldSleep := proofSleep
	proofSleep = func(*engine.Ctx, time.Duration) error { return nil }
	t.Cleanup(func() { proofSleep = oldSleep })
	return p
}

func (p *proofRun) ctx(answer func(int) string) *engine.Ctx {
	p.f.out.Reset()
	x := p.f.ctx()
	x.Runner = proofHost{answer: answer, syncs: &p.syncs}
	x.Values["flake"], x.Values["host"], x.Values["user"], x.Values["address"] = p.f.inv, "desk1", "support", "desk1"
	return x
}

// taken is the host's answer once it took the delivery: the registry's file
// etag, under the manifest, its commits accepted, no notice.
func (p *proofRun) taken(etag string) string {
	m := p.tag.Manifest
	return "origin=" + deliveryMirror + "\n" +
		"last.etag=\"" + etag + "\"\nlast.seq=1\nlast.not_after=" + delivery.FormatTime(m.NotAfter) + "\n" +
		"last.tagger_date=" + delivery.FormatTime(p.tag.Tagger) + "\nlast.format=1\nlast.source=registry\n" +
		"accepted=" + m.Config + "\naccepted_host=" + m.Secrets + "\nnotice=\n" +
		"key_file=secrets_deploy_key\nkey_file=config_deploy_key\noptional_keys=true\n"
}

// onForge is the host's answer before its first delivery: it runs the
// configuration with the registry, taken from the forge.
func (p *proofRun) onForge() string {
	m := p.tag.Manifest
	return "origin=ssh://git@forge/srv/inventory.git\naccepted=" + m.Config + "\naccepted_host=" + m.Secrets + "\nnotice=\n" +
		"key_file=secrets_deploy_key\noptional_keys=true\n"
}

// A host that took the delivery is proven at once, with no sync.
func TestTheProofHoldsForAHostThatTookItsDelivery(t *testing.T) {
	p := newProofRun(t)
	x := p.ctx(states(p.taken(p.etag)))
	if err := proveDelivery(x); err != nil {
		t.Fatalf("%v\n%s", err, p.f.out)
	}
	if x.Value("delivery_proven") != "true" || p.syncs != 0 {
		t.Errorf("proven %q after %d syncs\n%s", x.Value("delivery_proven"), p.syncs, p.f.out)
	}
	if out := flat(p.f.out.String()); !strings.Contains(out, "its fleetmgr-secrets-sync runs without deploy keys") {
		t.Errorf("output:\n%s", out)
	}
}

// A host that runs the configuration with its registry, taken from the
// forge, is synced once, and then takes its delivery.
func TestTheProofSyncsAHostOnceToTakeItsDelivery(t *testing.T) {
	p := newProofRun(t)
	x := p.ctx(states(p.onForge(), p.taken(p.etag)))
	if err := proveDelivery(x); err != nil {
		t.Fatalf("%v\n%s", err, p.f.out)
	}
	out := flat(p.f.out.String())
	if x.Value("delivery_proven") != "true" || p.syncs != 1 {
		t.Errorf("proven %q after %d syncs\n%s", x.Value("delivery_proven"), p.syncs, out)
	}
	for _, want := range []string{"not yet: /etc/nixos fetches from ssh://git@forge/srv/inventory.git, not from its delivery mirror", "not yet: desk1 has taken no delivery yet"} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
}

// Each check of the proof, failing alone after the sync, stops the run with
// the keys kept, and says what does not hold.
func TestTheProofStopsWithTheKeysKept(t *testing.T) {
	p := newProofRun(t)
	m := p.tag.Manifest
	good := p.taken(p.etag)
	for _, c := range []struct{ name, from, to, want string }{
		{"origin", "origin=" + deliveryMirror, "origin=ssh://git@forge/srv/inventory.git", "/etc/nixos fetches from ssh://git@forge/srv/inventory.git, not from its delivery mirror"},
		{"older delivery", "last.tagger_date=" + delivery.FormatTime(p.tag.Tagger), "last.tagger_date=2020-01-01T00:00:00Z",
			"the delivery desk1 took last was signed 2020-01-01T00:00:00Z, before " + delivery.FormatTime(p.tag.Tagger)},
		{"other file", "last.etag=\"" + p.etag, "last.etag=\"" + strings.Repeat("0", 64), "the file desk1 took last from the registry is not the registry's newest"},
		{"configuration", "accepted=" + m.Config, "accepted=" + strings.Repeat("1", 40), "its configuration is at " + strings.Repeat("1", 40) + ", not at " + m.Config},
		{"secrets", "accepted_host=" + m.Secrets, "accepted_host=", "its secrets are at nothing, not at " + m.Secrets},
		{"notice", "notice=", "notice=delivery-behind", "its sync has a notice, delivery-behind"},
	} {
		t.Run(c.name, func(t *testing.T) {
			p.syncs = 0
			x := p.ctx(states(strings.Replace(good, c.from, c.to, 1)))
			err := proveDelivery(x)
			if err == nil || err.Error() != "the deploy keys stay until desk1 has taken a delivery: run fleetmgr host enroll desk1 again" {
				t.Fatalf("err = %v\n%s", err, p.f.out)
			}
			out := flat(p.f.out.String())
			if !strings.Contains(out, c.want) || p.syncs != 1 || x.Value("delivery_proven") == "true" {
				t.Errorf("syncs %d, output lacks %q:\n%s", p.syncs, c.want, out)
			}
		})
	}
}

// A host whose own fleetmgr-secrets-sync makes deploy keys anyway keeps
// them: removing them would have its next init make them again.
func TestTheProofStopsOnToolsThatMakeKeysAnyway(t *testing.T) {
	p := newProofRun(t)
	x := p.ctx(states(strings.Replace(p.taken(p.etag), "optional_keys=true", "optional_keys=false", 1)))
	err := proveDelivery(x)
	if err == nil || !strings.Contains(err.Error(), "sync desk1 to a fleet-manager that runs without deploy keys, then run this again") {
		t.Fatalf("err = %v\n%s", err, p.f.out)
	}
	if x.Value("delivery_proven") == "true" {
		t.Error("proven")
	}
}

// laterVersion puts a version of desk1's tag at the registry under a manifest
// signed at when, with a layer of its own, and returns that layer's digest.
func (p *proofRun) laterVersion(t *testing.T, when time.Time, seq int64, fill byte) string {
	t.Helper()
	digest := hex.EncodeToString(bytes.Repeat([]byte{fill}, 32))
	layer := delivery.Descriptor{MediaType: delivery.OCILayerType, Digest: "sha256:" + digest, Size: 1 << 16}
	m, err := delivery.OCIManifest(layer, strings.Repeat("c", 64), when, seq)
	if err != nil {
		t.Fatal(err)
	}
	p.o.reg.Put(dlID, m)
	return digest
}

// Until the registry has a file under the manifest, the proof asks again,
// a line each time; once it has, the host is synced and takes it.
func TestTheProofWaitsForTheRegistrysFile(t *testing.T) {
	p := newProofRun(t)
	p.laterVersion(t, p.tag.Tagger.Add(-time.Hour), 2, 0xaa)
	calls := 0
	var digest string
	proofSleep = func(*engine.Ctx, time.Duration) error {
		if calls++; calls == 3 {
			digest = p.laterVersion(t, p.tag.Tagger, 3, 0xbb)
		}
		return nil
	}
	// After the sync, the host has the file put there on the third ask.
	x := p.ctx(func(n int) string {
		if n == 0 {
			return p.onForge()
		}
		return p.taken(digest)
	})
	if err := proveDelivery(x); err != nil {
		t.Fatalf("%v\n%s", err, p.f.out)
	}
	out := flat(p.f.out.String())
	if x.Value("delivery_proven") != "true" || p.syncs != 1 || calls != 3 {
		t.Errorf("proven %q after %d syncs and %d asks\n%s", x.Value("delivery_proven"), p.syncs, calls, out)
	}
	for _, want := range []string{"Asking every 30 seconds, for up to 20 minutes",
		"after 30 seconds: version 2, under the manifest signed " + delivery.FormatTime(p.tag.Tagger.Add(-time.Hour)) + ", an older one",
		"after 1 minute: version 2", "after 1 minute 30 seconds: version 3, under the manifest signed " + delivery.FormatTime(p.tag.Tagger)} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
}

// A registry that never gets the file stops the proof after 20 minutes,
// with no sync, and the keys kept.
func TestTheProofGivesUpOnALateRegistry(t *testing.T) {
	p := newProofRun(t)
	p.laterVersion(t, p.tag.Tagger.Add(-time.Hour), 2, 0xaa)
	calls := 0
	proofSleep = func(*engine.Ctx, time.Duration) error { calls++; return nil }
	x := p.ctx(states(p.onForge()))
	err := proveDelivery(x)
	if err == nil || !strings.Contains(err.Error(), "after 20 minutes the registry still has no file for desk1 under the manifest signed "+delivery.FormatTime(p.tag.Tagger)) ||
		!strings.HasSuffix(err.Error(), "the deploy keys stay until desk1 has taken a delivery: run fleetmgr host enroll desk1 again") {
		t.Fatalf("err = %v\n%s", err, p.f.out)
	}
	if calls != 40 || p.syncs != 0 {
		t.Errorf("%d asks, %d syncs", calls, p.syncs)
	}
}

// host check notes deploy keys left on a host that takes deliveries.
func TestHostCheckNotesDeployKeysLeftOnADeliveryHost(t *testing.T) {
	p := newProofRun(t)
	x := p.f.ctx()
	x.Runner = sshStub{"etag=\"" + p.etag + "\"\nseq=1\ndeploy_key_file=secrets_deploy_key\ndeploy_key_file=config_deploy_key\n"}
	x.Values["flake"], x.Values["host"], x.Values["user"], x.Values["address"] = p.f.inv, "desk1", "support", "desk1"
	p.f.out.Reset()
	if hostDeliveryStep.Hide(x) {
		t.Fatal("the step is left out")
	}
	if err := checkHostDelivery(x); err != nil {
		t.Fatalf("%v\n%s", err, p.f.out)
	}
	out := flat(p.f.out.String())
	for _, want := range []string{"desk1 accepted the newest version",
		"desk1 still has deploy keys (/var/lib/fleet/secrets_deploy_key, /var/lib/fleet/config_deploy_key), which a host that takes deliveries does not need: fleetmgr host enroll desk1 removes them"} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
}

const (
	removalSecretsKey = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIDdBK90 fleet-secrets@pi"
	removalConfigKey  = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIConfig9 fleet-config@pi"
	removalKeyless    = "version: 1\nhost: pi\ncreated: 2026-10-18T12:14:02Z\n" +
		"age_recipient: age1pq1testrecipient\nbundle_recipient: age1pq1testbundle\n"
)

// removalHost answers like pi with both keys, whose init then writes doc.
func removalHost(doc, origin string, gh func(engine.Spec) (engine.Result, error)) func(engine.Spec) (engine.Result, error) {
	return func(s engine.Spec) (engine.Result, error) {
		last := ""
		if len(s.Args) > 0 {
			last = s.Args[len(s.Args)-1]
		}
		switch {
		case s.Name == "ssh" && strings.Contains(last, ".pub 2>/dev/null"):
			return engine.Result{Stdout: "secrets_deploy_key " + removalSecretsKey + "\nconfig_deploy_key " + removalConfigKey + "\n"}, nil
		case s.Name == "ssh" && strings.Contains(last, "pi.enroll"):
			return engine.Result{Stdout: doc + sumOf(doc) + "  /var/lib/fleet/pi.enroll\n"}, nil
		case s.Name == "git" && strings.Contains(strings.Join(s.Args, " "), "remote get-url origin"):
			return engine.Result{Stdout: origin}, nil
		case s.Name == "gh" && gh != nil:
			return gh(s)
		}
		return engine.Result{}, nil
	}
}

func removalCtx(t *testing.T, respond func(engine.Spec) (engine.Result, error), values map[string]string) (*engine.Ctx, *engine.Fake, *bytes.Buffer) {
	t.Helper()
	var out bytes.Buffer
	fake := &engine.Fake{Respond: respond}
	x := &engine.Ctx{Context: context.Background(), UI: ui.NewWith(&out, nil), Runner: fake, Options: engine.Options{Yes: true},
		Values: map[string]string{"host": "pi", "address": "pi", "user": "support", "repo": t.TempDir(),
			"deploy_key": removalSecretsKey, "config_key": removalConfigKey, "config_url": "ssh://git@forge/srv/inventory.git",
			"recipient": "age1pq1testrecipient", "bundle_recipient": "age1pq1testbundle",
			"delivery_url": "oci://registry.example.org/example-org/fleet"},
		Stdin: strings.NewReader(""), LookPath: func(t string) (string, error) { return "/fake/bin/" + t, nil }}
	for k, v := range values {
		x.Values[k] = v
	}
	return x, fake, &out
}

// The removal deletes both registrations first, then the files, then makes
// the enrollment file again without them, copies it and checks it.
func TestTheRemovalDeregistersThenDeletesThenEnrollsAgain(t *testing.T) {
	x, fake, out := removalCtx(t, removalHost(removalKeyless, "ssh://git@forge/srv/secrets.git\n", nil),
		map[string]string{"deregister-with": "cat >> /forge/removed"})
	if err := removeDeployKeys(x); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	var steps []string
	var stdins []string
	for _, s := range fake.Ran {
		c := s.String()
		switch {
		case strings.Contains(c, "/forge/removed"):
			steps, stdins = append(steps, "deregister"), append(stdins, s.Stdin)
		case strings.Contains(c, "rm -f /var/lib/fleet/secrets_deploy_key"):
			steps = append(steps, "rm")
		case strings.Contains(c, "fleetmgr-secrets-sync init"):
			if strings.Contains(c, "--deploy-keys") {
				t.Errorf("init with --deploy-keys: %s", c)
			}
			steps = append(steps, "init")
		case strings.Contains(c, "cat /var/lib/fleet/{{.host}}.enroll"), strings.Contains(c, "cat /var/lib/fleet/pi.enroll"):
			steps = append(steps, "copy")
		}
	}
	if want := []string{"deregister", "deregister", "rm", "init", "copy"}; !slices.Equal(steps, want) {
		t.Errorf("ran %v, want %v\n%s", steps, want, strings.Join(fake.Commands(), "\n"))
	}
	if !slices.Equal(stdins, []string{removalSecretsKey, removalConfigKey}) {
		t.Errorf("deregistered %q", stdins)
	}
	if x.Value("keys_removed") != "true" || x.Value("deploy_key") != "" || x.Value("config_key") != "" {
		t.Errorf("keys_removed %q, deploy_key %q, config_key %q", x.Value("keys_removed"), x.Value("deploy_key"), x.Value("config_key"))
	}
	if got := flat(out.String()); !strings.Contains(got, "its enrollment file names no deploy keys") {
		t.Errorf("output:\n%s", got)
	}
}

// With gh, each key is found by its body on its repository and deleted by
// its id, and GitHub is asked again that it is gone.
func TestTheRemovalDeletesTheKeysWithGh(t *testing.T) {
	listed := map[string]bool{"example-org/secrets": true, "example-org/inventory": true}
	ids := map[string]string{"example-org/secrets": "7", "example-org/inventory": "9"}
	keys := map[string]string{"example-org/secrets": removalSecretsKey, "example-org/inventory": removalConfigKey}
	gh := func(s engine.Spec) (engine.Result, error) {
		a := strings.Join(s.Args, " ")
		for slug := range listed {
			switch {
			case a == "api repos/"+slug+"/keys":
				if !listed[slug] {
					return engine.Result{Stdout: "[]"}, nil
				}
				return engine.Result{Stdout: `[{"id":` + ids[slug] + `,"title":"pi","key":"` + keyBody(keys[slug]) + `","read_only":true}]`}, nil
			case a == "repo deploy-key delete "+ids[slug]+" --repo "+slug:
				listed[slug] = false
			}
		}
		return engine.Result{}, nil
	}
	x, fake, out := removalCtx(t, removalHost(removalKeyless, "git@github.com:example-org/secrets.git\n", gh),
		map[string]string{"config_url": "git@github.com:example-org/inventory.git"})
	if err := removeDeployKeys(x); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	cmds := strings.Join(fake.Commands(), "\n")
	for _, want := range []string{"gh repo deploy-key delete 7 --repo example-org/secrets", "gh repo deploy-key delete 9 --repo example-org/inventory"} {
		if !strings.Contains(cmds, want) {
			t.Errorf("did not run %q:\n%s", want, cmds)
		}
	}
	if listed["example-org/secrets"] || listed["example-org/inventory"] || x.Value("keys_removed") != "true" {
		t.Errorf("listed %v, keys_removed %q\n%s", listed, x.Value("keys_removed"), out)
	}
}

// An init that still writes the keys into the enrollment file stops the
// removal before the record changes.
func TestTheRemovalStopsWhenTheFileStillNamesKeys(t *testing.T) {
	doc := removalKeyless + "secrets_deploy_pubkey: " + removalSecretsKey + "\n"
	x, _, out := removalCtx(t, removalHost(doc, "ssh://git@forge/srv/secrets.git\n", nil), map[string]string{"deregister-with": "true"})
	err := removeDeployKeys(x)
	if err == nil || !strings.Contains(err.Error(), "still names deploy keys") {
		t.Fatalf("err = %v\n%s", err, out)
	}
	if x.Value("keys_removed") == "true" {
		t.Error("keys_removed")
	}
}

// The proof runs only for a host that takes deliveries, has keys, and is
// synced.
func TestTheRemovalRunsOnlyWhereKeysAreLeft(t *testing.T) {
	for _, c := range []struct {
		values map[string]string
		why    string
	}{
		{map[string]string{"delivery_url": ""}, "it fetches from the forge, which needs its deploy keys"},
		{map[string]string{"deploy_key": "", "config_key": ""}, "it has no deploy keys"},
		{map[string]string{"sync": "false"}, "not asked to sync it (--sync)"},
		{map[string]string{"deploy_key": "", "config_key": "", "has_secrets_key": "true"}, ""},
		{map[string]string{}, ""},
	} {
		v := map[string]string{"sync": "true"}
		for k, val := range c.values {
			v[k] = val
		}
		x, _, _ := removalCtx(t, nil, v)
		ok, why := keysToRemove(x)
		if ok != (c.why == "") || !strings.HasPrefix(why, c.why) {
			t.Errorf("%v: %v, %q", c.values, ok, why)
		}
	}
}

// host enroll and host adopt end with the proof and the removal: enroll
// after its check of the host, adopt before its last word.
func TestEnrollAndAdoptEndWithTheRemoval(t *testing.T) {
	titles := func(steps []engine.Step) []string {
		var ts []string
		for _, s := range steps {
			ts = append(ts, s.Title)
		}
		return ts
	}
	enroll := titles(HostEnroll.Steps)
	at := slices.Index(enroll, "Prove {{.host}} takes its deliveries")
	if at < 1 || enroll[at-1] != "Check {{.host}}" || enroll[len(enroll)-1] != "Deliver {{.host}} again" {
		t.Errorf("host enroll's steps: %v", enroll)
	}
	adopt := titles(HostAdopt.Steps)
	// The machine case's: the owner case comes first, with a Next of its own.
	at, next := slices.Index(adopt, "Prove {{.host}} takes its deliveries"), len(adopt)-1
	if at < 1 || adopt[next] != "Next" || adopt[at-1] != "Check {{.host}}" || adopt[next-1] != "Deliver {{.host}} again" {
		t.Errorf("host adopt's steps: %v", adopt)
	}
}

func TestSpell(t *testing.T) {
	for d, want := range map[time.Duration]string{30 * time.Second: "30 seconds", time.Minute: "1 minute", 90 * time.Second: "1 minute 30 seconds",
		20 * time.Minute: "20 minutes", time.Second: "1 second"} {
		if got := spell(d); got != want {
			t.Errorf("spell(%s) = %q, want %q", d, got, want)
		}
	}
}

// A record that names deploy keys the enrollment file no longer names is
// updated alone, in a commit that says so; with a new bundle key too, the
// subject names both.
func TestSecretsHostEnrollRecordsTheRemovedKeys(t *testing.T) {
	bundle := "bundle_recipient: " + nasBundle + "\n"
	for _, c := range []struct{ record, doc, subject string }{
		{nasHead + bundle + nasDeploy, nasHead + bundle, "host-enroll: nas, its deploy keys removed"},
		{nasHead + nasDeploy, nasHead + bundle, "host-enroll: nas, its bundle key, and its deploy keys removed"},
		// Back to the forge (host enroll --forge): keys for a record that names none.
		{nasHead + bundle, nasHead + bundle + nasDeploy, "host-enroll: nas, its deploy keys added"},
		{nasHead, nasHead + bundle + nasDeploy, "host-enroll: nas, its bundle key, and its deploy keys added"},
	} {
		err, fake, out := runSecretsHostEnrollOn(t, c.record, c.doc)
		if err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
		var commit string
		for _, cmd := range fake.Commands() {
			switch {
			case strings.Contains(cmd, "git commit"):
				commit = cmd
			case strings.HasPrefix(cmd, "sops --encrypt"):
				t.Errorf("ran %s", cmd)
			}
		}
		if !strings.Contains(commit, c.subject) {
			t.Errorf("commit %q, want %q\n%s", commit, c.subject, out)
		}
	}
}

// A clone made after the host was enrolled has its branch on origin only:
// nothing to push, not a failing push.
func TestAheadOfUpstreamWithoutTheBranchHere(t *testing.T) {
	dir := t.TempDir()
	origin, clone := filepath.Join(dir, "origin.git"), filepath.Join(dir, "clone")
	for _, args := range [][]string{
		{"init", "-q", "--bare", "-b", "main", origin},
		{"clone", "-q", origin, clone},
		{"-C", clone, "-c", "user.name=t", "-c", "user.email=t@test", "commit", "-q", "--allow-empty", "-m", "first"},
		{"-C", clone, "push", "-q", "origin", "HEAD:refs/heads/main", "HEAD:refs/heads/host/desk1"},
		{"-C", clone, "fetch", "-q", "origin", "+refs/heads/host/*:refs/remotes/origin/host/*"},
	} {
		if out, err := exec.Command("git", args...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	x, _, _ := newFakeCtx(nil)
	x.Runner = engine.Exec{}
	x.Values["repo"], x.Values["host"] = clone, "desk1"
	if ok, why := aheadOfUpstream(x); ok || !strings.Contains(why, "no host/desk1 of its own") {
		t.Errorf("without the branch here: %v, %q", ok, why)
	}
	if out, err := exec.Command("git", "-C", clone, "branch", "-q", "host/desk1", "origin/host/desk1").CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if ok, why := aheadOfUpstream(x); ok || why != "nothing to push" {
		t.Errorf("level with origin: %v, %q", ok, why)
	}
	if out, err := exec.Command("git", "-C", clone, "-c", "user.name=t", "-c", "user.email=t@test", "commit", "-q", "--allow-empty", "-m", "second").CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if out, err := exec.Command("git", "-C", clone, "update-ref", "refs/heads/host/desk1", "HEAD").CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if ok, _ := aheadOfUpstream(x); !ok {
		t.Error("ahead of origin: not pushed")
	}
}
