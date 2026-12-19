package flows

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/delivery"
	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/engine"
	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/trust"
	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/ui"
)

const (
	dlID              = "0123456789abcdef0123456789abcdef"
	dlRecipient       = "age1qqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqq"
	dlBundleRecipient = "age1pq1qqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqqq"
)

// dlFixture is an inventory and a secrets repository, each a bare origin and
// a checkout, with real git and an SSH signing key, for the delivery code to
// work on: desk1 has its branch in both, and lists alice and bob, whose
// branches are in the secrets repository.
type dlFixture struct {
	t                 *testing.T
	root, key         string
	inv, invOrigin    string
	sec, secOrigin    string
	invAddr, signers  string
	out               *bytes.Buffer
	now               time.Time
	settings          map[string]deliverySettings
	lastRun           *deliveryRun
	recipient         string // desk1's age recipient
	hostKey           string // and its identity, when age-keygen made it
	bundleRecipient   string // desk1's bundle recipient, which bundles are sealed to
	bundleKey         string // and its identity, when age-keygen made it
	userWork, hostDir string
}

func newDLFixture(t *testing.T) *dlFixture {
	t.Helper()
	for _, tool := range []string{"git", "ssh-keygen"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skip("no " + tool)
		}
	}
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("HOME", t.TempDir())
	f := &dlFixture{t: t, root: t.TempDir(), out: &bytes.Buffer{}, now: time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)}
	f.key = filepath.Join(f.root, "key")
	if out, err := exec.Command("ssh-keygen", "-q", "-t", "ed25519", "-N", "", "-C", "me@test", "-f", f.key).CombinedOutput(); err != nil {
		t.Fatalf("ssh-keygen: %v\n%s", err, out)
	}
	pub, _ := os.ReadFile(f.key + ".pub")
	pf := strings.Fields(string(pub))
	f.invOrigin, f.secOrigin = filepath.Join(f.root, "inv.git"), filepath.Join(f.root, "sec.git")
	f.inv, f.sec = filepath.Join(f.root, "inv"), filepath.Join(f.root, "sec")
	f.invAddr = "file://" + f.invOrigin
	for _, d := range []string{f.invOrigin, f.secOrigin} {
		f.git("", "init", "-q", "--bare", "-b", "main", d)
	}
	for _, d := range []string{f.inv, f.sec} {
		f.git("", "init", "-q", "-b", "main", d)
		for _, kv := range [][2]string{{"user.name", "t"}, {"user.email", "t@test"}, {"gpg.format", "ssh"},
			{"user.signingKey", f.key + ".pub"}, {"commit.gpgSign", "true"}} {
			f.git(d, "config", kv[0], kv[1])
		}
	}
	f.git(f.inv, "remote", "add", "origin", f.invAddr)
	f.git(f.sec, "remote", "add", "origin", "file://"+f.secOrigin)
	line := "me@test namespaces=\"git\" " + pf[0] + " " + pf[1] + "\n"
	f.write(f.inv, "fleet/allowed_signers", line)
	f.git(f.inv, "add", "-A")
	f.git(f.inv, "commit", "-q", "-m", "inventory")
	f.git(f.inv, "push", "-q", "origin", "main")
	f.git(f.inv, "checkout", "-q", "--orphan", "host/desk1")
	f.git(f.inv, "commit", "-q", "-m", "publish: desk1")
	f.git(f.inv, "push", "-q", "origin", "host/desk1")
	f.git(f.inv, "checkout", "-q", "main")
	copyPath, err := trust.SignersCopy(f.invAddr)
	if err != nil {
		t.Fatal(err)
	}
	if err := trust.WriteSignersCopy(copyPath, []byte(line)); err != nil {
		t.Fatal(err)
	}
	f.signers = copyPath

	f.recipient = dlRecipient
	f.bundleRecipient = dlBundleRecipient
	if _, err := exec.LookPath("age-keygen"); err == nil {
		f.hostKey = filepath.Join(f.root, "desk1.age")
		if out, err := exec.Command("age-keygen", "-pq=false", "-o", f.hostKey).CombinedOutput(); err != nil {
			t.Fatalf("age-keygen: %v\n%s", err, out)
		}
		out, err := exec.Command("age-keygen", "-y", f.hostKey).Output()
		if err != nil {
			t.Fatal(err)
		}
		f.recipient = strings.TrimSpace(string(out))
		f.bundleKey = filepath.Join(f.root, "desk1-bundle.age")
		if out, err := exec.Command("age-keygen", "-pq", "-o", f.bundleKey).CombinedOutput(); err != nil {
			t.Fatalf("age-keygen -pq: %v\n%s", err, out)
		}
		out, err = exec.Command("age-keygen", "-y", f.bundleKey).Output()
		if err != nil {
			t.Fatal(err)
		}
		f.bundleRecipient = strings.TrimSpace(string(out))
	}
	f.write(f.sec, "README.md", "secrets\n")
	f.git(f.sec, "add", "-A")
	f.git(f.sec, "commit", "-q", "-m", "secrets")
	f.git(f.sec, "push", "-q", "origin", "main")
	f.git(f.sec, "checkout", "-q", "--orphan", "host/desk1")
	f.git(f.sec, "rm", "-q", "-r", "-f", ".")
	f.write(f.sec, "enroll", "version: 1\nhost: desk1\nage_recipient: "+f.recipient+"\nbundle_recipient: "+f.bundleRecipient+"\nsecrets_deploy_pubkey: ssh-ed25519 AAAA desk1\n")
	f.write(f.sec, "hosts/desk1.yaml", "users:\n    bob: ENC[x]\n    alice: ENC[y]\nsops:\n    age:\n        - recipient: "+f.recipient+"\n          enc: x\n")
	f.git(f.sec, "add", "-A")
	f.git(f.sec, "commit", "-q", "-m", "host-enroll: desk1")
	f.git(f.sec, "push", "-q", "origin", "host/desk1")
	f.git(f.sec, "checkout", "-q", "-f", "main")
	f.git(f.sec, "clean", "-q", "-f", "-d")
	for _, u := range []string{"alice", "bob"} {
		f.git(f.sec, "checkout", "-q", "--orphan", "user/"+u)
		f.git(f.sec, "rm", "-q", "-r", "-f", ".")
		f.write(f.sec, "users/"+u+"/desk1.yaml", u+": 1\n")
		f.git(f.sec, "add", "users")
		f.git(f.sec, "commit", "-q", "-m", "user-enroll: "+u)
		f.git(f.sec, "push", "-q", "origin", "user/"+u)
		f.git(f.sec, "checkout", "-q", "-f", "main")
		f.git(f.sec, "clean", "-q", "-f", "-d")
	}
	f.settings = map[string]deliverySettings{"desk1": {URL: "oci://registry.example.org/fleet", ID: dlID, WindowDays: 14}}
	return f
}

