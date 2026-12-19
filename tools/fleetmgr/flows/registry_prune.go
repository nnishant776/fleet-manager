package flows

import (
	"errors"
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/delivery"
	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/engine"
	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/fleetmgr"
	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/forge"
)

// RegistryPrune deletes the versions at the delivery hosts' registries that no
// host takes.
var RegistryPrune = &engine.Flow{
	Path:  []string{"registry", "prune"},
	Title: "Delete the registry's versions that no host takes",
	Short: "Delete the versions at the delivery hosts' registries that no host takes any more",
	Long: "Each push of a host's file moves its tag, the host's id, to a new version, and the version\n" +
		"before it is left untagged. A host fetches by its tag alone, so it never takes an untagged\n" +
		"version; and no host takes the version of an id that no host uses, such as a retired host's.\n" +
		"At each registry the hosts take their deliveries from, this deletes:\n\n" +
		"  - every untagged version a day old or more;\n" +
		"  - every version whose tags are all ids no host uses, once it is older than twice the longest\n" +
		"    window of the hosts' manifests (conf.fleet.delivery.windowDays): a host refuses a manifest\n" +
		"    whose window is longer than twice its own, so no host would take it.\n\n" +
		"An id is in use when a host's conf.fleet.delivery.id sets it, or when a manifest on origin,\n" +
		"delivery/<host>, names it. Every version of an id in use is kept, and so is a version with any\n" +
		"other tag. When it finds no id in use at all, it deletes nothing.\n\n" +
		"It lists each registry's versions through the forge that runs the registry, with the token in\n" +
		"FLEETMGR_FORGE_TOKEN, shows every version it would delete and why, and asks once before it\n" +
		"deletes them. --dry-run only shows them.",
	Example: "  fleetmgr registry prune --flake inventory --dry-run\n" +
		"  fleetmgr registry prune --flake inventory",
	Inputs: []engine.Input{fleetmgr.FlakeInput},
	Needs:  []string{"git", "nix"},
	Steps: []engine.Step{
		cloneSync,
		signersCheck,
		{
			Title: "Read which ids are in use",
			Why: "Each host's conf.fleet.delivery: its registry, its id and its manifests' window. And the manifests on origin, delivery/<host>: " +
				"a host that leaves for the forge, or moves to another registry, still takes its deliveries from the registry its manifest names.",
			Do: engine.Func(engine.Method((*registryPrune).readIDs)),
		},
		{
			Title: "List each registry's versions",
			Why:   "Through the forge that runs the registry. Each version this run would delete is shown, with why.",
			Do:    engine.Func(engine.Method((*registryPrune).listVersions)),
		},
		{
			Title: "Delete the versions no host takes",
			Why:   "Asked once, for all of them. A version that is deleted cannot be fetched by any host again.",
			Do:    engine.Func(engine.Method((*registryPrune).deleteVersions)),
		},
	},
}

// untaggedAge is how old an untagged version is before it is deleted: a host
// that read its tag a moment before the tag moved may still be fetching it.
const untaggedAge = 24 * time.Hour

// registryPrune is a run of registry prune.
type registryPrune struct {
	inUse      map[string]bool // the ids in use
	registries []string        // the registries the hosts and manifests name, sorted
	retired    time.Duration   // how old a version of ids not in use is before it is deleted
	doomed     []prunable
}

// prunable is a version this run deletes, and where.
type prunable struct {
	registry    string
	at          forge.Packages
	owner, name string
	version     forge.PackageVersion
	why         string
}

// readIDs finds the ids in use, the registries, and the window.
func (self *registryPrune) readIDs(x *engine.Ctx) error {
	flake := x.Value("flake")
	settings, err := readDeliverySettings(x, flake)
	if err != nil {
		return err
	}
	self.inUse = map[string]bool{}
	registries := map[string]bool{}
	window := defaultWindowDays
	for _, s := range settings {
		if delivery.ValidID(s.ID) {
			self.inUse[s.ID] = true
		}
		if delivery.IsOCI(s.URL) {
			registries[s.URL] = true
		}
		window = max(window, s.WindowDays)
	}
	if _, err := fetchChecked(flake, "+refs/tags/delivery/*:refs/fleet/delivery/*").OK("fetched the manifests").Run(x); err != nil {
		return err
	}
	refs, err := engine.Silently(x, nil, "git", "-C", flake, "for-each-ref", "--format=%(refname)", "refs/fleet/delivery/")
	if err != nil {
		return err
	}
	for _, ref := range strings.Fields(refs) {
		res, err := fleetmgr.GitIn(x, flake, "cat-file", "tag", ref)
		if err != nil {
			return fmt.Errorf("git cat-file tag %s: %w", ref, err)
		}
		t, err := delivery.ParseTag(res.Stdout)
		if err != nil {
			return fmt.Errorf("%s on origin is not a manifest, so the ids in use are not known: %w", strings.TrimPrefix(ref, "refs/fleet/"), err)
		}
		self.inUse[t.Manifest.ID] = true
		if delivery.IsOCI(t.Manifest.Store) {
			registries[t.Manifest.Store] = true
		}
	}
	if len(self.inUse) == 0 {
		return errors.New("no host's id is in use, so nothing is deleted: check that --flake names the fleet's inventory")
	}
	self.registries = slices.Sorted(maps.Keys(registries))
	self.retired = 2 * delivery.Window(window)
	at := "1 registry"
	if len(self.registries) != 1 {
		at = fmt.Sprintf("%d registries", len(self.registries))
	}
	x.UI.OK(plural(len(self.inUse), "id") + " in use, at " + at)
	return nil
}

