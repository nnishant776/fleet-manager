package flows

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/engine"
	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/fleetmgr"
	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/gitrepo"
	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/inventory"
	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/trust"
)

// InventoryPin moves a private inventory to a newer fleet-manager: it changes
// the commit that the inventory's flake.lock pins for fleet-manager, checks
// that every host still evaluates, and commits and pushes the lock. Hosts
// fetch their own branches, so the inventory is published afterwards, or in
// the same run with --publish, which goes on through publish's own steps.
var InventoryPin = &engine.Flow{
	Path:  []string{"inventory", "pin"},
	Title: "Pin a newer fleet-manager in the inventory",
	Short: "Pin fleet-manager's newest trusted commit, or a given one, in the inventory, check every host, commit and push",
	Long: "An inventory builds its hosts from fleet-manager, at the commit its flake.lock pins.\n" +
		"This moves that pin. fleetmgr brings its clone of fleet-manager up to date, which only\n" +
		"takes a commit signed by a key you trust, and pins main's newest commit, or the one\n" +
		"you give with --to. Every commit the pin moves over must be signed by a key you trust\n" +
		"too, not only the newest. It shows the commits, and asks before it pins an older one.\n" +
		"Then it locks the new commit and evaluates every host, so that a host the new\n" +
		"fleet-manager breaks is found now, not on the host. If all of them evaluate,\n" +
		"it commits flake.lock, signed, and pushes it once you approve. The hosts take the new\n" +
		"fleet-manager when you publish the inventory after that.\n\n" +
		"With --publish, fleetmgr does that in the same run: once the pin is pushed it goes on\n" +
		"with the last steps below, which are those of fleetmgr inventory publish, for every\n" +
		"host, instead of telling you to publish. With --sync, as there, it then has each host\n" +
		"whose branch changed sync. Every check of both commands stays, and each push is still\n" +
		"asked about. If the inventory pins the commit already, there is nothing to pin, and\n" +
		"--publish still publishes, so it also finishes a pin that was never published. If the\n" +
		"publish fails, the pin stays pushed: run the same command again, which finds nothing\n" +
		"to pin, or fleetmgr inventory publish.",
	Example: "  fleetmgr inventory pin --flake inventory\n" +
		"  fleetmgr inventory pin --publish --flake inventory\n" +
		"  fleetmgr inventory pin --to 3f2a9c1 --flake inventory",
	Inputs: []engine.Input{
		fleetmgr.FlakeInput,
		{Name: "to", Prompt: "Commit to pin", Help: "A fleet-manager commit or branch to pin; its newest main by default", Optional: true},
		{Name: "publish", Prompt: "Publish the hosts' branches too?",
			Help: "Once the pin is pushed, publish each host's branch as fleetmgr inventory publish does, so that the hosts take it", Bool: true},
		pinSyncInput(),
	},
	Needs: []string{"git", "nix"},
	Steps: append([]engine.Step{
		cloneSync,
		signersCheck,
		{
			Title: "Check the inventory",
			Why: "The pin is committed on top of its main, so the checkout must be clean, level with origin's main, and that commit signed by a key you trust. " +
				"The pin it holds now is read from flake.lock.",
			Do: engine.Func(engine.Method((*inventoryPin).checkPinSource)),
		},
		{
			Title: "Bring fleet-manager's clone up to date",
			Why: "The new pin is taken from the tool's own clone of fleet-manager, fetched here. A commit is pinned only if a key you trust signed it, " +
				"and each commit it brings over the old pin, and it is on the line of main that you trusted.",
			Do: engine.Func(engine.Method((*inventoryPin).chooseNewPin)),
		},
		unlessPinned(engine.Step{
			Title: "See what changes",
			Why: "The commits between the old pin and the new one, so that you know what the hosts will get. Pinning an older commit is asked about first. " +
				"The hosts are evaluated as they are now, to compare with after.",
			Do: engine.Func(engine.Method((*inventoryPin).seeWhatChanges)),
		}),
		unlessPinned(engine.Step{
			Title: "Pin it",
			Why:   "Locks fleet-manager at the new commit in flake.lock, and nothing else. If the run stops before the commit, flake.lock is put back.",
			Do:    engine.Func(lockNewPin),
		}),
		unlessPinned(engine.Step{
			Title: "Check every host still evaluates",
			Why:   "A new fleet-manager may break a host. Each host is evaluated again, and the ones whose system changes are listed.",
			Do:    engine.Func(engine.Method((*inventoryPin).checkHostsAfterPin)),
		}),
		unlessPinned(engine.Step{
			Title: "Commit the pin",
			Why:   "One commit that changes flake.lock only. The repository's own git settings sign it.",
			Do:    engine.Func(engine.Method((*inventoryPin).commitPin)),
		}),
		unlessPinned(engine.Step{
			Title: "Push it",
			Why:   "Puts the commit on origin's main, once it checks that a key you trust signed it, as hosts check. A push that is not a fast-forward is refused: then someone else pushed first. What you push is the commit you trust on main from then on.",
			Do:    engine.Func(pushPin),
		}),
		unlessPinned(engine.Step{
			Title: "Next",
			Why:   "The pin is on main only. Each host fetches its own branch, so it gets the new fleet-manager once you publish.",
			Do: engine.Show("Hosts fetch their own branches, not main: publish them now, and each host takes the new fleet-manager at its next sync:\n" +
				"  fleetmgr inventory publish --flake {{.flake_given}}\n" +
				"Publish and sync the hosts at once: fleetmgr inventory publish --flake {{.flake_given}} --sync, or one host: fleetmgr host sync <host> --flake {{.flake_given}}"),
			// A run that publishes needs no telling to.
			Hide: func(x *engine.Ctx) bool { return x.Value("publish") == "true" },
		}),
		// Then, with --publish, the steps of fleetmgr inventory publish.
	}, publishAfterPin()...),
}

