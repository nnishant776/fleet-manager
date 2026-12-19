package flows

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/agekey"
	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/engine"
	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/enrollment"
	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/fleetmgr"
	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/secrets"
)

// A host moves to a new, post-quantum age key without ever holding a file it
// cannot open: fleetmgr-secrets-sync rekey (lib/secrets-sync.nix) puts the new
// key before the old one in the host's key file, the host's files are
// re-encrypted to the new key and synced, and only once the host has shown
// that every file opens with the new key alone, in the snapshot it uses and in
// every snapshot its sync keeps as a way back, does rekey --finish drop the
// old one. Every host-side step runs here, over SSH, as support.

// rekeyStateDir is where a host keeps its identity, as fleetmgr host enroll
// has it.
const rekeyStateDir = "/var/lib/fleet"

// rekeyAppliedFile is where the host's sync (fleet/sync.nix) records the
// snapshot the running system was last activated with, as snapshots/<name>.
const rekeyAppliedFile = "/var/lib/fleet-sync/secrets-applied"

// rekeyOnHost is the host's fleetmgr-secrets-sync rekey, as root, with args.
func rekeyOnHost(args string) string {
	return "sudo -n fleetmgr-secrets-sync rekey --state " + rekeyStateDir + " --host {{.host}}" + args
}

// rekeyTrouble explains a host whose fleetmgr-secrets-sync predates rekey.
func rekeyTrouble(r engine.Result) string {
	if why := fleetmgr.SSHTrouble("{{.user}}")(r); why != "" {
		return why
	}
	if strings.Contains(r.Stderr, "unknown command 'rekey'") {
		return "{{.host}}'s fleetmgr-secrets-sync has no rekey yet: pin a fleet-manager that has it in the inventory (fleetmgr inventory pin), " +
			"let {{.host}} switch to it (fleetmgr host sync {{.host}}), then run this again"
	}
	return ""
}

// rekeyLoginProbe logs in anew and asks sudo for root.
var rekeyLoginProbe = engine.Probe{
	What: "a new login as {{.user}} on {{.host}}, and sudo",
	Cmd:  fleetmgr.FreshLogin("sudo -n id -u"),
	Expect: func(out string) (string, error) {
		if strings.TrimSpace(out) != "0" {
			return "", errors.New("sudo did not give root: " + out)
		}
		return "logged in, and sudo gives root", nil
	},
}

