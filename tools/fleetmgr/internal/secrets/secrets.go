// Package secrets is the maintainer's side of the secrets repository: the
// commands behind `fleetmgr secrets …`. Each host has a branch, host/<name>,
// holding its files encrypted to the host and the maintainer's recovery
// recipient, and, for a user the host lists, the user has a branch of their
// own, user/<name>. A command runs sops, git, mkpasswd and ssh-keygen, and
// reads itself (yaml.go) what it needs of the files' YAML. It is checked
// command by command by tests/fleet/secrets-e2e.nix.
//
// A command for a host works in a temporary worktree of its branch, so the
// clone's own checkout stays on main. There is no registry of recipients: a
// file's recipients are in its own sops metadata, and the maintainer's
// recovery recipient is the one fleetmgr setup caches.
package secrets

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/appdirs"
	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/engine"
	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/fleetmgr"
)

// NamePattern is what host and user names may be: they end up in file names
// and in branch names.
const NamePattern = `^[a-z0-9][a-z0-9-]*$`

// RepoInput is the secrets checkout.
var RepoInput = engine.Input{
	Name:   "repo",
	Prompt: "Secrets repository checkout",
	Help: "Your clone of the secrets repository, left on main, or the name of a repository (fleetmgr repo list), which means the tool's own clone of it; " +
		"defaults to FLEETMGR_SECRETS_REPO, then this directory",
	Resolve: func(x *engine.Ctx, v string) (string, error) { return fleetmgr.ResolveName(x, "repo", v) },
	Default: func(*engine.Ctx) (string, error) {
		if v := os.Getenv("FLEETMGR_SECRETS_REPO"); v != "" {
			return v, nil
		}
		return ".", nil
	},
}

// RecoveryInput is the maintainer's recovery identity.
var RecoveryInput = engine.Input{
	Name:     "recovery",
	Prompt:   "Recovery identity",
	Help:     "Your passphrase-encrypted age identity (age -p). Empty: sops uses SOPS_AGE_KEY_FILE or SOPS_AGE_KEY",
	Optional: true,
	Default: func(*engine.Ctx) (string, error) {
		if v := os.Getenv("FLEETMGR_RECOVERY"); v != "" {
			return v, nil
		}
		home, err := os.UserHomeDir()
		if err != nil {
			return "", nil
		}
		if p := filepath.Join(home, ".fleet", "recovery.age"); exists(p) {
			return p, nil
		}
		return "", nil
	},
}

// HostName and UserName are positional inputs.
func HostName(prompt string) engine.Input {
	return engine.Input{Name: "host", Prompt: prompt, Pattern: NamePattern,
		Help: "The host's name: lowercase letters, digits and '-'"}
}

func UserName() engine.Input {
	return engine.Input{Name: "user", Prompt: "Which user?", Pattern: NamePattern,
		Help: "The user's name: lowercase letters, digits and '-'"}
}

// FromInput is where an enrollment file comes from.
var FromInput = engine.Input{
	Name:   "from",
	Prompt: "Enrollment file",
	Help:   "The host's enrollment file, as written by fleetmgr-secrets-sync init, or - for standard input",
}

// in is a path in the worktree the command works in.
func in(x *engine.Ctx, rel string) string { return filepath.Join(x.Value("work"), rel) }

func exists(p string) bool { _, err := os.Stat(p); return err == nil }

// repoCmd runs in the maintainer's clone, which stays on main.
func repoCmd(name string, args ...string) *engine.Command {
	return engine.Cmd(name, args...).In("{{.repo}}")
}

// cmd runs in the worktree of the host's branch.
func cmd(name string, args ...string) *engine.Command {
	return engine.Cmd(name, args...).In("{{.work}}")
}

// RecoveryCache is the file fleetmgr setup keeps the maintainer's recovery
// recipient in: $XDG_STATE_HOME/fleet/recovery.pub.
func RecoveryCache() (string, error) {
	dir, err := appdirs.State()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "recovery.pub"), nil
}

var agePattern = regexp.MustCompile(`^age1[0-9a-z]+$`)

