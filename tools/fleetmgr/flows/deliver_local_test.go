package flows

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/delivery"
	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/engine"
)

// hostStub stands in for desk1 over SSH, answering by the remote command's
// text, and for the rest it is ociStub. It notes each ssh call and the file
// the inbox script was given.
type hostStub struct {
	ociStub
	mu       sync.Mutex
	calls    []engine.Spec
	file     []byte
	revision string
	// etag is what the freshness record names; empty for the file's own.
	etag string
}

func (self *hostStub) Run(ctx context.Context, spec engine.Spec) (engine.Result, error) {
	if spec.Name != "ssh" || len(spec.Args) == 0 {
		return self.ociStub.Run(ctx, spec)
	}
	cmd := spec.Args[len(spec.Args)-1]
	self.mu.Lock()
	defer self.mu.Unlock()
	self.calls = append(self.calls, spec)
	switch {
	case cmd == "id -un; hostname":
		return engine.Result{Stdout: "support\ndesk1\n"}, nil
	case strings.Contains(cmd, hostInbox+"/.incoming"):
		self.file = []byte(spec.Stdin)
		return engine.Result{}, nil
	case strings.HasSuffix(cmd, "systemctl start config-auto-update"):
		return engine.Result{}, nil
	case cmd == "sudo -n cat "+hostDeliveryRecord:
		etag := self.etag
		if etag == "" {
			sum := sha256.Sum256(self.file)
			etag = hex.EncodeToString(sum[:])
		}
		return engine.Result{Stdout: "etag=\"" + etag + "\"\nsource=local\nseq=1\nnot_after=2026-12-16T12:00:00Z\n"}, nil
	case cmd == "cat /etc/org/revision":
		return engine.Result{Stdout: self.revision + "\n"}, nil
	case strings.Contains(cmd, "journalctl"):
		return engine.Result{Stdout: "the sync's log\n"}, nil
	}
	return engine.Result{}, fmt.Errorf("unexpected ssh command %q", cmd)
}

// Flags that do not go together are refused, naming the flag, before
// anything happens: origin gets no tag and no registry is asked.
func TestDeliverRefusesMisuseBeforeAnythingHappens(t *testing.T) {
	f, o := newOCIRun(t)
	for name, c := range map[string]struct {
		flags map[string]string
		want  string
	}{
		"--ci with ssh":             {map[string]string{"host": "desk1", "ci": "true", "protocol": "ssh"}, "--ci"},
		"file without --out":        {map[string]string{"host": "desk1", "protocol": "file"}, "--out"},
		"--out with the default":    {map[string]string{"host": "desk1", "out": t.TempDir()}, "--out"},
		"--out with --protocol ssh": {map[string]string{"host": "desk1", "protocol": "ssh", "out": t.TempDir()}, "--out"},
	} {
		err := o.deliver(c.flags)
		if err == nil || !strings.Contains(flat(f.out.String()), c.want) {
			t.Errorf("%s: %v\n%s", name, err, f.out)
		}
		if out, err := exec.Command("git", "-C", f.invOrigin, "rev-parse", "-q", "--verify", "refs/tags/delivery/desk1").Output(); err == nil {
			t.Errorf("%s: origin got a delivery tag %s", name, out)
		}
	}
	if len(o.reg.Log()) != 0 || len(o.gh.Calls()) != 0 {
		t.Errorf("registry %v, forge %v", o.reg.Log(), o.gh.Calls())
	}
}

// With --protocol file the host's file is written to --out as <id>.age,
// readable by its owner alone: padded, opening with desk1's bundle key to
// exactly its refs, with origin's manifest. No registry is asked, nor the forge.
func TestDeliverWritesTheFile(t *testing.T) {
	f, o := newOCIRun(t)
	out := t.TempDir()
	if err := o.deliver(map[string]string{"host": "desk1", "yes": "true", "protocol": "file", "out": out}); err != nil {
		t.Fatalf("%v\n%s", err, f.out)
	}
	path := filepath.Join(out, dlID+".age")
	info, err := os.Stat(path)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("%v %v\n%s", info, err, f.out)
	}
	body, _ := os.ReadFile(path)
	f.padded(body)
	tagObj := f.git(f.invOrigin, "rev-parse", "refs/tags/delivery/desk1")
	want := delivery.BundleRefs("desk1", f.tip(f.invOrigin, "host/desk1"), f.tip(f.secOrigin, "host/desk1"), tagObj,
		[]delivery.Floor{{User: "bob", Commit: f.tip(f.secOrigin, "user/bob")}, {User: "alice", Commit: f.tip(f.secOrigin, "user/alice")}})
	if err := sameRefs(f.openFile(body), want); err != nil {
		t.Errorf("the bundle: %v", err)
	}
	if line := fmt.Sprintf("desk1: written %s %d", path, len(body)); !strings.Contains(flat(f.out.String()), line) {
		t.Errorf("no %q:\n%s", line, f.out)
	}
	if len(o.reg.Log()) != 0 || len(o.gh.Calls()) != 0 {
		t.Errorf("registry %v, forge %v", o.reg.Log(), o.gh.Calls())
	}
}

