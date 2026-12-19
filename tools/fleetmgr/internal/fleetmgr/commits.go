package fleetmgr

// A signature on the newest commit of a range does not vouch for the commits
// under it: a signed commit can sit on unsigned ones. These check every commit
// of a range.

import (
	"fmt"
	"strings"

	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/engine"
	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/gitrepo"
	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/trust"
)

// RangeSignatures checks each commit of base..tip in the checkout dir. signers
// is the file of keys to check against, or "" for the repository's own
// gpg.ssh.allowedSignersFile setting. It returns, for each commit that no key
// in the file signed, a line "short-hash ✗ <fingerprint, or unsigned> subject",
// newest first, and how many commits the range holds.
func RangeSignatures(x *engine.Ctx, dir, signers, base, tip string) (bad []string, total int, err error) {
	commits, err := RepoAt(x, dir).Signatures(x.Context, signers, base, tip)
	if err != nil {
		return nil, 0, fmt.Errorf("listing the commits from %s to %s in %s: %w", gitrepo.Short(base), gitrepo.Short(tip), dir, err)
	}
	for _, c := range commits {
		if c.Good() {
			continue
		}
		who := "unsigned"
		switch {
		case c.Key != "":
			who = c.Key
		case c.Status != "N":
			who = "not verified (" + c.Status + ")"
		}
		bad = append(bad, gitrepo.Short(c.Hash)+" ✗ "+who+" "+c.Subject)
	}
	return bad, len(commits), nil
}

// UnverifiedCommits lists the commits of base..tip that no key in the signers
// file signed; see RangeSignatures.
func UnverifiedCommits(x *engine.Ctx, dir, signers, base, tip string) ([]string, error) {
	bad, _, err := RangeSignatures(x, dir, signers, base, tip)
	return bad, err
}

// CountCommits is how many commits base..tip holds.
func CountCommits(x *engine.Ctx, dir, base, tip string) (int, error) {
	_, n, err := RangeSignatures(x, dir, "", base, tip)
	return n, err
}

// checkRangeSigned refuses to take origin's main, at tip, over commits no key of
// the clone's own signers file signed. The commit you trusted last is where the
// range starts; without one (first use) or when it is not an ancestor of tip,
// there is no range, and CheckTrusted says what it says.
func checkRangeSigned(x *engine.Ctx, dir, address, tip string) error {
	rec, err := trust.ReadTrusted(address, "main")
	if err != nil {
		return err
	}
	tipHash, err := CommitOf(x, dir, tip)
	if err != nil {
		return err
	}
	if rec == "" || rec == tipHash {
		return nil
	}
	ok, err := Follows(x, dir, rec, tipHash)
	if err != nil || !ok {
		return nil
	}
	bad, _, err := RangeSignatures(x, dir, "", rec, tipHash)
	if err != nil {
		return err
	}
	if len(bad) == 0 {
		return nil
	}
	where := dir
	if id, err := trust.RepoID(address); err == nil {
		if n := NameOf(id); n != "" {
			where = n
		}
	}
	return fmt.Errorf("%d of the commits on main since %s, the commit you trusted, are not signed by a key you trust:\n  %s\n"+
		"Review them with fleetmgr repo sync %s", len(bad), gitrepo.Short(rec), strings.Join(bad, "\n  "), where)
}