func (self *dlFixture) git(dir string, args ...string) string {
	self.t.Helper()
	if dir != "" {
		args = append([]string{"-C", dir}, args...)
	}
	out, err := exec.Command("git", args...).CombinedOutput()
	if err != nil {
		self.t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return strings.TrimSpace(string(out))
}

func (self *dlFixture) write(dir, rel, text string) {
	self.t.Helper()
	p := filepath.Join(dir, rel)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		self.t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
		self.t.Fatal(err)
	}
}

// commitOn adds a signed commit to a branch of a checkout, on top of origin's,
// and pushes it.
func (self *dlFixture) commitOn(dir, branch, msg string) string {
	self.t.Helper()
	self.git(dir, "fetch", "-q", "origin")
	self.git(dir, "checkout", "-q", "-B", branch, "refs/remotes/origin/"+branch)
	self.git(dir, "commit", "-q", "--allow-empty", "-m", msg)
	self.git(dir, "push", "-q", "origin", branch)
	c := self.git(dir, "rev-parse", "HEAD")
	self.git(dir, "checkout", "-q", "-f", "main")
	return c
}

func (self *dlFixture) ctx() *engine.Ctx {
	return &engine.Ctx{Context: context.Background(), UI: ui.NewWith(self.out, nil), Runner: engine.Exec{},
		Options: engine.Options{Yes: true}, Values: map[string]string{}, LookPath: exec.LookPath}
}

