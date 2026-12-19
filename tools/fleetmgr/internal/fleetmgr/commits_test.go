package fleetmgr

import (
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/gitrepo"
)

// otherKeyCommit adds a commit to work's main signed by a second key, which
// the signers file does not list, and returns it and the key's fingerprint.
func (self *forge) otherKeyCommit(msg string) (commit, fingerprint string) {
	self.t.Helper()
	key := filepath.Join(self.root, "other")
	if out, err := exec.Command("ssh-keygen", "-q", "-t", "ed25519", "-N", "", "-C", "o@test", "-f", key).CombinedOutput(); err != nil {
		self.t.Fatalf("ssh-keygen: %v\n%s", err, out)
	}
	self.run("", "-C", self.work, "-c", "user.name=t", "-c", "user.email=t@test", "-c", "gpg.format=ssh",
		"-c", "user.signingKey="+key+".pub", "-c", "commit.gpgsign=true", "commit", "-q", "--allow-empty", "-m", msg)
	out := self.run("", "-C", self.work, "-c", "gpg.ssh.allowedSignersFile="+filepath.Join(self.root, "allowed_signers"), "log", "-1", "--format=%GK")
	return self.run("", "-C", self.work, "rev-parse", "HEAD"), out
}

func TestUnverifiedCommitsASignedRangeHasNone(t *testing.T) {
	f := newForge(t)
	base := f.git(f.work, "rev-parse", "HEAD")
	f.commit("two")
	f.commit("three")
	tip := f.git(f.work, "rev-parse", "HEAD")
	signers := filepath.Join(f.root, "allowed_signers")
	bad, total, err := RangeSignatures(f.x, f.work, signers, base, tip)
	if err != nil || len(bad) != 0 || total != 2 {
		t.Errorf("bad %v, total %d, err %v", bad, total, err)
	}
	if _, n, err := RangeSignatures(f.x, f.work, "", base, tip); err != nil || n != 2 {
		t.Errorf("count without signers = %d, %v", n, err)
	}
}

func TestUnverifiedCommitsListsAnUnsignedOneUnderASignedTip(t *testing.T) {
	f := newForge(t)
	base := f.git(f.work, "rev-parse", "HEAD")
	f.commit("two")
	mid := f.unsigned("sneaked in")
	f.commit("four")
	tip := f.git(f.work, "rev-parse", "HEAD")
	// The repository's own setting, as the clones have it.
	f.git(f.work, "config", "gpg.ssh.allowedSignersFile", filepath.Join(f.root, "allowed_signers"))
	bad, err := UnverifiedCommits(f.x, f.work, "", base, tip)
	if err != nil {
		t.Fatal(err)
	}
	if len(bad) != 1 || bad[0] != gitrepo.Short(mid)+" ✗ unsigned sneaked in" {
		t.Errorf("bad = %q", bad)
	}
}

func TestUnverifiedCommitsListsACommitByAnUnknownKeyWithItsFingerprint(t *testing.T) {
	f := newForge(t)
	base := f.git(f.work, "rev-parse", "HEAD")
	c, fp := f.otherKeyCommit("by someone else")
	f.commit("on top")
	tip := f.git(f.work, "rev-parse", "HEAD")
	if !strings.HasPrefix(fp, "SHA256:") {
		t.Fatalf("no fingerprint for the other key: %q", fp)
	}
	bad, err := UnverifiedCommits(f.x, f.work, filepath.Join(f.root, "allowed_signers"), base, tip)
	if err != nil {
		t.Fatal(err)
	}
	if len(bad) != 1 || bad[0] != gitrepo.Short(c)+" ✗ "+fp+" by someone else" {
		t.Errorf("bad = %q, want the fingerprint %s", bad, fp)
	}
}

// A signed tip over an unsigned commit is refused, and nothing is recorded or
// moved; the message names the command to review it with.
func TestSyncCloneRefusesAnUnsignedCommitUnderASignedTip(t *testing.T) {
	f := newForge(t)
	if err := f.sync(); err != nil {
		t.Fatalf("%v\n%s", err, f.out)
	}
	one := f.record("main")
	bad := f.unsigned("sneaked in")
	f.commit("two")
	f.git(f.work, "push", "-q", "origin", "main")
	err := f.sync()
	if err == nil {
		t.Fatalf("went ahead\n%s", f.out)
	}
	for _, want := range []string{"1 of the commits on main since " + gitrepo.Short(one), gitrepo.Short(bad) + " ✗ unsigned sneaked in", "Review them with fleetmgr repo sync "} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the error lacks %q: %v", want, err)
		}
	}
	if f.record("main") != one || f.head() != one || !f.detached() {
		t.Errorf("record %q, head %q, want both %q", f.record("main"), f.head(), one)
	}
}