// inventoryPin is what the pin flow finds as it goes: the commit the inventory
// pins now, how many commits the new pin brings, and the hosts' systems before
// and after it. The new pin, fleet-manager's clone and the commit text stay in
// Values, which command arguments and messages read.
type inventoryPin struct {
	oldPin       string
	count        int
	hostsBefore  map[string]string
	hostsChanged []string
}

// pinSyncInput is publish's --sync as pin takes it: with the same meaning, and
// only together with --publish, since there is nothing to sync before the
// branches are published.
func pinSyncInput() engine.Input {
	in := syncInput
	in.Help = "With --publish: sync each host whose branch changed, once it is pushed"
	in.Resolve = func(x *engine.Ctx, v string) (string, error) {
		if v == "true" && x.Value("publish") != "true" {
			return "", errors.New("it syncs the hosts once their branches are published: give --publish as well")
		}
		return v, nil
	}
	return in
}

// publishAfterPin is the steps of fleetmgr inventory publish, as the last
// steps of pin --publish: publish's own, with their checks, and left out of
// the run unless it publishes. They are read from the flow, so that a step
// publish gains is taken too. Its first two, cloneSync and signersCheck, are
// left out: pin has its own at its start.
func publishAfterPin() []engine.Step {
	var steps []engine.Step
	for _, s := range InventoryPublish.Steps[2:] {
		steps = append(steps, whenPublishing(s))
	}
	return steps
}

// whenPublishing leaves one of publish's steps out of the run unless it publishes.
func whenPublishing(s engine.Step) engine.Step {
	hide := s.Hide
	// Publish asks whether a host has a registry before its first step, and keeps
	// the answer. Here the pin changes the inventory first, so the step is shown
	// and reads it when it runs.
	if s.Title == deliverPublishedStep.Title {
		hide = nil
	}
	s.Hide = func(x *engine.Ctx) bool { return x.Value("publish") != "true" || (hide != nil && hide(x)) }
	return s
}

