package secrets

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/agekey"
	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/engine"
)

// The recovery identity moves to a new key in two runs. fleetmgr secrets
// recovery rotate adds the new key's recipient to every file of every branch,
// beside the old one, and puts the new identity in place of the old; fleetmgr
// secrets recovery finish removes the old recipient, once you have kept a copy
// of the new identity. In between, the move is in progress: the state folder
// holds the new recipient in recovery.pub, as always, and the old one in
// recovery-previous.pub, and every file names three keys, the host's (and a
// listed user's) and both recovery keys. Every command takes that as it is: a
// recovery recipient is either of the two (IsRecoveryRecipient), and a new file
// is encrypted to both (RecoveryList).

// PreviousRecoveryCache is where the old recovery recipient is kept while a
// move to a new one is in progress: $XDG_STATE_HOME/fleet/recovery-previous.pub.
func PreviousRecoveryCache() (string, error) {
	p, err := RecoveryCache()
	if err != nil {
		return "", err
	}
	return filepath.Join(filepath.Dir(p), "recovery-previous.pub"), nil
}

// ReadPreviousRecoveryRecipient reads the old recovery recipient of a move in
// progress, or "" when no move is.
func ReadPreviousRecoveryRecipient() (string, error) {
	p, err := PreviousRecoveryCache()
	if err != nil {
		return "", err
	}
	b, err := os.ReadFile(p)
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	line, _, _ := strings.Cut(string(b), "\n")
	line = strings.TrimSpace(line)
	if !agekey.Valid(line) {
		return "", fmt.Errorf("%s does not hold an age recipient: remove it only if no move of the recovery key is in progress", p)
	}
	return line, nil
}

// RecoveryRecipients are the recovery recipients files are encrypted to: the
// one fleetmgr setup caches (the value recovery_pub), and, while a move to a
// new one is in progress, the old one too (the value recovery_prev).
func RecoveryRecipients(x *engine.Ctx) []string {
	var out []string
	for _, v := range []string{"recovery_pub", "recovery_prev"} {
		if r := x.Value(v); r != "" && !slices.Contains(out, r) {
			out = append(out, r)
		}
	}
	return out
}

// IsRecoveryRecipient says whether r is a recovery recipient (RecoveryRecipients).
func IsRecoveryRecipient(x *engine.Ctx, r string) bool {
	return slices.Contains(RecoveryRecipients(x), r)
}

// RecoveryList is RecoveryRecipients as sops --age takes them, comma-separated.
func RecoveryList(x *engine.Ctx) string { return strings.Join(RecoveryRecipients(x), ",") }

// identityBase is the identity file's path without its .age ending.
func identityBase(recovery string) string { return strings.TrimSuffix(recovery, ".age") }

// NewIdentityPath is where rotate keeps the new identity, passphrase-protected,
// until every file opens with it: beside the identity, ~/.fleet/recovery-new.age
// for ~/.fleet/recovery.age. A run that stops carries on with it.
func NewIdentityPath(recovery string) string { return identityBase(recovery) + "-new.age" }

// PreviousIdentityPath is where rotate moves the old identity when the new one
// takes its place: ~/.fleet/recovery-classic.age for a classic old key, or
// recovery-previous.age for a post-quantum one. Once finish has run it opens
// no file.
func PreviousIdentityPath(recovery, oldRecipient string) string {
	if agekey.PostQuantum(oldRecipient) {
		return identityBase(recovery) + "-previous.age"
	}
	return identityBase(recovery) + "-classic.age"
}

// SameIdentity says whether two identity files hold the same secret keys,
// whatever their comments.
func SameIdentity(a, b string) bool {
	ka, kb := secretKeys(a), secretKeys(b)
	return len(ka) > 0 && slices.Equal(ka, kb)
}

func secretKeys(identity string) []string {
	var keys []string
	for _, line := range strings.Split(identity, "\n") {
		if line = strings.TrimSpace(line); strings.HasPrefix(line, "AGE-SECRET-KEY-") {
			keys = append(keys, line)
		}
	}
	return keys
}

// A MoveBranch is a branch the move covers: a host's or a user's.
type MoveBranch struct {
	Name string // host/<name> or user/<name>
	Ref  string // the local branch, or else origin's
	User string // the user, for a user's branch
}

