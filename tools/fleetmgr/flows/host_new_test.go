package flows

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/engine"
)

func accountsFor(t *testing.T, v map[string]string) ([]machineAccount, error) {
	t.Helper()
	x, _, _ := newFakeCtx(func(engine.Spec) (engine.Result, error) { return engine.Result{}, nil })
	x.Values["user"] = "support"
	for k, val := range v {
		x.Values[k] = val
	}
	return newHostAccounts(x)
}

func TestNewHostAccountsTakesTheFlag(t *testing.T) {
	got, err := accountsFor(t, map[string]string{"account": "alice:Alice Liddell:admin\nbob:Bob"})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].Name != "alice" || got[0].Full != "Alice Liddell" || !got[0].Privileged ||
		got[1].Name != "bob" || got[1].Privileged || !got[1].Password || got[1].Keys {
		t.Fatalf("accounts = %+v", got)
	}
}

func TestNewHostAccountsNoPasswordAndKeys(t *testing.T) {
	got, err := accountsFor(t, map[string]string{"account": "alice:Alice:admin\nbob:Bob", "no-password": "bob", "keys": "bob=/x"})
	if err != nil {
		t.Fatal(err)
	}
	if got[1].Password || !got[1].Keys || !got[0].Password || got[0].Keys {
		t.Fatalf("accounts = %+v", got)
	}
}

func TestNewHostAccountsRefusals(t *testing.T) {
	for name, v := range map[string]map[string]string{
		"twice":               {"account": "bob:Bob\nbob:Bobby"},
		"the support account": {"account": "support:Support"},
		"no-password unknown": {"account": "bob:Bob", "no-password": "carol"},
		"keys unknown":        {"account": "bob:Bob", "keys": "carol=/x"},
		"none":                {},
	} {
		if got, err := accountsFor(t, v); err == nil {
			t.Errorf("%s: accepted %+v", name, got)
		}
	}
}

func TestNewAccountPattern(t *testing.T) {
	for _, ok := range []string{"alice:Alice Liddell:admin", "bob:Bob", "alice:Alice:admin"} {
		if !newAccountPattern.MatchString(ok) {
			t.Errorf("refused %q", ok)
		}
	}
	for _, bad := range []string{"alice", "alice:", "Alice:x", "a:b:c:d"} {
		if newAccountPattern.MatchString(bad) {
			t.Errorf("took %q", bad)
		}
	}
}

func newHostTargetCtx(t *testing.T, subjects string) (*engine.Ctx, *engine.Fake) {
	t.Helper()
	e := newPinEnv(t, "")
	x, fake, _ := newFakeCtx(func(s engine.Spec) (engine.Result, error) {
		args := strings.Join(s.Args, " ")
		switch {
		case s.Name == "nix":
			return engine.Result{Stdout: `{"hostBranches":true,"hosts":"config/hosts","users":null,"shared":[]}`}, nil
		case strings.Contains(args, " ls-files "):
			return engine.Result{Stdout: "config/hosts/desk1/default.nix\n"}, nil
		case strings.Contains(args, " log ") && strings.Contains(args, "--diff-filter=A"):
			return engine.Result{Stdout: subjects}, nil
		}
		return e.respond(s)
	})
	x.Values["flake"], x.Values["host"] = e.flake, "desk1"
	return x, fake
}

func TestCheckNewHostTargetRefusesAHostItDidNotAdd(t *testing.T) {
	x, _ := newHostTargetCtx(t, "feat(hosts): desk1, adopted from a machine\n")
	err := checkNewHostTarget(x)
	if err == nil || !strings.Contains(err.Error(), "did not add it") {
		t.Fatalf("err = %v", err)
	}
}

func TestCheckNewHostTargetGoesOnFromItsOwnCommit(t *testing.T) {
	// git log lists newest first: the adding commit is the last line.
	x, _ := newHostTargetCtx(t, "fix(hosts): later change\n"+newHostSubject("desk1")+"\n")
	// Its folder, which the fake git lists, is not on disk: a host on the
	// forge has nothing to read there.
	x.Values["forge"] = "true"
	if err := checkNewHostTarget(x); err != nil {
		t.Fatal(err)
	}
	if !engine.State[adoptTarget](x).inInventory {
		t.Errorf("did not note the host is in the inventory")
	}
}

func TestNewHostRelease(t *testing.T) {
	answer := func(nixEval, defaultVersion string) func(engine.Spec) (engine.Result, error) {
		return func(s engine.Spec) (engine.Result, error) {
			args := strings.Join(s.Args, " ")
			switch {
			case strings.Contains(args, "defaultStateVersion"):
				return engine.Result{Stdout: defaultVersion}, nil
			case strings.Contains(args, "system.nixos.release"):
				if nixEval == "fail" {
					return engine.Result{Code: 1}, errors.New("exited with code 1")
				}
				return engine.Result{Stdout: nixEval}, nil
			}
			return engine.Result{}, nil
		}
	}
	for _, c := range []struct{ name, flag, eval, def, want string }{
		{"the flag wins", "24.11", "26.05", "25.11", "24.11"},
		{"the hosts' release", "", "26.05", "25.11", "26.05"},
		{"the inventory default", "", "fail", "25.11", "25.11"},
		{"an empty answer", "", "", "25.11", "25.11"},
	} {
		x, _, _ := newFakeCtx(answer(c.eval, c.def))
		x.Values["flake"], x.Values["state-version"] = "/inv", c.flag
		got, err := newHostRelease(x)
		if err != nil || got != c.want {
			t.Errorf("%s: %q, %v; want %q", c.name, got, err, c.want)
		}
	}
}

