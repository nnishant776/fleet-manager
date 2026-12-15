package delivery

import (
	"crypto/sha256"
	"encoding/hex"
	"testing"
)

// The content id is the SHA-256 of the sorted ref lines, then the recipient:
// written out here by hand.
func TestContentIDIsTheSortedRefLinesAndTheRecipient(t *testing.T) {
	refs := BundleRefs("desk1", cfg, sec, "5555555555555555555555555555555555555555",
		[]Floor{{"bob", ub}, {"alice", ua}})
	text := "refs/config/host " + cfg + "\n" +
		"refs/secrets/host " + sec + "\n" +
		"refs/tags/delivery/desk1 5555555555555555555555555555555555555555\n" +
		"refs/users/alice " + ua + "\n" +
		"refs/users/bob " + ub + "\n" +
		"recipient age1example\n"
	sum := sha256.Sum256([]byte(text))
	if got := ContentID(refs, "age1example"); got != hex.EncodeToString(sum[:]) {
		t.Errorf("content id %s, want %s", got, hex.EncodeToString(sum[:]))
	}
	if ContentID(refs, "age1other") == ContentID(refs, "age1example") {
		t.Error("a new recipient keeps the content id")
	}
}
