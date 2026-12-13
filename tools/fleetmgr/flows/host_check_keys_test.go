package flows

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestHostCheckNotesTheFilesThatNameAClassicKey(t *testing.T) {
	cacheRecovery(t) // age1recoveryrecipient, which the notes call yours
	answers := healthyPi()
	answers["recipient: age1"] = "own age1ownclassic\n" +
		"hosts/pi1.yaml age1ownclassic\n" +
		"users/admin/pi1.yaml age1ownclassic\n" +
		"users/admin/pi1.yaml age1recoveryrecipient\n" +
		"hosts/pi1.yaml age1recoveryrecipient\n" +
		"users/bob/pi1.yaml age1bobclassic\n"
	err, _, out := runHostCheck(t, answers)
	if err != nil {
		t.Fatalf("a classic key failed the check: %v\n%s", err, out)
	}
	flat := strings.Join(strings.Fields(out), " ")
	for _, want := range []string{
		"the host's own key, which is classic (age1ownclassic), is named by 2 files: hosts/pi1.yaml, users/admin/pi1.yaml: fleetmgr host rekey pi1 moves the host to a post-quantum one",
		"your recovery key, which is classic (age1recoveryrecipient), is named by 2 files: hosts/pi1.yaml, users/admin/pi1.yaml",
		"a classic key, age1bobclassic, is named by 1 file: users/bob/pi1.yaml",
	} {
		if !strings.Contains(flat, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}

	// A host without secrets has no keys to look at.
	answers["recipient: age1"] = ""
	_, _, out = runHostCheck(t, answers)
	if !strings.Contains(out, "✓ no secrets on this host") {
		t.Errorf("output:\n%s", out)
	}
}

func TestHostCheckNamesThePreviousRecoveryKeyDuringAMove(t *testing.T) {
	cacheRecovery(t)
	state := os.Getenv("XDG_STATE_HOME")
	_ = os.WriteFile(filepath.Join(state, "fleet", "recovery.pub"), []byte("age1pq1newrecovery\n"), 0o644)
	_ = os.WriteFile(filepath.Join(state, "fleet", "recovery-previous.pub"), []byte("age1recoveryrecipient\n"), 0o644)
	answers := healthyPi()
	answers["recipient: age1"] = "own age1pq1own\n" +
		"hosts/pi1.yaml age1pq1own\n" +
		"hosts/pi1.yaml age1recoveryrecipient\n" +
		"hosts/pi1.yaml age1pq1newrecovery\n"
	err, _, out := runHostCheck(t, answers)
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	want := "your previous recovery key, which is classic (age1recoveryrecipient), is named by 1 file: hosts/pi1.yaml: " +
		"a move to a new recovery key is in progress, and fleetmgr secrets recovery finish removes it from every file"
	if !strings.Contains(flat(out), want) {
		t.Errorf("output lacks %q:\n%s", want, out)
	}
}