// IsPostQuantum says whether an age recipient is a post-quantum one, made by
// age-keygen -pq (ML-KEM-768 with X25519): age1pq1…. A classic X25519
// recipient is age1 and bech32, which never holds a second 1.
func IsPostQuantum(recipient string) bool { return strings.HasPrefix(recipient, "age1pq1") }

// HostKeyHow says how a host gets a post-quantum key, for a refusal.
const HostKeyHow = "a host makes one when fleetmgr-secrets-sync init runs on it (an install and fleetmgr host enroll run it) " +
	"from a fleet-manager new enough to make post-quantum keys; a host that is enrolled already moves to one with fleetmgr host rekey"

// UserKeyHow says how a user gets a post-quantum key, for a refusal.
const UserKeyHow = "the user makes a new identity with fleetmgr user init, which makes post-quantum ones, and gives you its enrollment file"

// RequirePostQuantum refuses a classic recipient in a new enrollment: once a
// fleet moves to post-quantum keys, no file gains a classic recipient. how
// says how to get a post-quantum key (HostKeyHow, UserKeyHow).
func RequirePostQuantum(recipient, how string) error {
	if IsPostQuantum(recipient) {
		return nil
	}
	return fmt.Errorf("the enrollment file names a classic age key, %s; a new enrollment needs a post-quantum one, age1pq1…: %s",
		ShortRecipient(recipient), how)
}

// CheckBundleRecipient checks the bundle_recipient of an enrollment file
// against its age_recipient: when there is one, it is an age recipient, a
// post-quantum one, and not the host's own. A file without one passes, as
// files written before hosts had a bundle key do.
func CheckBundleRecipient(bundle, age string) error {
	if bundle == "" {
		return nil
	}
	if !agePattern.MatchString(bundle) {
		return errors.New("malformed bundle_recipient in the enrollment file")
	}
	if !IsPostQuantum(bundle) {
		return fmt.Errorf("the enrollment file names a classic bundle key, %s; a bundle key is post-quantum, age1pq1…", ShortRecipient(bundle))
	}
	if bundle == age {
		return errors.New("bundle_recipient in the enrollment file is the same as age_recipient; the bundle key is a key of its own")
	}
	return nil
}

// ShortRecipient is a recipient as messages show it. A post-quantum one is
// 1959 characters long, so only its start is shown, enough to tell keys
// apart; a classic one, 62 characters, is shown whole.
func ShortRecipient(recipient string) string {
	if len(recipient) <= 70 {
		return recipient
	}
	return recipient[:24] + "…"
}

// ReadRecoveryRecipient reads the cached recovery recipient, one age1… line.
func ReadRecoveryRecipient() (string, error) {
	p, err := RecoveryCache()
	if err != nil {
		return "", err
	}
	b, err := os.ReadFile(p)
	if err != nil {
		return "", fmt.Errorf("no recovery recipient in %s: run fleetmgr setup", p)
	}
	line, _, _ := strings.Cut(string(b), "\n")
	line = strings.TrimSpace(line)
	if !agePattern.MatchString(line) {
		return "", fmt.Errorf("%s does not hold an age recipient: run fleetmgr setup", p)
	}
	return line, nil
}

