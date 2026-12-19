package flows

import (
	"context"
	"errors"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/delivery"
	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/engine"
)

// nixStub answers deliver's one question of nix, the hosts' settings, and
// runs everything else for real.
type nixStub struct{ settings string }

func (self nixStub) Run(ctx context.Context, s engine.Spec) (engine.Result, error) {
	if s.Name == "nix" {
		return engine.Result{Stdout: self.settings}, nil
	}
	return engine.Exec{}.Run(ctx, s)
}

func needTools(t *testing.T, tools ...string) {
	t.Helper()
	for _, tool := range tools {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skip("no " + tool)
		}
	}
}

func (self *dlFixture) openFile(body []byte) map[string]string {
	self.t.Helper()
	dir := self.t.TempDir()
	sealed, padded, plain := filepath.Join(dir, "b.age"), filepath.Join(dir, "b.padded"), filepath.Join(dir, "b.bundle")
	os.WriteFile(sealed, body, 0o600)
	if out, err := exec.Command("age", "-d", "-i", self.bundleKey, "-o", padded, sealed).CombinedOutput(); err != nil {
		self.t.Fatalf("desk1's bundle key cannot decrypt it: %v\n%s", err, out)
	}
	data, _ := os.ReadFile(padded)
	bundle, err := delivery.Unpad(data)
	if err != nil {
		self.t.Fatalf("the padding: %v", err)
	}
	os.WriteFile(plain, bundle, 0o600)
	self.git("", "init", "-q", "--bare", filepath.Join(dir, "r.git"))
	refs := map[string]string{}
	for _, line := range strings.Split(self.git(filepath.Join(dir, "r.git"), "bundle", "list-heads", plain), "\n") {
		obj, ref, _ := strings.Cut(line, " ")
		refs[ref] = obj
	}
	return refs
}

// withStore points deliver's HTTP client at a registry stand-in.
func withStore(t *testing.T, srv *httptest.Server) {
	old := deliveryHTTP
	deliveryHTTP = srv.Client
	t.Cleanup(func() { deliveryHTTP = old })
	oldNow := deliveryNow
	t.Cleanup(func() { deliveryNow = oldNow })
}

// The maintainer's deliver signs the manifest, builds the bundle with
// exactly desk1's refs, encrypts it to desk1 alone and uploads it, signed;
type sshStub struct{ last string }

func (self sshStub) Run(ctx context.Context, spec engine.Spec) (engine.Result, error) {
	if spec.Name == "ssh" {
		return engine.Result{Stdout: self.last}, nil
	}
	return engine.Exec{}.Run(ctx, spec)
}

// host check shows a delivery host's manifest and the registry's newest version

// padded checks a file's plaintext is padded as deliver pads it: the line,
// the bundle, then zeros to its Padmé size, at least 64 KiB.
func (self *dlFixture) padded(body []byte) {
	self.t.Helper()
	sealed := filepath.Join(self.t.TempDir(), "b.age")
	os.WriteFile(sealed, body, 0o600)
	plain, err := exec.Command("age", "-d", "-i", self.bundleKey, sealed).Output()
	if err != nil {
		self.t.Fatalf("desk1's bundle key cannot decrypt it: %v", err)
	}
	b, err := delivery.Unpad(plain)
	if err != nil || int64(len(plain)) != delivery.PaddedSize(int64(len(b))) || len(plain) < delivery.PadFloor {
		self.t.Errorf("the plaintext is %d bytes for a bundle of %d: %v", len(plain), len(b), err)
	}
}

// A bundle is encrypted to desk1's bundle key alone, and what a registry
// holds is no other identity's to open.
func TestABundleOpensWithTheBundleKeyAlone(t *testing.T) {
	f, o := newOCIRun(t)
	t.Setenv("FLEETMGR_REGISTRY_USERNAME", "maintainer")
	t.Setenv("FLEETMGR_REGISTRY_PASSWORD", "registry-password-1")
	if err := o.deliver(map[string]string{"host": "desk1", "yes": "true"}); err != nil {
		t.Fatalf("%v\n%s\n%v", err, f.out, o.reg.Log())
	}
	body := o.reg.Blob(o.newest(t).Layer)
	other := filepath.Join(f.root, "other.age")
	exec.Command("age-keygen", "-pq=false", "-o", other).Run()
	sealed := filepath.Join(f.root, "v.age")
	os.WriteFile(sealed, body, 0o600)
	if err := exec.Command("age", "-d", "-i", other, "-o", os.DevNull, sealed).Run(); err == nil {
		t.Error("another identity decrypts it")
	}
	// The host's age key is not the bundle key: it cannot open the bundle.
	if err := exec.Command("age", "-d", "-i", f.hostKey, "-o", os.DevNull, sealed).Run(); err == nil {
		t.Error("desk1's age key decrypts it")
	}
}

