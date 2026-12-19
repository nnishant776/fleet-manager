package flows

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/engine"
	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/secrets"
)

const (
	oldRecoveryRecipient = "age1recoveryrecipient"
	newRecoveryRecipient = "age1pq1newrecoveryrecipient"
	oldRecoveryIdentity  = "AGE-SECRET-KEY-1OLDRECOVERY"
	newRecoveryIdentity  = "AGE-SECRET-KEY-PQ-1NEWRECOVERY"
)

// recoveryWorld is what the fakes answer a move of the recovery key from: the
// branches origin has, the recipients of each file on them,, and what keygen prints. An identity file
// holds the identity in clear here, which age -d prints and age -p writes. A sops rotate changes the recipients of the file
// on the branch whose worktree it runs in, a commit makes the branch local and
// ahead of origin's, and a push levels it.
type recoveryWorld struct {
	dir     string                         // where the identity files are
	files   map[string]map[string][]string // branch → file → recipients
	local   map[string]bool                // branches the clone has, ahead of origin's
	keygen  string                         // what age-keygen -pq prints
	current string                         // the branch whose worktree is open
}

func newRecoveryWorld(t *testing.T) *recoveryWorld {
	t.Helper()
	cacheRecovery(t) // recovery.pub: age1recoveryrecipient
	forgetTrusted(t)
	dir := t.TempDir()
	w := &recoveryWorld{
		dir: dir,
		files: map[string]map[string][]string{
			"host/laptop3": {"hosts/laptop3.yaml": {"age1pq1laptop3", oldRecoveryRecipient}},
			"host/pi1": {
				"hosts/pi1.yaml":     {"age1pq1pi1", oldRecoveryRecipient},
				"users/bob/pi1.yaml": {"age1pq1pi1", "age1pq1bob", oldRecoveryRecipient},
			},
		},
		local:  map[string]bool{},
		keygen: "# created: 2026-12-13T10:00:00Z\n# public key: " + newRecoveryRecipient + "\n" + newRecoveryIdentity + "\n",
	}
	_ = os.WriteFile(w.recovery(), []byte(oldRecoveryIdentity+"\n"), 0o600)
	return w
}

func (self *recoveryWorld) recovery() string { return filepath.Join(self.dir, "recovery.age") }

// opened is what age -d prints of an identity file.
func opened(path string) string {
	b, _ := os.ReadFile(path)
	return string(b)
}

func recipientOfIdentity(identity string) string {
	switch {
	case strings.Contains(identity, newRecoveryIdentity):
		return newRecoveryRecipient
	case strings.Contains(identity, oldRecoveryIdentity):
		return oldRecoveryRecipient
	case strings.Contains(identity, "AGE-SECRET-KEY-1CLASSICNEW"):
		return "age1classicnewrecipient"
	}
	return "age1someoneelse"
}

func (self *recoveryWorld) respond(s engine.Spec) (engine.Result, error) {
	args := strings.Join(s.Args, " ")
	switch s.Name {
	case "age-keygen":
		if slices.Contains(s.Args, "-pq") {
			return engine.Result{Stdout: self.keygen}, nil
		}
		return engine.Result{Stdout: recipientOfIdentity(s.Stdin) + "\n"}, nil
	case "age":
		if len(s.Args) == 2 && s.Args[0] == "-d" {
			return engine.Result{Stdout: opened(s.Args[1])}, nil
		}
	case "sh":
		// age -p writes the identity on stdin, encrypted, to the last argument.
		if strings.Contains(args, "age -p") {
			path := s.Args[len(s.Args)-1]
			_ = os.MkdirAll(filepath.Dir(path), 0o700)
			_ = os.WriteFile(path, []byte(s.Stdin), 0o600)
		}
	case "sops":
		if len(s.Args) > 3 && s.Args[0] == "rotate" {
			f := s.Args[len(s.Args)-1]
			rs := self.files[self.current][f]
			switch s.Args[2] {
			case "--add-age":
				rs = append(rs, s.Args[3])
			case "--rm-age":
				rs = slices.DeleteFunc(slices.Clone(rs), func(r string) bool { return r == s.Args[3] })
			}
			self.files[self.current][f] = rs
		}
	case "git":
		switch {
		case strings.Contains(args, "for-each-ref"):
			var refs []string
			for b := range self.files {
				refs = append(refs, "refs/remotes/origin/"+b)
				if self.local[b] {
					refs = append(refs, "refs/heads/"+b)
				}
			}
			slices.Sort(refs)
			return engine.Result{Stdout: strings.Join(refs, "\n") + "\n"}, nil
		case strings.Contains(args, "rev-list --left-right --count"):
			return engine.Result{Stdout: "0\t1\n"}, nil
		case strings.Contains(args, "ls-tree -r --name-only"):
			ref := s.Args[slices.Index(s.Args, "--name-only")+1]
			var names []string
			for f := range self.files[branchName(ref)] {
				names = append(names, f)
			}
			slices.Sort(names)
			return engine.Result{Stdout: strings.Join(names, "\n") + "\n"}, nil
		case len(s.Args) > 0 && s.Args[len(s.Args)-2] == "show":
			ref, path, _ := strings.Cut(s.Args[len(s.Args)-1], ":")
			rs, ok := self.files[branchName(ref)][path]
			if !ok {
				break
			}
			return engine.Result{Stdout: sopsFile(path, []string{"secret"}, rs...)}, nil
		case strings.Contains(args, "worktree add"):
			for b := range self.files {
				if slices.Contains(s.Args, b) {
					self.current = b
				}
			}
		case strings.Contains(args, "commit -q -m"):
			self.local[self.current] = true
		case strings.Contains(args, "push --atomic origin"):
			for _, b := range s.Args[3:] {
				delete(self.local, b)
			}
		}
	}
	return engine.Result{}, nil
}