// MoveBranches are every host's and user's branch, in the clone or fetched
// from origin, sorted by name; a local branch is taken over origin's, as the
// other commands take it. main holds no encrypted file.
func MoveBranches(x *engine.Ctx) ([]MoveBranch, error) {
	res, err := repoCmd("git", "for-each-ref", "--format=%(refname)",
		"refs/heads/host/", "refs/remotes/origin/host/", "refs/heads/user/", "refs/remotes/origin/user/").RunQuiet(x)
	if err != nil {
		return nil, err
	}
	byName := map[string]MoveBranch{}
	for _, ref := range strings.Fields(res.Stdout) {
		name, local := strings.CutPrefix(ref, "refs/heads/")
		if !local {
			name = strings.TrimPrefix(ref, "refs/remotes/origin/")
		}
		if b, ok := byName[name]; ok && strings.HasPrefix(b.Ref, "refs/heads/") {
			continue
		}
		b := MoveBranch{Name: name, Ref: ref}
		if u, ok := strings.CutPrefix(name, "user/"); ok {
			b.User = u
		}
		byName[name] = b
	}
	var out []MoveBranch
	for _, b := range byName {
		out = append(out, b)
	}
	slices.SortFunc(out, func(a, b MoveBranch) int { return strings.Compare(a.Name, b.Name) })
	return out, nil
}

// An EncryptedFile is a file of a branch and the recipients its sops metadata
// names.
type EncryptedFile struct {
	Path       string
	Recipients []string
}

// EncryptedFiles are the files under hosts/ and users/ on a ref that sops
// encrypted to age recipients, in path order.
func EncryptedFiles(x *engine.Ctx, ref string) ([]EncryptedFile, error) {
	res, err := repoCmd("git", "ls-tree", "-r", "--name-only", ref, "--", "hosts", "users").RunQuiet(x)
	if err != nil {
		return nil, err
	}
	var out []EncryptedFile
	for _, p := range strings.Fields(res.Stdout) {
		if !strings.HasSuffix(p, ".yaml") {
			continue
		}
		doc, err := repoCmd("git", "show", ref+":"+p).RunQuiet(x)
		if err != nil {
			return nil, err
		}
		rs, err := RecipientsIn(doc.Stdout)
		if err != nil {
			return nil, fmt.Errorf("%s on %s: %w", p, BranchOf(ref), err)
		}
		if len(rs) > 0 {
			out = append(out, EncryptedFile{Path: p, Recipients: rs})
		}
	}
	return out, nil
}

// OpensWith checks that a file on a ref opens with identity and with nothing
// else: none of the identities sops would also read (the other SOPS_AGE_KEY
// variables, its own keys file) is in reach. The file is decrypted to
// nowhere; nothing of it is shown or kept.
func OpensWith(x *engine.Ctx, ref, path, identity string) error {
	doc, err := repoCmd("git", "show", ref+":"+path).RunQuiet(x)
	if err != nil {
		return err
	}
	dir, err := os.MkdirTemp("", "fleetmgr-recovery-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	file := filepath.Join(dir, filepath.Base(path))
	if err := os.WriteFile(file, []byte(doc.Stdout), 0o600); err != nil {
		return err
	}
	empty := filepath.Join(dir, "config")
	if err := os.Mkdir(empty, 0o700); err != nil {
		return err
	}
	key := SopsKey(identity)
	var args []string
	keyVar, _, _ := strings.Cut(key.Entry, "=")
	for _, v := range []string{sopsKeyEnv, sopsKeyFileEnv, sopsKeyCmdEnv} {
		if v != keyVar {
			args = append(args, "-u", v)
		}
	}
	args = append(args, "XDG_CONFIG_HOME="+empty, "sops", "--decrypt", "--output", os.DevNull, file)
	spec := engine.Spec{Name: "env", Args: args}
	if key.File {
		spec.HiddenFiles = []string{key.Entry}
	} else {
		spec.Hidden = []string{key.Entry}
	}
	res, err := x.Runner.Run(x.Context, spec)
	if err != nil {
		msg := strings.TrimSpace(res.Stderr)
		if i := strings.LastIndexByte(msg, '\n'); i >= 0 {
			msg = msg[i+1:]
		}
		return fmt.Errorf("%s on %s does not open with the new recovery identity alone: %s", path, BranchOf(ref), msg)
	}
	return nil
}

// UseIdentityForSops makes identity the one the run's later sops commands
// decrypt with (SopsKey), in place of any the run unlocked before.
func UseIdentityForSops(x *engine.Ctx, identity string) {
	kept := x.Hidden[:0]
	for _, h := range x.Hidden {
		// An identity for sops is SopsKey's, or one from before it.
		isSopsKey := slices.Contains(h.To, "sops") &&
			(strings.HasPrefix(h.Entry, sopsKeyEnv+"=") || strings.HasPrefix(h.Entry, sopsKeyFileEnv+"="))
		if !isSopsKey {
			kept = append(kept, h)
		}
	}
	x.Hidden = append(kept, SopsKey(identity))
}
