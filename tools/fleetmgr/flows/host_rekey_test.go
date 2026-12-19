package flows

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/engine"
)

const (
	rekeyOld      = "age1oldhostkey"
	rekeyRecovery = "age1recoveryrecipient"
	rekeyDeploy   = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIAaJ2zd1Tv4i10L7o8kJBLT2upzNnBOJc13FgTh09Azx fleet-secrets@pi1"
	rekeyConfig   = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIBbJ2zd1Tv4i10L7o8kJBLT2upzNnBOJc13FgTh09Azx fleet-config@pi1"
)

var rekeyNew = "age1pq1" + strings.Repeat("n", 120)

// rekeyWorld is pi1 and the secrets repository as the fakes answer for them.
// The host goes through the phases of a move: classic (one classic key),
// pending (the new key before the old one), synced (its snapshot holds the
// re-encrypted files) and done (the new key alone). Its sync keeps the
// snapshot it replaced, a, until it runs again after it started with b.
type rekeyWorld struct {
	phase         string
	branchNew     bool   // the files on host/pi1 are encrypted to the new key
	pushed        bool   // origin has host/pi1 as the clone has it
	badHash       bool   // the host prints another hash than its file's
	notSynced     bool   // the sync does not take the re-encrypted files
	deployChanged bool   // the record on the branch names other deploy keys
	brokenFile    bool   // a file of the host does not open even now
	keptOld       bool   // the host keeps snapshot a, which only the old key opens
	holdsOld      bool   // its sync keeps snapshot a however often it runs
	unapplied     bool   // its sync does not record that it started with snapshot b
	hostBundle    string // the bundle_recipient the host's enrollment file names, if any
	branchBundle  string // the one the record on the branch names, if any
}

// applied is what the host's sync records it last started with.
func (self *rekeyWorld) applied() string {
	if (self.phase == "synced" || self.phase == "done") && !self.unapplied {
		return "snapshots/b\n"
	}
	return "snapshots/a\n"
}

// bundleLine is the line of an enrollment file that names the bundle key.
func bundleLine(b string) string {
	if b == "" {
		return ""
	}
	return "\nbundle_recipient: " + b
}

func (self *rekeyWorld) enroll() string {
	return "version: 1\nhost: pi1\ncreated: 2026-12-12T00:00:00Z\nage_recipient: " + rekeyNew +
		bundleLine(self.hostBundle) +
		"\nsecrets_deploy_pubkey: " + rekeyDeploy + "\nconfig_deploy_pubkey: " + rekeyConfig + "\n"
}

func (self *rekeyWorld) status() string {
	files := func(all, first string) string {
		if self.brokenFile {
			all, first = "fail", "fail"
		}
		return "file hosts/pi1.yaml all=" + all + " first=" + first + "\nfile users/support/pi1.yaml all=ok first=" + first + "\n"
	}
	switch self.phase {
	case "pending":
		return "move pending\nkey post-quantum\nrecipient " + rekeyNew + "\nold " + rekeyOld + "\nsnapshot a\n" + files("ok", "fail")
	case "synced":
		kept := ""
		if self.keptOld {
			kept = "kept a first=fail\n"
		}
		return "move pending\nkey post-quantum\nrecipient " + rekeyNew + "\nold " + rekeyOld + "\nsnapshot b\n" + files("ok", "ok") + kept
	case "done":
		return "move none\nkey post-quantum\nrecipient " + rekeyNew + "\nsnapshot b\n" + files("ok", "ok")
	}
	return "move none\nkey classic\nrecipient " + rekeyOld + "\nsnapshot a\n" + files("ok", "ok")
}

func (self *rekeyWorld) recipients() []string {
	if self.branchNew {
		return []string{rekeyNew, rekeyRecovery}
	}
	return []string{rekeyOld, rekeyRecovery}
}

