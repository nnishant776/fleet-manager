package flows

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/engine"
	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/secrets"
)

// fleetmgr secrets recovery rotate and finish move the recovery identity to a
// new, post-quantum key, in two runs, never leaving a file that no recovery
// identity you hold opens: internal/secrets/recovery.go says how the move in
// progress is recorded. Hosts take no part. They open their files with their
// own keys, which stay, and take the re-encrypted files at their next sync.

// recoveryIdentityInput is the identity that moves: rotate puts the new one
// in its place, and finish opens the files with it.
var recoveryIdentityInput = engine.Input{
	Name:    "recovery",
	Prompt:  "Recovery identity",
	Help:    "Your passphrase-encrypted age identity (age -p); ~/.fleet/recovery.age by default",
	Default: secrets.RecoveryInput.Default,
}

// SecretsRecoveryRotate starts the move to a new recovery key.
var SecretsRecoveryRotate = &engine.Flow{
	Path:  []string{"secrets", "recovery", "rotate"},
	Title: "Move the recovery key to a new, post-quantum one",
	Short: "Make a new post-quantum recovery identity, and add it to every file beside the old one",
	Long: "Makes a new post-quantum recovery identity (age-keygen -pq) in memory, writes it passphrase-protected\n" +
		"beside the old one (recovery-new.age), and opens it again to check it. With --backup it writes a second\n" +
		"copy there, checked the same way. Then it adds the new key's recipient to every file on every host's\n" +
		"branch and on the branch of each user a host lists, keeping every recipient a file has, checks that every\n" +
		"file opens with the new identity alone, and pushes the branches after asking. Only then does the new\n" +
		"identity take the old one's place; the old one is kept beside it (recovery-classic.age) until fleetmgr\n" +
		"secrets recovery finish removes the old key from every file. Until then every file opens with either.\n" +
		"Hosts take no part: they open their files with their own keys. The branch of a user no host lists is\n" +
		"left as it is, since no host reads it. A run that stops carries on, with the new identity it made, when\n" +
		"run again. Your passphrases: the old one once, the new one twice and once more to check it.",
	Example: "  fleetmgr secrets recovery rotate\n  fleetmgr secrets recovery rotate --backup /media/stick/recovery.age",
	Inputs: []engine.Input{
		secrets.RepoInput, recoveryIdentityInput,
		{Name: "backup", Prompt: "A backup copy of the new identity", Optional: true,
			Help: "A file for a second passphrase-protected copy of the new identity, written and checked, such as one on a USB stick; none by default"},
	},
	Needs: []string{"git", "sops", "age", "age-keygen", "env"},
	Steps: []engine.Step{
		secrets.Open(true),
		{
			Title: "See where the move stands",
			Why: "A move already in progress is finished with fleetmgr secrets recovery finish, not started again. A new identity an earlier run of this made, " +
				"recovery-new.age, is carried on with, so that no file gains a key nobody keeps. Origin is fetched, so that no branch is left out.",
			Do: engine.Func(rotateStart),
		},
		{
			Title: "Unlock your recovery identity",
			Why: "The one that opens every file today, which must be the one recovery.pub names: sops adds the new key to each file with it. " +
				"Decrypted into this run's memory only; age asks for its passphrase.",
			Do: engine.Func(unlockOldRecovery),
		},
		{
			Title: "Make the new recovery identity",
			Why: "A post-quantum key (age-keygen -pq), made in memory and written straight into {{.new_path}}, behind a passphrase age asks for twice; " +
				"it never touches the disk in clear. The file is opened again, with that passphrase, and must hold the same key.",
			When: func(x *engine.Ctx) (bool, string) {
				if x.Value("resume_new") == "true" {
					return false, "an earlier run made it: " + x.Value("new_path")
				}
				return true, ""
			},
			Do: engine.Func(makeNewRecovery),
		},
		{
			Title: "Open the new recovery identity an earlier run made",
			Why:   "{{.new_path}} holds it; age asks for the passphrase you gave it.",
			When: func(x *engine.Ctx) (bool, string) {
				if x.Value("resume_new") != "true" {
					return false, "this run made it"
				}
				return true, ""
			},
			Do: engine.Func(reopenNewRecovery),
		},
		{
			Title: "Write the backup copy",
			Why:   "A second copy of the new identity, in the file --backup names, behind a passphrase, opened again and checked like the first. One there already must hold the same key.",
			When: func(x *engine.Ctx) (bool, string) {
				if x.Value("backup") == "" {
					return false, "no --backup given"
				}
				return true, ""
			},
			Do: engine.Func(writeRecoveryBackup),
		},
		{
			Title: "Add the new recovery key to every file",
			Why: "On every host's branch and the branch of each user a host lists, each file encrypted with sops gains the new key's recipient, and keeps every one it has, the old recovery key's too. " +
				"A file that names the new key already is left alone. One commit per branch, signed, in a temporary worktree.",
			Do: engine.Func(addNewRecoveryKey),
		},
		{
			Title: "Check every file opens with the new identity alone",
			Why:   "Before anything is pushed: each file is decrypted, to nowhere, with the new identity and no other key sops could find.",
			Do:    engine.Func(checkNewRecoveryOpens),
		},
		{
			Title: "Push the branches",
			Why:   "All at once (--atomic): a host takes its branch and its users' branches as one. Hosts open the files with their own keys, as before.",
			Do:    engine.Func(pushMovedBranches),
		},
		{
			Title: "Put the new identity in place",
			Why: "{{.recovery}} becomes the new identity, and the old one moves beside it, to {{.previous_path}}. " +
				"The new recipient is cached for the next commands, and the old one too, until finish: new files are encrypted to both.",
			Do: engine.Func(placeNewRecovery),
		},
		{
			Title: "Next",
			Why:   "The old key comes out of the files only once you have kept a copy of the new identity.",
			Do: engine.Show("Every file now opens with your new recovery identity, {{.recovery}}, and with the old one, now\n" +
				"{{.previous_path}}. Keep a copy of the new one, with its passphrase, where you keep such things. Then run\n" +
				"  fleetmgr secrets recovery finish\n" +
				"which removes the old key from every file."),
		},
	},
}