// HostRekey moves a host to a new, post-quantum key.
var HostRekey = &engine.Flow{
	Path:  []string{"host", "rekey"},
	Title: "Move a host to a new, post-quantum key",
	Short: "Give an enrolled host a new, post-quantum age key over SSH, never leaving it a file it cannot open",
	Long: "Moves an enrolled host to a new age key, made on the host with age-keygen -pq,\n" +
		"logging in as support with nothing forwarded. The host keeps its old key until\n" +
		"it has shown that every file of its secrets opens with the new key alone.\n\n" +
		"It checks the host first: support logs in, the checks of fleetmgr host check\n" +
		"pass, and every file of the host opens. Then fleetmgr-secrets-sync rekey makes\n" +
		"the new key on the host, beside the old one, and rewrites the enrollment file,\n" +
		"which is copied here over SSH and checked against the hash the host printed.\n" +
		"The host's files are re-encrypted to the new key, as fleetmgr secrets\n" +
		"host-rekey does, with the recovery recipient kept; the commit is signed and\n" +
		"the host's branch pushed after you confirm. The deploy keys and the bundle key\n" +
		"do not change, though a host that has no bundle key gets one. The\n" +
		"host syncs, a new support login and sudo are tested, and the host shows that\n" +
		"every file opens with the new key alone. The sync keeps the snapshot of the\n" +
		"secrets the host last started with, to go back to, so the host must also have\n" +
		"started with the new files, and its sync, run once more, must have dropped the\n" +
		"snapshots before them. Only then does fleetmgr-secrets-sync rekey --finish drop\n" +
		"the old key, and the login is tested once more. At the end it reports that\n" +
		"none of the host's files names the old key.\n\n" +
		"If a step fails, the old key is still on the host and every file still opens.\n" +
		"The same command, run again, carries on from where it stopped. A host whose\n" +
		"key is post-quantum already, with its files encrypted to it, is only checked.",
	Example: "  fleetmgr host rekey pi1\n  fleetmgr host rekey pi1 --address 192.0.2.10 --repo secrets",
	Args:    []string{"host"},
	Inputs:  append(fleetmgr.HostInputs(), secrets.RepoInput, secrets.RecoveryInput, inventoryInput),
	Needs:   []string{"ssh", "git", "sops", "age"},
	Steps: []engine.Step{
		cloneSync,
		signersCheck,
		hostReachStep,
		secrets.Open(true),
		secrets.ExistingBranch("host '{{.host}}' is not enrolled in the secrets repository: it has no key to move", true),
		{
			Title:    "Look at {{.host}}'s key",
			Why:      "fleetmgr-secrets-sync rekey --status says, changing nothing, whether a move is under way and which of the host's files open with which key. A run that stopped is carried on from where it stopped.",
			Required: true,
			Do:       engine.Func(engine.Method((*hostRekey).lookAtHostKey)),
		},
		{
			Title:    "Check {{.host}} first",
			Why:      "Nothing changes on a host that is not well: the checks of fleetmgr host check must pass, and every file of the host must open with the key it has today.",
			Required: true,
			Do: engine.Seq(hostConfigStep.Do, hostSecretsStep.Do, hostHealthStep.Do, engine.Func(func(x *engine.Ctx) error {
				return engine.State[hostRekey](x).filesOpen(x, false)
			})),
		},
		{
			Title: "Make the new key on {{.host}}",
			Why: "fleetmgr-secrets-sync rekey makes a post-quantum key and puts it before the old one in age.key, so that the host opens files sealed to either; the old key is also kept alone, as age.key.old. " +
				"It makes a bundle key if the host has none. It rewrites the enrollment file for the new key and prints the file's SHA-256. Run again, it reuses the key it made.",
			When: func(x *engine.Ctx) (bool, string) {
				switch {
				case engine.State[hostRekey](x).done:
					return false, "the move is done"
				case engine.State[hostRekey](x).status.Move == "dropped":
					return false, "the old key is out of age.key already; only its copy is left to remove"
				}
				return true, ""
			},
			Do: fleetmgr.OnHost(rekeyOnHost("")).Capture("enroll_sum").Explain(rekeyTrouble).
				Expect(func(r engine.Result) error {
					if !sha256Hex.MatchString(strings.TrimSpace(r.Stdout)) {
						return errors.New("the host printed no sha256 of its enrollment file: " + r.Stdout)
					}
					return nil
				}).
				After(func(x *engine.Ctx) error {
					x.Kept("rekey", "{{.host}} holds its new key beside the old one, and every file it has still opens; fleetmgr host rekey {{.host}} carries on from here")
					self := engine.State[hostRekey](x)
					if err := self.readStatus(x); err != nil {
						return err
					}
					st := self.status
					if st.Move != "pending" {
						return fmt.Errorf("after rekey, %s says the move is %s, not pending", x.Value("host"), st.Move)
					}
					x.Values["new_recipient"], x.Values["old_recipient"] = st.Recipient, st.Old
					return nil
				}).OK("the new key is on {{.host}}, before the old one"),
		},
		{
			Title: "Copy {{.host}}'s enrollment file",
			Why:   "Over SSH, then checked against the hash the host printed. It names the new key, the same deploy keys as the record on the host's branch, and the same bundle key when the record names one.",
			When: func(x *engine.Ctx) (bool, string) {
				if x.Value("enroll_sum") == "" {
					return false, "no new key was made in this run"
				}
				return true, ""
			},
			Do: engine.Func(copyRekeyEnrollment),
		},
		{
			Title: "Re-encrypt {{.host}}'s files to its new key",
			Why: "As fleetmgr secrets host-rekey does: in the host's own file and its users' files the old recipient is replaced by the new one, and the recovery recipient stays; the files of users the host lists are re-encrypted on their own branches. " +
				"The enrollment record is replaced, and the commit is signed. The deploy keys have not changed, so there is none to register.",
			When: func(x *engine.Ctx) (bool, string) {
				if engine.State[hostRekey](x).done {
					return false, "the move is done"
				}
				if x.Value("host_recipient") != x.Value("old_recipient") {
					return false, "hosts/" + x.Value("host") + ".yaml on " + x.Value("branch") + " is encrypted to the new key already"
				}
				return true, ""
			},
			Do: engine.Func(reencryptForRekey),
		},
		{
			Title: "Push the branches",
			Why:   "The branches of the users whose files were re-encrypted go first, then host/{{.host}}: the host fetches its branch on its next sync, which checks the commits are signed by an allowed key.",
			When:  rekeyUnpushed,
			Do:    engine.Func(engine.Method((*hostRekey).pushRekeyBranches)),
		},
		deliverPushedStep(func(x *engine.Ctx) ([]string, string) {
			if !engine.State[hostRekey](x).pushedHost {
				return nil, "host/" + x.Value("host") + " was not pushed in this run"
			}
			return []string{x.Value("host")}, ""
		}),
		{
			Title: "Sync {{.host}}",
			Why:   "As fleetmgr host sync does: the host fetches the re-encrypted files, which it opens with either key, and activates with them.",
			When: func(x *engine.Ctx) (bool, string) {
				if engine.State[hostRekey](x).done {
					return false, "the move is done"
				}
				return true, ""
			},
			Do: engine.Func(startHostSync),
		},
		{
			Title:    "Test {{.host}} with the new key",
			Why:      "A new support login must work, and sudo; the checks of fleetmgr host check must pass; and on the host, every file must open with the new key alone. Until all of that holds, the old key stays.",
			Required: true,
			Do: engine.Seq(engine.Checks(rekeyLoginProbe), hostConfigStep.Do, hostSecretsStep.Do, hostHealthStep.Do, engine.Func(func(x *engine.Ctx) error {
				self := engine.State[hostRekey](x)
				if err := self.readStatus(x); err != nil {
					return err
				}
				return self.filesOpen(x, true)
			})),
		},
		{
			Title: "Let {{.host}} put away the snapshots that need the old key",
			Why: "The host's sync keeps the snapshot of the secrets the host last started with, and goes back to it when a system fails to start with a newer one; the host then boots with it too. " +
				"So the old key stays until the sync has recorded that the host started with the re-encrypted files, and keeps no snapshot that only the old key opens. " +
				"The sync drops the older snapshots at its next run after that, which this starts when it is needed.",
			When: func(x *engine.Ctx) (bool, string) {
				if m := engine.State[hostRekey](x).status.Move; m != "pending" && m != "dropped" {
					return false, "the host holds one key, the new one"
				}
				return true, ""
			},
			Do: engine.Func(engine.Method((*hostRekey).awaitNewSnapshot)),
		},
		{
			Title: "Drop the old key on {{.host}}",
			Why:   "fleetmgr-secrets-sync rekey --finish checks again, by itself, that every file of every snapshot the host keeps, the one in use and those the sync could go back to, opens with the new key alone, and only then removes the old key, from age.key and age.key.old.",
			When: func(x *engine.Ctx) (bool, string) {
				if m := engine.State[hostRekey](x).status.Move; m != "pending" && m != "dropped" {
					return false, "the host holds one key, the new one"
				}
				return true, ""
			},
			Do: fleetmgr.OnHost(rekeyOnHost(" --finish")).Explain(rekeyTrouble).After(func(x *engine.Ctx) error {
				x.Kept("rekey", "")
				return engine.State[hostRekey](x).readStatus(x)
			}).OK("the old key is gone from {{.host}}"),
		},
		{
			Title:    "Test a new login once more",
			Why:      "With the old key gone: support must still log in, sudo must work, and every file must still open.",
			Required: true,
			Do:       engine.Seq(engine.Checks(rekeyLoginProbe), engine.Func(engine.Method((*hostRekey).checkOneNewKey))),
		},
		{
			Title: "Report",
			Why:   "What the host's files on the secrets repository are encrypted to now.",
			Do:    engine.Func(engine.Method((*hostRekey).reportRekey)),
		},
	},
}