func TestSharedHostValue(t *testing.T) {
	for _, c := range []struct {
		name, out string
		fail      bool
		want      string
	}{
		{"all equal", `{"a":"Europe/Berlin","b":"Europe/Berlin"}`, false, "Europe/Berlin"},
		{"different", `{"a":"Europe/Berlin","b":"UTC"}`, false, ""},
		{"an error", "", true, ""},
	} {
		x, _, _ := newFakeCtx(func(engine.Spec) (engine.Result, error) {
			if c.fail {
				return engine.Result{Code: 1}, errors.New("exited with code 1")
			}
			return engine.Result{Stdout: c.out}, nil
		})
		x.Values["flake"] = "/inv"
		got, err := sharedHostValue("conf.host.timezone")(x)
		if err != nil || got != c.want {
			t.Errorf("%s: %q, %v; want %q", c.name, got, err, c.want)
		}
	}
}

const (
	enrollKey    = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIAaJ2zd1Tv4i10L7o8kJBLT2upzNnBOJc13FgTh09Azx"
	enrollConfig = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIBcOnfigKeyForTheNewHostDesk100000000000"
)

func enrollmentDoc(host, configKey string) string {
	doc := "version: 1\nhost: " + host + "\nuser: support\nage_recipient: age1deskrecipient\nsecrets_deploy_pubkey: " + enrollKey + "\n"
	if configKey != "" {
		doc += "config_deploy_pubkey: " + configKey + "\n"
	}
	return doc
}

func sumOf(doc string) string {
	s := sha256.Sum256([]byte(doc))
	return hex.EncodeToString(s[:])
}

