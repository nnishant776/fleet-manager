package flows

// Moving a host that takes deliveries back to the forge, the last resort:
// fleetmgr host enroll <host> --forge. On the forge a host fetches with its
// deploy keys, which a host set up for deliveries has none of, so the
// enrollment steps make them first (init --deploy-keys), as for any host that
// fetches from the forge, record them on host/<host> and register them
// read-only. Then conf.fleet.delivery goes from its folder in the inventory,
// in a commit that is pushed and published; host deliver sends it one last
// delivery with it (deliver_leave.go), as its registry is the only place it
// fetches from; and the host is synced until it fetches from the forge.

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/delivery"
	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/engine"
	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/fleetmgr"
	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/nixedit"
)

// forgeInput is --forge, for host new, host enroll and host adopt: the host
// fetches from the forge, with deploy keys, and with host enroll one that
// takes deliveries moves back there.
var forgeInput = engine.Input{Name: "forge", Prompt: "Fetch from the forge, with deploy keys?", Bool: true,
	Help: "The last resort: the host fetches its configuration and secrets from the forge, with deploy keys made and registered for it, " +
		"instead of from a registry. With host enroll, a host that takes deliveries moves back: its conf.fleet.delivery is taken out of the inventory, " +
		"and one last delivery moves it",
	Default: func(*engine.Ctx) (string, error) { return "false", nil },
	Resolve: func(x *engine.Ctx, v string) (string, error) {
		switch {
		case v == "true" && x.Value("delivery") != "":
			return "", errors.New("--forge and --delivery ask for opposite things: give one of them")
		case v == "true" && x.Value("delivery-id") != "":
			return "", errors.New("--delivery-id is a host's id at its registry, and --forge gives it none: give one of them")
		}
		return v, nil
	}}

// toForge is whether this run puts the host on the forge: --forge.
func toForge(x *engine.Ctx) bool { return x.Value("forge") == "true" }

// withForge leaves a step out of the run unless --forge is given.
func withForge(s engine.Step) engine.Step {
	s.Hide = func(x *engine.Ctx) bool { return !toForge(x) }
	return s
}

// movesToForge is whether the host is still to move: its definition gives it
// a registry (leaving_url, which lookAtHost reads), or its checkout still
// fetches from the delivery mirror.
func movesToForge(x *engine.Ctx) (bool, string) {
	if x.Value("leaving_url") == "" && x.Value("origin") != deliveryMirror && !x.Options.DryRun {
		return false, "it fetches from the forge already"
	}
	return true, ""
}

// forgeSteps move a host that takes deliveries back to the forge, once its
// deploy keys are recorded and registered. They come before
// enrollFinishSteps, whose sync is then the host's first from the forge alone.
var forgeSteps = []engine.Step{
	withForge(engine.Step{
		Title: "Take {{.host}}'s registry out of the inventory",
		Why: "{{.host}} fetches from the forge once its definition no longer sets conf.fleet.delivery. It is taken out of the host's folder: " +
			"delivery.nix goes when it is the file fleetmgr wrote, otherwise the settings alone. The change is shown first, and committed once " +
			"the host's configuration has no registry. The inventory must be clean, level with origin's main, and that commit signed by a key you trust.",
		When: func(x *engine.Ctx) (bool, string) {
			if ok, why := movesToForge(x); !ok {
				return false, why
			}
			if x.Value("leaving_url") == "" && !x.Options.DryRun {
				return false, "its definition gives it no registry already"
			}
			return true, ""
		},
		Do: engine.Func(removeEnrollDelivery),
	}),
	withForge(engine.Step{
		Title: "Push it",
		Why:   "Puts the commit on origin's main. A push that is not a fast-forward is refused: then someone else pushed first.",
		When: func(x *engine.Ctx) (bool, string) {
			if x.Value("forge_written") != "true" && !x.Options.DryRun {
				return false, "nothing was written"
			}
			return adoptAhead(x)
		},
		Do: engine.Func(pushImport),
	}),
	withForge(engine.Step{
		Title: "Publish its branch",
		Why:   "{{.host}} takes its own branch, host/{{.host}}, and its last delivery is cut from it.",
		When: func(x *engine.Ctx) (bool, string) {
			switch {
			case x.Value("forge_written") != "true" && !x.Options.DryRun:
				return false, "nothing was written"
			case x.Value("imp_host_branches") != "true" && !x.Options.DryRun:
				return false, "the inventory does not set hostBranches: its hosts fetch main"
			}
			return true, ""
		},
		Do: engine.Func(publishImport),
	}),
	withForge(engine.Step{
		Title: "Send {{.host}} its last delivery",
		Why: "Its registry is the only place it fetches from, so the change reaches it in a delivery: fleetmgr host deliver signs a last manifest, " +
			"with the registry and id it has, for the commits that name the forge, and sends its file. At ghcr.io the inventory's workflow pushes it a few minutes later.",
		When: movesToForge,
		Do:   engine.Func(deliverEnrolled),
	}),
	withForge(engine.Step{
		Title: "Move {{.host}} to the forge",
		Why: "Once the registry has the last delivery, the host is synced: that sync takes it and switches to the configuration without a registry, " +
			"and the next fetches from the forge, with its keys. At ghcr.io this asks the registry every 30 seconds, for up to 20 minutes. " +
			"Then it checks that /etc/nixos fetches from the forge, that the host took the commits of its last delivery, and that its sync has no notice.",
		When: movesToForge,
		Do:   engine.Func(syncToForge),
	}),
}