// hostRekey is what one run of the move learns and does: the host's status as
// it last read it, whether the move was done already, and whether the host's
// branch was pushed in this run.
type hostRekey struct {
	status     rekeyStatus
	done       bool
	pushedHost bool
}

var sha256Hex = regexp.MustCompile(`^[0-9a-f]{64}$`)

// rekeyStatus is what fleetmgr-secrets-sync rekey --status prints.
type rekeyStatus struct {
	Move      string // none, half, pending or dropped
	Key       string // the kind of the first key in age.key: post-quantum or classic
	Recipient string // the first key's recipient
	Old       string // age.key.old's recipient, while there is one
	Snapshot  string // the snapshot in use, or none
	Files     []rekeyFile
	Kept      []rekeyKept
}

// rekeyKept is a snapshot the host keeps besides the one in use, and whether
// every file of it opens with the first key of age.key alone.
type rekeyKept struct {
	Name  string
	First bool
}

// rekeyFile is one file of the snapshot in use, and whether it opens with
// every key of age.key (All) and with the first alone (First).
type rekeyFile struct {
	Path       string
	All, First bool
}

func parseRekeyStatus(out string) (rekeyStatus, error) {
	var st rekeyStatus
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		key, rest, _ := strings.Cut(strings.TrimSpace(line), " ")
		switch key {
		case "move":
			st.Move = rest
		case "key":
			st.Key = rest
		case "recipient":
			st.Recipient = rest
		case "old":
			st.Old = rest
		case "snapshot":
			st.Snapshot = rest
		case "file":
			f := strings.Fields(rest)
			if len(f) != 3 {
				return st, fmt.Errorf("unexpected line from rekey --status: %s", line)
			}
			st.Files = append(st.Files, rekeyFile{Path: f[0], All: f[1] == "all=ok", First: f[2] == "first=ok"})
		case "kept":
			f := strings.Fields(rest)
			if len(f) != 2 {
				return st, fmt.Errorf("unexpected line from rekey --status: %s", line)
			}
			st.Kept = append(st.Kept, rekeyKept{Name: f[0], First: f[1] == "first=ok"})
		}
	}
	switch {
	case st.Move == "" || st.Recipient == "":
		return st, fmt.Errorf("unexpected answer from rekey --status: %s", out)
	case !slices.Contains([]string{"none", "half", "pending", "dropped"}, st.Move):
		return st, fmt.Errorf("rekey --status says the move is %q, which this fleetmgr does not know", st.Move)
	}
	return st, nil
}