// Open checks the repository is one and that it can be trusted: git checks
// signatures against your own copy of the keys, outside every checkout, and
// does not run the repository's own hook. With recovery, it also checks that
// the recovery recipient is cached, since new files are encrypted to it, and
// keeps it as the value recovery_pub.
func Open(recovery bool) engine.Step {
	why := "The change builds on the host's branch and encrypts for the recipients that branch names, so git must check its signatures against keys a pushed commit cannot change."
	if recovery {
		why += " New files are encrypted to the host and to your recovery recipient, which fleetmgr setup caches."
	}
	return engine.Step{
		Title: "Open the secrets repository",
		Why:   why,
		Do: engine.Seq(
			engine.Checks(
				engine.Probe{
					What:   "{{.repo}} is a git repository",
					Cmd:    repoCmd("git", "rev-parse", "--git-dir"),
					Expect: func(string) (string, error) { return "", nil },
				},
				engine.Probe{
					What:   "{{.repo}} is the secrets repository, not a flake",
					Cmd:    repoCmd("sh", "-c", flakeMarks),
					Expect: notAFlake,
				},
				engine.Probe{
					What: "git checks signatures against your own copy of the keys",
					Cmd:  repoCmd("sh", "-c", signersOutsideCheckout),
					Expect: func(out string) (string, error) {
						if f, ok := strings.CutPrefix(strings.TrimSpace(out), "inside "); ok {
							return "", fmt.Errorf("git checks signatures against %s, which is inside a checkout, so a pushed commit could add "+
								"the key that signs it: run fleetmgr setup, which points it at your own copy of the keys", f)
						}
						return "", nil
					},
				},
				engine.Probe{
					What: "git runs a copy of the hook you have read",
					Cmd:  repoCmd("git", "config", "--local", "--default", "", "--get", "core.hooksPath"),
					Expect: func(out string) (string, error) {
						if strings.TrimSpace(out) == ".githooks" {
							return "", errors.New("git runs the repository's own hook (core.hooksPath is .githooks):" +
								" run fleetmgr setup, which installs a copy you have read in its place")
						}
						return "", nil
					},
				},
			),
			engine.Func(func(x *engine.Ctx) error {
				if !recovery {
					return nil
				}
				r, err := ReadRecoveryRecipient()
				if err != nil {
					return err
				}
				x.Values["recovery_pub"] = r
				x.UI.OK("your recovery recipient is cached: " + ShortRecipient(r))
				prev, err := ReadPreviousRecoveryRecipient()
				if err != nil {
					return err
				}
				if prev != "" && prev != r {
					x.Values["recovery_prev"] = prev
					x.UI.Note("A move to a new recovery key is in progress: files name it and the previous one, " + ShortRecipient(prev) +
						", until fleetmgr secrets recovery finish. New files are encrypted to both.")
				}
				return nil
			}),
		),
	}
}

// flakeMarks prints which of the names that tell a flake apart are at the
// top of the checkout. A secrets repository has none of them: its main holds
// a README and its tooling, its branches hosts/, users/ and enroll. An
// inventory and fleet-manager each have a flake.nix.
const flakeMarks = `for f in flake.nix config tools modules; do [ -e "$f" ] && echo "$f"; done; true`

// notAFlake refuses a checkout with a flake.nix, saying what it looks like:
// secrets commands default to the folder they are run from, which is easily
// the inventory's checkout.
func notAFlake(out string) (string, error) {
	has := map[string]bool{}
	for _, f := range strings.Fields(out) {
		has[f] = true
	}
	if !has["flake.nix"] {
		return "", nil
	}
	what := "a Nix flake"
	switch {
	case has["config"]:
		what = "an inventory (it has config/)"
	case has["modules"] && has["tools"]:
		what = "fleet-manager (it has modules/ and tools/)"
	}
	return "", fmt.Errorf("it holds flake.nix, so it looks like %s, not the secrets repository. "+
		"Without --repo, secrets commands use FLEETMGR_SECRETS_REPO, then the folder you run them from. "+
		"Point at the secrets with --repo NAME, a name fleetmgr repo list shows, or export FLEETMGR_SECRETS_REPO=NAME", what)
}

// Unlock decrypts the recovery identity into this run's environment only.
func Unlock() engine.Step {
	return engine.Step{
		Title: "Unlock your recovery identity",
		Why:   "Decrypted into this run's memory only, for the sops commands below. age asks for its passphrase.",
		When: func(x *engine.Ctx) (bool, string) {
			if x.Value("recovery") == "" {
				return false, "no recovery identity given; sops reads SOPS_AGE_KEY_FILE or SOPS_AGE_KEY"
			}
			return true, ""
		},
		Do: engine.Cmd("age", "-d", "{{.recovery}}").ReadOnly().Prompts().CaptureHidden(SopsKey).OK("unlocked for this run"),
	}
}