func enrollmentCtx(t *testing.T, doc, address string) (*engine.Ctx, string) {
	t.Helper()
	dir := t.TempDir()
	file := filepath.Join(dir, "desk1.enroll")
	if doc != "" {
		if err := os.WriteFile(file, []byte(doc), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	x, _, _ := newFakeCtx(func(engine.Spec) (engine.Result, error) { return engine.Result{}, nil })
	x.Values["host"], x.Values["repo"], x.Values["imp_address"] = "desk1", dir, address
	if doc != "" {
		x.Values["enroll-sha256"] = sumOf(doc)
	}
	return x, file
}

func TestTakeNewHostEnrollment(t *testing.T) {
	x, file := enrollmentCtx(t, enrollmentDoc("desk1", enrollConfig), "git@github.com:example-org/inventory.git")
	x.Values["from"] = file
	if err := takeNewHostEnrollment(x); err != nil {
		t.Fatal(err)
	}
	for k, want := range map[string]string{
		"recipient": "age1deskrecipient", "deploy_key": enrollKey, "config_key": enrollConfig,
		"from": file, "config_url": "git@github.com:example-org/inventory.git",
	} {
		if x.Value(k) != want {
			t.Errorf("%s = %q, want %q", k, x.Value(k), want)
		}
	}
}

func TestTakeNewHostEnrollmentRefusals(t *testing.T) {
	x, file := enrollmentCtx(t, enrollmentDoc("laptop3", enrollConfig), "git@github.com:example-org/inventory.git")
	x.Values["from"] = file
	if err := takeNewHostEnrollment(x); err == nil || !strings.Contains(err.Error(), "not of desk1") {
		t.Errorf("another host's file: %v", err)
	}
	x, file = enrollmentCtx(t, enrollmentDoc("desk1", ""), "git@github.com:example-org/inventory.git")
	x.Values["from"] = file
	if err := takeNewHostEnrollment(x); err == nil || !strings.Contains(err.Error(), "configuration key") {
		t.Errorf("an SSH address and no configuration key: %v", err)
	}
	// Without --from, a file at <repo>/<host>.enroll is taken; none, and not on a terminal, is an error.
	x, _ = enrollmentCtx(t, "", "git@github.com:example-org/inventory.git")
	if err := takeNewHostEnrollment(x); err == nil || !strings.Contains(err.Error(), "--from") {
		t.Errorf("no file: %v", err)
	}
	x, file = enrollmentCtx(t, enrollmentDoc("desk1", enrollConfig), "git@github.com:example-org/inventory.git")
	if err := takeNewHostEnrollment(x); err != nil || x.Value("from") != file {
		t.Errorf("the file beside the repo: %v, from=%q", err, x.Value("from"))
	}
}

func TestStoreNewHostPasswordsSkipsWhatIsDone(t *testing.T) {
	x, fake, out := newFakeCtx(func(s engine.Spec) (engine.Result, error) {
		args := strings.Join(s.Args, " ")
		if s.Name == "git" && strings.Contains(args, " show ") && strings.HasSuffix(args, ":users/bob/desk1.yaml") {
			return engine.Result{Stdout: sopsFile("bob", []string{"password"}, "age1deskrecipient")}, nil
		}
		return engine.Result{}, nil
	})
	x.Values["host"], x.Values["repo"], x.Values["user"] = "desk1", "/secrets", "support"
	x.Values["account"], x.Values["no-password"] = "alice:Alice:admin\nbob:Bob", "alice"
	if err := storeNewHostPasswords(x); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	for _, c := range fake.Commands() {
		if !strings.HasPrefix(c, "git ") {
			t.Errorf("ran %s", c)
		}
	}
	for _, want := range []string{"alice gets no password", "bob has a password stored already"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
}

func TestTakeNewHostEnrollmentChecksTheInstallersHash(t *testing.T) {
	doc := enrollmentDoc("desk1", enrollConfig)
	address := "git@github.com:example-org/inventory.git"
	x, file := enrollmentCtx(t, doc, address)
	x.Values["from"] = file
	x.Values["enroll-sha256"] = "0000" + sumOf(doc)[4:]
	if err := takeNewHostEnrollment(x); err == nil || !strings.Contains(err.Error(), "not the file the host made") {
		t.Errorf("a wrong hash: %v", err)
	}
	// Spaced in fours, in capitals, and at the first 32 digits.
	x, file = enrollmentCtx(t, doc, address)
	x.Values["from"] = file
	grouped := regexp.MustCompile(`.{4}`).ReplaceAllString(strings.ToUpper(sumOf(doc)[:32]), "$0 ")
	x.Values["enroll-sha256"] = "sha256: " + grouped
	if err := takeNewHostEnrollment(x); err != nil {
		t.Errorf("a spaced, upper-case prefix: %v", err)
	}
	// Needed without a terminal.
	x, file = enrollmentCtx(t, doc, address)
	x.Values["from"] = file
	delete(x.Values, "enroll-sha256")
	if err := takeNewHostEnrollment(x); err == nil || !strings.Contains(err.Error(), "--enroll-sha256") {
		t.Errorf("no hash: %v", err)
	}
}

// A new host's file may name a bundle key, kept as a value for the record; a
// classic one, or the host's age key, is refused.
func TestTakeNewHostEnrollmentBundleKey(t *testing.T) {
	doc := strings.Replace(enrollmentDoc("desk1", enrollConfig), "age_recipient: age1deskrecipient\n", "age_recipient: age1pq1deskrecipient\nbundle_recipient: age1pq1deskbundle\n", 1)
	x, file := enrollmentCtx(t, doc, "git@github.com:example-org/inventory.git")
	x.Values["from"] = file
	x.Values["enroll-sha256"] = sumOf(doc)
	if err := takeNewHostEnrollment(x); err != nil || x.Value("bundle_recipient") != "age1pq1deskbundle" {
		t.Fatalf("got %v, bundle_recipient %q", err, x.Value("bundle_recipient"))
	}
	for name, bundle := range map[string]string{"classic": classicAge, "the age key": "age1pq1deskrecipient"} {
		bad := strings.Replace(doc, "age1pq1deskbundle", bundle, 1)
		x, file := enrollmentCtx(t, bad, "git@github.com:example-org/inventory.git")
		x.Values["from"] = file
		x.Values["enroll-sha256"] = sumOf(bad)
		if err := takeNewHostEnrollment(x); err == nil || !strings.Contains(err.Error(), "bundle") {
			t.Errorf("%s: got %v", name, err)
		}
	}
}

// A new host's file is checked as strictly as the enrollment reader checks it:
// its age recipient has the form of one, and its keys are ssh-ed25519 keys,
// the configuration key too.
func TestTakeNewHostEnrollmentKeysChecked(t *testing.T) {
	doc := enrollmentDoc("desk1", enrollConfig)
	for name, c := range map[string]struct{ from, to, want string }{
		"recipient":  {"age_recipient: age1deskrecipient", "age_recipient: age1Bad Recipient!", "malformed age_recipient"},
		"config key": {"config_deploy_pubkey: " + enrollConfig, "config_deploy_pubkey: ssh-rsa AAAAB3", "config_deploy_pubkey in the enrollment file is not an ssh-ed25519 key"},
		"deploy key": {"secrets_deploy_pubkey: " + enrollKey, "secrets_deploy_pubkey: ssh-rsa AAAAB3", "secrets_deploy_pubkey in the enrollment file is not an ssh-ed25519 key"},
	} {
		bad := strings.Replace(doc, c.from, c.to, 1)
		x, file := enrollmentCtx(t, bad, "git@github.com:example-org/inventory.git")
		x.Values["from"] = file
		x.Values["enroll-sha256"] = sumOf(bad)
		if err := takeNewHostEnrollment(x); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: got %v, want %q", name, err, c.want)
		}
	}
}