// readStatus asks the host for its status and keeps it as status.
func (self *hostRekey) readStatus(x *engine.Ctx) error {
	if x.Options.DryRun && self.status.Move != "" {
		return nil
	}
	res, err := fleetmgr.OnHost(rekeyOnHost(" --status")).Explain(rekeyTrouble).RunQuiet(x)
	if err != nil {
		return err
	}
	st, err := parseRekeyStatus(res.Stdout)
	if err != nil {
		return err
	}
	self.status = st
	return nil
}

// lookAtHostKey reads the host's status and decides where this run starts:
// with a move to make, one to carry on, or none at all. It keeps the
// recipients as new_recipient and old_recipient, as far as they are known.
func (self *hostRekey) lookAtHostKey(x *engine.Ctx) error {
	if err := self.readStatus(x); err != nil {
		return err
	}
	st := self.status
	host, branch := x.Value("host"), x.Value("branch")
	onBranch := x.Value("host_recipient")
	short := agekey.Short
	describe := fmt.Sprintf("hosts/%s.yaml on %s is encrypted to %s", host, branch, short(onBranch))
	switch st.Move {
	case "none":
		x.Values["old_recipient"] = st.Recipient
		if onBranch != st.Recipient {
			return fmt.Errorf("%s, but %s's key is %s: the two must agree before a move. If %s was reinstalled with a new identity, "+
				"use fleetmgr secrets host-rekey %s with its enrollment file and the SHA-256 the installer shows for it", describe, host, short(st.Recipient), host, host)
		}
		if st.Key == "post-quantum" {
			self.done, x.Values["new_recipient"] = true, st.Recipient
			x.UI.OK(fmt.Sprintf("%s's key, %s, is post-quantum already, and its files are encrypted to it: there is nothing to move; the checks still run", host, short(st.Recipient)))
			return nil
		}
		x.UI.OK(fmt.Sprintf("%s holds one classic key, %s, the one its files are encrypted to: the move starts here", host, short(st.Recipient)))
	case "half":
		x.Values["old_recipient"] = st.Old
		if onBranch != st.Old {
			return fmt.Errorf("%s, but %s's key is %s: they must agree before the move goes on", describe, host, short(st.Old))
		}
		x.UI.OK(host + " began a move and stopped before its new key was in place: this run carries on from there")
	case "pending", "dropped":
		x.Values["old_recipient"], x.Values["new_recipient"] = st.Old, st.Recipient
		switch {
		case onBranch == st.Recipient:
			x.UI.OK(fmt.Sprintf("%s holds its new key, %s, and its files on %s are encrypted to it already: this run carries on from there", host, short(st.Recipient), branch))
		case onBranch == st.Old && st.Move == "pending":
			x.UI.OK(fmt.Sprintf("%s holds its new key, %s, before the old one, %s; its files are still encrypted to the old one: this run carries on from there",
				host, short(st.Recipient), short(st.Old)))
		default:
			return fmt.Errorf("%s, which is neither %s's new key, %s, nor its old one: look at the branch before going on", describe, host, short(st.Recipient))
		}
	}
	return nil
}