// BranchRef is the ref that holds the host's branch: the local branch, or
// else the one fetched from origin; empty when there is neither.
func BranchRef(x *engine.Ctx, host string) string {
	for _, ref := range []string{"refs/heads/host/" + host, "refs/remotes/origin/host/" + host} {
		if _, err := engine.Silently(x, nil, "git", "-C", x.Value("repo"), "rev-parse", "--verify", "-q", ref); err == nil {
			return ref
		}
	}
	return ""
}

// Recipients are the age recipients in the sops metadata of hosts/<host>.yaml
// on a ref.
func Recipients(x *engine.Ctx, ref, host string) ([]string, error) {
	doc, err := repoCmd("git", "show", ref+":hosts/"+host+".yaml").RunQuiet(x)
	if err != nil {
		return nil, fmt.Errorf("%s has no hosts/%s.yaml", ref, host)
	}
	x.Values["host_file"] = doc.Stdout
	all, err := RecipientsIn(doc.Stdout)
	if err != nil {
		return nil, fmt.Errorf("hosts/%s.yaml on %s: %w", host, ref, err)
	}
	return all, nil
}

// HostRecipient is the host's own recipient on a ref: the one in the sops
// metadata of hosts/<host>.yaml that is not the recovery recipient, nor,
// while a move to a new recovery key is in progress, the previous one.
func HostRecipient(x *engine.Ctx, ref, host, recovery string) (string, error) {
	all, err := Recipients(x, ref, host)
	if err != nil {
		return "", err
	}
	var others []string
	for _, r := range all {
		if r != recovery && (x.Value("recovery_prev") == "" || r != x.Value("recovery_prev")) {
			others = append(others, r)
		}
	}
	if len(others) != 1 {
		return "", fmt.Errorf("hosts/%s.yaml on %s should be encrypted to the recovery recipient and exactly one other, the host's", host, ref)
	}
	return others[0], nil
}

// EnrollTarget checks the host has no branch yet, or has one for this very
// identity, in which case it sets the value done and the later steps skip.
func EnrollTarget() engine.Step {
	return engine.Step{
		Title: "Look up host/{{.host}}",
		Why:   "A host's branch is host/<name>; a host that has one is enrolled. A branch of another identity is re-keyed, not enrolled over. A branch of this identity whose record names no bundle key, or another one, or deploy keys the host no longer has, or none for a host that has them again, has only its record updated.",
		Do: engine.Func(func(x *engine.Ctx) error {
			host := x.Value("host")
			ref := BranchRef(x, host)
			x.Values["ref"] = ref
			x.Values["branch"] = "host/" + host
			if ref == "" {
				if err := RequirePostQuantum(x.Value("recipient"), HostKeyHow); err != nil {
					return err
				}
				x.UI.OK("host/" + host + " does not exist yet")
				return nil
			}
			old, err := HostRecipient(x, ref, host, x.Value("recovery_pub"))
			if err != nil {
				return err
			}
			if old != x.Value("recipient") {
				return fmt.Errorf("host '%s' is already enrolled with another identity; use host-rekey", host)
			}
			update, err := RecordUpdate(x, ref)
			if err != nil {
				return err
			}
			if update {
				if err := VerifyTip(x, ref); err != nil {
					return err
				}
				x.Values["update"] = "true"
				x.UI.OK("host/" + host + " holds this identity already; its record is updated: " + x.Value("record_change"))
				return nil
			}
			x.Values["done"] = "true"
			x.UI.OK("host/" + host + " holds this identity already; nothing to do")
			return nil
		}),
	}
}