// SecretsRecoveryFinish ends the move to a new recovery key.
var SecretsRecoveryFinish = &engine.Flow{
	Path:  []string{"secrets", "recovery", "finish"},
	Title: "Finish moving the recovery key",
	Short: "Remove the previous recovery key from every file, once the new one opens them all",
	Long: "For a move that fleetmgr secrets recovery rotate started. It opens your new recovery identity and checks that it\n" +
		"opens every file alone, on every host's branch and the branch of each user a host lists; then it removes the previous recovery key from every\n" +
		"file, checks that none names it and that each still opens with the new identity, and pushes the branches\n" +
		"after asking. The previous identity then opens no file, and the move ends. The file holding the previous\n" +
		"identity is left for you to delete.",
	Example: "  fleetmgr secrets recovery finish",
	Inputs:  []engine.Input{secrets.RepoInput, recoveryIdentityInput},
	Needs:   []string{"git", "sops", "age", "age-keygen", "env"},
	Steps: []engine.Step{
		secrets.Open(true),
		{
			Title: "Check a move is in progress",
			Why:   "fleetmgr secrets recovery rotate starts one, and records the previous key until this ends it. Origin is fetched, so that no branch is left out.",
			Do:    engine.Func(finishStart),
		},
		{
			Title: "Unlock your new recovery identity",
			Why:   "{{.recovery}}, which must be the identity rotate put in place. Decrypted into this run's memory only; age asks for its passphrase.",
			Do:    engine.Func(unlockNewRecovery),
		},
		{
			Title: "Check every file opens with the new identity alone",
			Why:   "Before the previous key goes: a file the new identity cannot open would be left to the host alone.",
			Do:    engine.Func(checkNewRecoveryOpens),
		},
		{
			Title: "Remove the previous recovery key from every file",
			Why:   "On every host's branch and the branch of each user a host lists, each file that names it. One commit per branch, signed, in a temporary worktree.",
			Do:    engine.Func(removePreviousRecoveryKey),
		},
		{
			Title: "Check no file names the previous key",
			Why:   "And that each still opens with the new identity alone.",
			Do:    engine.Func(checkPreviousRecoveryGone),
		},
		{
			Title: "Push the branches",
			Why:   "All at once (--atomic): a host takes its branch and its users' branches as one.",
			Do:    engine.Func(pushMovedBranches),
		},
		{
			Title: "End the move",
			Why:   "The previous key is no longer cached: new files are encrypted to the new recovery key alone.",
			Do:    engine.Func(endRecoveryMove),
		},
	},
}