func branchName(ref string) string {
	if b, ok := strings.CutPrefix(ref, "refs/heads/"); ok {
		return b
	}
	return strings.TrimPrefix(ref, "refs/remotes/origin/")
}

func (self *recoveryWorld) run(t *testing.T, f *engine.Flow, flags map[string]string) (error, *engine.Fake, string) {
	t.Helper()
	x, fake, out := newFakeCtx(self.respond)
	all := map[string]string{"repo": t.TempDir(), "recovery": self.recovery()}
	for k, v := range flags {
		all[k] = v
	}
	err := engine.RunWith(x, f, all)
	return err, fake, out.String()
}

func stateFile(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(os.Getenv("XDG_STATE_HOME"), "fleet", name))
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

// movedNothing fails if the run changed a file or a branch.
func movedNothing(t *testing.T, fake *engine.Fake) {
	t.Helper()
	for _, c := range fake.Commands() {
		if strings.HasPrefix(c, "sops rotate") || strings.HasPrefix(c, "git commit") || strings.HasPrefix(c, "git push") || strings.Contains(c, "age -p") {
			t.Errorf("ran %s", c)
		}
	}
}

func TestRecoveryRotateAddsTheNewKeyEverywhereAndPutsTheNewIdentityInPlace(t *testing.T) {
	w := newRecoveryWorld(t)
	// A retired user's branch, which no host lists and no host reads.
	w.files["user/carol"] = map[string][]string{"users/carol/pi1.yaml": {"age1pq1pi1", "age1pq1carol", oldRecoveryRecipient}}
	// A cache that is read-only, as one copied from the Nix store is, is
	// replaced all the same.
	_ = os.Chmod(filepath.Join(os.Getenv("XDG_STATE_HOME"), "fleet", "recovery.pub"), 0o444)
	backup := filepath.Join(t.TempDir(), "stick", "recovery.age")
	err, fake, out := w.run(t, SecretsRecoveryRotate, map[string]string{"backup": backup})
	if err != nil {
		t.Fatalf("rotate: %v\n%s", err, out)
	}
	if rs := w.files["user/carol"]["users/carol/pi1.yaml"]; len(rs) != 3 || !strings.Contains(flat(out), "user/carol: no host lists carol, so no host reads this branch, and the move leaves it as it is") {
		t.Errorf("carol's branch was not left as it is: %v\n%s", rs, out)
	}
	delete(w.files, "user/carol")
	for b, files := range w.files {
		for f, rs := range files {
			if !slices.Contains(rs, newRecoveryRecipient) || !slices.Contains(rs, oldRecoveryRecipient) || len(rs) < 3 {
				t.Errorf("%s on %s names %v", f, b, rs)
			}
		}
	}
	cmds := fake.Commands()
	if !slices.ContainsFunc(cmds, func(c string) bool { return strings.HasSuffix(c, "push --atomic origin host/laptop3 host/pi1") }) {
		t.Errorf("no single push of both branches:\n%s", strings.Join(cmds, "\n"))
	}
	for _, c := range cmds {
		if strings.Contains(c, oldRecoveryIdentity) || strings.Contains(c, newRecoveryIdentity) {
			t.Errorf("a command shows an identity: %s", c)
		}
	}
	if got := opened(w.recovery()); !strings.Contains(got, newRecoveryIdentity) {
		t.Errorf("recovery.age holds %q, not the new identity", got)
	}
	if !strings.Contains(opened(backup), newRecoveryIdentity) {
		t.Errorf("the backup holds %q", opened(backup))
	}
	if !fileExists(filepath.Join(w.dir, "recovery-classic.age")) || fileExists(filepath.Join(w.dir, "recovery-new.age")) {
		t.Error("the old identity is not recovery-classic.age, or recovery-new.age is left")
	}
	if stateFile(t, "recovery.pub") != newRecoveryRecipient || stateFile(t, "recovery-previous.pub") != oldRecoveryRecipient {
		t.Errorf("recovery.pub %q, recovery-previous.pub %q", stateFile(t, "recovery.pub"), stateFile(t, "recovery-previous.pub"))
	}
	// Every file was checked with the new identity alone, and with nothing
	// else sops would read.
	checks := 0
	for _, s := range fake.Ran {
		if s.Name == "env" && slices.Contains(s.Args, "--decrypt") {
			checks++
			// The identity file, comments and all, as SopsKey passes it.
			set, _, _ := strings.Cut(secrets.SopsKey(newRecoveryIdentity).Entry, "=")
			if !slices.ContainsFunc(append(slices.Clone(s.Hidden), s.HiddenFiles...), func(h string) bool {
				return strings.HasPrefix(h, set+"=") && strings.Contains(h, newRecoveryIdentity)
			}) {
				t.Errorf("check %v got %v %v", s.Args, s.Hidden, s.HiddenFiles)
			}
			// Every other variable sops reads an identity from is unset.
			for _, v := range []string{"SOPS_AGE_KEY", "SOPS_AGE_KEY_FILE", "SOPS_AGE_KEY_CMD"} {
				if slices.Contains(s.Args, v) == (v == set) {
					t.Errorf("check %v, with the identity in %s", s.Args, set)
				}
			}
		}
	}
	if checks != 3 {
		t.Errorf("%d files checked, want 3", checks)
	}
}