// RecordUpdate says whether the enrollment file taken in (the values
// bundle_recipient, deploy_key and config_key) updates the record on ref, a
// branch that holds this identity already, and sets record_change to what
// changes, for the commit's subject: the file's bundle_recipient is new or
// different; or the file names no deploy keys and the record names some (a
// host that takes deliveries, whose keys were removed once it took one); or
// the file names deploy keys and the record names none (a host that moves
// back to the forge, host enroll --forge); or a new bundle key with either.
// Otherwise the deploy keys must be the record's (a record from before
// configuration keys may lack one): other deploy keys are refused, as they
// need a re-enroll. A branch without a record takes the file's as it is.
func RecordUpdate(x *engine.Ctx, ref string) (bool, error) {
	bundle := x.Value("bundle_recipient")
	if bundle == "" {
		return false, nil
	}
	x.Values["record_change"] = "its bundle key"
	doc, err := repoCmd("git", "show", ref+":enroll").RunQuiet(x)
	if err != nil {
		x.UI.Note(ref + " has no enrollment record; the file's becomes its record")
		return true, nil
	}
	was, err := ParseEnrollment(doc.Stdout)
	if err != nil {
		return false, fmt.Errorf("enroll on %s: %w", ref, err)
	}
	deploy, config := x.Value("deploy_key"), x.Value("config_key")
	removed := deploy == "" && config == "" && (was.DeployKey != "" || was.ConfigKey != "")
	added := was.DeployKey == "" && was.ConfigKey == "" && deploy != ""
	newBundle := was.BundleRecipient != bundle
	if !newBundle && !removed && !added {
		return false, nil
	}
	// A record from before hosts had a configuration key names none.
	if !removed && !added && (was.DeployKey != deploy || (was.ConfigKey != "" && was.ConfigKey != config)) {
		return false, fmt.Errorf("the deploy keys in the enrollment file are not the ones the record on %s names, "+
			"though the age key is: only a new bundle key, their removal, or keys for a record that names none update a record, so look at the host before going on", ref)
	}
	change := ""
	switch {
	case removed:
		change = "its deploy keys removed"
	case added:
		change = "its deploy keys added"
	}
	switch {
	case newBundle && change != "":
		x.Values["record_change"] = "its bundle key, and " + change
	case change != "":
		x.Values["record_change"] = change
	}
	return true, nil
}

// Creating makes a step run only for a host being enrolled, not for one whose
// record is only updated.
func Creating(s engine.Step) engine.Step {
	s = Unless(s)
	own := s.When
	s.When = func(x *engine.Ctx) (bool, string) {
		if x.Value("update") == "true" {
			return false, "only the record is updated"
		}
		return own(x)
	}
	return s
}

// Updating makes a step run only when the record is updated.
func Updating(s engine.Step) engine.Step {
	s = Unless(s)
	own := s.When
	s.When = func(x *engine.Ctx) (bool, string) {
		if x.Value("update") != "true" {
			return false, "the record is not updated"
		}
		return own(x)
	}
	return s
}

// Pending is the When of the steps that follow EnrollTarget.
func Pending(x *engine.Ctx) (bool, string) {
	if x.Value("done") == "true" {
		return false, "it is enrolled already, with this identity"
	}
	return true, ""
}

// Unless makes a step run only when Pending says so, besides its own When.
func Unless(s engine.Step) engine.Step {
	own := s.When
	s.When = func(x *engine.Ctx) (bool, string) {
		if ok, why := Pending(x); !ok {
			return false, why
		}
		if own != nil {
			return own(x)
		}
		return true, ""
	}
	return s
}

// ExistingBranch checks the host has a branch, host/<name>, and says
// otherwise when it has not. With work, the command builds on it, so its tip
// must be signed by a trusted key, and the host's recipient is kept as the
// value host_recipient.
func ExistingBranch(otherwise string, work bool) engine.Step {
	return engine.Step{
		Title: "Look up host/{{.host}}",
		Why:   "A host's branch is host/<name>; a host that has none is not enrolled.",
		Do: engine.Func(func(x *engine.Ctx) error {
			host := x.Value("host")
			ref := BranchRef(x, host)
			if ref == "" {
				msg, _ := x.Expand(otherwise)
				return errors.New(msg)
			}
			x.Values["ref"] = ref
			x.Values["branch"] = "host/" + host
			x.UI.OK(ref)
			if !work {
				return nil
			}
			if err := VerifyTip(x, ref); err != nil {
				return err
			}
			x.UI.OK("its newest commit is signed by a trusted key")
			r, err := HostRecipient(x, ref, host, x.Value("recovery_pub"))
			if err != nil {
				return err
			}
			x.Values["host_recipient"] = r
			x.UI.OK("the host's recipient is " + ShortRecipient(r))
			return nil
		}),
	}
}

