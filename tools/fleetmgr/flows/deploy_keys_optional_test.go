package flows

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strings"
	"testing"

	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/engine"
	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/ui"
)

// A host that takes deliveries has no deploy keys.

const (
	noKeysReason       = "it has no deploy key: it takes its secrets from its deliveries"
	noConfigKeyReason  = "it has no configuration key: it takes its configuration from its deliveries"
	noKeysEnrollDoc    = "version: 1\nhost: pi\ncreated: 2026-10-18T12:14:02Z\nage_recipient: age1pq1testrecipient\nbundle_recipient: age1pq1testbundle\n"
	deliveryProbe      = "$(fleetmgr-secrets-sync --help 2>&1 | grep -q -e --deploy-keys && echo --deploy-keys)"
	registryForTesting = "oci://registry.example.org/example-org/fleet"
)

// runEnrollWith is runEnroll with more values given, as the flags would; a
// host given no registry fetches from the forge, as with --forge.
func runEnrollWith(t *testing.T, respond func(engine.Spec) (engine.Result, error), extra map[string]string) (error, *engine.Fake, string) {
	t.Helper()
	var out bytes.Buffer
	fake := &engine.Fake{Respond: gitFacts(respond)}
	x := &engine.Ctx{
		Context: context.Background(), UI: ui.NewWith(&out, nil), Runner: fake,
		Options: engine.Options{Yes: true}, Values: map[string]string{}, Stdin: strings.NewReader(""),
		LookPath: func(t string) (string, error) { return "/fake/bin/" + t, nil },
	}
	values := map[string]string{
		"host": "pi", "flake": "/no/such/flake", "key": "/keys/home", "repo": t.TempDir(), "recovery": "",
		"register-with": "cat >> /forge/authorized_keys", "sync": "false",
	}
	for k, v := range extra {
		values[k] = v
	}
	if values["delivery_url"] == "" && values["forge"] == "" {
		values["forge"] = "true"
	}
	err := engine.RunWith(x, flowFor(values), values)
	return err, fake, out.String()
}

// hostKeys makes the host answer with the deploy keys it has.
func hostKeys(base func(engine.Spec) (engine.Result, error), secretsKey, configKey bool) func(engine.Spec) (engine.Result, error) {
	flag := map[bool]string{true: "true", false: "false"}
	return func(s engine.Spec) (engine.Result, error) {
		r, err := base(s)
		if s.Name == "ssh" && len(s.Args) > 0 && strings.Contains(s.Args[len(s.Args)-1], "has_tooling") {
			r.Stdout = strings.Replace(r.Stdout, "has_secrets_key=true", "has_secrets_key="+flag[secretsKey], 1)
			r.Stdout = strings.Replace(r.Stdout, "has_secrets_key=false", "has_secrets_key="+flag[secretsKey], 1)
			r.Stdout = strings.Replace(r.Stdout, "has_config_key=true", "has_config_key="+flag[configKey], 1)
			r.Stdout = strings.Replace(r.Stdout, "has_config_key=false", "has_config_key="+flag[configKey], 1)
		}
		return r, err
	}
}

// enrollFileIs makes the host's enrollment file the given document.
func enrollFileIs(base func(engine.Spec) (engine.Result, error), doc string) func(engine.Spec) (engine.Result, error) {
	sum := sha256.Sum256([]byte(doc))
	return func(s engine.Spec) (engine.Result, error) {
		if s.Name == "ssh" && len(s.Args) > 0 && strings.Contains(s.Args[len(s.Args)-1], "pi.enroll") {
			return engine.Result{Stdout: doc + hex.EncodeToString(sum[:]) + "  /var/lib/fleet/pi.enroll\n"}, nil
		}
		return base(s)
	}
}

func initRuns(f *engine.Fake) []engine.Spec { return ranMatching(f, "fleetmgr-secrets-sync init") }

func TestEnrollInitProbesForDeployKeysOnAForgeHost(t *testing.T) {
	err, fake, out := runEnrollWith(t, enrollHost(false, false, false), nil)
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	runs := initRuns(fake)
	if len(runs) != 1 || !strings.Contains(runs[0].String(), deliveryProbe) {
		t.Errorf("init did not carry the probe for --deploy-keys: %v\n%s", runs, out)
	}
}

func TestEnrollInitAsksNoDeployKeysOfADeliveryHost(t *testing.T) {
	err, fake, out := runEnrollWith(t, enrollFileIs(enrollHost(false, false, false), noKeysEnrollDoc), toRegistry)
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	runs := initRuns(fake)
	if len(runs) != 1 {
		t.Fatalf("init ran %d times, want once\n%s", len(runs), out)
	}
	if strings.Contains(runs[0].String(), "--deploy-keys") {
		t.Errorf("init of a host that takes deliveries mentions --deploy-keys: %s", runs[0])
	}
}

