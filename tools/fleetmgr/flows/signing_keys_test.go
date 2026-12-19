package flows

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/engine"
	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/fleetmgr"
	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/gitrepo"
	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/ui"
)

// partReal runs git and ssh-keygen for real, and answers nix and ssh (and
// anything respond knows) itself.
type partReal struct {
	respond func(engine.Spec) (engine.Result, error, bool)
	ran     []engine.Spec
}

func (self *partReal) Run(ctx context.Context, s engine.Spec) (engine.Result, error) {
	self.ran = append(self.ran, s)
	if res, err, ok := self.respond(s); ok {
		return res, err
	}
	return engine.Exec{}.Run(ctx, s)
}

// signingWorld is an inventory with one host, nas, and fleet-manager, each a
// file:// origin with a checkout that signs with the world's key, which both
// lists trust, as your copies do; and a second key, made but trusted nowhere.
type signingWorld struct {
	*repoWorld
	inv, invAddr string
	fm, fmAddr   string
	newKey       string
	// running is the inventory commit each host runs, for the logins that
	// read /etc/org/revision.
	running map[string]string
	// hostFile, when set, is what a host's configuration reads as its
	// signers file, instead of the inventory's.
	hostFile map[string]string
	runner   *partReal
}

func newSigningWorld(t *testing.T) *signingWorld {
	t.Helper()
	w := &signingWorld{repoWorld: newRepoWorld(t), running: map[string]string{}, hostFile: map[string]string{}}
	w.invAddr, w.inv = w.origin("inventory", true)
	w.fmAddr, w.fm = w.origin("fleet-manager", true)
	old := fleetManagerURL
	fleetManagerURL = w.fmAddr
	t.Cleanup(func() { fleetManagerURL = old })
	for _, dir := range []string{w.inv, w.fm} {
		for _, kv := range [][2]string{{"user.name", "t"}, {"user.email", "t@test"}, {"gpg.format", "ssh"},
			{"user.signingKey", w.key + ".pub"}, {"commit.gpgSign", "true"}} {
			w.git(dir, "config", kv[0], kv[1])
		}
	}
	for _, a := range []string{w.invAddr, w.fmAddr} {
		p, _ := fleetmgr.SignersCopy(a)
		if err := fleetmgr.WriteSignersCopy(p, []byte(w.pub)); err != nil {
			t.Fatal(err)
		}
	}
	w.git(w.inv, "config", "gpg.ssh.allowedSignersFile", w.copyPath(w.invAddr))
	w.git(w.fm, "config", "gpg.ssh.allowedSignersFile", w.copyPath(w.fmAddr))
	w.newKey = filepath.Join(w.root, "new")
	if out, err := exec.Command("ssh-keygen", "-q", "-t", "ed25519", "-N", "", "-C", "new@test", "-f", w.newKey).CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	w.runner = &partReal{respond: w.respond}
	return w
}

func (self *signingWorld) copyPath(address string) string {
	p, _ := fleetmgr.SignersCopy(address)
	return p
}

func (self *signingWorld) respond(s engine.Spec) (engine.Result, error, bool) {
	args := strings.Join(s.Args, " ")
	switch s.Name {
	case "nix":
		switch {
		case strings.Contains(args, "#fleetLayout"):
			return engine.Result{Stdout: `{"hostBranches":false,"hosts":"hosts","users":null,"shared":[]}`}, nil, true
		case strings.Contains(args, "conf.fleet.signing.allowedSignersFile"):
			data, _ := os.ReadFile(filepath.Join(self.inv, "fleet", "allowed_signers"))
			f := string(data)
			if v, ok := self.hostFile["nas"]; ok {
				f = v
			}
			js, _ := json.Marshal(map[string]*string{"nas": &f, "mac": nil})
			return engine.Result{Stdout: string(js)}, nil, true
		case strings.Contains(args, "c.config.conf.fleet.delivery or null"):
			return engine.Result{Stdout: `{"nas":null}`}, nil, true
		case strings.Contains(args, "builtins.attrNames"):
			return engine.Result{Stdout: `["nas"]`}, nil, true
		}
		return engine.Result{Code: 1, Stderr: "unexpected nix " + args}, errors.New("exited with code 1"), true
	case "ssh":
		if strings.HasSuffix(args, "cat /etc/org/revision") {
			for h, rev := range self.running {
				if strings.Contains(args, "support@"+h+" ") {
					return engine.Result{Stdout: rev + "\n"}, nil, true
				}
			}
			return engine.Result{Code: 255, Stderr: "ssh: connect to host: No route to host"}, errors.New("exited with code 255"), true
		}
		return engine.Result{}, nil, true
	case "gh", "ssh-add":
		return engine.Result{Code: 1}, errors.New("exited with code 1"), true
	}
	return engine.Result{}, nil, false
}