func TestRecoveryRotateRefusesAClassicNewIdentity(t *testing.T) {
	w := newRecoveryWorld(t)
	w.keygen = "# public key: age1classicnewrecipient\nAGE-SECRET-KEY-1CLASSICNEW\n"
	err, fake, out := w.run(t, SecretsRecoveryRotate, nil)
	if err == nil || !strings.Contains(flat(out), "is a classic key") {
		t.Fatalf("err = %v\n%s", err, out)
	}
	movedNothing(t, fake)
	if fileExists(filepath.Join(w.dir, "recovery-new.age")) || stateFile(t, "recovery.pub") != oldRecoveryRecipient {
		t.Error("the classic identity was kept")
	}
}

func TestRecoveryRotateRefusesAnIdentityFilesAreNotEncryptedTo(t *testing.T) {
	w := newRecoveryWorld(t)
	_ = os.WriteFile(w.recovery(), []byte("AGE-SECRET-KEY-1SOMEONEELSE\n"), 0o600)
	err, fake, out := w.run(t, SecretsRecoveryRotate, nil)
	if err == nil || !strings.Contains(flat(out), "is not the recovery identity your files are encrypted to") {
		t.Fatalf("err = %v\n%s", err, out)
	}
	movedNothing(t, fake)
	if slices.ContainsFunc(fake.Commands(), func(c string) bool { return c == "age-keygen -pq" }) {
		t.Error("a new identity was made")
	}
}

