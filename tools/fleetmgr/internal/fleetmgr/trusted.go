package fleetmgr

// A branch's tip, or a pinned commit, checked against the commit you
// trusted last (internal/trust), with what to run when it is refused; and the
// reads of a checkout that the checks make.

import (
	"fmt"

	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/engine"
	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/gitrepo"
	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/trust"
)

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
	id, err := trust.RepoID(address)
	if err != nil {
		return fmt.Errorf("%w: trusted commits are kept per repository, named after its address (a repository on this machine needs a file:// address, git remote set-url origin file://<path>)", err)
	}
	tip, err := CommitOf(x, dir, ref)
	if err != nil {
		return err
	}
	rec, err := trust.ReadTrusted(address, branch)
	if err != nil {
		return err
	}
	// A pin never moves the record; only the branch's own tips do.
	save := func() error {
		if line || x.Options.DryRun {
			return nil
		}
		return trust.WriteTrusted(address, branch, tip)
	}
	what := id + " " + branch
	verdict, err := trust.Judge(rec, tip, line, func(a, b string) (bool, error) { return Follows(x, dir, a, b) })
	if err != nil {
		return err
	}
	switch verdict {
	case trust.First:
		if line {
			x.UI.Note("You have no trusted commit for " + what + " yet, so only its signature vouches for " + tip + ". " +
				"fleetmgr repo sync, or a command that checks the branch itself, records one.")
			return nil
		}
		x.UI.Note("You have no trusted commit for " + what + " yet: taking " + tip + " as the first. " +
			"Later tips are accepted only when they follow it.")
		return save()
	case trust.Same:
		x.UI.OK(branch + " is at " + gitrepo.Short(tip) + ", the commit you trusted")
		return nil
	case trust.Ahead:
		x.UI.OK(branch + " at " + gitrepo.Short(tip) + " follows " + gitrepo.Short(rec) + ", the commit you trusted")
		return save()
	case trust.OnLine:
		x.UI.OK(gitrepo.Short(tip) + " is on the line of " + what + ", behind " + gitrepo.Short(rec) + ", the commit you trusted")
		return nil
	}
	p, _ := trust.TrustedPath(address, branch)
	why := fmt.Sprintf("%s at %s does not follow %s, the commit you trusted last: it could be an old commit served again. ", branch, tip, rec)
	if verdict == trust.Behind {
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
	return trust.WriteTrusted(address, branch, tip)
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
	return trust.RemoveTrusted(address, branch)
}