func TestEnrollSkipsInitForADeliveryHostWithNoDeployKeys(t *testing.T) {
	base := hostKeys(enrollHost(true, true, false), false, false)
	err, fake, out := runEnrollWith(t, enrollFileIs(base, noKeysEnrollDoc), toRegistry)
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if n := len(initRuns(fake)); n != 0 {
		t.Errorf("init ran %d times on a delivery host with its identity and bundle key\n%s", n, out)
	}
	if !strings.Contains(out, "skipped: it has all its keys") {
		t.Errorf("the identity step was not skipped for its keys:\n%s", out)
	}
}

func TestEnrollRunsInitForAForgeHostWithNoDeployKeys(t *testing.T) {
	base := hostKeys(enrollHost(true, true, false), false, false)
	err, fake, out := runEnrollWith(t, base, nil)
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if n := len(initRuns(fake)); n != 1 {
		t.Errorf("init ran %d times on a forge host without deploy keys, want once\n%s", n, out)
	}
}

func TestEnrollRefusesAForgeHostsFileWithNoDeployKey(t *testing.T) {
	err, fake, out := runEnrollWith(t, enrollFileIs(enrollHost(false, false, false), noKeysEnrollDoc), nil)
	if err == nil {
		t.Fatalf("a forge host's file without a deploy key was taken\n%s", out)
	}
	if !strings.Contains(out, "names no deploy key, which a host that fetches from the forge") {
		t.Errorf("the refusal is not said:\n%s", out)
	}
	if len(ranMatching(fake, "authorized_keys")) != 0 {
		t.Error("a key was registered")
	}
}

func TestEnrollTakesADeliveryHostsFileWithNoDeployKeysAndRegistersNone(t *testing.T) {
	err, fake, out := runEnrollWith(t, enrollFileIs(enrollHost(false, false, false), noKeysEnrollDoc), toRegistry)
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if got := ranMatching(fake, "authorized_keys"); len(got) != 0 {
		t.Errorf("registered %d keys for a host without any", len(got))
	}
	for _, want := range []string{"skipped: " + noKeysReason} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
}

// The register steps are shared by host enroll, host adopt and host new.
func TestRegisterStepsSkipForAHostThatTakesDeliveries(t *testing.T) {
	for name, c := range map[string]struct {
		values   map[string]string
		dry      bool
		wantRun  bool
		wantWhy  string
		deploy   bool
		whyKnown bool
	}{
		"delivery, no keys":     {map[string]string{"delivery_url": registryForTesting, "config_url": "git@github.com:example-org/inventory.git"}, false, false, "", true, true},
		"flag, no keys":         {map[string]string{"delivery": "oci://registry.example.org/fleet", "config_url": "git@github.com:example-org/inventory.git"}, false, false, "", true, true},
		"delivery, keys it has": {map[string]string{"delivery_url": registryForTesting, "deploy_key": "ssh-ed25519 A", "config_key": "ssh-ed25519 B", "config_url": "git@github.com:example-org/inventory.git"}, false, true, "", true, false},
		"forge, no keys":        {map[string]string{"config_url": "git@github.com:example-org/inventory.git"}, false, true, "", true, false},
		"delivery, dry run":     {map[string]string{"delivery_url": registryForTesting, "config_url": "git@github.com:example-org/inventory.git"}, true, true, "", true, false},
	} {
		x, _, _ := newFakeCtx(nil)
		x.Values = c.values
		x.Options.DryRun = c.dry
		run, why := registerDeployKeyStep.When(x)
		if run != c.wantRun || (!run && why != noKeysReason) {
			t.Errorf("%s: deploy key step run=%v why=%q", name, run, why)
		}
		run, why = registerConfigKeyStep.When(x)
		if run != c.wantRun || (!run && why != noConfigKeyReason) {
			t.Errorf("%s: configuration key step run=%v why=%q", name, run, why)
		}
	}
}

func TestNewHostTakesADeliveryHostWithoutDeployKeys(t *testing.T) {
	url := "git@github.com:example-org/inventory.git"
	x, file := enrollmentCtx(t, noKeysEnrollDoc2("desk1"), url)
	x.Values["from"], x.Values["delivery_url"] = file, registryForTesting
	if err := takeNewHostEnrollment(x); err != nil {
		t.Fatalf("a delivery host's file without deploy keys: %v", err)
	}
	if x.Value("deploy_key") != "" || x.Value("config_key") != "" {
		t.Errorf("keys %q and %q from a file with none", x.Value("deploy_key"), x.Value("config_key"))
	}
	x.Values["register-with"] = "touch /tmp/owned"
	for _, st := range []engine.Step{registerDeployKeyStep, registerConfigKeyStep} {
		if run, why := st.When(x); run || !strings.HasPrefix(why, "it has no ") {
			t.Errorf("%s: run=%v why=%q", st.Title, run, why)
		}
	}
}

