package secrets

import (
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"testing"

	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/engine"
)

const (
	classicRecovery = "age1vqk5ztslmuzddvyphz46t4v6cnfaedtx6hr36xjcva59fjguas4s7qkzrd"
	newRecovery     = "age1pq1newrecoveryrecipient"
)

func TestPreviousRecoveryRecipientIsEmptyWithoutAMove(t *testing.T) {
	state := t.TempDir()
	t.Setenv("XDG_STATE_HOME", state)
	if r, err := ReadPreviousRecoveryRecipient(); r != "" || err != nil {
		t.Fatalf("with no file: %q, %v", r, err)
	}
	_ = os.MkdirAll(filepath.Join(state, "fleet"), 0o755)
	p := filepath.Join(state, "fleet", "recovery-previous.pub")
	_ = os.WriteFile(p, []byte(classicRecovery+"\n"), 0o644)
	if r, err := ReadPreviousRecoveryRecipient(); r != classicRecovery || err != nil {
		t.Fatalf("with the old recipient: %q, %v", r, err)
	}
	_ = os.WriteFile(p, []byte("not a recipient\n"), 0o644)
	if _, err := ReadPreviousRecoveryRecipient(); err == nil {
		t.Fatal("a file that holds no recipient was taken")
	}
}

func TestRecoveryRecipientsAreBothKeysWhileAMoveIsInProgress(t *testing.T) {
	x := &engine.Ctx{Values: map[string]string{"recovery_pub": newRecovery}}
	if got := RecoveryList(x); got != newRecovery {
		t.Errorf("without a move: %q", got)
	}
	x.Values["recovery_prev"] = classicRecovery
	if got := RecoveryList(x); got != newRecovery+","+classicRecovery {
		t.Errorf("during a move: %q", got)
	}
	for r, want := range map[string]bool{newRecovery: true, classicRecovery: true, "age1pq1hostrecipient": false, "": false} {
		if IsRecoveryRecipient(x, r) != want {
			t.Errorf("IsRecoveryRecipient(%q) = %v", r, !want)
		}
	}
}

func TestIdentityPathsSitBesideTheIdentity(t *testing.T) {
	r := "/home/admin/.fleet/recovery.age"
	for got, want := range map[string]string{
		NewIdentityPath(r):                       "/home/admin/.fleet/recovery-new.age",
		PreviousIdentityPath(r, classicRecovery): "/home/admin/.fleet/recovery-classic.age",
		PreviousIdentityPath(r, newRecovery):     "/home/admin/.fleet/recovery-previous.age",
	} {
		if got != want {
			t.Errorf("got %s, want %s", got, want)
		}
	}
}

func TestSameIdentityComparesTheKeysAlone(t *testing.T) {
	a := "# created: 2026-12-13T10:00:00Z\n# public key: age1pq1aaa\nAGE-SECRET-KEY-PQ-1AAAA\n"
	if !SameIdentity(a, "AGE-SECRET-KEY-PQ-1AAAA\n") {
		t.Error("the same key with other comments differs")
	}
	if SameIdentity(a, "AGE-SECRET-KEY-PQ-1BBBB\n") {
		t.Error("another key is the same")
	}
	if SameIdentity("", "") || SameIdentity("# nothing\n", "# nothing\n") {
		t.Error("files without a key are the same identity")
	}
}

func TestUseIdentityForSopsReplacesTheOneUnlockedBefore(t *testing.T) {
	for _, before := range []engine.HiddenEnv{
		{Entry: "SOPS_AGE_KEY=AGE-SECRET-KEY-OLD", To: []string{"sops"}},
		SopsKey("AGE-SECRET-KEY-OLD"),
	} {
		x := &engine.Ctx{Hidden: []engine.HiddenEnv{before, {Entry: "OTHER=1", To: []string{"ssh"}}}}
		UseIdentityForSops(x, "AGE-SECRET-KEY-PQ-NEW\n")
		if len(x.Hidden) != 2 || x.Hidden[0].Entry != "OTHER=1" || !sameHidden(x.Hidden[1], SopsKey("AGE-SECRET-KEY-PQ-NEW")) {
			t.Errorf("hidden: %+v", x.Hidden)
		}
	}
}

func sameHidden(a, b engine.HiddenEnv) bool {
	return a.Entry == b.Entry && a.File == b.File && slices.Equal(a.To, b.To)
}

// On Linux, sops gets the identity in a file in memory, never in its
// environment; elsewhere in SOPS_AGE_KEY.
func TestSopsKeyIsAFileOnLinux(t *testing.T) {
	k := SopsKey("AGE-SECRET-KEY-PQ-1X\n")
	want := engine.HiddenEnv{Entry: "SOPS_AGE_KEY=AGE-SECRET-KEY-PQ-1X", To: []string{"sops"}}
	if runtime.GOOS == "linux" {
		want = engine.HiddenEnv{Entry: "SOPS_AGE_KEY_FILE=AGE-SECRET-KEY-PQ-1X", To: []string{"sops"}, File: true}
	}
	if !sameHidden(k, want) {
		t.Errorf("SopsKey: %+v, want %+v", k, want)
	}
}