// run makes the manifests, as the maintainer, or as CI.
func (self *dlFixture) run(ci, renew bool) *deliveryHost {
	self.t.Helper()
	self.out.Reset()
	r := &deliveryRun{x: self.ctx(), flake: self.inv, origin: self.invAddr, signers: self.signers, repo: self.sec, ci: ci, renew: renew, now: self.now}
	r.addHosts(self.settings, []string{"desk1"}, false)
	err := r.fetchAll()
	if err == nil {
		err = r.manifests()
	}
	if err != nil {
		self.t.Fatalf("%v\n%s", err, self.out)
	}
	self.lastRun = r
	return r.hosts[0]
}

// originTag is origin's delivery/desk1, read.
func (self *dlFixture) originTag() (string, delivery.Tag) {
	self.t.Helper()
	obj := self.git(self.invOrigin, "rev-parse", "refs/tags/delivery/desk1")
	tag, err := delivery.ParseTag(self.git(self.invOrigin, "cat-file", "tag", obj) + "\n")
	if err != nil {
		self.t.Fatal(err)
	}
	return obj, tag
}

func (self *dlFixture) tip(dir, ref string) string { return self.git(dir, "rev-parse", ref) }

// The maintainer's first run signs a manifest that names the tips, the users
// in the order the host's file lists them, and a window from the signing
// time; it pushes it to origin, where it verifies against the trusted keys.
func TestTheFirstManifestNamesTheTipsAndIsPushed(t *testing.T) {
	f := newDLFixture(t)
	h := f.run(false, false)
	if h.done() || !h.signed {
		t.Fatalf("outcome %s %s\n%s", h.outcome, h.reason, f.out)
	}
	if !strings.Contains(f.out.String(), "it has no manifest yet") {
		t.Errorf("does not say why it signs:\n%s", f.out)
	}
	_, tag := f.originTag()
	m := tag.Manifest
	want := delivery.Manifest{Host: "desk1", ID: dlID, Store: "oci://registry.example.org/fleet",
		Config: f.tip(f.invOrigin, "host/desk1"), Secrets: f.tip(f.secOrigin, "host/desk1"),
		Users:    []delivery.Floor{{User: "bob", Commit: f.tip(f.secOrigin, "user/bob")}, {User: "alice", Commit: f.tip(f.secOrigin, "user/alice")}},
		NotAfter: f.now.Add(14 * 24 * time.Hour)}
	if !manifestsEqual(m, want) || !tag.Tagger.Equal(f.now) {
		t.Errorf("manifest %+v at %v\nwant %+v at %v", m, tag.Tagger, want, f.now)
	}
	if out, err := exec.Command("git", "-C", f.invOrigin, "-c", "gpg.ssh.allowedSignersFile="+f.signers, "verify-tag", "delivery/desk1").CombinedOutput(); err != nil {
		t.Errorf("origin's tag does not verify: %v\n%s", err, out)
	}
}

// Nothing moved: no new manifest. A user's push raises the floor; --renew
// and a manifest within half its window of running out sign anew too.
func TestAManifestIsSignedAnewOnlyWhenSomethingMoved(t *testing.T) {
	f := newDLFixture(t)
	f.run(false, false)
	first, _ := f.originTag()
	f.now = f.now.Add(time.Hour)
	if h := f.run(false, false); h.signed || h.done() {
		t.Fatalf("signed again with nothing moved: %s %s\n%s", h.outcome, h.reason, f.out)
	}
	if obj, _ := f.originTag(); obj != first {
		t.Error("origin's tag changed")
	}
	alice := f.commitOn(f.sec, "user/alice", "alice's change")
	if h := f.run(false, false); !h.signed {
		t.Fatalf("a user's push did not raise the floor\n%s", f.out)
	}
	if _, tag := f.originTag(); floorOf(tag.Manifest, "alice") != alice {
		t.Errorf("alice's floor is %s, not %s", floorOf(tag.Manifest, "alice"), alice)
	}
	if !strings.Contains(f.out.String(), "its users' branches moved") {
		t.Errorf("does not say why:\n%s", f.out)
	}
	if h := f.run(false, true); !h.signed {
		t.Fatalf("--renew signed nothing\n%s", f.out)
	}
	f.now = f.now.Add(7 * 24 * time.Hour)
	if h := f.run(false, false); !h.signed || !strings.Contains(f.out.String(), "runs out within half a window") {
		t.Fatalf("a manifest half way through its window was kept\n%s", f.out)
	}
	sec := f.commitOn(f.sec, "host/desk1", "a secret")
	if h := f.run(false, false); !h.signed || h.tag.Manifest.Secrets != sec {
		t.Fatalf("a secrets change did not sign anew\n%s", f.out)
	}
}