func TestNewHostRefusesAForgeHostWithoutADeployKey(t *testing.T) {
	x, file := enrollmentCtx(t, noKeysEnrollDoc2("desk1"), "git@github.com:example-org/inventory.git")
	x.Values["from"] = file
	err := takeNewHostEnrollment(x)
	if err == nil || !strings.Contains(err.Error(), "the enrollment file lists no deploy key, which a host that fetches from the forge fetches its secrets with") {
		t.Errorf("got %v", err)
	}
}

func TestNewHostStillRefusesADeployKeyThatIsNotEd25519(t *testing.T) {
	doc := noKeysEnrollDoc2("desk1") + "secrets_deploy_pubkey: ssh-rsa AAAA x\n"
	x, file := enrollmentCtx(t, doc, "https://github.com/example-org/inventory.git")
	x.Values["from"], x.Values["delivery_url"] = file, registryForTesting
	if err := takeNewHostEnrollment(x); err == nil || !strings.Contains(err.Error(), "not an ssh-ed25519 key") {
		t.Errorf("got %v", err)
	}
}

func noKeysEnrollDoc2(host string) string {
	return "version: 1\nhost: " + host + "\nuser: support\nage_recipient: age1deskrecipient\n"
}

// toRegistry stands for --delivery: the registry the definition names.
var toRegistry = map[string]string{"delivery_url": "oci://registry.example.org/fleet"}

// flowFor is host enroll; given a registry, it is host enroll with that
// registry settled as the value delivery_url, without the steps that write
// it into an inventory.
func flowFor(values map[string]string) *engine.Flow {
	url := values["delivery_url"]
	if url == "" {
		return HostEnroll
	}
	f := *HostEnroll
	f.Steps = append([]engine.Step{{
		Title: "Settle the registry",
		Do:    engine.Func(func(x *engine.Ctx) error { x.Values["delivery_url"] = url; return nil }),
	}}, HostEnroll.Steps[len(enrollDeliverySteps):]...)
	return &f
}

// fleetmgr secrets host-retire lists the host's deploy keys to delete only
// when its enrollment record names some.
func retireNas(t *testing.T, record string) string {
	t.Helper()
	cacheRecovery(t)
	x, _, out := newFakeCtx(func(s engine.Spec) (engine.Result, error) {
		if s.Name == "git" && strings.HasSuffix(strings.Join(s.Args, " "), ":enroll") {
			if record == "" {
				return engine.Result{Code: 128}, errors.New("exited with code 128")
			}
			return engine.Result{Stdout: record}, nil
		}
		return engine.Result{}, nil
	})
	if err := engine.RunWith(x, SecretsHostRetire, map[string]string{"repo": t.TempDir(), "host": "nas"}); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	return flat(out.String())
}

func TestRetireListsNoDeployKeysForARecordThatNamesNone(t *testing.T) {
	out := retireNas(t, "version: 1\nhost: nas\nage_recipient: age1abc\nbundle_recipient: age1pq1def\n")
	if strings.Contains(out, "Delete the host's deploy keys") {
		t.Errorf("the deploy keys are listed for a host without:\n%s", out)
	}
	if !strings.Contains(out, "1. Delete the branch on the forge") || !strings.Contains(out, "2. Rotate what the host could decrypt") ||
		strings.Contains(out, "3. ") {
		t.Errorf("the list is not 1, 2:\n%s", out)
	}
}

func TestRetireListsTheDeployKeysOfARecordThatNamesThem(t *testing.T) {
	record := "version: 1\nhost: nas\nage_recipient: age1abc\nsecrets_deploy_pubkey: " + enrollKey + "\n"
	for name, rec := range map[string]string{"a record with keys": record, "no record": ""} {
		out := retireNas(t, rec)
		if !strings.Contains(out, "2. Delete the host's deploy keys on the forge") || !strings.Contains(out, "3. Rotate what the host could decrypt") {
			t.Errorf("%s: the list is not 1, 2, 3 with the keys second:\n%s", name, out)
		}
	}
}

func TestSecretsHostEnrollSkipsTheDeployKeyOfAFileWithNone(t *testing.T) {
	x, _, _ := newFakeCtx(nil)
	x.Values["host"] = "desk1"
	run, why := deployKeyText("").When(x)
	if run || why != "its enrollment file names no deploy keys: a host that takes deliveries has none" {
		t.Errorf("run=%v why=%q", run, why)
	}
	x.Values["deploy_key"] = enrollKey
	if run, _ := deployKeyText("").When(x); !run {
		t.Error("the step is skipped for a file with a deploy key")
	}
	x.Values["deploy_key"], x.Values["config_key"] = "", enrollConfig
	if run, _ := deployKeyText("").When(x); !run {
		t.Error("the step is skipped for a file with a configuration key")
	}
}