// removeEnrollDelivery takes conf.fleet.delivery out of the host's folder in
// the inventory, and commits that.
func removeEnrollDelivery(x *engine.Ctx) error {
	if err := checkInventoryCheckout(x); err != nil {
		return err
	}
	res, err := engine.Cmd("nix", "eval", "--json", "{{.flake}}#fleetLayout").ReadOnly().Quiet().OK("read the inventory's layout").Run(x)
	if err != nil {
		return err
	}
	var l layout
	if err := json.Unmarshal([]byte(res.Stdout), &l); err != nil && !x.Options.DryRun {
		return fmt.Errorf("fleetLayout: %w", err)
	}
	hosts, err := cleanLayoutDir("hosts", l.Hosts)
	if err != nil && !x.Options.DryRun {
		return err
	}
	host, flake := x.Value("host"), x.Value("flake")
	rel := hosts + "/" + host
	x.Values["imp_paths"], x.Values["imp_host_branches"] = rel, fmt.Sprint(l.HostBranches)
	files, err := hostFolderFiles(filepath.Join(flake, filepath.FromSlash(rel)))
	if err != nil {
		return err
	}
	ch, maybes, err := deliveryRemoval(files)
	if err != nil {
		return fmt.Errorf("%s: %w", rel, err)
	}
	if len(ch) == 0 {
		where := "nothing in " + rel + " sets conf.fleet.delivery"
		if len(maybes) > 0 {
			where = "nothing in " + rel + " sets conf.fleet.delivery in a way fleetmgr changes (it may be set at " + strings.Join(maybes, "; ") + ")"
		}
		return fmt.Errorf("%s's configuration takes the registry %s, but %s: take it out where it is set, by hand, commit and push it, and run this again",
			host, x.Value("leaving_url"), where)
	}
	var paths []string
	for _, c := range ch {
		paths = append(paths, rel+"/"+c.name)
		if c.remove {
			x.UI.Text(rel + "/" + c.name + " goes: it sets nothing but conf.fleet.delivery.")
		} else {
			x.UI.Text("From " + rel + "/" + c.name + ", these go:\n\n" + strings.Join(c.removed, "\n") + "\n")
		}
	}
	if ok, err := x.Approve("Take conf.fleet.delivery out of " + rel + "?"); !ok || err != nil {
		return err
	}
	if x.Options.DryRun {
		x.UI.Skip("dry run: not changed")
		return nil
	}
	restore := func() {
		_, _ = engine.Cmd("git", append([]string{"-C", flake, "checkout", "-q", "HEAD", "--"}, paths...)...).Quiet().ReadOnly().Run(x)
	}
	for _, c := range ch {
		file := filepath.Join(flake, filepath.FromSlash(rel), c.name)
		if c.remove {
			err = os.Remove(file)
		} else {
			err = os.WriteFile(file, c.text, 0o644)
		}
		if err != nil {
			restore()
			return err
		}
	}
	x.Kept("delivery removal", "the change to "+rel+" in {{.flake}}, not committed: look at it, and run this again to go on from it, or undo it with git -C {{.flake}} checkout HEAD -- "+rel)
	// A git flake sees only what is tracked.
	if _, err := engine.Cmd("git", append([]string{"-C", "{{.flake}}", "add", "-A", "--"}, paths...)...).Quiet().OK("staged it").Run(x); err != nil {
		return err
	}
	after, err := readDeliverySettings(x, flake)
	if _, still := after[host]; err != nil || still {
		_, _ = engine.Cmd("git", append([]string{"-C", flake, "reset", "-q", "--"}, paths...)...).Quiet().ReadOnly().Run(x)
		restore()
		x.Kept("delivery removal", "")
		if err == nil {
			err = errors.New("its configuration still takes a registry, set somewhere else than " + rel + ": take it out there by hand, commit and push it, and run this again")
		}
		return fmt.Errorf("%s without conf.fleet.delivery in %s: %w; the files are as they were", host, rel, err)
	}
	x.UI.OK(host + "'s configuration has no registry")
	x.Values["imp_subject"] = "feat(hosts): " + host + " fetches from the forge again"
	x.Values["imp_body"] = "Written by fleetmgr host enroll --forge: " + host + " fetches its configuration and secrets from the forge, with its deploy keys, " +
		"instead of from " + x.Value("leaving_url") + ". Its last delivery from there moves it."
	if _, err := engine.Cmd("git", append([]string{"-C", "{{.flake}}", "commit", "-q", "-m", "{{.imp_subject}}", "-m", "{{.imp_body}}", "--"}, paths...)...).
		OK("committed: {{.imp_subject}}").Run(x); err != nil {
		return err
	}
	x.Kept("delivery removal", "")
	x.Kept("push import", "the commit “{{.imp_subject}}” in {{.flake}}, not pushed yet (git -C {{.flake}} push origin HEAD:refs/heads/main)")
	x.Values["forge_written"] = "true"
	return nil
}