// WorkBranch is the branch the command works on, the value branch: the
// host's, host/<name>, unless a step chose another, such as a listed user's.
func WorkBranch(x *engine.Ctx) string {
	if b := x.Value("branch"); b != "" {
		return b
	}
	return "host/" + x.Value("host")
}

// OpenWork makes the temporary worktree of the branch (host/<name>, or the
// value branch) the command works in, as the value work: the branch is made,
// empty, when it has no ref yet, and made from origin's when only that exists.
// A run that stops takes the worktree, and a branch made for it, away again.
func OpenWork() engine.Step {
	return engine.Step{
		Title: "Open a worktree of {{.branch}}",
		Why: "The change is made in a temporary worktree of the branch, so that your checkout stays on main and the commit holds this change and nothing else. " +
			"It goes away at the end, or when the run stops.",
		Do: engine.Func(func(x *engine.Ctx) error {
			dir := "<worktree>"
			if !x.Options.DryRun {
				var err error
				if dir, err = os.MkdirTemp("", "fleetmgr-secrets-"); err != nil {
					return err
				}
			}
			x.Values["work"] = dir
			branch := WorkBranch(x)
			var args []string
			madeBranch := false
			switch ref := x.Value("ref"); {
			case ref == "":
				args = []string{"worktree", "add", "-q", "--orphan", "-b", branch, "{{.work}}"}
			case ref == "refs/heads/"+branch:
				args = []string{"worktree", "add", "-q", "{{.work}}", branch}
			default:
				args = []string{"worktree", "add", "-q", "-b", branch, "{{.work}}", ref}
				madeBranch = true
			}
			if _, err := repoCmd("git", args...).Run(x); err != nil {
				if !x.Options.DryRun {
					os.Remove(dir)
				}
				return err
			}
			undo := []engine.Action{repoCmd("git", "worktree", "remove", "--force", "{{.work}}").OK("the worktree is removed")}
			if madeBranch {
				undo = append(undo, repoCmd("git", "branch", "-D", "-q", branch).OK("and the branch made for it"))
			}
			x.Undo("worktree", engine.Seq(undo...))
			return nil
		}),
	}
}

// CloseWork removes the worktree once the commit is made.
func CloseWork() engine.Step {
	return engine.Step{
		Title: "Remove the worktree",
		Why:   "It was only for this change; the commit is on {{.branch}} in your clone.",
		Do: repoCmd("git", "worktree", "remove", "--force", "{{.work}}").OK("removed").After(func(x *engine.Ctx) error {
			x.Done("worktree")
			return nil
		}),
	}
}

// ReadEnrollment reads and checks the host's enrollment file, and keeps its
// age recipient and deploy key as values.
func ReadEnrollment() engine.Step {
	return engine.Step{
		Title: "Read the enrollment file",
		Why:   "It holds the host's public keys: the age recipient its secrets are encrypted to, the bundle recipient its deliveries are encrypted to, and, for a host that fetches from the forge, the deploy keys it fetches with.",
		Do: engine.Func(func(x *engine.Ctx) error {
			var doc []byte
			var err error
			if from := x.Value("from"); from == "-" {
				doc, err = io.ReadAll(x.Stdin)
			} else if !exists(from) {
				return fmt.Errorf("no such file: %s", from)
			} else {
				doc, err = os.ReadFile(from)
			}
			if err != nil {
				return err
			}
			x.Values["enrollment"] = string(doc)
			e, err := ParseEnrollment(string(doc))
			if err != nil {
				return err
			}
			if e.Version != "1" {
				return fmt.Errorf("unsupported enrollment file version '%s'", e.Version)
			}
			if e.Host != x.Value("host") {
				return fmt.Errorf("enrollment file is for host '%s', not '%s'", e.Host, x.Value("host"))
			}
			r := e.AgeRecipient
			if !strings.HasPrefix(r, "age1") || len(r) == 4 || strings.IndexFunc(r[4:], func(c rune) bool {
				return !(c >= '0' && c <= '9' || c >= 'a' && c <= 'z')
			}) >= 0 {
				return errors.New("malformed age_recipient in the enrollment file")
			}
			// Absent from the file of a host without deploy keys, as one that
			// takes deliveries.
			if e.DeployKey != "" && !strings.HasPrefix(e.DeployKey, "ssh-ed25519 ") {
				return errors.New("secrets_deploy_pubkey in the enrollment file is not an ssh-ed25519 key")
			}
			// Absent from files written before hosts had a configuration key,
			// and from a host's without deploy keys.
			if e.ConfigKey != "" && !strings.HasPrefix(e.ConfigKey, "ssh-ed25519 ") {
				return errors.New("config_deploy_pubkey in the enrollment file is not an ssh-ed25519 key")
			}
			if err := CheckBundleRecipient(e.BundleRecipient, r); err != nil {
				return err
			}
			x.Values["recipient"], x.Values["deploy_key"], x.Values["config_key"] = r, e.DeployKey, e.ConfigKey
			x.Values["bundle_recipient"] = e.BundleRecipient
			x.UI.OK("for " + e.Host + ", recipient " + ShortRecipient(r))
			return nil
		}),
	}
}