func (self *rekeyWorld) respond(s engine.Spec) (engine.Result, error) {
	args := strings.Join(s.Args, " ")
	switch s.Name {
	case "ssh":
		script := s.Args[len(s.Args)-1]
		switch {
		case strings.Contains(script, "rekey --state") && strings.HasSuffix(script, " --status"):
			return engine.Result{Stdout: self.status()}, nil
		case strings.Contains(script, "rekey --state") && strings.HasSuffix(script, " --finish"):
			if self.phase != "synced" || self.keptOld {
				return engine.Result{Code: 17, Stderr: "fleetmgr-secrets-sync: these files do not open with the new key alone"}, errors.New("exit status 17")
			}
			self.phase = "done"
			return engine.Result{}, nil
		case strings.Contains(script, "fleetmgr-secrets-sync rekey --state"):
			if self.phase == "classic" || self.phase == "" {
				self.phase = "pending"
			}
			sum := sha256.Sum256([]byte(self.enroll()))
			if self.badHash {
				sum = sha256.Sum256([]byte("something else"))
			}
			return engine.Result{Stdout: hex.EncodeToString(sum[:]) + "\n"}, nil
		case strings.Contains(script, "cat /var/lib/fleet/pi1.enroll"):
			return engine.Result{Stdout: self.enroll()}, nil
		case strings.Contains(script, "cat /var/lib/fleet-sync/secrets-applied"):
			return engine.Result{Stdout: self.applied()}, nil
		case strings.Contains(script, "systemctl start config-auto-update"):
			switch {
			case self.phase == "pending" && self.branchNew && self.pushed && !self.notSynced:
				self.phase, self.keptOld = "synced", true
			case self.phase == "synced" && !self.holdsOld && !self.unapplied:
				self.keptOld = false
			}
			return engine.Result{}, nil
		case strings.Contains(script, "sudo -n id -u"):
			return engine.Result{Stdout: "0\n"}, nil
		}
		return healthyPi().respond(s)
	case "git":
		switch {
		case s.Args[0] == "show" && strings.HasSuffix(args, ":enroll"):
			deploy := rekeyDeploy
			if self.deployChanged {
				deploy = strings.Replace(rekeyDeploy, "AAAAIAaJ", "AAAAIAzz", 1)
			}
			return engine.Result{Stdout: "version: 1\nhost: pi1\nage_recipient: " + rekeyOld + bundleLine(self.branchBundle) + "\nsecrets_deploy_pubkey: " + deploy + "\nconfig_deploy_pubkey: " + rekeyConfig + "\n"}, nil
		case s.Args[0] == "show" && strings.HasSuffix(args, ".yaml"):
			return engine.Result{Stdout: sopsFile("pi1", []string{"wifi"}, self.recipients()...)}, nil
		case strings.HasPrefix(args, "ls-tree -r --name-only"):
			return engine.Result{Stdout: "enroll\nhosts/pi1.yaml\nusers/support/pi1.yaml\n"}, nil
		case strings.HasPrefix(args, "worktree add"):
			dir := s.Args[3]
			for _, f := range []string{"hosts/pi1.yaml", "users/support/pi1.yaml"} {
				_ = os.MkdirAll(filepath.Dir(filepath.Join(dir, f)), 0o755)
				_ = os.WriteFile(filepath.Join(dir, f), []byte(sopsFile("pi1", []string{"wifi"}, self.recipients()...)), 0o644)
			}
		case s.Args[0] == "commit" && strings.Contains(args, "host-rekey: pi1"):
			self.branchNew = true
		case strings.Contains(args, "rev-list --count refs/remotes/origin/host/pi1..refs/heads/host/pi1"):
			if self.branchNew && !self.pushed {
				return engine.Result{Stdout: "1\n"}, nil
			}
			return engine.Result{Stdout: "0\n"}, nil
		case strings.Contains(args, "rev-parse --verify -q refs/heads/user/"), strings.Contains(args, "rev-parse --verify -q refs/remotes/origin/user/"):
			return engine.Result{Code: 1}, errors.New("exit status 1")
		case strings.HasPrefix(args, "push origin host/pi1"):
			self.pushed = true
		}
	case "sops":
		if s.Args[0] == "rotate" && s.Dir != "" {
			rotateFile(s, false)
		}
	}
	return engine.Result{}, nil
}