// folderChange is what happens to one file of a host's folder when its
// registry goes: removed, or rewritten without the bindings shown.
type folderChange struct {
	name    string
	remove  bool
	text    []byte
	removed []string
}

// deliveryRemoval works out how conf.fleet.delivery leaves a host's files:
// each binding of it, or of something in it, goes, and delivery.nix, which
// host enroll --delivery writes, goes altogether once it sets nothing else.
// maybes are the places that may set it in a way the scan does not follow,
// such as conf.fleet = common;: the evaluation after the change shows
// whether one of them does.
func deliveryRemoval(files map[string][]byte) (changes []folderChange, maybes []string, err error) {
	path := []string{"conf", "fleet", "delivery"}
	for _, name := range keysSorted(files) {
		src := files[name]
		f, err := nixedit.Parse(src)
		if err != nil {
			return nil, nil, fmt.Errorf("%s: %w", name, err)
		}
		var edits []nixedit.Edit
		var removed []string
		var seen []int
		for _, s := range f.Find(path) {
			if s.Kind == nixedit.Opaque {
				maybes = append(maybes, fmt.Sprintf("%s, line %d", name, s.Line()))
				continue
			}
			if slices.Contains(seen, s.Binding.Start()) {
				continue
			}
			seen = append(seen, s.Binding.Start())
			edits = append(edits, f.RemoveBinding(s.Binding))
			removed = append(removed, "  "+s.Binding.Text())
		}
		if len(edits) == 0 {
			continue
		}
		text, err := nixedit.Apply(src, edits...)
		if err != nil {
			return nil, nil, fmt.Errorf("%s: %w", name, err)
		}
		if _, err := nixedit.Parse(text); err != nil {
			return nil, nil, fmt.Errorf("%s without conf.fleet.delivery would not parse: take it out by hand, commit and push it, and run this again", name)
		}
		if name == "delivery.nix" && emptyModule(text) {
			changes = append(changes, folderChange{name: name, remove: true})
			continue
		}
		changes = append(changes, folderChange{name: name, text: text, removed: removed})
	}
	return changes, maybes, nil
}