// awaitNewSnapshot makes sure no snapshot on the host still needs the old
// key before it goes: the host's sync must have recorded that the running
// system started with the snapshot in use, and keep no other snapshot that
// the new key alone does not open. The sync drops those at its next run after
// that, so it is run once more when one is left; whatever is left after that
// stops the move, with the old key kept.
func (self *hostRekey) awaitNewSnapshot(x *engine.Ctx) error {
	host := x.Value("host")
	for round := 0; ; round++ {
		if err := self.readStatus(x); err != nil {
			return err
		}
		res, err := fleetmgr.OnHost("cat " + rekeyAppliedFile + " 2>/dev/null || true").RunQuiet(x)
		if err != nil {
			return err
		}
		if x.Options.DryRun {
			x.UI.Skip("dry run: the snapshots are not looked at")
			return nil
		}
		st := self.status
		applied := strings.TrimPrefix(strings.TrimSpace(res.Stdout), "snapshots/")
		started := st.Snapshot != "" && st.Snapshot != "none" && applied == st.Snapshot
		var old []string
		for _, k := range st.Kept {
			if !k.First {
				old = append(old, shortSnapshot(k.Name))
			}
		}
		if started && len(old) == 0 {
			x.UI.OK(fmt.Sprintf("%s started with the snapshot in use, %s, and keeps no snapshot that needs the old key", host, shortSnapshot(st.Snapshot)))
			return nil
		}
		if round > 0 {
			if !started {
				recorded := "none"
				if applied != "" {
					recorded = shortSnapshot(applied)
				}
				return fmt.Errorf("%s's sync has not recorded that it started with the snapshot in use, %s (it records %s), so it could still go back to one that needs the old key, which stays. "+
					"Wait for a sync of %s to go through (fleetmgr host check %s shows how the last one ended), then run this again", host, shortSnapshot(st.Snapshot), recorded, host, host)
			}
			return fmt.Errorf("%s keeps %s as a way back, and only the old key opens it, so the old key stays. "+
				"The sync drops such a snapshot once the host has started with a newer one and synced again: let %s sync (fleetmgr host sync %s), then run this again",
				host, strings.Join(old, ", "), host, host)
		}
		if !started {
			x.UI.Note(fmt.Sprintf("%s's sync has not recorded yet that it started with the snapshot in use: it runs once more", host))
		} else {
			x.UI.Note(fmt.Sprintf("%s still keeps %s, which only the old key opens, as a way back: its sync runs once more, and drops it", host, strings.Join(old, ", ")))
		}
		if err := startHostSync(x); err != nil {
			return err
		}
	}
}

// shortSnapshot is the start of a snapshot's name, as messages show it.
func shortSnapshot(name string) string {
	if len(name) > 12 {
		return name[:12] + "…"
	}
	return name
}