// unlessPinned leaves a step out when the inventory pins the commit already.
func unlessPinned(s engine.Step) engine.Step {
	s.When = func(x *engine.Ctx) (bool, string) {
		if x.Value("done") == "true" {
			return false, "the inventory pins " + gitrepo.Short(x.Value("new_pin")) + " already"
		}
		return true, ""
	}
	return s
}

// pinnedFleetManager reads the commit and the address that flake.lock pins
// fleet-manager at.
func pinnedFleetManager(flake string) (rev, url string, err error) {
	data, err := os.ReadFile(filepath.Join(flake, "flake.lock"))
	if err != nil {
		return "", "", err
	}
	rev, url, found, err := fleetManagerPin(data, filepath.Join(flake, "flake.lock"))
	if err == nil && !found {
		err = errors.New("the inventory has no fleet-manager input")
	}
	return rev, url, err
}

// fleetManagerPin reads the commit and the address that the text of a
// flake.lock pins fleet-manager at; where names the lock in errors. found is
// false when there is no such input.
func fleetManagerPin(lock []byte, where string) (rev, url string, found bool, err error) {
	n, found, err := inventory.LockedInput(lock, "fleet-manager")
	if err != nil {
		return "", "", false, fmt.Errorf("%s: %w", where, err)
	}
	if !found {
		return "", "", false, nil
	}
	if n.Type != "git" || n.URL == "" || n.Rev == "" {
		return "", "", true, fmt.Errorf("the inventory pins fleet-manager as a %q input, not a git one with a commit: pin it by hand", n.Type)
	}
	return n.Rev, n.URL, true, nil
}

// checkInventoryCheckout checks the inventory checkout that a commit is made
// on top of: a git checkout, clean, level with origin's main, its newest
// commit signed by a key you trust and following the commit you trusted. It
// leaves the origin in inv_origin, your copy of the keys in signers, the
// commit in inv_head, and the flake as given in flake_given.
func checkInventoryCheckout(x *engine.Ctx) error {
	flake := x.Value("flake")
	if _, err := os.Stat(filepath.Join(flake, ".git")); err != nil {
		return fmt.Errorf("%s is not a git checkout of the inventory", flake)
	}
	x.Values["flake_given"] = flake
	if n := x.Value("flake_name"); n != "" {
		x.Values["flake_given"] = n
	}
	if _, err := fleetmgr.GitRead("{{.flake}}", "status", "--porcelain", "--untracked-files=no").Expect(func(r engine.Result) error {
		if strings.TrimSpace(r.Stdout) != "" {
			return errors.New("the checkout has uncommitted changes: commit or discard them first")
		}
		return nil
	}).OK("no uncommitted changes").Run(x); err != nil {
		return err
	}
	if _, err := fleetmgr.GitRead("{{.flake}}", "remote", "get-url", "origin").Capture("inv_origin").OK("the checkout fetches {{.inv_origin}}").Run(x); err != nil {
		return err
	}
	origin := x.Value("inv_origin")
	if _, err := fleetmgr.GitRead("{{.flake}}", "fetch", "-q", "origin", "main").OK("fetched origin's main").Run(x); err != nil {
		return err
	}
	head, err := fleetmgr.CommitOf(x, flake, "HEAD")
	if err != nil {
		return err
	}
	main, err := fleetmgr.CommitOf(x, flake, "refs/remotes/origin/main")
	if err != nil {
		return err
	}
	if head != main {
		behind, err := fleetmgr.Follows(x, flake, head, main)
		if err != nil {
			return err
		}
		if behind {
			return errors.New("it is behind origin's main: pull first")
		}
		ahead, err := fleetmgr.Follows(x, flake, main, head)
		if err != nil {
			return err
		}
		if ahead {
			return errors.New("it has commits origin's main does not: push them, or set them aside, first")
		}
		return errors.New("it and origin's main have gone apart")
	}
	x.UI.OK("the checkout is level with origin's main, " + gitrepo.Short(head))
	signers, err := trustedSignersFor(x, origin, flake)
	if err != nil {
		return err
	}
	x.Values["signers"], x.Values["inv_head"] = signers, head
	if _, err := fleetmgr.GitRead("{{.flake}}", gitrepo.VerifyCommit("{{.signers}}", "HEAD")...).
		Explain(func(engine.Result) string {
			return "the newest commit, {{.inv_head}}, is not signed by a key you trust ({{.signers}})"
		}).OK("{{.inv_head}} is signed by a key you trust").Run(x); err != nil {
		return err
	}
	return fleetmgr.CheckTrusted(x, flake, origin, "main", head)
}

