package flows

// host enroll moving a host from one registry to another (deliver_move.go
// has the delivery side). --delivery naming another registry than the one
// the host has writes it into the host's folder; a host whose definition
// names another registry than its manifest already, as when the fleet's
// deliveryUrl changed, moves without it. Its deliveries go to its old
// registry until it has switched, so the run waits for its last file there,
// syncs the host until it has taken it, then delivers it at its new registry
// (host deliver --moved), and checks it takes that delivery.

import (
	"errors"
	"fmt"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/delivery"
	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/engine"
	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/nixedit"
)

// registryMoveEdits works out how a host's files give it the registry to
// instead of the one they give it now: the url binding gets the new
// address, or goes when to is the fleet's registry, which the host then
// takes; a host that takes the fleet's registry gets a url beside its id.
func registryMoveEdits(files map[string][]byte, to, fleet string) ([]folderChange, error) {
	urlPath := []string{"conf", "fleet", "delivery", "url"}
	var changes []folderChange
	var urls, ids []string
	for _, name := range slices.Sorted(maps.Keys(files)) {
		f, err := nixedit.Parse(files[name])
		if err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
		var edits []nixedit.Edit
		for _, s := range f.Find(urlPath) {
			where := fmt.Sprintf("%s, line %d", name, s.Line())
			if s.Kind != nixedit.Exact {
				return nil, fmt.Errorf("conf.fleet.delivery.url may be set at %s in a way fleetmgr does not change", where)
			}
			urls = append(urls, where)
			if to == fleet {
				edits = append(edits, f.RemoveBinding(s.Binding))
				continue
			}
			e, err := nixedit.SetValue(s, nixString(to))
			if err != nil {
				return nil, fmt.Errorf("conf.fleet.delivery.url at %s: %w", where, err)
			}
			edits = append(edits, e)
		}
		for _, s := range f.Find([]string{"conf", "fleet", "delivery", "id"}) {
			if s.Kind == nixedit.Exact {
				ids = append(ids, name)
			}
		}
		if len(edits) == 0 {
			continue
		}
		text, err := nixedit.Apply(files[name], edits...)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
		changes = append(changes, folderChange{name: name, text: text})
	}
	switch {
	case len(urls) > 1:
		return nil, fmt.Errorf("conf.fleet.delivery.url is set in more than one place (%s)", strings.Join(urls, "; "))
	case len(urls) == 1:
	case len(ids) != 1:
		return nil, errors.New("conf.fleet.delivery.id is not set in one place fleetmgr can add the url beside")
	default:
		f, _ := nixedit.Parse(files[ids[0]])
		e, err := f.Insert(urlPath, nixString(to))
		if err != nil {
			return nil, fmt.Errorf("%s: adding conf.fleet.delivery.url: %w", ids[0], err)
		}
		text, err := nixedit.Apply(files[ids[0]], e)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", ids[0], err)
		}
		changes = append(changes, folderChange{name: ids[0], text: text})
	}
	for _, c := range changes {
		if _, err := nixedit.Parse(c.text); err != nil {
			return nil, fmt.Errorf("%s with the new registry would not parse", c.name)
		}
	}
	return changes, nil
}