// syncToForge waits for the host's last delivery at its registry, then syncs
// the host, twice at most, until it fetches from the forge, and checks it.
func syncToForge(x *engine.Ctx) error {
	host := x.Value("host")
	if x.Options.DryRun {
		x.UI.Skip("dry run: not synced")
		return nil
	}
	again := "its deploy keys are registered, and it moves at its next syncs; run fleetmgr host enroll " + host + " --forge again to check it"
	tag, err := manifestTag(x)
	if err != nil {
		return err
	}
	x.UI.OK("its last delivery, delivery/" + host + ", was signed " + delivery.FormatTime(tag.Tagger) + ", for configuration " + tag.Manifest.Config)
	if reg, err := registryCurrent(x, tag.Manifest); err != nil {
		return err
	} else if !hasFileFor(reg, tag) {
		if _, err := waitForFile(x, tag); err != nil {
			return fmt.Errorf("%w; %s", err, again)
		}
	}
	url := x.Value("config_url")
	var s hostDelivery
	for i := 0; i < 2; i++ {
		x.UI.Text("Syncing " + host + ":")
		_, serr := fleetmgr.StillRunning(fleetmgr.OnHost("sudo -n systemctl reset-failed config-auto-update 2>/dev/null; sudo -n systemctl start config-auto-update"),
			"the sync", "config-auto-update", "{{.user}}").Run(x)
		if serr != nil && x.Context.Err() != nil {
			return serr
		}
		if serr != nil {
			x.UI.Note("The sync failed (" + serr.Error() + "); what it left is looked at below.")
		}
		if s, err = lookAtDelivery(x); err != nil {
			return err
		}
		if s.origin == url {
			break
		}
	}
	if gaps := s.forgeGaps(host, url, tag); len(gaps) > 0 {
		for _, g := range gaps {
			x.UI.Fail(g)
		}
		return fmt.Errorf("%s does not fetch from the forge yet: %s", host, again)
	}
	x.UI.OK(host + " fetches from " + url + ", took the commits of its last delivery, and its sync has no notice")
	return nil
}

// forgeGaps says what does not hold yet of a host that has moved to the
// forge: none once it fetches from there.
func (self hostDelivery) forgeGaps(host, url string, tag *delivery.Tag) []string {
	var g []string
	m := tag.Manifest
	if self.origin != url {
		g = append(g, "/etc/nixos fetches from "+orNothing(self.origin)+", not from the forge, "+url)
	}
	if self.accepted != m.Config {
		g = append(g, "its configuration is at "+orNothing(self.accepted)+", not at "+m.Config+", the commit its last delivery names")
	}
	if self.acceptedHost != m.Secrets {
		g = append(g, "its secrets are at "+orNothing(self.acceptedHost)+", not at "+m.Secrets+", the commit its last delivery names")
	}
	if self.notice != "" {
		g = append(g, "its sync has a notice, "+self.notice+", which fleetmgr host check "+host+" shows")
	}
	return g
}

// moduleComment and moduleSpace are what emptyModule looks past.
var (
	moduleComment = regexp.MustCompile(`(?m)#.*$`)
	moduleSpace   = regexp.MustCompile(`\s+`)
	emptyModuleRe = regexp.MustCompile(`^(\{[^{}]*\}:|[A-Za-z_][A-Za-z0-9_'-]*:)?\{\}$`)
)

// emptyModule says whether a module file sets nothing: { ... }: { },
// _: { }, or { }, with comments.
func emptyModule(src []byte) bool {
	s := moduleComment.ReplaceAllString(string(src), "")
	return emptyModuleRe.MatchString(moduleSpace.ReplaceAllString(s, ""))
}
