package flows

import (
	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/engine"
	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/fleetmgr"
	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/gitrepo"
)

// fetchesMain is why a step that publishes the hosts' branches is skipped.
const fetchesMain = "the inventory does not set hostBranches: its hosts fetch main"

// notPushed is the note a stop leaves for a commit made in the inventory
// checkout and not pushed yet; subject may be a value, such as
// {{.imp_subject}}.
func notPushed(subject string) string {
	return "the commit “" + subject + "” in {{.flake}}, not pushed yet (git -C {{.flake}} push origin HEAD:refs/heads/main)"
}

// pushInventoryMain pushes the inventory checkout's HEAD to origin's main,
// and returns the commit it pushed, "" in a dry run. What the tool pushed is
// what you trust on main then: the caller records it, once its own notes
// are settled. So the commit must be signed by a key in {{.signers}}, your
// copy of the inventory's keys, before it goes: a checkout that does not
// sign its commits would push one no host takes, and record it as trusted.
// Every flow that pushes checks the checkout first (checkInventoryCheckout),
// which finds that copy.
func pushInventoryMain(x *engine.Ctx) (string, error) {
	commit := ""
	if !x.Options.DryRun {
		var err error
		if commit, err = fleetmgr.CommitOf(x, x.Value("flake"), "HEAD"); err != nil {
			return "", err
		}
		short := gitrepo.Short(commit)
		if _, err := fleetmgr.GitRead("{{.flake}}", gitrepo.VerifyCommit("{{.signers}}", commit)...).
			Explain(func(engine.Result) string {
				return "the commit to push, " + short + ", is not signed by a key you trust ({{.signers}}), so no host would take it: " +
					"commits in {{.flake}} are signed when it sets commit.gpgSign and a user.signingKey of yours; " +
					"sign it with git -C {{.flake}} commit --amend -S --no-edit, then run this again"
			}).OK(short + " is signed by a key you trust").Run(x); err != nil {
			return "", err
		}
	}
	if _, err := engine.Cmd("git", "-C", "{{.flake}}", "push", "origin", "HEAD:refs/heads/main").OK("pushed").Run(x); err != nil {
		return "", err
	}
	return commit, nil
}