// writeRegistryMove gives a host that has the registry s another one, to,
// in its folder rel, and commits that. Its deliveries still go to the
// registry its manifest names until it has switched (deliver_move.go).
func writeRegistryMove(x *engine.Ctx, rel string, s deliverySettings, to string) error {
	host, flake := x.Value("host"), x.Value("flake")
	if given := x.Value("delivery-id"); given != "" && given != s.ID {
		return fmt.Errorf("%s has the id %s at %s, not %s: it keeps its id when it moves", host, s.ID, s.URL, given)
	}
	if err := checkInventoryCheckout(x); err != nil {
		return err
	}
	files, err := hostFolderFiles(filepath.Join(flake, filepath.FromSlash(rel)))
	if err != nil {
		return err
	}
	ch, err := registryMoveEdits(files, to, engine.State[invLayout](x).fleetDelivery)
	if err != nil {
		return fmt.Errorf("%s: %w: change it to %s by hand, commit and push it, and run fleetmgr host enroll %s again", rel, err, to, host)
	}
	x.UI.Text(host + " takes its configuration from " + s.URL + ", and is to take it from " + to + ", with its id, " + s.ID + ".")
	var paths []string
	for _, c := range ch {
		paths = append(paths, path.Join(rel, c.name))
		x.UI.Text(rel + "/" + c.name + ", as it becomes:\n\n" + string(c.text))
	}
	if ok, err := x.Approve("Give " + host + " the registry " + to + " in " + rel + "?"); !ok || err != nil {
		return err
	}
	if x.Options.DryRun {
		x.UI.Skip("dry run: not changed")
		x.Values["delivery_url"], x.Values["delivery_id"] = to, s.ID
		return nil
	}
	restore := func() {
		_, _ = engine.Cmd("git", append([]string{"-C", flake, "checkout", "-q", "HEAD", "--"}, paths...)...).Quiet().ReadOnly().Run(x)
	}
	for _, c := range ch {
		if err := os.WriteFile(filepath.Join(flake, filepath.FromSlash(rel), c.name), c.text, 0o644); err != nil {
			restore()
			return err
		}
	}
	x.Kept("registry move", "the change to "+rel+" in {{.flake}}, not committed: look at it, and run this again to go on from it, or undo it with git -C {{.flake}} checkout HEAD -- "+rel)
	if _, err := engine.Cmd("git", append([]string{"-C", "{{.flake}}", "add", "--"}, paths...)...).Quiet().OK("staged it").Run(x); err != nil {
		return err
	}
	after, err := readDeliverySettings(x, flake)
	if a := after[host]; err != nil || a.URL != to || a.ID != s.ID {
		_, _ = engine.Cmd("git", append([]string{"-C", flake, "reset", "-q", "--"}, paths...)...).Quiet().ReadOnly().Run(x)
		restore()
		x.Kept("registry move", "")
		if err == nil {
			err = fmt.Errorf("its configuration takes %s, as id %s", orNothing(a.URL), orNothing(a.ID))
		}
		return fmt.Errorf("%s with the new registry in %s: %w; the files are as they were", host, rel, err)
	}
	x.UI.OK(host + "'s configuration takes " + to + ", as id " + s.ID)
	x.Values["imp_subject"] = "feat(hosts): " + host + " moves to another registry"
	x.Values["imp_body"] = "Written by fleetmgr host enroll --delivery: " + host + " takes its configuration and secrets from " + to +
		" instead of " + s.URL + ", with the same id. Its deliveries go to " + s.URL + " until it runs this change; host enroll then delivers it at " + to + "."
	if _, err := engine.Cmd("git", append([]string{"-C", "{{.flake}}", "commit", "-q", "-m", "{{.imp_subject}}", "-m", "{{.imp_body}}", "--"}, paths...)...).
		OK("committed: {{.imp_subject}}").Run(x); err != nil {
		return err
	}
	x.Kept("registry move", "")
	x.Kept("push import", notPushed("{{.imp_subject}}"))
	x.Values["delivery_written"] = "true"
	x.Values["delivery_url"], x.Values["delivery_id"] = to, s.ID
	return nil
}

// moveSteps finish a move from one registry to another, for host enroll,
// once host deliver has sent the host its delivery from the old one.
var moveSteps = []engine.Step{
	withDelivery(engine.Step{
		Title: "Move {{.host}} to its new registry",
		Why: "A host whose registry changed fetches from its old one until it runs the configuration that names the new one, and host deliver sent it that " +
			"configuration there. This waits for that file (where the inventory's workflow pushes the file, it comes a few minutes after the manifest; until the registry has it, this asks every 30 seconds, for up to 20 minutes), " +
			"then syncs the host, twice at most, until it has taken the delivery's commits. A host whose manifest names the registry its definition names is not moving, and nothing is done.",
		When: func(x *engine.Ctx) (bool, string) {
			if ok, _ := wantSync(x); !ok {
				return false, "not asked to sync it (--sync): a host whose registry changed moves at its next syncs; run host enroll again with --sync to finish the move"
			}
			return true, ""
		},
		Do: engine.Func(syncToNewRegistry),
	}),
	withDelivery(engine.Step{
		Title: "Deliver {{.host}} at its new registry",
		Why:   "fleetmgr host deliver --moved signs {{.host}}'s manifest for the registry it now runs with, and its file goes there: when your run has no credentials for the registry, the inventory's workflow pushes it a few minutes later.",
		When:  movingRegistry,
		Do:    engine.Func(deliverMoved),
	}),
	withDelivery(engine.Step{
		Title: "Check {{.host}} takes its deliveries from there",
		Why: "As the proof before a removal of deploy keys checks: /etc/nixos fetches from its delivery mirror, it took the delivery delivery/{{.host}} names, the registry's newest file, " +
			"and its commits, and its sync has no notice. Until the registry has the file this asks every 30 seconds, for up to 20 minutes; then it syncs the host once and looks again.",
		When: movingRegistry,
		Do: engine.Func(func(x *engine.Ctx) error {
			if x.Options.DryRun {
				x.UI.Skip("dry run: not looked at")
				return nil
			}
			host := x.Value("host")
			if _, err := proveTaken(x, host+" has not taken a delivery from "+x.Value("delivery_url")+" yet: run fleetmgr host enroll "+host+" again to check it"); err != nil {
				return err
			}
			x.UI.OK(host + " takes its deliveries from " + x.Value("delivery_url"))
			return nil
		}),
	}),
}