// rotateStart sees where the move stands: none in progress, or one an
// earlier run of rotate left before the new identity took the old one's
// place; it refuses a move rotate finished already, and fetches origin.
func rotateStart(x *engine.Ctx) error {
	recovery := x.Value("recovery")
	if recovery == "" {
		return errors.New("give your recovery identity with --recovery: the file the new identity takes the place of")
	}
	newPath := secrets.NewIdentityPath(recovery)
	old := x.Value("recovery_pub")
	if p := x.Value("recovery_prev"); p != "" {
		old = p
	}
	prevPath := secrets.PreviousIdentityPath(recovery, old)
	x.Values["new_path"], x.Values["previous_path"], x.Values["old_recipient"] = newPath, prevPath, old
	x.Values["old_identity"] = recovery
	resume := fileExists(newPath)
	switch {
	case x.Value("recovery_prev") != "" && !resume:
		return errors.New("a move to a new recovery key is in progress already: keep a copy of " + recovery +
			", then run fleetmgr secrets recovery finish, which removes the previous key from every file")
	case resume && !fileExists(recovery) && fileExists(prevPath):
		// An earlier run stopped between the two moves of placeNewRecovery.
		x.Values["old_identity"] = prevPath
	case !fileExists(recovery):
		return errors.New("no recovery identity at " + recovery + ": give it with --recovery")
	case fileExists(prevPath):
		return errors.New(prevPath + " is there from an earlier move: the old identity would take its place. " +
			"Delete it once no file names its key (fleetmgr host check reports one that does), or move it away, then run this again")
	}
	if b := x.Value("backup"); b != "" && (b == recovery || b == newPath || b == prevPath) {
		return errors.New("--backup must be another file than " + b + ", which the move uses")
	}
	if resume {
		x.Values["resume_new"] = "true"
		x.UI.OK("an earlier run made the new identity, " + newPath + ": this run carries on with it")
	} else {
		x.UI.OK("no move is in progress: this starts one")
	}
	return freshBranches(x)
}

// finishStart checks rotate started a move and put the new identity in place,
// and fetches origin.
func finishStart(x *engine.Ctx) error {
	recovery := x.Value("recovery")
	if recovery == "" {
		return errors.New("give your recovery identity with --recovery: the new one, which rotate put in place")
	}
	prev, err := secrets.ReadPreviousRecoveryRecipient()
	if err != nil {
		return err
	}
	switch {
	case prev == "":
		return errors.New("no move to a new recovery key is in progress: fleetmgr secrets recovery rotate starts one")
	case prev == x.Value("recovery_pub") || fileExists(secrets.NewIdentityPath(recovery)):
		return errors.New("rotate did not finish putting the new identity in place: run fleetmgr secrets recovery rotate again, which carries on")
	}
	x.Values["new_recipient"] = x.Value("recovery_pub")
	x.Values["previous_path"] = secrets.PreviousIdentityPath(recovery, prev)
	x.UI.OK("the move from " + secrets.ShortRecipient(prev) + " to " + secrets.ShortRecipient(x.Value("recovery_pub")) + " is in progress")
	return freshBranches(x)
}