// sshRun is deliver --protocol ssh with desk1 played by a stub whose
// revision is the tip of its branch.
func sshRun(t *testing.T, mod func(*hostStub)) (*dlFixture, *ociRun, *hostStub, error) {
	f, o := newOCIRun(t)
	s := &hostStub{revision: f.tip(f.invOrigin, "host/desk1")}
	if mod != nil {
		mod(s)
	}
	o.wrap = func(stub ociStub) engine.Runner { s.ociStub = stub; return s }
	err := o.deliver(map[string]string{"host": "desk1", "yes": "true", "protocol": "ssh"})
	return f, o, s, err
}

// With --protocol ssh the file goes into desk1's inbox as support, with no
// agent, the host's sync is started, and the run sees its record name this
// file and its revision the branch's tip. The registry is not asked.
func TestDeliverSendsOverSSH(t *testing.T) {
	f, o, s, err := sshRun(t, nil)
	if err != nil {
		t.Fatalf("%v\n%s", err, f.out)
	}
	if len(s.file) == 0 {
		t.Fatal("no file was sent")
	}
	if want := fmt.Sprintf("desk1: delivered over SSH %d, and it took it", len(s.file)); !strings.Contains(flat(f.out.String()), want) {
		t.Errorf("no %q:\n%s", want, f.out)
	}
	for _, c := range s.calls {
		if !strings.Contains(strings.Join(c.Args, " "), "support@desk1") || !strings.Contains(strings.Join(c.Args, " "), "ForwardAgent=no") {
			t.Errorf("ssh went %v", c.Args)
		}
	}
	f.padded(s.file)
	tagObj := f.git(f.invOrigin, "rev-parse", "refs/tags/delivery/desk1")
	want := delivery.BundleRefs("desk1", f.tip(f.invOrigin, "host/desk1"), f.tip(f.secOrigin, "host/desk1"), tagObj,
		[]delivery.Floor{{User: "bob", Commit: f.tip(f.secOrigin, "user/bob")}, {User: "alice", Commit: f.tip(f.secOrigin, "user/alice")}})
	if err := sameRefs(f.openFile(s.file), want); err != nil {
		t.Errorf("the bundle: %v", err)
	}
	if len(o.reg.Log()) != 0 {
		t.Errorf("the registry got %v", o.reg.Log())
	}
}

// A host whose record names another file did not take this one, and the run
// says so.
func TestDeliverOverSSHFailsWhenTheHostDoesNotTakeIt(t *testing.T) {
	f, _, _, err := sshRun(t, func(s *hostStub) { s.etag = strings.Repeat("a", 64) })
	if err == nil || !strings.Contains(flat(f.out.String()), "did not take the file") {
		t.Errorf("another etag: %v\n%s", err, f.out)
	}
}