// checkOneNewKey checks, from a status read afresh, that the host holds one
// key, the new post-quantum one, which opens every file.
func (self *hostRekey) checkOneNewKey(x *engine.Ctx) error {
	if err := self.readStatus(x); err != nil {
		return err
	}
	if x.Options.DryRun {
		return nil
	}
	st, host := self.status, x.Value("host")
	switch nr := x.Value("new_recipient"); {
	case st.Move != "none":
		return fmt.Errorf("%s still holds its old key (the move is %s)", host, st.Move)
	case st.Key != "post-quantum":
		return fmt.Errorf("%s's key is %s, not post-quantum", host, st.Key)
	case nr != "" && st.Recipient != nr:
		return fmt.Errorf("%s's key is %s, not the new one, %s", host, agekey.Short(st.Recipient), agekey.Short(nr))
	}
	x.UI.OK(fmt.Sprintf("%s holds one key, its new post-quantum one, %s", host, agekey.Short(st.Recipient)))
	return self.filesOpen(x, true)
}

// filesOpen checks, from the status kept, that the snapshot holds the host's
// file and that every file opens: with every key the host has, or, with
// first, with the first key alone.
func (self *hostRekey) filesOpen(x *engine.Ctx, first bool) error {
	st := self.status
	if x.Options.DryRun && st.Snapshot == "" {
		return nil
	}
	host := x.Value("host")
	if st.Snapshot == "" || st.Snapshot == "none" {
		return fmt.Errorf("%s has no secrets snapshot: it has not synced its secrets yet", host)
	}
	which := "the key " + host + " has"
	if st.Move == "pending" {
		which = "the keys " + host + " has"
	}
	if first {
		which = "the new key alone"
	}
	var bad, good []string
	hasHost := false
	for _, f := range st.Files {
		hasHost = hasHost || f.Path == "hosts/"+host+".yaml"
		ok := f.All
		if first {
			ok = f.First
		}
		if ok {
			good = append(good, f.Path)
		} else {
			bad = append(bad, f.Path)
		}
	}
	if !hasHost {
		return fmt.Errorf("the snapshot in use on %s has no hosts/%s.yaml", host, host)
	}
	if len(bad) > 0 {
		if first {
			return fmt.Errorf("on %s, %s do not open with the new key alone yet, so the old key stays; did the sync take the re-encrypted files? "+
				"Sync %s (fleetmgr host sync %s), then run this again", host, strings.Join(bad, ", "), host, host)
		}
		return fmt.Errorf("on %s, %s do not open with %s: put that right before moving its key", host, strings.Join(bad, ", "), which)
	}
	x.UI.OK(fmt.Sprintf("every file of %s opens with %s: %s", host, which, strings.Join(good, ", ")))
	return nil
}