// freshBranches fetches origin, and refuses a local host's or user's branch
// that origin has moved past: a file only origin has would be left out of
// the move.
func freshBranches(x *engine.Ctx) error {
	if _, err := repoGit("fetch", "-q", "origin").ReadOnly().OK("fetched origin").Run(x); err != nil {
		return err
	}
	branches, left, err := moveBranches(x)
	if err != nil {
		return err
	}
	for _, b := range left {
		x.UI.Note(b + ": no host lists " + strings.TrimPrefix(b, "user/") + ", so no host reads this branch, and the move leaves it as it is. " +
			"Delete it once you no longer need it (git -C " + x.Value("repo") + " push origin --delete " + b + ").")
	}
	for _, b := range branches {
		if !strings.HasPrefix(b.Ref, "refs/heads/") {
			continue
		}
		behind, ahead, err := aheadBehind(x, b.Name)
		if err != nil {
			return err
		}
		if behind > 0 {
			return fmt.Errorf("%s in %s is behind origin's: bring it up to date (git -C %s merge --ff-only, on it), or delete it if it holds nothing unpushed, then run this again",
				b.Name, x.Value("repo"), x.Value("repo"))
		}
		if ahead > 0 {
			// The move pushes its own commits; it must not push other work
			// along with them.
			base := "refs/remotes/origin/" + b.Name + ".."
			if _, err := engine.Silently(x, nil, "git", "-C", x.Value("repo"), "rev-parse", "--verify", "-q", "refs/remotes/origin/"+b.Name); err != nil {
				base = ""
			}
			subjects, err := engine.Silently(x, nil, "git", "-C", x.Value("repo"), "log", "--format=%s", base+"refs/heads/"+b.Name)
			if err != nil {
				return err
			}
			for _, s := range strings.Split(subjects, "\n") {
				if s != rotateMessage && s != finishMessage {
					return fmt.Errorf("%s in %s has commits origin has not, such as “%s”: push them first (git -C %s push origin %s), then run this again",
						b.Name, x.Value("repo"), s, x.Value("repo"), b.Name)
				}
			}
		}
	}
	x.UI.OK(strconv.Itoa(len(branches)) + " branches of hosts and users")
	return nil
}

// moveBranches are the branches the move covers: every host's, and the branch
// of each user a host lists. The branch of a user no host lists is left as it
// is: no host reads it, fleetmgr secrets user-retire leaves it on origin for you
// to delete, and its newest commit may be signed by the user's own key, which
// no host file vouches for any more. The hosts' files list users in clear.
func moveBranches(x *engine.Ctx) (kept []secrets.MoveBranch, left []string, err error) {
	all, err := secrets.MoveBranches(x)
	if err != nil {
		return nil, nil, err
	}
	listed := map[string]bool{}
	for _, b := range all {
		host, ok := strings.CutPrefix(b.Name, "host/")
		if !ok {
			continue
		}
		doc, err := engine.Silently(x, nil, "git", "-C", x.Value("repo"), "show", b.Ref+":hosts/"+host+".yaml")
		if err != nil {
			return nil, nil, fmt.Errorf("%s has no hosts/%s.yaml", b.Name, host)
		}
		users, err := secrets.ListedUsers(doc)
		if err != nil {
			return nil, nil, fmt.Errorf("hosts/%s.yaml on %s: %w", host, b.Name, err)
		}
		for _, u := range users {
			listed[u] = true
		}
	}
	for _, b := range all {
		if b.User != "" && !listed[b.User] {
			left = append(left, b.Name)
		} else {
			kept = append(kept, b)
		}
	}
	return kept, left, nil
}

// aheadBehind counts the commits origin's branch has that the local one has
// not, and the other way round; a branch only one side has counts as all
// behind or all ahead.
func aheadBehind(x *engine.Ctx, branch string) (behind, ahead int, err error) {
	if _, err := engine.Silently(x, nil, "git", "-C", x.Value("repo"), "rev-parse", "--verify", "-q", "refs/remotes/origin/"+branch); err != nil {
		return 0, 1, nil
	}
	out, err := engine.Silently(x, nil, "git", "-C", x.Value("repo"), "rev-list", "--left-right", "--count", "refs/remotes/origin/"+branch+"...refs/heads/"+branch)
	if err != nil {
		return 0, 0, err
	}
	f := strings.Fields(out)
	if len(f) != 2 {
		return 0, 0, fmt.Errorf("git rev-list --count printed %q", out)
	}
	behind, _ = strconv.Atoi(f[0])
	ahead, _ = strconv.Atoi(f[1])
	return behind, ahead, nil
}