func (self *inventoryPin) checkPinSource(x *engine.Ctx) error {
	if err := checkInventoryCheckout(x); err != nil {
		return err
	}
	rev, url, err := pinnedFleetManager(x.Value("flake"))
	if err != nil {
		return err
	}
	have, err1 := trust.RepoID(url)
	want, err2 := trust.RepoID(fleetmgr.UpstreamURL)
	if err1 != nil || err2 != nil || have != want {
		return fmt.Errorf("it pins fleet-manager from %s, not %s: pin that one by hand", url, fleetmgr.UpstreamURL)
	}
	self.oldPin = rev
	x.UI.OK("fleet-manager is pinned at " + gitrepo.Short(rev))
	return nil
}

func (self *inventoryPin) chooseNewPin(x *engine.Ctx) error {
	id, err := trust.RepoID(fleetmgr.UpstreamURL)
	if err != nil {
		return err
	}
	names, err := fleetmgr.ReadNames()
	if err != nil {
		return err
	}
	name := ""
	for n, i := range names {
		if i == id {
			name = n
		}
	}
	if name == "" {
		return errors.New("fleetmgr repo add first: run it with no address and it adds fleet-manager")
	}
	clone, err := fleetmgr.ClonePathOfID(id)
	if err != nil {
		return err
	}
	if !fileExists(clone) {
		return fmt.Errorf("the clone of %s is not in %s: run fleetmgr repo add again", name, clone)
	}
	x.Values["fm_clone"] = clone
	x.UI.OK(name + " is the tool's clone in " + clone)
	if err := fleetmgr.SyncClone(x, clone); err != nil {
		return err
	}
	var pin string
	if to := x.Value("to"); to == "" {
		if pin, err = fleetmgr.CommitOf(x, clone, "refs/remotes/origin/main"); err != nil {
			return err
		}
	} else {
		if strings.HasPrefix(to, "-") {
			return fmt.Errorf("%q is not a commit or a branch", to)
		}
		if pin, err = fleetmgr.CommitOf(x, clone, to); err != nil {
			var err2 error
			if pin, err2 = fleetmgr.CommitOf(x, clone, "refs/remotes/origin/"+to); err2 != nil {
				return fmt.Errorf("%s is neither a commit nor a branch in fleet-manager's clone", to)
			}
		}
	}
	x.Values["new_pin"] = pin
	if pin == self.oldPin {
		x.Values["done"] = "true"
		x.UI.OK("the inventory pins " + gitrepo.Short(pin) + " already: nothing to do")
		return nil
	}
	// The pin, and each commit it brings: a signature on the newest commit does
	// not vouch for the ones under it. Hosts build all of them.
	defer releaseFleetManagerHistory(x)
	if err := verifyFleetManagerPin(x, pin, self.oldPin); err != nil {
		return err
	}
	x.UI.OK("pinning " + gitrepo.Short(pin))
	return nil
}