// copyRekeyEnrollment copies the host's enrollment file, checks its hash
// against the one rekey printed, and checks what it says: this host, its
// new post-quantum key, and the deploy keys of the record on its branch.
func copyRekeyEnrollment(x *engine.Ctx) error {
	res, err := fleetmgr.OnHost("sudo -n cat " + rekeyStateDir + "/{{.host}}.enroll").Quiet().RunQuiet(x)
	if err != nil {
		return err
	}
	if x.Options.DryRun {
		x.UI.Skip("dry run: the hash is not compared")
		return nil
	}
	doc := res.Stdout
	sum := sha256.Sum256([]byte(doc))
	if got, want := hex.EncodeToString(sum[:]), x.Value("enroll_sum"); got != want {
		return fmt.Errorf("the enrollment file copied has sha256 %s…, not %s… as the host printed: copy it again, and do not go on while they differ", got[:16], want[:16])
	}
	e, err := enrollment.Parse(doc)
	if err != nil {
		return fmt.Errorf("from the host: %w", err)
	}
	host, short := x.Value("host"), agekey.Short
	switch {
	case e.Version != enrollment.Version:
		return fmt.Errorf("the enrollment file has version '%s'", e.Version)
	case e.Host != host:
		return fmt.Errorf("the enrollment file is %s's, not %s's", e.Host, host)
	case e.AgeRecipient != x.Value("new_recipient"):
		return fmt.Errorf("the enrollment file names %s, not the key the host holds first, %s", short(e.AgeRecipient), short(x.Value("new_recipient")))
	case !agekey.PostQuantum(e.AgeRecipient):
		return fmt.Errorf("the enrollment file names %s, which is not a post-quantum key", short(e.AgeRecipient))
	}
	if err := e.CheckBundleRecipient(); err != nil {
		return err
	}
	// The record the branch holds now, for the deploy keys: rekey keeps them.
	if old, err := repoGit("show", x.Value("ref")+":enroll").RunQuiet(x); err == nil {
		was, err := enrollment.Parse(old.Stdout)
		if err != nil {
			return fmt.Errorf("enroll on %s: %w", x.Value("branch"), err)
		}
		if was.DeployKey != e.DeployKey || (was.ConfigKey != "" && was.ConfigKey != e.ConfigKey) {
			return fmt.Errorf("the enrollment file names other deploy keys than the record on %s: a move keeps them, so %s's keys were replaced some other way. "+
				"Look at it before going on; for a host reinstalled with a new identity, use fleetmgr secrets host-rekey with its enrollment file and the SHA-256 the installer shows for it", x.Value("branch"), host)
		}
		// A rekey moves age.key only: the bundle key is the record's, or new
		// where the record had none.
		if was.BundleRecipient != "" && was.BundleRecipient != e.BundleRecipient {
			return fmt.Errorf("the enrollment file names another bundle key than the record on %s: a rekey moves the host's age key only, so %s's bundle key was replaced some other way. "+
				"Look at it before going on", x.Value("branch"), host)
		}
		x.UI.OK("the deploy keys are the ones the record on " + x.Value("branch") + " names")
	} else {
		x.UI.Note(x.Value("branch") + " has no enrollment record to compare the deploy keys with; rekey keeps them as they are")
	}
	x.Values["enrollment"], x.Values["recipient"] = doc, e.AgeRecipient
	x.Values["deploy_key"], x.Values["config_key"] = e.DeployKey, e.ConfigKey
	x.Values["bundle_recipient"] = e.BundleRecipient
	x.UI.OK(fmt.Sprintf("copied; sha256 %s… on both sides, for %s, recipient %s", x.Value("enroll_sum")[:16], host, short(e.AgeRecipient)))
	return nil
}

// reencryptForRekey runs the steps of secrets host-rekey that change the
// branches: the old recipient (host_recipient) is replaced by the new one
// (recipient) in the files of the users the host lists, on their branches,
// and in every file of the host on its branch, with the enrollment record.
func reencryptForRekey(x *engine.Ctx) error {
	if x.Value("recipient") == "" && !x.Options.DryRun {
		return errors.New("the new key's enrollment file was not copied in this run: run this again")
	}
	return x.RunSteps(nil, nil, []engine.Step{
		secrets.Unlock(),
		{
			Title: "Re-key the files of the users {{.host}} lists",
			Why:   "On their own branches, user/<user>, one commit each; a file that has the new recipient already is left alone.",
			Do:    engine.Func(rekeyListedUsers),
		},
		secrets.OpenWork(),
		secrets.Rotate("Re-encrypt {{.host}}'s files on {{.branch}}",
			"Its own file and its users' files: the old recipient is replaced by the new one, the recovery recipient stays."),
		secrets.WriteEnrollment(),
		secrets.Commit("host-rekey: {{.host}}", "enroll", "{{.files}}"),
		secrets.CloseWork(),
	})
}

// rekeyUnpushedBranches are the branches this move changed that origin does
// not have yet: those of the users the host lists, then the host's.
func rekeyUnpushedBranches(x *engine.Ctx) []string {
	host := x.Value("host")
	var out []string
	if doc, err := engine.Silently(x, nil, "git", "-C", x.Value("repo"), "show", "refs/heads/host/"+host+":hosts/"+host+".yaml"); err == nil {
		users, _ := secrets.ListedUsers(doc)
		for _, u := range users {
			if ahead(x, "user/"+u) {
				out = append(out, "user/"+u)
			}
		}
	}
	if ahead(x, "host/"+host) {
		out = append(out, "host/"+host)
	}
	return out
}