// WriteEnrollment writes the enrollment file as given to enroll in the
// worktree: the host's public identity, a record only.
func WriteEnrollment() engine.Step {
	return engine.Step{
		Title: "Write the enrollment record",
		Why:   "enroll holds the host's public identity as the host wrote it. Hosts do not read it; fleetmgr host deliver encrypts the host's bundles to the bundle key it names, and it records what the branch was made for.",
		Do: engine.Func(func(x *engine.Ctx) error {
			if x.Options.DryRun {
				x.UI.Skip("dry run: not written")
				return nil
			}
			doc := strings.TrimRight(x.Value("enrollment"), "\n") + "\n"
			if err := os.WriteFile(in(x, "enroll"), []byte(doc), 0o644); err != nil {
				return err
			}
			x.UI.OK("wrote enroll")
			return nil
		}),
	}
}

// HostFiles are the files of the host on the worktree's branch that exist, in
// the order of a sorted glob: the host's own file, then its users' files.
func HostFiles(x *engine.Ctx, host string) []string {
	var files []string
	if exists(in(x, "hosts/"+host+".yaml")) {
		files = append(files, "hosts/"+host+".yaml")
	}
	users, _ := filepath.Glob(in(x, "users/*/"+host+".yaml"))
	for _, u := range users {
		rel, _ := filepath.Rel(x.Value("work"), u)
		files = append(files, rel)
	}
	return files
}

// Rotate replaces the host's old recipient (the value host_recipient) by its
// new one (the value recipient) in every file of the host on its branch,
// keeping them as the value "files", one per line, for the commit.
func Rotate(title, why string) engine.Step {
	return engine.Step{
		Title: title,
		Why:   why,
		Do: engine.Func(func(x *engine.Ctx) error {
			fs := HostFiles(x, x.Value("host"))
			if x.Options.DryRun && len(fs) == 0 {
				fs = []string{"hosts/" + x.Value("host") + ".yaml"}
			}
			x.Values["files"] = strings.Join(fs, "\n")
			for _, f := range fs {
				if _, err := cmd("sops", "rotate", "-i", "--rm-age", "{{.host_recipient}}", "--add-age", "{{.recipient}}", f).Run(x); err != nil {
					return err
				}
			}
			return nil
		}),
	}
}

// CreateEmpty creates an empty file encrypted to the host, whose recipient is
// in the value recipientValue, and to the recovery recipient.
func CreateEmpty(title, rel, recipientValue string) engine.Step {
	return engine.Step{
		Title: title,
		Why:   "sops encrypts an empty document to the host and to your recovery recipient.",
		Do: engine.Func(func(x *engine.Ctx) error {
			rel, err := x.Expand(rel)
			if err != nil {
				return err
			}
			return CreateEmptyFile(x, rel, x.Value(recipientValue))
		}),
	}
}