// A user's branch that does not descend from its floor was rewritten: the
// manifest stays as it is, and the host is skipped, saying so.
func TestARewrittenUserBranchKeepsTheManifest(t *testing.T) {
	f := newDLFixture(t)
	f.run(false, false)
	before, _ := f.originTag()
	f.git(f.sec, "checkout", "-q", "--orphan", "rewritten")
	f.git(f.sec, "rm", "-q", "-r", "-f", ".")
	f.git(f.sec, "commit", "-q", "--allow-empty", "-m", "another history")
	f.git(f.sec, "push", "-q", "--force", "origin", "rewritten:user/alice")
	f.git(f.sec, "checkout", "-q", "-f", "main")
	h := f.run(false, false)
	if h.outcome != "skipped" || !strings.Contains(h.reason, "user/alice") || !strings.Contains(h.reason, "was rewritten") {
		t.Fatalf("outcome %s %s\n%s", h.outcome, h.reason, f.out)
	}
	if after, _ := f.originTag(); after != before {
		t.Error("the manifest changed")
	}
}

// CI never signs: it goes on with a manifest that names the config and
// secrets tips and users that descend from their floors, and skips a host
// whose manifest is behind, or has run out.
func TestCINeverSignsAndSkipsAManifestThatIsBehind(t *testing.T) {
	f := newDLFixture(t)
	if h := f.run(true, false); h.outcome != "skipped" || !strings.Contains(h.reason, "has no manifest yet") {
		t.Fatalf("CI without a manifest: %s %s\n%s", h.outcome, h.reason, f.out)
	}
	f.run(false, false)
	before, _ := f.originTag()
	alice := f.commitOn(f.sec, "user/alice", "alice's change")
	h := f.run(true, false)
	if h.done() || h.signed || h.users[1].Commit != alice {
		t.Fatalf("CI with a user's push: %s %s %+v\n%s", h.outcome, h.reason, h.users, f.out)
	}
	f.commitOn(f.sec, "host/desk1", "a secret")
	if h := f.run(true, false); h.outcome != "skipped" || !strings.Contains(h.reason, "names secrets") {
		t.Fatalf("CI with the secrets moved: %s %s\n%s", h.outcome, h.reason, f.out)
	}
	if after, _ := f.originTag(); after != before {
		t.Error("CI changed the manifest")
	}
	f.run(false, false)
	f.now = f.now.Add(15 * 24 * time.Hour)
	if h := f.run(true, false); h.outcome != "skipped" || !strings.Contains(h.reason, "ran out") {
		t.Fatalf("CI with an expired manifest: %s %s\n%s", h.outcome, h.reason, f.out)
	}
}

// A tag on origin that no trusted key signed is not built on.
func TestATagSomeoneElseSignedIsRefused(t *testing.T) {
	f := newDLFixture(t)
	other := filepath.Join(f.root, "other")
	if out, err := exec.Command("ssh-keygen", "-q", "-t", "ed25519", "-N", "", "-f", other).CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	f.git(f.inv, "fetch", "-q", "origin")
	cfg := f.tip(f.inv, "refs/remotes/origin/host/desk1")
	f.git(f.inv, "-c", "user.signingKey="+other+".pub", "tag", "-s", "-m", "format: 1", "delivery/desk1", cfg)
	f.git(f.inv, "push", "-q", "origin", "refs/tags/delivery/desk1")
	f.git(f.inv, "tag", "-d", "delivery/desk1")
	h := f.run(false, false)
	if h.outcome != "failed" || !strings.Contains(h.reason, "not signed by a key you trust") {
		t.Fatalf("outcome %s %s\n%s", h.outcome, h.reason, f.out)
	}
}