// postQuantumHow says how a new recovery identity is post-quantum.
const postQuantumHow = "age-keygen -pq makes one: is age 1.3 or later on PATH?"

// recipientOf derives the recipient of the identity in the value from, into
// the value new_recipient, and checks it is post-quantum and new.
func recipientOf(x *engine.Ctx, from string) error {
	res, err := engine.Cmd("age-keygen", "-y").StdinFrom(from).StdinNote("the new identity").ReadOnly().Quiet().
		OK("its recipient").Run(x)
	if err != nil {
		return err
	}
	r := firstLine(res.Stdout)
	if !secrets.IsPostQuantum(r) {
		return fmt.Errorf("the new recovery identity is a classic key, %s, not a post-quantum one, age1pq1…: %s", secrets.ShortRecipient(r), postQuantumHow)
	}
	if r == x.Value("old_recipient") {
		return errors.New("the new recovery identity is the old one")
	}
	x.Values["new_recipient"] = r
	x.UI.OK("the new recipient is " + secrets.ShortRecipient(r))
	return nil
}

// writeIdentity writes the identity in the value from to path behind a
// passphrase age asks for, then opens it again and checks it holds the same
// key; a file that does not is removed.
func writeIdentity(x *engine.Ctx, from, path string) error {
	x.Values["write_path"] = path
	if _, err := engine.Cmd("sh", "-c", `umask 077 && mkdir -p "$(dirname "$1")" && age -p -o "$1"`, "sh", "{{.write_path}}").
		StdinFrom(from).StdinNote("the new identity").Prompts().OK("written to {{.write_path}}").Run(x); err != nil {
		return err
	}
	if x.Options.DryRun {
		return nil
	}
	return sameIdentityIn(x, from, path)
}

// sameIdentityIn opens path, age asking for its passphrase, and checks it
// holds the identity in the value from; a file that does not is removed.
func sameIdentityIn(x *engine.Ctx, from, path string) error {
	x.Values["write_path"] = path
	_, err := engine.Cmd("age", "-d", "{{.write_path}}").ReadOnly().Prompts().Quiet().CaptureSecret("identity_check").
		OK("opened again").Run(x)
	defer delete(x.Values, "identity_check")
	if err != nil {
		return err
	}
	if !secrets.SameIdentity(x.Value("identity_check"), x.Value(from)) {
		_ = os.Remove(path)
		return errors.New(path + " does not hold the new identity; it is removed, and nothing else changed: run this again")
	}
	x.UI.OK(path + " holds the new identity")
	return nil
}

func makeNewRecovery(x *engine.Ctx) error {
	if _, err := engine.Cmd("age-keygen", "-pq").ReadOnly().Quiet().CaptureSecret("new_identity").OK("made, in memory only").Run(x); err != nil {
		return err
	}
	if err := recipientOf(x, "new_identity"); err != nil {
		return err
	}
	return writeIdentity(x, "new_identity", x.Value("new_path"))
}

func reopenNewRecovery(x *engine.Ctx) error {
	if _, err := engine.Cmd("age", "-d", "{{.new_path}}").ReadOnly().Prompts().Quiet().CaptureSecret("new_identity").
		OK("opened").Run(x); err != nil {
		return err
	}
	return recipientOf(x, "new_identity")
}

func writeRecoveryBackup(x *engine.Ctx) error {
	b := x.Value("backup")
	if fileExists(b) {
		if x.Options.DryRun {
			x.UI.Skip("dry run: " + b + " would be opened and checked")
			return nil
		}
		x.UI.OK(b + " is there already: it must hold the new identity")
		return sameIdentityIn(x, "new_identity", b)
	}
	return writeIdentity(x, "new_identity", b)
}

