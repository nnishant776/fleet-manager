// Package gitrepo is git as fleet tools use it: a checkout's commits, their
// ancestry and their signatures, read through a run.Runner (Repo); and the
// argument lists of the git commands that steps run and show. It knows
// nothing of flows, and takes plain strings, whatever they hold: a caller
// may pass templates, such as {{.flake}}, to fill in later.
package gitrepo

// In is git's arguments to run args in the checkout dir.
func In(dir string, args ...string) []string { return append([]string{"-C", dir}, args...) }

// WithSigners has args check signatures against the allowed signers file
// signers; "" leaves the checkout's own gpg.ssh.allowedSignersFile.
func WithSigners(signers string, args ...string) []string {
	if signers == "" {
		return args
	}
	return append([]string{"-c", "gpg.ssh.allowedSignersFile=" + signers}, args...)
}

// VerifyCommit is git's arguments to check that a key in signers ("" for
// the checkout's own setting) signed ref's commit.
func VerifyCommit(signers, ref string) []string { return WithSigners(signers, "verify-commit", ref) }

// VerifyTag is git's arguments to check that a key in signers signed the
// tag ref, with an SSH signature.
func VerifyTag(signers, ref string) []string {
	return WithSigners(signers, "-c", "gpg.format=ssh", "verify-tag", ref)
}

// Short is the first 12 characters of a commit hash.
func Short(c string) string {
	if len(c) > 12 {
		return c[:12]
	}
	return c
}