// commitLog lists the commits of a range of fleet-manager's clone, newest
// first, one per line.
func commitLog(x *engine.Ctx, rng string) ([]string, error) {
	res, err := engine.Cmd("git", "-C", "{{.fm_clone}}", "log", "--format=%h %ad %s", "--date=short", rng).RunQuiet(x)
	if err != nil {
		return nil, err
	}
	var lines []string
	for _, l := range strings.Split(strings.TrimSpace(res.Stdout), "\n") {
		if l != "" {
			lines = append(lines, l)
		}
	}
	return lines, nil
}

// commits is a count of commits in words.
func commits(n int) string {
	if n == 1 {
		return "1 commit"
	}
	return fmt.Sprintf("%d commits", n)
}

func showCommits(x *engine.Ctx, lines []string) {
	const max = 30
	shown := lines
	if len(shown) > max {
		shown = append(append([]string{}, lines[:max]...), fmt.Sprintf("… and %d more", len(lines)-max))
	}
	x.UI.Text("  " + strings.Join(shown, "\n  "))
}

func (self *inventoryPin) seeWhatChanges(x *engine.Ctx) error {
	oldPin, newPin, clone := self.oldPin, x.Value("new_pin"), x.Value("fm_clone")
	self.count = 0
	_, err := fleetmgr.GitIn(x, clone, "cat-file", "-e", oldPin+"^{commit}")
	switch {
	case err != nil:
		x.UI.Note("the pinned commit is not in fleet-manager's history as fetched")
		if _, err := x.Approve("Pin " + gitrepo.Short(newPin) + " anyway?"); err != nil {
			return err
		}
	default:
		up, err := fleetmgr.Follows(x, clone, oldPin, newPin)
		if err != nil {
			return err
		}
		if up {
			lines, err := commitLog(x, oldPin+".."+newPin)
			if err != nil {
				return err
			}
			self.count = len(lines)
			x.UI.OK(fmt.Sprintf("%s since the pinned %s", commits(len(lines)), gitrepo.Short(oldPin)))
			showCommits(x, lines)
			break
		}
		down, err := fleetmgr.Follows(x, clone, newPin, oldPin)
		if err != nil {
			return err
		}
		if down {
			lines, err := commitLog(x, newPin+".."+oldPin)
			if err != nil {
				return err
			}
			x.UI.Note(fmt.Sprintf("%s is older than the pinned %s: pinning it takes %s out:", gitrepo.Short(newPin), gitrepo.Short(oldPin), commits(len(lines))))
			showCommits(x, lines)
			if _, err := x.Approve("Pin the older commit?"); err != nil {
				return err
			}
			break
		}
		x.UI.Note(fmt.Sprintf("the pinned %s and %s have gone apart: neither follows the other in fleet-manager's history", gitrepo.Short(oldPin), gitrepo.Short(newPin)))
		if _, err := x.Approve("Pin " + gitrepo.Short(newPin) + " anyway?"); err != nil {
			return err
		}
	}
	self.hostsBefore, err = evalHosts(x)
	return err
}

// evalHosts is each host's system derivation, by name. An inventory without
// Macs, or without NixOS hosts, has no such attribute: that is no hosts.
func evalHosts(x *engine.Ctx) (map[string]string, error) {
	hosts := map[string]string{}
	for _, kind := range []string{"nixos", "darwin"} {
		res, err := engine.Cmd("nix", "eval", "--json", "{{.flake}}#"+kind+"Configurations",
			"--apply", "cs: builtins.mapAttrs (_: c: c.config.system.build.toplevel.drvPath) cs").
			ReadOnly().Quiet().OK("evaluated the " + kind + " hosts").Run(x)
		if err != nil {
			if strings.Contains(res.Stderr, "does not provide attribute") {
				continue
			}
			return nil, fmt.Errorf("evaluating the %s hosts: %w: %s", kind, err, strings.TrimSpace(res.Stderr))
		}
		var m map[string]string
		if err := json.Unmarshal([]byte(res.Stdout), &m); err != nil {
			return nil, fmt.Errorf("%sConfigurations: %w", kind, err)
		}
		for h, d := range m {
			hosts[h] = d
		}
	}
	return hosts, nil
}