// listVersions reads each registry's versions, and keeps those no host takes.
func (self *registryPrune) listVersions(x *engine.Ctx) error {
	now := deliveryNow()
	for _, addr := range self.registries {
		at, owner, name, err := packagesAt(x, addr)
		if err != nil {
			return err
		}
		versions, err := at.PackageVersions(x.Context, owner, name)
		if err != nil {
			return fmt.Errorf("listing the versions at %s: %w", addr, err)
		}
		n := 0
		for _, v := range versions {
			why := pruneReason(v, self.inUse, now, self.retired)
			if why == "" {
				continue
			}
			n++
			self.doomed = append(self.doomed, prunable{registry: addr, at: at, owner: owner, name: name, version: v, why: why})
			x.UI.Text("  " + addr + " " + v.ID + ": " + why)
		}
		x.UI.OK(fmt.Sprintf("%s: %s, %d that no host takes", addr, plural(len(versions), "version"), n))
	}
	return nil
}

// deleteVersions deletes what listVersions kept, after asking once.
func (self *registryPrune) deleteVersions(x *engine.Ctx) error {
	if len(self.doomed) == 0 {
		x.UI.OK("nothing to delete")
		return nil
	}
	return x.ApproveAll("Delete "+plural(len(self.doomed), "version")+"?", func() error {
		for _, d := range self.doomed {
			if err := d.at.DeletePackageVersion(x.Context, d.owner, d.name, d.version); err != nil {
				return fmt.Errorf("%s %s was not deleted: %w", d.registry, d.version.ID, err)
			}
			x.UI.OK("deleted " + d.registry + " " + d.version.ID)
		}
		return nil
	})
}

// packagesAt is the forge that runs the registry at addr, as the tools can
// ask it, with the package's owner and name there: GitHub's API for its
// registry, or the API of the Gitea or Forgejo the inventory declares
// (lib.mkFleet's forge), which runs its registry on its own host.
func packagesAt(x *engine.Ctx, addr string) (forge.Packages, string, string, error) {
	a, err := delivery.ParseOCI(addr)
	if err != nil {
		return nil, "", "", err
	}
	owner, name, ok := strings.Cut(a.Repository, "/")
	if !ok {
		return nil, "", "", fmt.Errorf("%s names no package under an owner", addr)
	}
	var at forge.Packages
	if a.Registry == githubRegistry {
		at = forge.API{Base: githubAPI, Token: os.Getenv(forge.TokenVariable), Client: forgeClient, Admit: x.Admit}
	} else {
		p, ok := forgeOf(x, forge.Repo{Host: a.Host}).(forge.Packages)
		if !ok {
			return nil, "", "", fmt.Errorf("%s: no forge the tools know runs this registry, so its versions cannot be listed", addr)
		}
		at = p
	}
	if err := at.Ready(x.Context); err != nil {
		return nil, "", "", fmt.Errorf("%s: %w", addr, err)
	}
	return at, owner, name, nil
}

// pruneReason is why v is deleted, or "" when it is kept: untagged and a day
// old or more, or tagged only with ids none of which is in use, and older
// than retired.
func pruneReason(v forge.PackageVersion, inUse map[string]bool, now time.Time, retired time.Duration) string {
	if v.Created.IsZero() || v.Created.After(now) {
		return ""
	}
	age := now.Sub(v.Created)
	old := plural(int(age/(24*time.Hour)), "day") + " old"
	if len(v.Tags) == 0 {
		if age < untaggedAge {
			return ""
		}
		return "untagged, " + old
	}
	for _, t := range v.Tags {
		if !delivery.ValidID(t) || inUse[t] {
			return ""
		}
	}
	if age < retired {
		return ""
	}
	return "tagged " + strings.Join(v.Tags, ", ") + ", an id no host uses, " + old
}