// A host whose enrollment record names a recipient its file is not encrypted
// to gets nothing.
func TestAStaleEnrollmentRecordIsRefused(t *testing.T) {
	f := newDLFixture(t)
	f.git(f.sec, "checkout", "-q", "host/desk1")
	f.write(f.sec, "enroll", "version: 1\nhost: desk1\nage_recipient: age1zzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzz\n")
	f.git(f.sec, "commit", "-q", "-am", "stale")
	f.git(f.sec, "push", "-q", "origin", "host/desk1")
	f.git(f.sec, "checkout", "-q", "-f", "main")
	h := f.run(false, false)
	if h.outcome != "failed" || !strings.Contains(h.reason, "is not one hosts/desk1.yaml is encrypted to") {
		t.Fatalf("outcome %s %s\n%s", h.outcome, h.reason, f.out)
	}
	if _, err := exec.Command("git", "-C", f.invOrigin, "rev-parse", "-q", "--verify", "refs/tags/delivery/desk1").Output(); err == nil {
		t.Error("a manifest was pushed")
	}
}

func TestDeliverySettingsLeaveOutHostsWithoutAStore(t *testing.T) {
	s, err := parseDeliverySettings(`{"desk1":{"url":"oci://s.example.org/fleet","id":"` + dlID + `","windowDays":7,"secretsUrl":null},"laptop3":null}`)
	if err != nil {
		t.Fatal(err)
	}
	if len(s) != 1 || s["desk1"].WindowDays != 7 || s["desk1"].MaxBytes != 32<<20 || s["desk1"].check() != nil {
		t.Errorf("settings %+v", s)
	}
	s, _ = parseDeliverySettings(`{"desk1":{"url":"oci://ghcr.io/example-org/fleet-delivery","id":"` + dlID + `","windowDays":7,"maxBytes":1000,"secretsUrl":null}}`)
	if s["desk1"].MaxBytes != 1000 || s["desk1"].check() != nil {
		t.Errorf("a registry's settings %+v: %v", s, s["desk1"].check())
	}
	for _, url := range []string{"http://s.example.org", "oci://GHCR.io/example-org/x", "oci://ghcr.io/x/../y", "oci://ghcr.io/x?y=1",
		"oci://ghcr.io", "oci://ghcr.io/x\n", "ftp://s.example.org"} {
		bad := deliverySettings{URL: url, ID: dlID, WindowDays: 14}
		if bad.check() == nil {
			t.Errorf("took %q", url)
		}
	}
}

// setEnroll replaces the enrollment record of desk1 on origin.
func (self *dlFixture) setEnroll(doc string) {
	self.t.Helper()
	self.git(self.sec, "checkout", "-q", "host/desk1")
	self.write(self.sec, "enroll", doc)
	self.git(self.sec, "commit", "-q", "-am", "record")
	self.git(self.sec, "push", "-q", "origin", "host/desk1")
	self.git(self.sec, "checkout", "-q", "-f", "main")
}

// A host whose enrollment record names no bundle key is skipped, with the
// way to add one.
func TestAHostWithoutABundleKeyIsSkipped(t *testing.T) {
	f := newDLFixture(t)
	f.setEnroll("version: 1\nhost: desk1\nage_recipient: " + f.recipient + "\nsecrets_deploy_pubkey: ssh-ed25519 AAAA desk1\n")
	h := f.run(false, false)
	if h.outcome != "skipped" || h.reason != "its enrollment record names no bundle key: run fleetmgr host enroll desk1 to add one" {
		t.Fatalf("outcome %s %s\n%s", h.outcome, h.reason, f.out)
	}
}

// A bundle key that is classic is an error, not a skip.
func TestAClassicBundleKeyIsAnError(t *testing.T) {
	f := newDLFixture(t)
	f.setEnroll("version: 1\nhost: desk1\nage_recipient: " + f.recipient + "\nbundle_recipient: " + dlRecipient + "\nsecrets_deploy_pubkey: ssh-ed25519 AAAA desk1\n")
	h := f.run(false, false)
	if h.outcome != "failed" || !strings.Contains(h.reason, "classic bundle key") {
		t.Fatalf("outcome %s %s\n%s", h.outcome, h.reason, f.out)
	}
}