// CreateEmptyFile creates the empty file rel in the worktree (the value work),
// encrypted to the recipients (comma-separated) and to the recovery recipient,
// or both recovery recipients while a move to a new one is in progress.
func CreateEmptyFile(x *engine.Ctx, rel, recipients string) error {
	tmp, err := os.CreateTemp("", "fleetmgr-empty-*.yaml")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.WriteString("{}\n"); err != nil {
		return err
	}
	tmp.Close()
	x.Values["recipients"] = recipients + "," + RecoveryList(x)
	res, err := cmd("sops", "--encrypt", "--age", "{{.recipients}}", "--input-type", "yaml", "--output-type", "yaml",
		tmp.Name()).Quiet().OK("encrypted").Run(x)
	if err != nil {
		return fmt.Errorf("could not create %s: %w", rel, err)
	}
	if x.Options.DryRun {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(in(x, rel)), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(in(x, rel), []byte(strings.TrimRight(res.Stdout, "\n")+"\n"), 0o644); err != nil {
		return err
	}
	x.UI.OK("wrote " + rel)
	return nil
}

// Commit adds paths (templated; "{{.files}}" expands to one per line) in the
// worktree and commits them with message, on the host's branch.
func Commit(message string, paths ...string) engine.Step {
	return engine.Step{
		Title: "Commit",
		Why:   "Signed with your key, if this checkout signs; hosts accept only signed commits. Push the branch afterwards.",
		Do: engine.Func(func(x *engine.Ctx) error {
			args := []string{"add"}
			for _, p := range paths {
				e, err := x.Expand(p)
				if err != nil {
					return err
				}
				args = append(args, strings.Fields(e)...)
			}
			if _, err := cmd("git", args...).Run(x); err != nil {
				return err
			}
			msg, err := x.Expand(message)
			if err != nil {
				return err
			}
			_, err = cmd("git", "commit", "-q", "-m", msg).OK("committed: " + msg).After(func(x *engine.Ctx) error {
				x.Settled()
				branch := WorkBranch(x)
				x.Kept("push "+branch, "the commit “"+msg+"” on "+branch+" in {{.repo}}, not pushed yet (git -C {{.repo}} push origin "+branch+")")
				return nil
			}).Run(x)
			return err
		}),
	}
}

// PushBranch pushes the host's branch, and drops the note that it is not.
func PushBranch() *engine.Command {
	return repoCmd("git", "push", "origin", "host/{{.host}}").After(func(x *engine.Ctx) error {
		x.Kept("push host/"+x.Value("host"), "")
		return Pushed(x, "host/"+x.Value("host"))
	})
}

// PushWork pushes the branch the command worked on (WorkBranch), and drops
// the note that it is not pushed.
func PushWork() *engine.Command {
	return repoCmd("git", "push", "origin", "{{.branch}}").After(func(x *engine.Ctx) error {
		x.Kept("push "+WorkBranch(x), "")
		return Pushed(x, WorkBranch(x))
	})
}

// JSON encodes s as a JSON string for sops set: trailing newlines dropped, as
// a shell's $(cat) drops them.
func JSON(s string) string {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(strings.TrimRight(s, "\n"))
	return strings.TrimRight(b.String(), "\n")
}

// Set sets one key of an encrypted file in the worktree from a value, passed
// on stdin so it never appears in a process listing.
func Set(file, key, value, note string) *engine.Command {
	return cmd("sops", "set", "--value-stdin", file, `["`+key+`"]`).StdinFrom(value).StdinNote(note)
}

// signersOutsideCheckout prints "inside FILE" when git's
// gpg.ssh.allowedSignersFile lies inside a git checkout, where a pushed commit
// could add the key that signs it; fleetmgr setup points it at your own copy
// (fleetmgr trust signers). It goes by what rev-parse prints, not by its exit
// status: in a folder git finds a bare repository from, such as a home whose
// .git points at a bare dotfiles repository, it prints false and exits 0, and
// the folder is no checkout.
const signersOutsideCheckout = `f="$(git config --get gpg.ssh.allowedSignersFile)" || exit 0
case "$f" in \~/*) f="$HOME/${f#\~/}" ;; esac
case "$f" in /*) ;; *) f="$(git rev-parse --show-toplevel)/$f" ;; esac
if [ "$(git -C "$(dirname "$f")" rev-parse --is-inside-work-tree 2>/dev/null)" = true ]; then echo "inside $f"; fi`