func (self *signingWorld) run(f *engine.Flow, flags map[string]string) error {
	self.out.Reset()
	x := &engine.Ctx{Context: context.Background(), UI: ui.NewWith(self.out, nil), Runner: self.runner, Options: engine.Options{Yes: true},
		Values: map[string]string{}, Stdin: strings.NewReader(""),
		LookPath: func(t string) (string, error) {
			switch t {
			case "gh":
				return "", errors.New("not found")
			case "nix", "ssh":
				// partReal answers them, so they need not be installed.
				return "/stub/" + t, nil
			}
			return exec.LookPath(t)
		}}
	return engine.RunWith(x, f, flags)
}

// originFile is a file as origin's ref has it, in the repository work
// fetches from.
func (self *signingWorld) originFile(work, ref, file string) string {
	self.git(work, "fetch", "-q", "origin")
	out, err := exec.Command("git", "-C", work, "show", "refs/remotes/origin/"+ref+":"+file).CombinedOutput()
	if err != nil {
		return ""
	}
	return string(out)
}

func (self *signingWorld) newPub() string {
	b, _ := os.ReadFile(self.newKey + ".pub")
	return strings.Join(strings.Fields(string(b))[:2], " ")
}

func (self *signingWorld) add(extra map[string]string) error {
	flags := map[string]string{"flake": self.inv, "key": self.newKey, "kind": "software", "label": "new@test", "fleet-manager": self.fm}
	for k, v := range extra {
		flags[k] = v
	}
	return self.run(SigningKeyAdd, flags)
}

// add puts the key in the inventory's list, signed by the current key, and
// pushes it; your copy takes it; fleet-manager gets a branch, not a push to
// main. Run again, it changes nothing.
func TestSigningKeyAddTrustsTheKeyBesideTheCurrentOne(t *testing.T) {
	w := newSigningWorld(t)
	fmMain := gitOut(t, w.fm, "rev-parse", "origin/main")
	if err := w.add(nil); err != nil {
		t.Fatalf("%v\n%s", err, w.out)
	}
	line := `new@test namespaces="git" ` + w.newPub()
	inv := w.originFile(w.inv, "main", "fleet/allowed_signers")
	if inv != w.pub+line+"\n" {
		t.Errorf("the inventory's list on origin:\n%s", inv)
	}
	head := gitOut(t, w.inv, "rev-parse", "origin/main")
	if out, err := exec.Command("git", "-C", w.inv, "-c", "gpg.ssh.allowedSignersFile="+filepath.Join(w.root, "old-signers"), "verify-commit", head).CombinedOutput(); err == nil {
		t.Errorf("verify-commit passed with no signers file: %s", out)
	}
	_ = os.WriteFile(filepath.Join(w.root, "old-signers"), []byte(w.pub), 0o644)
	if out, err := exec.Command("git", "-C", w.inv, "-c", "gpg.ssh.allowedSignersFile="+filepath.Join(w.root, "old-signers"), "verify-commit", head).CombinedOutput(); err != nil {
		t.Errorf("the commit is not signed by the current key: %v\n%s", err, out)
	}
	if c, _ := os.ReadFile(w.copyPath(w.invAddr)); string(c) != inv {
		t.Errorf("your copy of the inventory's keys:\n%s", c)
	}
	if r := trustedOf(t, w.invAddr, "main"); r != head {
		t.Errorf("the trusted main is %s, not %s", r, head)
	}
	branch := signersBranch(true, fingerprintOf(t, w.newKey+".pub"))
	if got := w.originFile(w.fm, branch, "fleet/allowed_signers"); got != w.pub+line+"\n" {
		t.Errorf("fleet-manager's branch %s:\n%s", branch, got)
	}
	if p := gitOut(t, w.fm, "rev-parse", "origin/"+branch+"^"); p != fmMain {
		t.Errorf("the branch is not cut from fleet-manager's main: %s", p)
	}
	if m := gitOut(t, w.fm, "rev-parse", "origin/main"); m != fmMain {
		t.Errorf("fleet-manager's main moved to %s", m)
	}
	if c, _ := os.ReadFile(w.copyPath(w.fmAddr)); string(c) != w.pub {
		t.Errorf("your copy of fleet-manager's keys changed before the change is merged:\n%s", c)
	}
	if !strings.Contains(flat(w.out.String()), "Have the branch "+branch) {
		t.Errorf("no word on the pull request:\n%s", w.out)
	}
	if wts := gitOut(t, w.fm, "worktree", "list"); strings.Count(wts, "\n") != 0 {
		t.Errorf("a worktree was left behind:\n%s", wts)
	}

	if err := w.add(nil); err != nil {
		t.Fatalf("again: %v\n%s", err, w.out)
	}
	if again := gitOut(t, w.inv, "rev-parse", "origin/main"); again != head {
		t.Errorf("a second run committed again: %s", again)
	}
	out := flat(w.out.String())
	if !strings.Contains(out, "the inventory's list has the key already") || !strings.Contains(out, "origin has the branch "+branch+" already") {
		t.Errorf("a second run:\n%s", w.out)
	}
}