func runHostRekey(t *testing.T, w *rekeyWorld) (error, *engine.Fake, string) {
	t.Helper()
	cacheRecovery(t)
	forgetTrusted(t)
	x, fake, out := newFakeCtx(w.respond)
	err := engine.RunWith(x, HostRekey, map[string]string{
		"host": "pi1", "flake": "/no/such/flake", "repo": t.TempDir(), "recovery": "", "inventory": "",
	})
	return err, fake, out.String()
}

// Commands the move runs on the host, as the fake records them.
const (
	rekeyStart  = "fleetmgr-secrets-sync rekey --state /var/lib/fleet --host pi1'"
	rekeyFinish = "fleetmgr-secrets-sync rekey --state /var/lib/fleet --host pi1 --finish'"
)

func ranAny(fake *engine.Fake, fragment string) bool {
	return strings.Contains(strings.Join(fake.Commands(), "\n"), fragment)
}

func TestHostRekeyMovesAClassicHostAndDropsTheOldKeyLast(t *testing.T) {
	w := &rekeyWorld{phase: "classic"}
	err, fake, out := runHostRekey(t, w)
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	inOrder(t, fake,
		"rekey --state /var/lib/fleet --host pi1 --status'",
		rekeyStart,
		"sudo -n cat /var/lib/fleet/pi1.enroll",
		"sops rotate -i --rm-age "+rekeyOld+" --add-age "+rekeyNew+" hosts/pi1.yaml",
		"sops rotate -i --rm-age "+rekeyOld+" --add-age "+rekeyNew+" users/support/pi1.yaml",
		"git commit -q -m 'host-rekey: pi1'",
		"git push origin host/pi1",
		"sudo -n systemctl start config-auto-update",
		"ControlPath=none support@pi1 'sudo -n id -u'",
		"cat /var/lib/fleet-sync/secrets-applied",
		"sudo -n systemctl start config-auto-update",
		rekeyFinish,
		"ControlPath=none support@pi1 'sudo -n id -u'",
	)
	if w.phase != "done" {
		t.Errorf("the host ends in phase %s", w.phase)
	}
	for _, want := range []string{"none names its old key", "every file of pi1 opens with the new key alone", "keeps no snapshot that needs the old key"} {
		if !strings.Contains(out, want) {
			t.Errorf("the output lacks %q:\n%s", want, out)
		}
	}
	// Commands are shown as they run; what is said shows the recipient's start.
	for _, line := range strings.Split(out, "\n") {
		if strings.Contains(line, rekeyNew) && !strings.HasPrefix(strings.TrimSpace(line), "$") {
			t.Errorf("a message shows the whole post-quantum recipient: %s", line)
		}
	}
	if strings.Contains(out, "deploy key of") || strings.Contains(out, "Register") {
		t.Errorf("a move has no deploy key to register:\n%s", out)
	}
}

func TestHostRekeyCarriesOnFromWhereItStopped(t *testing.T) {
	// A run that stopped after the push: the host holds both keys, and the
	// branch is re-encrypted and pushed.
	w := &rekeyWorld{phase: "pending", branchNew: true, pushed: true}
	err, fake, out := runHostRekey(t, w)
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	for _, not := range []string{"sops rotate", "git commit", "git push"} {
		if ranAny(fake, not) {
			t.Errorf("ran %q again:\n%s", not, strings.Join(fake.Commands(), "\n"))
		}
	}
	inOrder(t, fake, rekeyStart, "systemctl start config-auto-update", rekeyFinish)
	if w.phase != "done" {
		t.Errorf("the host ends in phase %s", w.phase)
	}
}