// A host that has no registry is skipped, and deliver exits 2; --ci with
// --renew, or neither hosts nor --all, are refused before anything runs.
func TestDeliverRefusesWhatItCannotDo(t *testing.T) {
	f, o := newOCIRun(t)
	err := o.deliver(map[string]string{"host": "laptop3", "yes": "true"})
	var exit *ExitError
	if !errors.As(err, &exit) || exit.Code != 2 || !strings.Contains(f.out.String(), "laptop3: skipped: it does not deliver through a registry") {
		t.Errorf("a host without a registry: %v\n%s", err, f.out)
	}
	for _, flags := range []map[string]string{{"all": "true", "ci": "true", "renew": "true"}, {}, {"all": "true", "host": "desk1"}} {
		if err := o.deliver(flags); err == nil || errors.As(err, &exit) && exit.Code == 2 {
			t.Errorf("%v: %v\n%s", flags, err, f.out)
		}
	}
	if len(o.reg.Log()) != 0 {
		t.Errorf("the registry was asked: %v", o.reg.Log())
	}
}

// A dry run looks, and changes nothing: no tag, no request to the registry.
func TestADryRunOfDeliverChangesNothing(t *testing.T) {
	f, o := newOCIRun(t)
	t.Setenv("FLEETMGR_REGISTRY_USERNAME", "maintainer")
	t.Setenv("FLEETMGR_REGISTRY_PASSWORD", "registry-password-1")
	if err := o.deliver(map[string]string{"host": "desk1", "dry-run": "true"}); err != nil {
		t.Fatalf("%v\n%s", err, f.out)
	}
	if _, err := exec.Command("git", "-C", f.invOrigin, "rev-parse", "-q", "--verify", "refs/tags/delivery/desk1").Output(); err == nil {
		t.Error("a dry run pushed a manifest")
	}
	if _, err := exec.Command("git", "-C", f.inv, "rev-parse", "-q", "--verify", "refs/tags/delivery/desk1").Output(); err == nil {
		t.Error("a dry run signed a manifest")
	}
	if len(o.reg.Log()) != 0 {
		t.Errorf("a dry run asked the registry: %v", o.reg.Log())
	}
	if !strings.Contains(f.out.String(), "desk1: dry run: its manifest would be signed and pushed") {
		t.Errorf("does not say what it would do:\n%s", f.out)
	}
}

// CI on a fresh machine keeps no copy of the keys: it checks the manifest
// against the file of the main it checked out, with paths given as typed.
func TestCIWithoutKeptKeysChecksAgainstTheCheckoutsFile(t *testing.T) {
	f, o := newOCIRun(t)
	t.Setenv("FLEETMGR_REGISTRY_USERNAME", "maintainer")
	t.Setenv("FLEETMGR_REGISTRY_PASSWORD", "registry-password-1")
	if err := o.deliver(map[string]string{"host": "desk1", "yes": "true"}); err != nil {
		t.Fatalf("%v\n%s", err, f.out)
	}
	f.commitOn(f.sec, "user/alice", "alice's change")
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	t.Setenv("FLEETMGR_REGISTRY_USERNAME", "")
	t.Setenv("FLEETMGR_REGISTRY_PASSWORD", "")
	t.Setenv("GITHUB_ACTOR", "ci-bot")
	t.Setenv("GITHUB_TOKEN", "ghs_job_token_2")
	t.Chdir(f.root)
	if err := o.deliver(map[string]string{"all": "true", "ci": "true", "flake": "inv", "repo": "sec"}); err != nil {
		t.Fatalf("%v\n%s", err, f.out)
	}
	if !strings.Contains(flat(f.out.String()), "manifests are checked against "+filepath.Join(f.root, "inv", "fleet", "allowed_signers")) ||
		o.newest(t).Identity != "ci-bot" {
		t.Errorf("CI on a fresh machine:\n%s", f.out)
	}
}