// A host whose configuration reads another signers file would never take
// the key: add refuses before it commits, and puts the file back.
func TestSigningKeyAddRefusesAHostThatReadsAnotherList(t *testing.T) {
	w := newSigningWorld(t)
	w.hostFile["nas"] = w.pub
	head := gitOut(t, w.inv, "rev-parse", "HEAD")
	err := w.add(nil)
	if err == nil || !strings.Contains(flat(w.out.String()), "the signers file of nas is not the inventory's fleet/allowed_signers") {
		t.Fatalf("%v\n%s", err, w.out)
	}
	if h := gitOut(t, w.inv, "rev-parse", "HEAD"); h != head {
		t.Errorf("committed: %s", h)
	}
	if st := gitOut(t, w.inv, "status", "--porcelain"); st != "" {
		t.Errorf("the checkout was left changed:\n%s", st)
	}
}

// Without a copy of fleet-manager's keys its main cannot be checked, so
// nothing is cut from it.
func TestSigningKeyAddRefusesAnUncheckedFleetManager(t *testing.T) {
	w := newSigningWorld(t)
	_ = os.Remove(w.copyPath(w.fmAddr))
	if err := w.add(nil); err == nil || !strings.Contains(flat(w.out.String()), "you trust no keys for fleet-manager yet") {
		t.Fatalf("%v\n%s", err, w.out)
	}
}

func fingerprintOf(t *testing.T, pub string) string {
	t.Helper()
	fp, err := fingerprintFile(pub)
	if err != nil {
		t.Fatal(err)
	}
	return fp
}

func TestSigningKeygenNamesTheKeyForSigning(t *testing.T) {
	got := strings.Join(keygenArgsFor("signing", "hardware", "k"), " ")
	if got != "-t ed25519-sk -O resident -O application=ssh:fleet-signing -C fleet signing -f k" {
		t.Errorf("hardware: %s", got)
	}
	if strings.Contains(got, "verify-required") || strings.Contains(got, "no-touch-required") {
		t.Errorf("a signing key on a security key asks for a touch on every signature, and the PIN only when it is loaded: %s", got)
	}
	if got := strings.Join(keygenArgsFor("signing", "pq", "k"), " "); got != "-t mldsa44-ed25519 -a 100 -C fleet signing -f k" {
		t.Errorf("pq: %s", got)
	}
}

// mergeFleetManager merges add's branch into fleet-manager's main on its
// origin, and takes the change into your copy, as repo sync would.
func (self *signingWorld) mergeFleetManager(t *testing.T) {
	t.Helper()
	branch := signersBranch(true, fingerprintOf(t, self.newKey+".pub"))
	self.git(self.fm, "fetch", "-q", "origin")
	self.git(self.fm, "push", "-q", "origin", "refs/remotes/origin/"+branch+":refs/heads/main")
	if err := fleetmgr.WriteSignersCopy(self.copyPath(self.fmAddr), []byte(self.originFile(self.fm, "main", "fleet/allowed_signers"))); err != nil {
		t.Fatal(err)
	}
}

func (self *signingWorld) use(extra map[string]string) error {
	flags := map[string]string{"flake": self.inv, "key": self.newKey, "fleet-manager": self.fm}
	for k, v := range extra {
		flags[k] = v
	}
	return self.run(SigningKeyUse, flags)
}

func signingKeyIn(t *testing.T, dir string) string {
	t.Helper()
	out, _ := exec.Command("git", "-C", dir, "config", "--get", "user.signingKey").Output()
	return strings.TrimSpace(string(out))
}