func TestHostRekeyKeepsTheOldKeyUntilEveryFileOpensWithTheNewOne(t *testing.T) {
	w := &rekeyWorld{phase: "classic", notSynced: true}
	err, fake, out := runHostRekey(t, w)
	if err == nil {
		t.Fatalf("the move went on with files the new key does not open:\n%s", out)
	}
	if ranAny(fake, rekeyFinish) {
		t.Error("the old key was dropped")
	}
	for _, want := range []string{"do not open with the new key alone yet, so the old key stays", "carries on from here"} {
		if !strings.Contains(out, want) {
			t.Errorf("the output lacks %q:\n%s", want, out)
		}
	}
	// Run again once the host has synced: it carries on.
	w.notSynced = false
	err, fake, out = runHostRekey(t, w)
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if ranAny(fake, "git commit") {
		t.Error("the second run committed again")
	}
	if w.phase != "done" {
		t.Errorf("the host ends in phase %s", w.phase)
	}
}

func TestHostRekeyKeepsTheOldKeyWhileTheSyncKeepsASnapshotThatNeedsIt(t *testing.T) {
	// The files are re-encrypted and synced, but the host's sync keeps the
	// snapshot before them, which only the old key opens.
	w := &rekeyWorld{phase: "classic", holdsOld: true}
	err, fake, out := runHostRekey(t, w)
	if err == nil {
		t.Fatalf("the old key went while a snapshot needs it:\n%s", out)
	}
	if ranAny(fake, rekeyFinish) {
		t.Error("the old key was dropped")
	}
	for _, want := range []string{"keeps a as a way back, and only the old key opens it, so the old key stays", "carries on from here"} {
		if !strings.Contains(out, want) {
			t.Errorf("the output lacks %q:\n%s", want, out)
		}
	}
	// Once the sync drops it, the same command finishes the move.
	w.holdsOld = false
	err, fake, out = runHostRekey(t, w)
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	inOrder(t, fake, "systemctl start config-auto-update", rekeyFinish)
	if w.phase != "done" {
		t.Errorf("the host ends in phase %s", w.phase)
	}
}

func TestHostRekeyWaitsUntilTheHostStartedWithTheNewFiles(t *testing.T) {
	w := &rekeyWorld{phase: "classic", unapplied: true}
	err, fake, out := runHostRekey(t, w)
	if err == nil || !strings.Contains(out, "has not recorded that it started with the snapshot in use, b (it records a)") {
		t.Fatalf("it did not wait for the host to start with the new files (%v):\n%s", err, out)
	}
	if ranAny(fake, rekeyFinish) {
		t.Error("the old key was dropped")
	}
}

func TestHostRekeyDoesNotSyncAgainWhenNoSnapshotNeedsTheOldKey(t *testing.T) {
	// A run that stopped after the host synced twice: nothing is left to drop.
	w := &rekeyWorld{phase: "synced", branchNew: true, pushed: true}
	err, fake, out := runHostRekey(t, w)
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if n := strings.Count(strings.Join(fake.Commands(), "\n"), "systemctl start config-auto-update"); n != 1 {
		t.Errorf("the sync ran %d times, not once:\n%s", n, strings.Join(fake.Commands(), "\n"))
	}
	if w.phase != "done" {
		t.Errorf("the host ends in phase %s", w.phase)
	}
}

func TestHostRekeyChecksTheEnrollmentFileAgainstTheHashTheHostPrinted(t *testing.T) {
	w := &rekeyWorld{phase: "classic", badHash: true}
	err, fake, out := runHostRekey(t, w)
	if err == nil || !strings.Contains(out, "not ") || !strings.Contains(out, "as the host printed") {
		t.Fatalf("a file whose hash differs was taken (%v):\n%s", err, out)
	}
	if ranAny(fake, "sops rotate") || ranAny(fake, rekeyFinish) {
		t.Error("it went on after the hashes differed")
	}
}

func TestHostRekeyRefusesOtherDeployKeys(t *testing.T) {
	w := &rekeyWorld{phase: "classic", deployChanged: true}
	err, fake, out := runHostRekey(t, w)
	if err == nil || !strings.Contains(out, "other deploy keys") {
		t.Fatalf("other deploy keys were taken (%v):\n%s", err, out)
	}
	if ranAny(fake, "git commit") {
		t.Error("it committed")
	}
}