// ahead says whether the clone's branch has commits origin's copy lacks, or
// origin has none; a branch the clone does not have is not.
func ahead(x *engine.Ctx, branch string) bool {
	if _, err := engine.Silently(x, nil, "git", "-C", x.Value("repo"), "rev-parse", "--verify", "-q", "refs/heads/"+branch); err != nil {
		return false
	}
	out, err := engine.Silently(x, nil, "git", "-C", x.Value("repo"), "rev-list", "--count", "refs/remotes/origin/"+branch+"..refs/heads/"+branch)
	return err != nil || out != "0"
}

func rekeyUnpushed(x *engine.Ctx) (bool, string) {
	if len(rekeyUnpushedBranches(x)) == 0 {
		return false, "origin has every commit of the move already"
	}
	return true, ""
}

func (self *hostRekey) pushRekeyBranches(x *engine.Ctx) error {
	for _, b := range rekeyUnpushedBranches(x) {
		if b == "host/"+x.Value("host") {
			if _, err := secrets.PushBranch().Run(x); err != nil {
				return err
			}
			self.pushedHost = true
			continue
		}
		if _, err := repoGit("push", "origin", b).After(func(x *engine.Ctx) error {
			x.Kept("push "+b, "")
			return secrets.Pushed(x, b)
		}).Run(x); err != nil {
			return err
		}
	}
	return nil
}

// reportRekey reads every file of the host on the secrets repository, on its
// branch and on the branches of the users it lists, and says what each is
// encrypted to: the host's new key, and never its old one.
func (self *hostRekey) reportRekey(x *engine.Ctx) error {
	host := x.Value("host")
	ref := secrets.BranchRef(x, host)
	newKey, oldKey := x.Value("new_recipient"), x.Value("old_recipient")
	if newKey == "" {
		newKey = self.status.Recipient
	}
	type file struct{ ref, path string }
	var files []file
	res, err := repoGit("ls-tree", "-r", "--name-only", ref).RunQuiet(x)
	if err != nil {
		return err
	}
	for _, p := range strings.Fields(res.Stdout) {
		if p == "hosts/"+host+".yaml" || strings.HasPrefix(p, "users/") && strings.HasSuffix(p, "/"+host+".yaml") {
			files = append(files, file{ref, p})
		}
	}
	if doc, err := repoGit("show", ref+":hosts/"+host+".yaml").RunQuiet(x); err == nil {
		users, _ := secrets.ListedUsers(doc.Stdout)
		for _, u := range users {
			if uref := secrets.UserBranchRef(x, u); uref != "" && hasPath(x, uref, userFilePath(u, host)) {
				files = append(files, file{uref, userFilePath(u, host)})
			}
		}
	}
	if x.Options.DryRun && len(files) == 0 {
		return nil
	}
	var problems, classic []string
	for _, f := range files {
		doc, err := repoGit("show", f.ref+":"+f.path).RunQuiet(x)
		if err != nil {
			return err
		}
		recipients, err := secrets.RecipientsIn(doc.Stdout)
		if err != nil {
			return fmt.Errorf("%s on %s: %w", f.path, secrets.BranchOf(f.ref), err)
		}
		where := f.path + " on " + secrets.BranchOf(f.ref)
		switch {
		case !slices.Contains(recipients, newKey):
			problems = append(problems, where+" is not encrypted to the new key")
		case oldKey != "" && oldKey != newKey && slices.Contains(recipients, oldKey):
			problems = append(problems, where+" still names the old key")
		}
		for _, r := range recipients {
			if !agekey.PostQuantum(r) {
				classic = append(classic, where)
				break
			}
		}
	}
	if len(problems) > 0 {
		return fmt.Errorf("%s; run this again", strings.Join(problems, "; "))
	}
	x.UI.OK(fmt.Sprintf("all %d of %s's files are encrypted to its new key, %s, and none names its old key", len(files), host, agekey.Short(newKey)))
	if len(classic) > 0 {
		x.UI.Note(fmt.Sprintf("%d of them still name a classic key besides: the recovery key's or a user's, which move on their own (%s)", len(classic), strings.Join(classic, ", ")))
	}
	return nil
}