// use waits until every host runs a list with the key, and your copies of
// both lists have it; then it switches each checkout that signs, and a
// commit it makes is signed with the new key.
func TestSigningKeyUseWaitsForEveryHostAndBothLists(t *testing.T) {
	w := newSigningWorld(t)
	before := gitOut(t, w.inv, "rev-parse", "HEAD")
	if err := w.add(nil); err != nil {
		t.Fatalf("%v\n%s", err, w.out)
	}
	after := gitOut(t, w.inv, "rev-parse", "HEAD")
	old := signingKeyIn(t, w.inv)

	w.running["nas"] = before
	if err := w.use(nil); err == nil || !strings.Contains(flat(w.out.String()), "your copy of fleet-manager's keys") {
		t.Fatalf("fleet-manager's list without the key: %v\n%s", err, w.out)
	}
	w.mergeFleetManager(t)
	if err := w.use(nil); err == nil || !strings.Contains(flat(w.out.String()), "nas runs "+gitrepo.Short(before)+", whose list does not have the key yet") {
		t.Fatalf("a host on the old list: %v\n%s", err, w.out)
	}
	if k := signingKeyIn(t, w.inv); k != old {
		t.Errorf("switched anyway: %s", k)
	}
	w.running["nas"] = after

	// A checkout that checks signatures against a list without the key
	// stops the switch.
	secrets := filepath.Join(w.root, "secrets")
	w.git(w.root, "init", "-q", "-b", "main", secrets)
	w.git(secrets, "config", "user.signingKey", w.key+".pub")
	w.git(secrets, "config", "gpg.ssh.allowedSignersFile", filepath.Join(w.root, "old-only"))
	_ = os.WriteFile(filepath.Join(w.root, "old-only"), []byte(w.pub), 0o644)
	if err := w.use(map[string]string{"checkout": secrets}); err == nil || !strings.Contains(flat(w.out.String()), secrets+" checks signatures against "+filepath.Join(w.root, "old-only")+", which does not have the key") {
		t.Fatalf("a checkout whose keys lack it: %v\n%s", err, w.out)
	}
	if k := signingKeyIn(t, w.inv); k != old {
		t.Errorf("switched the inventory though the switch stopped: %s", k)
	}

	w.git(secrets, "config", "gpg.ssh.allowedSignersFile", w.copyPath(w.invAddr))
	if err := w.use(map[string]string{"checkout": secrets}); err != nil {
		t.Fatalf("%v\n%s", err, w.out)
	}
	for _, dir := range []string{w.inv, w.fm, secrets} {
		if k := signingKeyIn(t, dir); k != w.newKey+".pub" {
			t.Errorf("%s signs with %s", dir, k)
		}
	}
	if !strings.Contains(w.out.String(), "the signature checks out with") {
		t.Errorf("no test signature:\n%s", w.out)
	}
	// What the inventory checkout commits now verifies with the new key.
	out, err := exec.Command("git", "-C", w.inv, "commit", "-q", "--allow-empty", "-m", "with the new key").CombinedOutput()
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	_ = os.WriteFile(filepath.Join(w.root, "new-only"), []byte(`new@test namespaces="git" `+w.newPub()+"\n"), 0o644)
	if out, err := exec.Command("git", "-C", w.inv, "-c", "gpg.ssh.allowedSignersFile="+filepath.Join(w.root, "new-only"), "verify-commit", "HEAD").CombinedOutput(); err != nil {
		t.Errorf("a commit after the switch is not signed with the new key: %v\n%s", err, out)
	}
	// setup and repo add now offer the key the checkouts sign with.
	x := &engine.Ctx{Context: context.Background(), Runner: engine.Exec{}, Values: map[string]string{"config": w.inv}}
	if k := signingKeyOfCheckout(x, w.inv); k != w.newKey {
		t.Errorf("setup would offer %s", k)
	}
}

// A host that cannot be reached stops the switch, unless it is left out.
func TestSigningKeyUseLeavesOutOnlyTheHostsYouName(t *testing.T) {
	w := newSigningWorld(t)
	if err := w.add(nil); err != nil {
		t.Fatalf("%v\n%s", err, w.out)
	}
	w.mergeFleetManager(t)
	if err := w.use(nil); err == nil || !strings.Contains(flat(w.out.String()), "nas: what it runs could not be read") {
		t.Fatalf("an unreachable host: %v\n%s", err, w.out)
	}
	if err := w.use(map[string]string{"skip-host": "nas\nlaptop3"}); err == nil || !strings.Contains(flat(w.out.String()), "laptop3, given to leave out, is not a host of the inventory") {
		t.Fatalf("a host to leave out that is not one: %v\n%s", err, w.out)
	}
	if err := w.use(map[string]string{"skip-host": "nas"}); err != nil {
		t.Fatalf("%v\n%s", err, w.out)
	}
	if !strings.Contains(flat(w.out.String()), "nas is left out (--skip-host)") || signingKeyIn(t, w.inv) != w.newKey+".pub" {
		t.Errorf("%s", w.out)
	}
}

