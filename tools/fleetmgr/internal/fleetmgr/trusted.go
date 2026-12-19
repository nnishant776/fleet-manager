package fleetmgr

// Phase 2 of fleetmgr trust: the trusted commit of each branch of each
// repository, kept beside the copy of its signers. A signed commit is not
// enough: an old one, served again, is signed too, and a tool that builds on
// it (publish cuts every host's branch from main as a new commit that you
// sign) would launder the rollback. Hosts refuse this with their accepted
// records; this gives the maintainer's machine the same.
//
// The record of a branch is one line, a full commit hash, in
// <state>/repos/<host>/<owner>/<repo>/trusted/<branch>; a branch with a / is
// a nested path (trusted/host/laptop1). A tip is accepted when there is no
// record yet (it becomes the record) or the record is that commit or an
// ancestor of it (the record moves to it).

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/appdirs"
	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/engine"
	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/fsx"
	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/gitrepo"
)

// TrustedPath is where the trusted commit of a branch of the repository at
// address is recorded.
func TrustedPath(address, branch string) (string, error) {
	id, err := RepoID(address)
	if err != nil {
		return "", err
	}
	for _, p := range strings.Split(branch, "/") {
		if p == "" || p == "." || p == ".." {
			return "", fmt.Errorf("%q is not a branch name", branch)
		}
	}
	dir, err := appdirs.State()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "repos", filepath.FromSlash(id), "trusted", filepath.FromSlash(branch)), nil
}

var commitHash = regexp.MustCompile(`^[0-9a-f]{40}([0-9a-f]{24})?$`)

// ReadTrusted is the recorded commit of the branch, or "" when there is none.
func ReadTrusted(address, branch string) (string, error) {
	p, err := TrustedPath(address, branch)
	if err != nil {
		return "", err
	}
	data, err := os.ReadFile(p)
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	rec := strings.TrimSpace(string(data))
	if !commitHash.MatchString(rec) {
		return "", fmt.Errorf("%s does not hold a commit hash: remove it to trust the branch afresh", p)
	}
	return rec, nil
}

// WriteTrusted records commit as the branch's trusted one: atomically, the
// file readable by the owner only, its folders too.
func WriteTrusted(address, branch, commit string) error {
	p, err := TrustedPath(address, branch)
	if err != nil {
		return err
	}
	if !commitHash.MatchString(commit) {
		return fmt.Errorf("%q is not a full commit hash", commit)
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return err
	}
	return fsx.WriteFile(p, []byte(commit+"\n"), 0o600)
}

