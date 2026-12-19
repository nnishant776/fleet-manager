package fleetmgr

import (
	"bytes"
	"context"
	"os/exec"
	"strings"
	"testing"

	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/engine"
	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/trust"
	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/ui"
)

const testOrigin = "git@github.com:example-org/inventory.git"

// gitRepo is a real repository with origin set to testOrigin, and a state
// folder of its own.
type gitRepo struct {
	t   *testing.T
	dir string
	x   *engine.Ctx
	out *bytes.Buffer
}

func newGitRepo(t *testing.T) *gitRepo {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	g := &gitRepo{t: t, dir: t.TempDir(), out: &bytes.Buffer{}}
	g.x = &engine.Ctx{Context: context.Background(), UI: ui.NewWith(g.out, nil), Runner: engine.Exec{},
		Values: map[string]string{}, LookPath: exec.LookPath}
	g.git("init", "-q", "-b", "main")
	g.git("remote", "add", "origin", testOrigin)
	return g
}

func (self *gitRepo) git(args ...string) string {
	self.t.Helper()
	cmd := exec.Command("git", append([]string{"-C", self.dir, "-c", "user.name=t", "-c", "user.email=t@test",
		"-c", "commit.gpgsign=false", "-c", "protocol.file.allow=always"}, args...)...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		self.t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return strings.TrimSpace(string(out))
}

// commit adds a commit on the current branch and returns it.
func (self *gitRepo) commit(msg string) string {
	self.t.Helper()
	self.git("commit", "-q", "--allow-empty", "-m", msg)
	return self.git("rev-parse", "HEAD")
}

func (self *gitRepo) check(branch, tip string) error {
	return CheckTrusted(self.x, self.dir, testOrigin, branch, tip)
}

func record(t *testing.T, branch string) string {
	t.Helper()
	r, err := trust.ReadTrusted(testOrigin, branch)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestFirstUseIsAcceptedRecordedAndSaid(t *testing.T) {
	g := newGitRepo(t)
	c1 := g.commit("one")
	if err := g.check("main", "HEAD"); err != nil {
		t.Fatal(err)
	}
	if r := record(t, "main"); r != c1 {
		t.Errorf("record %q, want %q", r, c1)
	}
	if !strings.Contains(g.out.String(), "no trusted commit") {
		t.Errorf("first use not said:\n%s", g.out)
	}
}

func TestATipThatFollowsTheRecordAdvancesIt(t *testing.T) {
	g := newGitRepo(t)
	g.commit("one")
	if err := g.check("main", "HEAD"); err != nil {
		t.Fatal(err)
	}
	if err := g.check("main", "HEAD"); err != nil {
		t.Fatalf("the same commit: %v", err)
	}
	c3 := func() string { g.commit("two"); return g.commit("three") }()
	if err := g.check("main", "HEAD"); err != nil {
		t.Fatal(err)
	}
	if r := record(t, "main"); r != c3 {
		t.Errorf("record %q, want %q", r, c3)
	}
}

func TestARolledBackTipIsRefused(t *testing.T) {
	g := newGitRepo(t)
	c1 := g.commit("one")
	c2 := g.commit("two")
	if err := g.check("main", c2); err != nil {
		t.Fatal(err)
	}
	err := g.check("main", c1)
	if err == nil {
		t.Fatal("an older commit was accepted")
	}
	p, _ := trust.TrustedPath(testOrigin, "main")
	for _, want := range []string{"main at " + c1, "does not follow " + c2, "but comes before it", "old commit served again",
		"(git pull)", "rm " + p, "or give the repository a name with fleetmgr repo add and use fleetmgr repo sync"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the refusal lacks %q:\n%v", want, err)
		}
	}
	if r := record(t, "main"); r != c2 {
		t.Errorf("the record moved to %q", r)
	}
}

func TestARewrittenHistoryIsRefusedAndAcceptedAfterTheRecordIsRemoved(t *testing.T) {
	g := newGitRepo(t)
	g.commit("one")
	c2 := g.commit("two")
	if err := g.check("main", "HEAD"); err != nil {
		t.Fatal(err)
	}
	// The branch is rewritten: a commit that is not on the old line.
	g.git("reset", "-q", "--hard", "HEAD~1")
	rewritten := g.commit("two, differently")
	if err := g.check("main", rewritten); err == nil || !strings.Contains(err.Error(), "does not follow "+c2) {
		t.Fatalf("a rewrite was accepted: %v", err)
	}
	if err := trust.RemoveTrusted(testOrigin, "main"); err != nil {
		t.Fatal(err)
	}
	if err := g.check("main", rewritten); err != nil {
		t.Fatalf("after the record is removed: %v", err)
	}
	if r := record(t, "main"); r != rewritten {
		t.Errorf("record %q", r)
	}
}

func TestTheRecordOfOneBranchIsNotAnothers(t *testing.T) {
	g := newGitRepo(t)
	c1 := g.commit("one")
	g.commit("two")
	if err := g.check("host/a", "HEAD"); err != nil {
		t.Fatal(err)
	}
	if err := g.check("host/b", c1); err != nil {
		t.Fatalf("another branch has its own record: %v", err)
	}
}

func TestAPinnedCommitMayBeOnTheLineBehindOrAhead(t *testing.T) {
	g := newGitRepo(t)
	c1 := g.commit("one")
	c2 := g.commit("two")
	c3 := g.commit("three")
	// With no record yet, a pin is taken on its signature alone, and no record
	// is made: a pin is not the branch's tip.
	if err := CheckTrustedLine(g.x, g.dir, testOrigin, "main", c2); err != nil {
		t.Fatal(err)
	}
	if r := record(t, "main"); r != "" {
		t.Errorf("a pin made the record %q", r)
	}
	if err := CheckTrusted(g.x, g.dir, testOrigin, "main", c2); err != nil {
		t.Fatal(err)
	}
	// Behind the record: accepted, the record stays.
	if err := CheckTrustedLine(g.x, g.dir, testOrigin, "main", c1); err != nil {
		t.Fatalf("an ancestor of the record: %v", err)
	}
	if r := record(t, "main"); r != c2 {
		t.Errorf("record moved back to %q", r)
	}
	// Ahead: accepted, and the record stays too; only the branch's own tips
	// move it.
	if err := CheckTrustedLine(g.x, g.dir, testOrigin, "main", c3); err != nil {
		t.Fatalf("a descendant: %v", err)
	}
	if r := record(t, "main"); r != c2 {
		t.Errorf("a pin ahead moved the record to %q", r)
	}
	if err := CheckTrusted(g.x, g.dir, testOrigin, "main", c3); err != nil {
		t.Fatal(err)
	}
	// Off the line: a side branch from c1.
	g.git("checkout", "-q", "-b", "side", c1)
	side := g.commit("side")
	err := CheckTrustedLine(g.x, g.dir, testOrigin, "main", side)
	if err == nil || !strings.Contains(err.Error(), "does not follow "+c3) {
		t.Errorf("a commit off the line: %v", err)
	}
	// A followed branch (not pinned) refuses an older commit.
	if err := CheckTrusted(g.x, g.dir, testOrigin, "main", c1); err == nil {
		t.Error("CheckTrusted accepted an ancestor of the record")
	}
}

func TestAShallowCloneSaysItCannotTell(t *testing.T) {
	g := newGitRepo(t)
	c1 := g.commit("one")
	g.commit("two")
	g.commit("three")
	if err := g.check("main", c1); err != nil {
		t.Fatal(err)
	}
	clone := t.TempDir()
	if out, err := exec.Command("git", "clone", "-q", "--depth=1", "file://"+g.dir, clone).CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	err := CheckTrusted(g.x, clone, testOrigin, "main", "HEAD")
	if err == nil || !strings.Contains(err.Error(), "shallow clone") || !strings.Contains(err.Error(), "--unshallow") {
		t.Errorf("a shallow clone: %v", err)
	}
	if r := record(t, "main"); r != c1 {
		t.Errorf("the record moved to %q", r)
	}
	if out, err := exec.Command("git", "-C", clone, "fetch", "-q", "--unshallow").CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if err := CheckTrusted(g.x, clone, testOrigin, "main", "HEAD"); err != nil {
		t.Errorf("after the rest is fetched: %v", err)
	}
}

func TestAdvanceAndForgetFollowAPush(t *testing.T) {
	g := newGitRepo(t)
	g.git("checkout", "-q", "-b", "host/h")
	c1 := g.commit("one")
	if err := AdvanceTrusted(g.x, g.dir, "host/h"); err != nil {
		t.Fatal(err)
	}
	if r := record(t, "host/h"); r != c1 {
		t.Errorf("record %q, want %q", r, c1)
	}
	if err := ForgetTrusted(g.x, g.dir, "host/h"); err != nil || record(t, "host/h") != "" {
		t.Errorf("forget: %v", err)
	}
	g.x.Options.DryRun = true
	if err := AdvanceTrusted(g.x, g.dir, "host/h"); err != nil || record(t, "host/h") != "" {
		t.Errorf("a dry run wrote a record: %v", err)
	}
}

func TestTheRefusalOfARepositoryWithANameSaysToUseRepoSync(t *testing.T) {
	g := newGitRepo(t)
	c1 := g.commit("one")
	c2 := g.commit("two")
	if err := g.check("main", c2); err != nil {
		t.Fatal(err)
	}
	id, _ := trust.RepoID(testOrigin)
	if err := SetName("inventory", id); err != nil {
		t.Fatal(err)
	}
	err := g.check("main", c1)
	if err == nil {
		t.Fatal("an older commit was accepted")
	}
	for _, want := range []string{"does not follow " + c2 + ", the commit you trusted last",
		"review and accept it with fleetmgr repo sync inventory --accept-rewrite main"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the refusal lacks %q:\n%v", want, err)
		}
	}
	if strings.Contains(err.Error(), "rm ") {
		t.Errorf("a named repository is told to remove a file:\n%v", err)
	}
}