func TestRecoveryRotateCarriesOnAndSkipsFilesThatNameTheNewKeyAlready(t *testing.T) {
	w := newRecoveryWorld(t)
	// An earlier run made the new identity and changed host/pi1, then stopped.
	newPath := filepath.Join(w.dir, "recovery-new.age")
	_ = os.WriteFile(newPath, []byte(newRecoveryIdentity+"\n"), 0o600)
	for f, rs := range w.files["host/pi1"] {
		w.files["host/pi1"][f] = append(rs, newRecoveryRecipient)
	}
	err, fake, out := w.run(t, SecretsRecoveryRotate, nil)
	if err != nil {
		t.Fatalf("rotate: %v\n%s", err, out)
	}
	for _, want := range []string{"this run carries on with it", "host/pi1: 2 files, 0 to change", "host/laptop3: 1 file, 1 to change"} {
		if !strings.Contains(flat(out), want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	var rotated []string
	for _, s := range fake.Ran {
		if s.Name == "sops" {
			rotated = append(rotated, s.Args[len(s.Args)-1])
		}
		if s.Name == "age-keygen" && slices.Contains(s.Args, "-pq") {
			t.Error("a second new identity was made")
		}
	}
	if !slices.Equal(rotated, []string{"hosts/laptop3.yaml"}) {
		t.Errorf("sops rotate ran on %v", rotated)
	}
	if !strings.Contains(opened(w.recovery()), newRecoveryIdentity) {
		t.Error("the new identity is not in place")
	}
}

func TestRecoveryRotateRefusesAMoveInProgressAndAPreviousIdentityFile(t *testing.T) {
	w := newRecoveryWorld(t)
	prev := filepath.Join(os.Getenv("XDG_STATE_HOME"), "fleet", "recovery-previous.pub")
	_ = os.WriteFile(prev, []byte("age1olderrecipient\n"), 0o644)
	err, fake, out := w.run(t, SecretsRecoveryRotate, nil)
	if err == nil || !strings.Contains(flat(out), "in progress already") || !strings.Contains(flat(out), "fleetmgr secrets recovery finish") {
		t.Fatalf("err = %v\n%s", err, out)
	}
	movedNothing(t, fake)

	_ = os.Remove(prev)
	_ = os.WriteFile(filepath.Join(w.dir, "recovery-classic.age"), []byte("an earlier move's"), 0o600)
	err, fake, out = w.run(t, SecretsRecoveryRotate, nil)
	if err == nil || !strings.Contains(flat(out), "recovery-classic.age is there from an earlier move") {
		t.Fatalf("err = %v\n%s", err, out)
	}
	movedNothing(t, fake)
}

func TestRecoveryFinishRefusesWithoutAMoveInProgress(t *testing.T) {
	w := newRecoveryWorld(t)
	err, fake, out := w.run(t, SecretsRecoveryFinish, nil)
	if err == nil || !strings.Contains(flat(out), "no move to a new recovery key is in progress") {
		t.Fatalf("err = %v\n%s", err, out)
	}
	movedNothing(t, fake)
}

func TestRecoveryFinishRemovesThePreviousKeyFromEveryFile(t *testing.T) {
	w := newRecoveryWorld(t)
	if err, _, out := w.run(t, SecretsRecoveryRotate, nil); err != nil {
		t.Fatalf("rotate: %v\n%s", err, out)
	}
	err, fake, out := w.run(t, SecretsRecoveryFinish, nil)
	if err != nil {
		t.Fatalf("finish: %v\n%s", err, out)
	}
	for b, files := range w.files {
		for f, rs := range files {
			if slices.Contains(rs, oldRecoveryRecipient) || !slices.Contains(rs, newRecoveryRecipient) {
				t.Errorf("%s on %s names %v", f, b, rs)
			}
		}
	}
	if stateFile(t, "recovery-previous.pub") != "" || stateFile(t, "recovery.pub") != newRecoveryRecipient {
		t.Error("the move is still recorded")
	}
	classic := filepath.Join(w.dir, "recovery-classic.age")
	if !fileExists(classic) || !strings.Contains(flat(out), "rm "+classic) {
		t.Errorf("the previous identity was deleted, or not named:\n%s", out)
	}
	if !slices.ContainsFunc(fake.Commands(), func(c string) bool { return strings.HasSuffix(c, "push --atomic origin host/laptop3 host/pi1") }) {
		t.Error("no single push of both branches")
	}

	// Finished, it is not in progress any more.
	err, _, out = w.run(t, SecretsRecoveryFinish, nil)
	if err == nil || !strings.Contains(flat(out), "no move to a new recovery key is in progress") {
		t.Errorf("a second finish: %v", err)
	}
}

func TestRecoveryFinishRefusesARotateThatDidNotPutTheIdentityInPlace(t *testing.T) {
	w := newRecoveryWorld(t)
	_ = os.WriteFile(filepath.Join(os.Getenv("XDG_STATE_HOME"), "fleet", "recovery-previous.pub"), []byte("age1olderrecipient\n"), 0o644)
	_ = os.WriteFile(filepath.Join(w.dir, "recovery-new.age"), []byte("age-encrypted"), 0o600)
	err, fake, out := w.run(t, SecretsRecoveryFinish, nil)
	if err == nil || !strings.Contains(flat(out), "run fleetmgr secrets recovery rotate again") {
		t.Fatalf("err = %v\n%s", err, out)
	}
	movedNothing(t, fake)
}