// movingRegistry is whether the host is moving to another registry, as
// syncToNewRegistry found.
func movingRegistry(x *engine.Ctx) (bool, string) {
	if x.Value("moving_from") == "" && !x.Options.DryRun {
		return false, "it is not moving to another registry"
	}
	return true, ""
}

// syncToNewRegistry finds whether the host is moving: its manifest names
// another registry than its definition. If so, it waits for its delivery
// at the old registry, and syncs the host, twice at most, until it has
// taken that delivery's commits, as moving_from.
func syncToNewRegistry(x *engine.Ctx) error {
	host, to := x.Value("host"), x.Value("delivery_url")
	if x.Options.DryRun {
		x.UI.Skip("dry run: not looked at")
		return nil
	}
	tag, err := manifestTag(x)
	if err != nil {
		return err
	}
	m := tag.Manifest
	if m.Store == to {
		x.UI.OK("delivery/" + host + " names " + to + ", the registry its definition names: it is not moving")
		return nil
	}
	again := "it moves at its next syncs; run fleetmgr host enroll " + host + " again to finish the move"
	x.UI.OK("delivery/" + host + " names " + m.Store + ", its old registry, and was signed " + delivery.FormatTime(tag.Tagger) + ", for configuration " + m.Config)
	if reg, err := registryCurrent(x, m); err != nil {
		return err
	} else if !hasFileFor(reg, tag) {
		if _, err := waitForFile(x, tag); err != nil {
			return fmt.Errorf("%w; %s", err, again)
		}
	}
	var s hostDelivery
	for i := 0; i < 2; i++ {
		x.UI.Text("Syncing " + host + ":")
		if err := syncHostOnce(x); err != nil {
			return err
		}
		if s, err = lookAtDelivery(x); err != nil {
			return err
		}
		if s.accepted == m.Config {
			break
		}
	}
	if gaps := s.moveGaps(host, tag); len(gaps) > 0 {
		for _, g := range gaps {
			x.UI.Fail(g)
		}
		return fmt.Errorf("%s does not run the configuration with %s yet: %s", host, to, again)
	}
	x.Values["moving_from"] = m.Store
	x.UI.OK(host + " took the commits of its last delivery from " + m.Store + ": it runs the configuration that names " + to)
	return nil
}

// moveGaps says what does not hold yet of a host that has switched to the
// configuration its last delivery from its old registry carries. A sync
// that found no file at the new registry yet is what a switched host's sync
// finds, and is no gap.
func (self hostDelivery) moveGaps(host string, tag *delivery.Tag) []string {
	var g []string
	m := tag.Manifest
	if self.accepted != m.Config {
		g = append(g, "its configuration is at "+orNothing(self.accepted)+", not at "+m.Config+", the commit its last delivery names")
	}
	if self.acceptedHost != m.Secrets {
		g = append(g, "its secrets are at "+orNothing(self.acceptedHost)+", not at "+m.Secrets+", the commit its last delivery names")
	}
	if self.notice != "" && self.notice != "delivery-missing" {
		g = append(g, "its sync has a notice, "+self.notice+", which fleetmgr host check "+host+" shows")
	}
	return g
}

// deliverMoved runs fleetmgr host deliver --moved for the host.
func deliverMoved(x *engine.Ctx) error {
	inv := x.Value("flake_given")
	if inv == "" {
		inv = x.Value("flake")
	}
	args := []string{"host", "deliver", x.Value("host"), "--moved", "--flake", inv, "--repo", x.Value("repo")}
	if x.AgreesToAll() {
		args = append(args, "--yes")
	}
	if x.Options.DryRun {
		x.UI.Command("fleetmgr " + strings.Join(args, " "))
		x.UI.Skip("dry run: not run")
		return nil
	}
	_, err := engine.Cmd("fleetmgr", args...).ReadOnly().Interactive().OK("delivered").Run(x)
	return err
}