// unlockIdentity opens the identity file in the value file, age asking for its
// passphrase, into the value into, and checks its recipient is want: what a
// wrong file would do is refused before anything changes.
func unlockIdentity(x *engine.Ctx, file, into, want, what string) error {
	if _, err := engine.Cmd("age", "-d", "{{."+file+"}}").ReadOnly().Prompts().Quiet().CaptureSecret(into).
		OK("unlocked for this run").Run(x); err != nil {
		return err
	}
	res, err := engine.Cmd("age-keygen", "-y").StdinFrom(into).StdinNote("the identity").ReadOnly().Quiet().
		OK("its recipient").Run(x)
	if err != nil {
		return err
	}
	if r := firstLine(res.Stdout); r != want {
		return fmt.Errorf("%s is not %s: its recipient is %s, and %s", x.Value(file), what, secrets.ShortRecipient(r), secrets.ShortRecipient(want))
	}
	secrets.UseIdentityForSops(x, x.Value(into))
	return nil
}

// unlockOldRecovery opens the identity that opens every file today.
func unlockOldRecovery(x *engine.Ctx) error {
	return unlockIdentity(x, "old_identity", "old_key", x.Value("old_recipient"),
		"the recovery identity your files are encrypted to, which recovery.pub names")
}

// unlockNewRecovery opens the identity rotate put in place, which must be the
// one the move is to, and makes it the one sops decrypts with.
func unlockNewRecovery(x *engine.Ctx) error {
	return unlockIdentity(x, "recovery", "new_identity", x.Value("new_recipient"), "the identity the move is to")
}

// planned is a branch of the move and the files a step changes on it.
type planned struct {
	branch secrets.MoveBranch
	files  []string
}

// planFiles verifies each branch's tip, as every command does before it
// builds on one, and lists the files of each that need the change.
func planFiles(x *engine.Ctx, needs func(secrets.EncryptedFile) bool) ([]planned, int, error) {
	branches, _, err := moveBranches(x)
	if err != nil {
		return nil, 0, err
	}
	var plan []planned
	total := 0
	for _, b := range branches {
		if b.User == "" {
			err = secrets.VerifyTip(x, b.Ref)
		} else {
			var key string
			if key, err = secrets.UserSigningKey(x, b.User); err == nil {
				err = secrets.VerifyUserTip(x, b.Ref, b.User, key)
			}
		}
		if err != nil {
			return nil, 0, err
		}
		files, err := secrets.EncryptedFiles(x, b.Ref)
		if err != nil {
			return nil, 0, err
		}
		p := planned{branch: b}
		for _, f := range files {
			if needs(f) {
				p.files = append(p.files, f.Path)
			}
		}
		x.UI.OK(fmt.Sprintf("%s: %s, %d to change", b.Name, plural(len(files), "file"), len(p.files)))
		total += len(p.files)
		plan = append(plan, p)
	}
	return plan, total, nil
}

// changeFiles runs sops rotate with args on each planned file, and commits
// each branch with message, once you approve the whole change.
func changeFiles(x *engine.Ctx, plan []planned, total int, question, message string, args ...string) error {
	if total == 0 {
		return nil
	}
	ok, err := x.Approve(question)
	if err != nil || !ok {
		return err
	}
	// One question for the whole change, not one per command.
	defer func(yes bool) { x.Options.Yes = yes }(x.Options.Yes)
	x.Options.Yes = true
	for _, p := range plan {
		if len(p.files) == 0 {
			continue
		}
		branch := p.branch.Name
		dir, err := secrets.WorktreeAt(x, branch, p.branch.Ref)
		if err != nil {
			return err
		}
		x.Values["work"] = dir
		for _, f := range p.files {
			a := append(append([]string{"rotate", "-i"}, args...), f)
			if _, err := engine.Cmd("sops", a...).In("{{.work}}").OK(f).Run(x); err != nil {
				return err
			}
		}
		if _, err := engine.Cmd("git", append([]string{"add", "--"}, p.files...)...).In("{{.work}}").Quiet().Run(x); err != nil {
			return err
		}
		if _, err := engine.Cmd("git", "commit", "-q", "-m", message).In("{{.work}}").OK("committed on " + branch + ": " + message).Run(x); err != nil {
			return err
		}
		x.Kept("push "+branch, "the commit “"+message+"” on "+branch+" in {{.repo}}, not pushed yet (git -C {{.repo}} push origin "+branch+")")
		if err := secrets.CloseWorktree(x, branch, dir); err != nil {
			return err
		}
	}
	return nil
}

