package gitrepo

import (
	"context"
	"fmt"
	"strings"

	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/run"
)

// Repo is the git checkout at Dir, read through Runner. Its commands only
// read, and are not shown (run.Spec.Silent): they are facts that code
// decides on.
type Repo struct {
	Dir    string
	Runner run.Runner
}

// Git runs git with args in the checkout and returns what it printed; a
// nonzero exit is an error, with the result's Code set.
func (self Repo) Git(ctx context.Context, args ...string) (run.Result, error) {
	return self.Runner.Run(ctx, run.Spec{Name: "git", Args: In(self.Dir, args...), Silent: true})
}

// CommitOf is the full hash of a ref or commit in the checkout.
func (self Repo) CommitOf(ctx context.Context, ref string) (string, error) {
	res, err := self.Git(ctx, "rev-parse", "--verify", "-q", ref+"^{commit}")
	if err != nil || strings.TrimSpace(res.Stdout) == "" {
		return "", fmt.Errorf("%s is no commit in %s", ref, self.Dir)
	}
	return strings.TrimSpace(res.Stdout), nil
}

// Follows says whether commit a is b or an ancestor of it. A shallow clone
// may not have the history that tells, and then it says so rather than
// guess.
func (self Repo) Follows(ctx context.Context, a, b string) (bool, error) {
	if a == b {
		return true, nil
	}
	shallow := false
	if res, err := self.Git(ctx, "rev-parse", "--is-shallow-repository"); err == nil && strings.TrimSpace(res.Stdout) == "true" {
		shallow = true
	}
	cannotTell := fmt.Errorf("%s is a shallow clone, and cannot tell whether %s follows %s from the history it has: "+
		"fetch the rest (git -C %s fetch --unshallow) and try again", self.Dir, b, a, self.Dir)
	if _, err := self.Git(ctx, "cat-file", "-e", a+"^{commit}"); err != nil {
		// With the whole history, a commit that b descends from is there.
		if shallow {
			return false, cannotTell
		}
		return false, nil
	}
	res, err := self.Git(ctx, "merge-base", "--is-ancestor", a, b)
	switch {
	case err == nil:
		return true, nil
	case res.Code == 1:
		if shallow {
			return false, cannotTell
		}
		return false, nil
	}
	return false, fmt.Errorf("git merge-base --is-ancestor %s %s in %s: %w", a, b, self.Dir, err)
}

// Origin is the address the checkout's origin fetches from, or "" if it
// has none.
func (self Repo) Origin(ctx context.Context) (string, error) {
	res, err := self.Git(ctx, "remote", "get-url", "origin")
	return strings.TrimSpace(res.Stdout), err
}

// Signed is one commit, and what git says of its signature.
type Signed struct {
	Hash    string
	Status  string // git's %G?: G for a good signature by a key in the signers file
	Key     string // the signing key's fingerprint, if it is signed
	Subject string
}

// Good says whether a key in the signers file signed the commit.
func (self Signed) Good() bool { return self.Status == "G" }

// Signatures lists the commits of base..tip, newest first, with what git
// says of each one's signature against the allowed signers file signers
// ("" for the checkout's own setting).
func (self Repo) Signatures(ctx context.Context, signers, base, tip string) ([]Signed, error) {
	res, err := self.Git(ctx, WithSigners(signers, "log", "--format=%H%x1f%G?%x1f%GK%x1f%s", base+".."+tip)...)
	if err != nil {
		return nil, err
	}
	var commits []Signed
	for _, l := range strings.Split(strings.TrimSpace(res.Stdout), "\n") {
		f := strings.SplitN(l, "\x1f", 4)
		if len(f) != 4 {
			continue
		}
		commits = append(commits, Signed{Hash: f[0], Status: f[1], Key: f[2], Subject: f[3]})
	}
	return commits, nil
}
