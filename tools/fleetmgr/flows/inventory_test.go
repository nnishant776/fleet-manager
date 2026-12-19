package flows

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/engine"
)

// With real git: a commit no key you trust signed is not pushed, so it is
// never recorded as trusted; signed, it goes.
func TestTheInventoryPushTakesOnlyASignedCommit(t *testing.T) {
	w := newRepoWorld(t)
	_, work := w.origin("inv", true)
	bare := filepath.Join(w.root, "inv", "inv.git")
	signers := filepath.Join(w.root, "signers")
	if err := os.WriteFile(signers, []byte(w.pub), 0o644); err != nil {
		t.Fatal(err)
	}
	originMain := func() string {
		out, err := exec.Command("git", "-C", bare, "rev-parse", "main").Output()
		if err != nil {
			t.Fatal(err)
		}
		return strings.TrimSpace(string(out))
	}
	before := originMain()
	w.git(work, "-c", "commit.gpgsign=false", "commit", "-q", "--allow-empty", "-m", "unsigned")
	push := func() (string, error) {
		x := w.ctx(engine.Options{Yes: true})
		x.Values["flake"], x.Values["signers"] = work, signers
		return pushInventoryMain(x)
	}
	if commit, err := push(); err == nil || !strings.Contains(err.Error(), "is not signed by a key you trust") || commit != "" {
		t.Fatalf("pushed an unsigned commit, or did not say why: %q %v\n%s", commit, err, w.out)
	}
	if got := originMain(); got != before {
		t.Errorf("origin's main moved to %s", got)
	}
	w.git(work, "commit", "-q", "--amend", "--no-edit", "--allow-empty")
	head := w.git(work, "rev-parse", "HEAD")
	if commit, err := push(); err != nil || commit != head {
		t.Fatalf("a signed commit: %q %v\n%s", commit, err, w.out)
	}
	if got := originMain(); got != head {
		t.Errorf("origin's main is %s, not %s", got, head)
	}
}