func addNewRecoveryKey(x *engine.Ctx) error {
	newKey := x.Value("new_recipient")
	plan, total, err := planFiles(x, func(f secrets.EncryptedFile) bool { return !slices.Contains(f.Recipients, newKey) })
	if err != nil {
		return err
	}
	if total == 0 {
		x.UI.OK("every file names the new recovery key already")
		return nil
	}
	return changeFiles(x, plan, total, fmt.Sprintf("Add the new recovery key to %s?", plural(total, "file")),
		rotateMessage, "--add-age", "{{.new_recipient}}")
}

func removePreviousRecoveryKey(x *engine.Ctx) error {
	prev := x.Value("recovery_prev")
	plan, total, err := planFiles(x, func(f secrets.EncryptedFile) bool { return slices.Contains(f.Recipients, prev) })
	if err != nil {
		return err
	}
	if total == 0 {
		x.UI.OK("no file names the previous recovery key")
		return nil
	}
	return changeFiles(x, plan, total, fmt.Sprintf("Remove the previous recovery key from %s?", plural(total, "file")),
		finishMessage, "--rm-age", "{{.recovery_prev}}")
}

// checkFiles checks every file of every branch with check, and fails naming
// each that does not pass.
func checkFiles(x *engine.Ctx, check func(b secrets.MoveBranch, f secrets.EncryptedFile) error) (int, error) {
	branches, _, err := moveBranches(x)
	if err != nil {
		return 0, err
	}
	var problems []string
	n := 0
	for _, b := range branches {
		files, err := secrets.EncryptedFiles(x, b.Ref)
		if err != nil {
			return 0, err
		}
		for _, f := range files {
			n++
			if err := check(b, f); err != nil {
				problems = append(problems, err.Error())
			}
		}
	}
	if len(problems) > 0 {
		return n, errors.New(strings.Join(problems, "; "))
	}
	return n, nil
}

func checkNewRecoveryOpens(x *engine.Ctx) error {
	if x.Options.DryRun {
		x.UI.Skip("dry run: nothing was changed to check")
		return nil
	}
	newKey, identity := x.Value("new_recipient"), x.Value("new_identity")
	n, err := checkFiles(x, func(b secrets.MoveBranch, f secrets.EncryptedFile) error {
		if !slices.Contains(f.Recipients, newKey) {
			return fmt.Errorf("%s on %s does not name the new recovery key", f.Path, b.Name)
		}
		return secrets.OpensWith(x, b.Ref, f.Path, identity)
	})
	if err != nil {
		return err
	}
	x.UI.OK(fmt.Sprintf("%s open with it alone", plural(n, "file")))
	return nil
}

func checkPreviousRecoveryGone(x *engine.Ctx) error {
	if x.Options.DryRun {
		x.UI.Skip("dry run: nothing was changed to check")
		return nil
	}
	prev, newKey, identity := x.Value("recovery_prev"), x.Value("new_recipient"), x.Value("new_identity")
	n, err := checkFiles(x, func(b secrets.MoveBranch, f secrets.EncryptedFile) error {
		switch {
		case slices.Contains(f.Recipients, prev):
			return fmt.Errorf("%s on %s still names the previous recovery key", f.Path, b.Name)
		case !slices.Contains(f.Recipients, newKey):
			return fmt.Errorf("%s on %s does not name the new recovery key", f.Path, b.Name)
		}
		return secrets.OpensWith(x, b.Ref, f.Path, identity)
	})
	if err != nil {
		return err
	}
	x.UI.OK(fmt.Sprintf("none of %s names it, and each opens with the new identity alone", plural(n, "file")))
	return nil
}