// RemoveTrusted drops the record of a branch, as the branch goes away. A
// branch without a record is fine.
func RemoveTrusted(address, branch string) error {
	p, err := TrustedPath(address, branch)
	if err != nil {
		return err
	}
	if err := os.Remove(p); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// OriginOf is the address of the checkout's origin.
func OriginOf(x *engine.Ctx, dir string) (string, error) {
	origin, err := RepoAt(x, dir).Origin(x.Context)
	if err != nil || origin == "" {
		return "", fmt.Errorf("%s has no origin: trusted commits are kept per repository, named after its address", dir)
	}
	return origin, nil
}

// RepoAt is the checkout dir, read through the run's gate, unshown.
func RepoAt(x *engine.Ctx, dir string) gitrepo.Repo { return gitrepo.Repo{Dir: dir, Runner: x.Gate()} }

// GitIn runs git in the checkout dir, unshown, and returns what it printed;
// a nonzero exit is an error with the result's Code set.
func GitIn(x *engine.Ctx, dir string, args ...string) (engine.Result, error) {
	return RepoAt(x, dir).Git(x.Context, args...)
}

// CommitOf is the full hash of a ref or commit in the checkout.
func CommitOf(x *engine.Ctx, dir, ref string) (string, error) {
	return RepoAt(x, dir).CommitOf(x.Context, ref)
}

// Follows says whether commit a is b or an ancestor of it (gitrepo.Repo.Follows).
func Follows(x *engine.Ctx, dir, a, b string) (bool, error) {
	return RepoAt(x, dir).Follows(x.Context, a, b)
}

// GitRead is a git command in dir that only reads, as a step shows it, with
// its output kept quiet.
func GitRead(dir string, args ...string) *engine.Command {
	return engine.Cmd("git", gitrepo.In(dir, args...)...).ReadOnly().Quiet()
}

// CheckTrusted accepts the tip (a ref or commit in the checkout dir) of the
// branch of the repository at address when it follows the branch's trusted
// commit, or when there is none yet, and moves the record to it. It comes
// after the signature check. Otherwise it refuses, and says what to run.
func CheckTrusted(x *engine.Ctx, dir, address, branch, tip string) error {
	return checkTrusted(x, dir, address, branch, tip, false)
}

// CheckTrustedLine is CheckTrusted for a commit that is pinned rather than
// followed, such as the fleet-manager commit a flake.lock holds: it may also
// be an ancestor of the trusted commit. It never moves the record.
func CheckTrustedLine(x *engine.Ctx, dir, address, branch, commit string) error {
	return checkTrusted(x, dir, address, branch, commit, true)
}

func checkTrusted(x *engine.Ctx, dir, address, branch, ref string, line bool) error {
	id, err := RepoID(address)
	if err != nil {
		return fmt.Errorf("%w: trusted commits are kept per repository, named after its address (a repository on this machine needs a file:// address, git remote set-url origin file://<path>)", err)
	}
	tip, err := CommitOf(x, dir, ref)
	if err != nil {
		return err
	}
	rec, err := ReadTrusted(address, branch)
	if err != nil {
		return err
	}
	save := func() error {
		if x.Options.DryRun {
			return nil
		}
		return WriteTrusted(address, branch, tip)
	}
	what := id + " " + branch
	if line {
		// A pin is not the branch's tip: it may sit anywhere on the line, or
		// even on another branch that grew from it, so it never moves the
		// record. Only the branch's own tips do.
		save = func() error { return nil }
		if rec == "" {
			x.UI.Note("You have no trusted commit for " + what + " yet, so only its signature vouches for " + tip + ". " +
				"fleetmgr repo sync, or a command that checks the branch itself, records one.")
			return nil
		}
	}
	if rec == "" {
		x.UI.Note("You have no trusted commit for " + what + " yet: taking " + tip + " as the first. " +
			"Later tips are accepted only when they follow it.")
		return save()
	}
	if rec == tip {
		x.UI.OK(branch + " is at " + gitrepo.Short(tip) + ", the commit you trusted")
		return nil
	}
	ok, err := Follows(x, dir, rec, tip)
	if err != nil {
		return err
	}
	if ok {
		x.UI.OK(branch + " at " + gitrepo.Short(tip) + " follows " + gitrepo.Short(rec) + ", the commit you trusted")
		return save()
	}
	behind, err := Follows(x, dir, tip, rec)
	if err != nil && line {
		return err
	}
	if behind && line {
		x.UI.OK(gitrepo.Short(tip) + " is on the line of " + what + ", behind " + gitrepo.Short(rec) + ", the commit you trusted")
		return nil
	}
	p, _ := TrustedPath(address, branch)
	why := fmt.Sprintf("%s at %s does not follow %s, the commit you trusted last: it could be an old commit served again. ", branch, tip, rec)
	if behind {
		// Most often a checkout of yours that is not up to date, since the
		// record moved on elsewhere (fleetmgr repo sync, or another checkout).
		why = fmt.Sprintf("%s at %s does not follow %s, the commit you trusted last, but comes before it: "+
			"a checkout that is not up to date, or an old commit served again. If %s is your checkout, bring it up to date "+
			"(git pull) and run this again. ", branch, tip, rec, dir)
	}
	if name := NameOf(id); name != "" {
		return fmt.Errorf("%sIf the history was rewritten on purpose and you know why, review and accept it with fleetmgr repo sync %s --accept-rewrite %s", why, name, branch)
	}
	return fmt.Errorf("%sIf the history was rewritten on purpose and you know why, trust it afresh: rm %s, then run this again; "+
		"or give the repository a name with fleetmgr repo add and use fleetmgr repo sync", why, p)
}

// AdvanceTrusted moves the record of a branch to what the checkout's local
// branch holds, after the tool pushed it: what a tool pushed is what it
// trusts. Nothing happens in a dry run.
func AdvanceTrusted(x *engine.Ctx, dir, branch string) error {
	if x.Options.DryRun {
		return nil
	}
	address, err := OriginOf(x, dir)
	if err != nil {
		return err
	}
	tip, err := CommitOf(x, dir, "refs/heads/"+branch)
	if err != nil {
		return err
	}
	return WriteTrusted(address, branch, tip)
}

// ForgetTrusted drops the record of a branch the tool deleted.
func ForgetTrusted(x *engine.Ctx, dir, branch string) error {
	if x.Options.DryRun {
		return nil
	}
	address, err := OriginOf(x, dir)
	if err != nil {
		return err
	}
	return RemoveTrusted(address, branch)
}