// A signing key on a security key leaves only its .pub once loaded: setup
// never makes a key over it.
func TestSetupKeepsASigningKeyWithOnlyItsPublicHalf(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	dir := t.TempDir()
	config, repo := filepath.Join(dir, "config"), filepath.Join(dir, "secrets")
	_ = os.MkdirAll(filepath.Join(config, "fleet"), 0o755)
	_ = os.MkdirAll(repo, 0o755)
	key := filepath.Join(dir, "yubikey")
	writePub(t, key+".pub", skLine)
	x, fake, out := newFakeCtx(func(s engine.Spec) (engine.Result, error) {
		if s.Name == "sh" && strings.Contains(strings.Join(s.Args, " "), "age-keygen -y") {
			return engine.Result{Stdout: "age1freshrecipient\n"}, nil
		}
		return engine.Result{}, nil
	})
	err := engine.RunWith(x, Setup, map[string]string{
		"config": config, "repo": repo, "recovery": filepath.Join(dir, "recovery.age"), "signing-key": key, "label": "me@test",
	})
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if ranAny(fake, "ssh-keygen -t ed25519") {
		t.Errorf("made a key over %s.pub:\n%s", key, strings.Join(fake.Commands(), "\n"))
	}
	if !strings.Contains(out.String(), key+".pub exists") {
		t.Errorf("%s", out)
	}
}

func (self *signingWorld) remove(key string, extra map[string]string) error {
	flags := map[string]string{"flake": self.inv, "key": key, "fleet-manager": self.fm}
	for k, v := range extra {
		flags[k] = v
	}
	return self.run(SigningKeyRemove, flags)
}

// remove refuses the key a checkout signs with; after the switch it takes
// the old key out of the inventory's list, in a commit signed with the new
// key, and proposes the same to fleet-manager.
func TestSigningKeyRemoveTakesOutTheOldKeyOnceNothingSignsWithIt(t *testing.T) {
	w := newSigningWorld(t)
	if err := w.add(nil); err != nil {
		t.Fatalf("%v\n%s", err, w.out)
	}
	w.mergeFleetManager(t)
	head := gitOut(t, w.inv, "rev-parse", "HEAD")
	if err := w.remove(w.key+".pub", nil); err == nil || !strings.Contains(flat(w.out.String()), w.inv+" signs with it: switch first") {
		t.Fatalf("the key in use: %v\n%s", err, w.out)
	}
	if h := gitOut(t, w.inv, "rev-parse", "HEAD"); h != head {
		t.Fatalf("committed: %s", h)
	}
	w.running["nas"] = head
	if err := w.use(nil); err != nil {
		t.Fatalf("%v\n%s", err, w.out)
	}
	if err := w.remove(w.key+".pub", nil); err != nil {
		t.Fatalf("%v\n%s", err, w.out)
	}
	newLine := `new@test namespaces="git" ` + w.newPub() + "\n"
	if got := w.originFile(w.inv, "main", "fleet/allowed_signers"); got != newLine {
		t.Errorf("the inventory's list on origin:\n%s", got)
	}
	_ = os.WriteFile(filepath.Join(w.root, "new-only"), []byte(newLine), 0o644)
	if out, err := exec.Command("git", "-C", w.inv, "-c", "gpg.ssh.allowedSignersFile="+filepath.Join(w.root, "new-only"), "verify-commit", "origin/main").CombinedOutput(); err != nil {
		t.Errorf("the removal is not signed with the new key: %v\n%s", err, out)
	}
	if c, _ := os.ReadFile(w.copyPath(w.invAddr)); string(c) != newLine {
		t.Errorf("your copy of the inventory's keys:\n%s", c)
	}
	branch := signersBranch(false, fingerprintOf(t, w.key+".pub"))
	if got := w.originFile(w.fm, branch, "fleet/allowed_signers"); got != newLine {
		t.Errorf("fleet-manager's branch %s:\n%s", branch, got)
	}
}

// A list is never left without the key its change is signed with, nor
// empty.
func TestSigningKeyRemoveNeverEmptiesAList(t *testing.T) {
	w := newSigningWorld(t)
	// The inventory checkout signs with a key its list does not have.
	w.git(w.inv, "config", "user.signingKey", w.newKey+".pub")
	err := w.remove(w.key+".pub", map[string]string{"fleet-manager": ""})
	if err == nil || !strings.Contains(flat(w.out.String()), "it is the last key of the inventory's list, which is never left empty") {
		t.Fatalf("%v\n%s", err, w.out)
	}
}