// pushMovedBranches pushes, in one atomic push, every branch of the move that
// has commits origin has not: this run's, or those of an earlier run that
// stopped before its push.
func pushMovedBranches(x *engine.Ctx) error {
	branches, _, err := moveBranches(x)
	if err != nil {
		return err
	}
	var push []string
	for _, b := range branches {
		if !strings.HasPrefix(b.Ref, "refs/heads/") {
			continue
		}
		behind, ahead, err := aheadBehind(x, b.Name)
		if err != nil {
			return err
		}
		switch {
		case ahead > 0 && behind > 0:
			return fmt.Errorf("%s in %s and origin's have both moved on: bring them together, then run this again", b.Name, x.Value("repo"))
		case ahead > 0:
			push = append(push, b.Name)
		}
	}
	if len(push) == 0 {
		x.UI.OK("every branch is as origin has it: nothing to push")
		return nil
	}
	args := append([]string{"push", "--atomic", "origin"}, push...)
	_, err = repoGit(args...).OK("pushed " + strings.Join(push, ", ")).After(func(x *engine.Ctx) error {
		for _, b := range push {
			x.Kept("push "+b, "")
			if err := secrets.Pushed(x, b); err != nil {
				return err
			}
		}
		return nil
	}).Run(x)
	return err
}

// placeNewRecovery puts the new identity in the old one's place, and records
// the move: recovery-previous.pub first, then recovery.pub, then the files,
// so that a run stopped anywhere in between is carried on by the next.
func placeNewRecovery(x *engine.Ctx) error {
	recovery, newPath, prevPath := x.Value("recovery"), x.Value("new_path"), x.Value("previous_path")
	if x.Options.DryRun {
		x.UI.Skip("dry run: " + recovery + " would become the new identity, and the old one " + prevPath)
		return nil
	}
	ok, err := x.Approve("Put the new identity in place of " + recovery + "?")
	if err != nil || !ok {
		return err
	}
	prevCache, err := secrets.PreviousRecoveryCache()
	if err != nil {
		return err
	}
	cache, err := secrets.RecoveryCache()
	if err != nil {
		return err
	}
	if !fileExists(prevCache) {
		if err := replaceFile(prevCache, x.Value("old_recipient")+"\n"); err != nil {
			return err
		}
	}
	if err := replaceFile(cache, x.Value("new_recipient")+"\n"); err != nil {
		return err
	}
	x.UI.OK("cached the new recipient, and the previous one until finish")
	if fileExists(recovery) {
		if fileExists(prevPath) {
			return errors.New(prevPath + " is there already: move it away, then run this again")
		}
		if err := os.Rename(recovery, prevPath); err != nil {
			return err
		}
		x.UI.OK("the old identity is now " + prevPath)
	}
	if err := os.Rename(newPath, recovery); err != nil {
		return err
	}
	x.UI.OK(recovery + " is the new identity")
	return nil
}

// replaceFile writes content to path through a temporary file beside it and a
// rename, so that a run stopped half way leaves the old file whole, and a
// read-only file is replaced like any other.
func replaceFile(path, content string) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+"-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.WriteString(content); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Chmod(0o644); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

// endRecoveryMove forgets the previous key, and says the file of the
// previous identity can go.
func endRecoveryMove(x *engine.Ctx) error {
	if x.Options.DryRun {
		x.UI.Skip("dry run: the previous key would no longer be cached")
		return nil
	}
	p, err := secrets.PreviousRecoveryCache()
	if err != nil {
		return err
	}
	if err := os.Remove(p); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	x.UI.OK("the move is done: files are encrypted to your new recovery key alone")
	if prev := x.Value("previous_path"); fileExists(prev) {
		x.UI.Note("The previous identity, " + prev + ", opens no file now. Delete it when you are ready: rm " + prev)
	}
	return nil
}

// The subjects of the move's commits, one per branch for each run.
const (
	rotateMessage = "recovery-rotate: add the new recovery key"
	finishMessage = "recovery-finish: remove the previous recovery key"
)