func TestHostRekeyDoesNotStartOnAHostWithAFileThatDoesNotOpen(t *testing.T) {
	w := &rekeyWorld{phase: "classic", brokenFile: true}
	err, fake, out := runHostRekey(t, w)
	if err == nil || !strings.Contains(out, "hosts/pi1.yaml do not open") {
		t.Fatalf("the move started (%v):\n%s", err, out)
	}
	if ranAny(fake, rekeyStart) {
		t.Error("a new key was made")
	}
}

func TestHostRekeyOfAHostWhoseKeyIsPostQuantumAlreadyOnlyChecks(t *testing.T) {
	w := &rekeyWorld{phase: "done", branchNew: true, pushed: true}
	err, fake, out := runHostRekey(t, w)
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	for _, not := range []string{rekeyStart, rekeyFinish, "git commit", "systemctl start config-auto-update"} {
		if ranAny(fake, not) {
			t.Errorf("ran %q", not)
		}
	}
	if !strings.Contains(out, "nothing to move") {
		t.Errorf("it does not say there is nothing to move:\n%s", out)
	}
}

func TestHostRekeyRefusesAHostWhoseKeyIsNotTheOneItsFilesNeed(t *testing.T) {
	// The host was reinstalled: its key is not the one on its branch.
	w := &rekeyWorld{phase: "done"}
	err, fake, out := runHostRekey(t, w)
	if err == nil || !strings.Contains(out, "secrets host-rekey") {
		t.Fatalf("it went on (%v):\n%s", err, out)
	}
	if ranAny(fake, rekeyStart) {
		t.Error("a new key was made")
	}
}

func TestParseRekeyStatus(t *testing.T) {
	st, err := parseRekeyStatus("move pending\nkey post-quantum\nrecipient age1pq1abc\nold age1old\nsnapshot a\nfile hosts/pi1.yaml all=ok first=fail\nkept z first=fail\n")
	if err != nil {
		t.Fatal(err)
	}
	if st.Move != "pending" || st.Old != "age1old" || len(st.Files) != 1 || !st.Files[0].All || st.Files[0].First {
		t.Errorf("parsed %+v", st)
	}
	if len(st.Kept) != 1 || st.Kept[0].Name != "z" || st.Kept[0].First {
		t.Errorf("parsed the kept snapshots as %+v", st.Kept)
	}
	if _, err := parseRekeyStatus("move sideways\nrecipient age1x\n"); err == nil {
		t.Error("an unknown move was taken")
	}
}

var rekeyBundle = "age1pq1" + strings.Repeat("b", 120)

// A rekey moves age.key only: the host's bundle key goes on as the record names it.
func TestHostRekeyKeepsTheBundleKeyOfTheRecord(t *testing.T) {
	w := &rekeyWorld{phase: "classic", hostBundle: rekeyBundle, branchBundle: rekeyBundle}
	if err, _, out := runHostRekey(t, w); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
}

// A record that had no bundle key may gain one at a rekey.
func TestHostRekeyAcceptsABundleKeyTheRecordLacked(t *testing.T) {
	w := &rekeyWorld{phase: "classic", hostBundle: rekeyBundle}
	if err, _, out := runHostRekey(t, w); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
}

// A bundle key that changed during a rekey was replaced some other way.
func TestHostRekeyRefusesAChangedBundleKey(t *testing.T) {
	for name, host := range map[string]string{"another": "age1pq1" + strings.Repeat("c", 120), "none": ""} {
		w := &rekeyWorld{phase: "classic", hostBundle: host, branchBundle: rekeyBundle}
		err, fake, out := runHostRekey(t, w)
		if err == nil || !strings.Contains(out, "another bundle key") {
			t.Fatalf("%s: a changed bundle key was taken (%v):\n%s", name, err, out)
		}
		if ranAny(fake, "git commit") {
			t.Errorf("%s: it committed", name)
		}
	}
}

// A classic bundle key is refused in a rekey's file.
func TestHostRekeyRefusesAClassicBundleKey(t *testing.T) {
	w := &rekeyWorld{phase: "classic", hostBundle: classicAge}
	err, _, out := runHostRekey(t, w)
	if err == nil || !strings.Contains(out, "classic bundle key") {
		t.Fatalf("got %v\n%s", err, out)
	}
}