func lockNewPin(x *engine.Ctx) error {
	_, err := engine.Cmd("nix", "flake", "lock", "--override-input", "fleet-manager", "git+"+fleetmgr.UpstreamURL+"?rev={{.new_pin}}").
		In("{{.flake}}").
		After(func(x *engine.Ctx) error {
			x.Undo("flake.lock", engine.Cmd("git", "-C", "{{.flake}}", "checkout", "--", "flake.lock").OK("put flake.lock back"))
			return nil
		}).OK("flake.lock pins fleet-manager at {{.new_pin}}").Run(x)
	return err
}

func (self *inventoryPin) checkHostsAfterPin(x *engine.Ctx) error {
	if x.Options.DryRun {
		x.UI.Skip("dry run: flake.lock is not changed, so there is nothing new to evaluate")
		self.hostsChanged = nil
		return nil
	}
	after, err := evalHosts(x)
	if err != nil {
		return err
	}
	before := self.hostsBefore
	seen := map[string]bool{}
	var names []string
	for h := range after {
		seen[h] = true
		names = append(names, h)
	}
	for h := range before {
		if !seen[h] {
			names = append(names, h)
		}
	}
	slices.Sort(names)
	var changed []string
	for _, h := range names {
		switch {
		case after[h] == "":
			x.UI.OK(h + ": is no longer evaluated; it is gone from the inventory")
			changed = append(changed, h)
		case after[h] != before[h]:
			x.UI.OK(h + ": its system changes; it rebuilds after you publish")
			changed = append(changed, h)
		default:
			x.UI.Skip(h + ": stays the same")
		}
	}
	self.hostsChanged = changed
	return nil
}

func (self *inventoryPin) commitPin(x *engine.Ctx) error {
	body := fmt.Sprintf("From %s to %s: %s.", gitrepo.Short(self.oldPin), gitrepo.Short(x.Value("new_pin")), commits(self.count))
	switch {
	case x.Options.DryRun:
		// The hosts were not evaluated with the new lock.
	case len(self.hostsChanged) > 0:
		body += " Hosts that change: " + strings.Join(self.hostsChanged, ", ") + "."
	default:
		body += " No host changes."
	}
	x.Values["pin_subject"] = "build: pin fleet-manager at " + gitrepo.Short(x.Value("new_pin"))
	x.Values["pin_body"] = body
	if _, err := engine.Cmd("git", "-C", "{{.flake}}", "commit", "-q", "-m", "{{.pin_subject}}", "-m", "{{.pin_body}}", "--", "flake.lock").
		OK("committed: {{.pin_subject}}").Run(x); err != nil {
		return err
	}
	if x.Options.DryRun {
		return nil
	}
	// The change is part of a commit now; a stop leaves the commit, unpushed.
	x.Done("flake.lock")
	x.Kept("push pin", notPushed("{{.pin_subject}}"))
	return nil
}

func pushPin(x *engine.Ctx) error {
	commit, err := pushInventoryMain(x)
	if err != nil {
		return err
	}
	if x.Options.DryRun {
		if x.Value("publish") == "true" {
			x.UI.Note("dry run: the pin is not pushed, so the steps that publish look at main as it is now")
		}
		return nil
	}
	x.Kept("push pin", "")
	if x.Value("publish") == "true" {
		// A stop from here on leaves the pin on main with the hosts' branches as
		// they were; the note shows only if the run stops.
		x.Kept("publish pin", "the pin is pushed to main, but the hosts' branches are not all published: run this again, which finds nothing to pin, or fleetmgr inventory publish --flake {{.flake_given}}")
	}
	// What the tool pushed is what you trust on main now.
	return trust.WriteTrusted(x.Value("inv_origin"), "main", commit)
}