// A manifest origin cannot take is delivered all the same and kept as
// pending; the next run, of any protocol, pushes it first, and with the
// registries a pending manifest that cannot be pushed fails the host.
func TestDeliverKeepsAManifestOriginCouldNotTakePending(t *testing.T) {
	f, o := newOCIRun(t)
	out := t.TempDir()
	file := filepath.Join(out, dlID+".age")
	if err := o.deliver(map[string]string{"host": "desk1", "yes": "true", "protocol": "file", "out": out}); err != nil {
		t.Fatalf("%v\n%s", err, f.out)
	}
	before := f.git(f.invOrigin, "rev-parse", "refs/tags/delivery/desk1")

	gone := f.invOrigin + ".gone"
	if err := os.Rename(f.invOrigin, gone); err != nil {
		t.Fatal(err)
	}
	restored := false
	restore := func() {
		if !restored {
			restored = true
			if err := os.Rename(gone, f.invOrigin); err != nil {
				t.Fatal(err)
			}
		}
	}
	defer restore()
	f.now = f.now.Add(time.Hour)
	if err := o.deliver(map[string]string{"host": "desk1", "yes": "true", "protocol": "file", "out": out, "renew": "true"}); err != nil {
		t.Fatalf("%v\n%s", err, f.out)
	}
	text := flat(f.out.String())
	pending := f.git(f.inv, "rev-parse", "refs/fleet/pending/desk1")
	body, _ := os.ReadFile(file)
	if !strings.Contains(text, "could not fetch from the inventory's origin") || !strings.Contains(text, "could not push delivery/desk1") ||
		!strings.HasSuffix(strings.TrimSpace(strings.SplitN(strings.Split(text, "desk1: written")[1], "\n", 2)[0]),
			"; its manifest is not on origin yet: the next host deliver pushes it") {
		t.Errorf("the output:\n%s", f.out)
	}
	if pending == before || f.openFile(body)["refs/tags/delivery/desk1"] != pending {
		t.Errorf("the file's manifest is not the pending one %s: %v", pending, f.openFile(body))
	}

	// Through the registries, with origin gone altogether, the run stops at its fetch.
	t.Setenv("FLEETMGR_REGISTRY_USERNAME", "maintainer")
	t.Setenv("FLEETMGR_REGISTRY_PASSWORD", "registry-password-1")
	if err := o.deliver(map[string]string{"host": "desk1", "yes": "true"}); err == nil {
		t.Errorf("oci with origin gone:\n%s", f.out)
	}

	// Origin fetches but takes no push: through the registries the host fails.
	restore()
	f.git(f.inv, "remote", "set-url", "--push", "origin", f.invOrigin+".nowhere")
	err := o.deliver(map[string]string{"host": "desk1", "yes": "true"})
	if err == nil || !strings.Contains(flat(f.out.String()), "could not push delivery/desk1, which an earlier run signed") {
		t.Errorf("oci with no push: %v\n%s", err, f.out)
	}
	if len(o.reg.Versions(dlID)) != 0 {
		t.Error("it pushed with its manifest behind")
	}

	// Origin takes pushes again: the registries' run pushes the pending manifest first.
	f.git(f.inv, "config", "--unset", "remote.origin.pushurl")
	if err := o.deliver(map[string]string{"host": "desk1", "yes": "true"}); err != nil {
		t.Fatalf("%v\n%s\n%v", err, f.out, o.reg.Log())
	}
	if got := f.git(f.invOrigin, "rev-parse", "refs/tags/delivery/desk1"); got != pending {
		t.Errorf("origin's tag is %s, not the pending %s\n%s", got, pending, f.out)
	}
	if _, err := exec.Command("git", "-C", f.inv, "rev-parse", "-q", "--verify", "refs/fleet/pending/desk1").Output(); err == nil {
		t.Error("the pending ref is kept")
	}
	if !strings.Contains(flat(f.out.String()), "pushed delivery/desk1, which an earlier run signed and could not push") {
		t.Errorf("no word of the push:\n%s", f.out)
	}
}

// A dry run changes no ref and makes no bundle: a manifest an earlier run
// signed, as old as origin's, is not dropped, and no scratch repository for
// a bundle is made.
func TestADryRunOfDeliverMakesNoRefAndNoBundle(t *testing.T) {
	f, o := newOCIRun(t)
	t.Setenv("FLEETMGR_REGISTRY_USERNAME", "maintainer")
	t.Setenv("FLEETMGR_REGISTRY_PASSWORD", "registry-password-1")
	if err := o.deliver(map[string]string{"host": "desk1", "yes": "true"}); err != nil {
		t.Fatalf("%v\n%s\n%v", err, f.out, o.reg.Log())
	}
	tag := f.git(f.invOrigin, "rev-parse", "refs/tags/delivery/desk1")
	f.git(f.inv, "update-ref", "refs/fleet/pending/desk1", tag)
	refs := f.git(f.inv, "for-each-ref", "refs/fleet")
	tmp := t.TempDir()
	t.Setenv("TMPDIR", tmp)
	f.now = f.now.Add(time.Hour)
	if err := o.deliver(map[string]string{"host": "desk1", "renew": "true", "dry-run": "true"}); err != nil {
		t.Fatalf("%v\n%s", err, f.out)
	}
	if got := f.git(f.inv, "for-each-ref", "refs/fleet"); got != refs {
		t.Errorf("a dry run changed the refs:\nbefore:\n%s\nafter:\n%s", refs, got)
	}
	if left, _ := filepath.Glob(filepath.Join(tmp, "fleetmgr-bundle-*")); len(left) != 0 {
		t.Errorf("a dry run made a bundle: %v", left)
	}
}
