package flows

// fleetmgr secrets host-retire, for a host that took its configuration from a
// store: in this order, its manifest, delivery/<host>, goes from the
// inventory, so that nothing more is delivered to it; its branch goes, as for
// any host; its id is retired at the store, which then answers 404 to it and
// refuses uploads; and what to rotate includes its last file, which stays on
// its disk and which its key opens for good. A host that took no deliveries,
// or a run with no inventory known, gets none of this. A host on an oci://
// registry keeps its tag there: deleting it needs the package's Admin role,
// which nothing of the fleet holds; the step says so, and changes nothing
// there.

import (
	"errors"
	"strings"

	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/delivery"
	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/engine"
	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/fleetmgr"
)

// noRetireInventory leaves the store steps out when no inventory is known to
// tell whether the host took deliveries.
func noRetireInventory(x *engine.Ctx) bool {
	path, _ := deliveryInventory(x)
	return path == ""
}

var retireDeliveryTagStep = engine.Step{
	Title: "Remove {{.host}}'s manifest, delivery/{{.host}}",
	Why: "A host that took its configuration from a store has a manifest in the inventory, which names what it may take. " +
		"It goes from origin first, so that nothing more is delivered to the host: CI uploads only under a manifest. " +
		"A host the inventory has no manifest of took no deliveries, and nothing is done.",
	Hide: noRetireInventory,
	Do:   engine.Func(removeDeliveryTag),
}

var retireDeliveryIDStep = engine.Step{
	Title: "Retire {{.host}}'s id at its store, or leave its tag at the registry",
	Why: "At an https:// store: a request signed with your key, as deliver's are. The store then answers 404 to the host and refuses uploads for it; " +
		"its files stay in the store's history, and fleetmgr store revive undoes it, for a host retired by mistake. " +
		"At an oci:// registry: nothing is sent. Its tag cannot be deleted with the workflow's Write role, by design, so its old, encrypted version " +
		"stays until you delete it in the package's settings; nothing new is delivered to it, its manifest being gone.",
	Hide: noRetireInventory,
	When: func(x *engine.Ctx) (bool, string) {
		if x.Value("retire_id") == "" {
			return false, "it took no deliveries"
		}
		return true, ""
	},
	Do: engine.Func(func(x *engine.Ctx) error { return markDeliveryID(x, "retire") }),
}

var retireDeliveryRotateStep = engine.Step{
	Title: "Also to rotate, as it took deliveries",
	Why:   "What the host could decrypt includes the files the store gave it.",
	Hide:  noRetireInventory,
	When: func(x *engine.Ctx) (bool, string) {
		if x.Value("retire_id") == "" {
			return false, "it took no deliveries"
		}
		return true, ""
	},
	Do: engine.Show("  4. Its last file from {{.retire_store}} stays on its disk, and its bundle key opens it for good: it holds host/{{.host}} of the\n" +
		"     inventory and of the secrets, and the branches of the users it lists, as they were then. Rotate what\n" +
		"     their files held for {{.host}}, as in 3, and keep in mind that its configuration as of then is known.\n" +
		"  5. Remove {{.host}}'s folder from the inventory, and publish, so that no deliver asks for it again."),
}

// retireInventory is the inventory checkout the store steps work in, and the
// keys its tags are checked against.
func retireInventory(x *engine.Ctx) (path, signers string, err error) {
	path, _ = deliveryInventory(x)
	if path == "" {
		return "", "", errors.New("no inventory is known (--inventory)")
	}
	origin, err := fleetmgr.OriginOf(x, path)
	if err != nil {
		return "", "", err
	}
	signers, err = trustedSignersFor(x, origin, path)
	return path, signers, err
}

// removeDeliveryTag reads the host's manifest, as retire_store and
// retire_id, and deletes delivery/<host> on origin. The copy kept in
// refs/fleet/delivery/ stays until the id is retired, so that a run that
// stops in between can go on.
func removeDeliveryTag(x *engine.Ctx) error {
	host := x.Value("host")
	inv, signers, err := retireInventory(x)
	if err != nil {
		return err
	}
	kept := "refs/fleet/delivery/" + host
	_, ferr := engine.Silently(x, nil, "git", "-C", inv, "-c", "fetch.fsckObjects=true", "fetch", "-q", "origin",
		"+refs/tags/delivery/"+host+":"+kept)
	onOrigin := ferr == nil
	if obj, _ := engine.Silently(x, nil, "git", "-C", inv, "rev-parse", "-q", "--verify", kept); obj == "" {
		x.UI.Skip("the inventory has no manifest of " + host + ": it took no deliveries")
		return nil
	}
	r := &deliveryRun{x: x, flake: inv, signers: signers}
	h := &deliveryHost{name: host}
	if err := r.checkTag(h, kept); err != nil {
		return errors.New("delivery/" + host + ": " + err.Error())
	}
	m := h.tag.Manifest
	x.Values["retire_store"], x.Values["retire_id"], x.Values["retire_inventory"] = m.Store, m.ID, inv
	x.UI.OK(host + " took its configuration from " + m.Store + ", as id " + m.ID)
	if !onOrigin {
		x.UI.OK("origin has no delivery/" + host + " any more")
		return nil
	}
	if ok, err := x.Approve("Delete delivery/" + host + " on origin?"); !ok || err != nil {
		return err
	}
	if _, err := engine.Cmd("git", "-C", inv, "push", "origin", ":refs/tags/delivery/"+host).OK("deleted on origin").Run(x); err != nil {
		return err
	}
	if out, _ := engine.Silently(x, nil, "git", "-C", inv, "rev-parse", "-q", "--verify", "refs/tags/delivery/"+host); out != "" {
		_, err = engine.Cmd("git", "-C", inv, "tag", "-d", "delivery/"+host).Quiet().OK("and in your clone").Run(x)
	}
	return err
}

// markDeliveryID retires or revives the id retire_id at the store
// retire_store, with a request signed with your key in the inventory
// retire_inventory; a retire then forgets the copy of the manifest kept
// there.
func markDeliveryID(x *engine.Ctx, what string) error {
	inv, store, id := x.Value("retire_inventory"), x.Value("retire_store"), x.Value("retire_id")
	if delivery.IsOCI(store) {
		return markRegistryID(x, what, inv, store, id)
	}
	origin, err := fleetmgr.OriginOf(x, inv)
	if err != nil {
		return err
	}
	signers, err := trustedSignersFor(x, origin, inv)
	if err != nil {
		return err
	}
	x.UI.Command("POST " + strings.TrimRight(store, "/") + "/v1/" + what + "/" + id)
	if x.Options.DryRun {
		x.UI.Skip("dry run: not sent")
		return nil
	}
	r := &deliveryRun{x: x, flake: inv, signers: signers}
	defer r.cleanup()
	c, err := r.storeOf(store)
	if err != nil {
		return err
	}
	if what == "revive" {
		err = c.Revive(x.Context, id)
	} else {
		err = c.Retire(x.Context, id)
	}
	if err != nil {
		return err
	}
	if what == "revive" {
		x.UI.OK("revived: the store serves its newest file again")
		return nil
	}
	x.UI.OK("retired: the store answers 404 for it now")
	_, err = gitRead(inv, "update-ref", "-d", "refs/fleet/delivery/"+x.Value("host")).OK("forgot its manifest").Run(x)
	return err
}

// markRegistryID is the retire of a host on an oci:// registry, which can
// delete nothing there: the workflow pushes with Write, never Admin, so its
// tag, and the versions under it, stay until deleted in the package's
// settings. Nothing new reaches it, since its manifest is gone; the copy
// kept here is forgotten, as for a store. A revive has nothing to undo.
func markRegistryID(x *engine.Ctx, what, inv, store, id string) error {
	if what == "revive" {
		return errors.New(store + " is an oci:// registry, where a retire deletes nothing: there is nothing to revive. " +
			"Deliver the host again, which signs a new manifest: fleetmgr deliver " + x.Value("host"))
	}
	x.UI.Note("The tag " + id + " stays at " + store + ": deleting it needs the package's Admin role, which the inventory's workflow is never given. " +
		"Its old, encrypted version stays until you delete it in the package's settings; nothing new is delivered to " + x.Value("host") +
		", whose manifest is gone.")
	if x.Options.DryRun {
		return nil
	}
	_, err := gitRead(inv, "update-ref", "-d", "refs/fleet/delivery/"+x.Value("host")).OK("forgot its manifest").Run(x)
	return err
}

// StoreRevive undoes the retire of a host's id at its store, for a host
// retired by mistake: the store is its only source, so until then it learns
// nothing new.
var StoreRevive = &engine.Flow{
	Path:  []string{"store", "revive"},
	Title: "Revive a host's id at its store",
	Short: "Undo the retire of a host's id at its store, for a host retired by mistake",
	Long: "fleetmgr secrets host-retire retires the id of a host that took its configuration from a store: the store\n" +
		"answers 404 to it from then on and refuses uploads for it, and keeps its files. A host retired by mistake\n" +
		"can then learn nothing new, since the store is its only source. This undoes it, with a request signed with\n" +
		"your key, as deliver's are. The store and the id are the host's conf.fleet.delivery in the inventory, or\n" +
		"--delivery and --delivery-id when its folder is gone. Then deliver the host again: its manifest went with\n" +
		"the retire. It is for https:// stores only: a retire deletes nothing at an oci:// registry.",
	Example: "  fleetmgr store revive desk1 --flake inventory\n" +
		"  fleetmgr store revive desk1 --flake inventory --delivery https://store.example.org --delivery-id 0123456789abcdef0123456789abcdef",
	Args: []string{"host"},
	Inputs: []engine.Input{
		fleetmgr.FlakeInput,
		{Name: "host", Prompt: "Which host?", Pattern: `^[a-z0-9][a-z0-9-]{0,62}$`, Help: "The host whose id to revive"},
		deliveryStoreInput, deliveryIDInput,
	},
	Needs: []string{"git", "nix", "ssh-keygen"},
	Steps: []engine.Step{
		{
			Title: "Find {{.host}}'s store and id",
			Why:   "--delivery and --delivery-id when given, otherwise the host's conf.fleet.delivery in the inventory.",
			Do:    engine.Func(findReviveID),
		},
		{
			Title: "Revive its id at the store",
			Why:   "A request signed with your key, which the store takes from the maintainer only. It is idempotent.",
			Do:    engine.Func(func(x *engine.Ctx) error { return markDeliveryID(x, "revive") }),
		},
		{
			Title: "Next",
			Why:   "Its manifest went with the retire, so the store's newest file for it is one it may refuse.",
			Do:    engine.Show("Deliver it again, which signs a new manifest:\n  fleetmgr deliver {{.host}} --flake {{.flake}}"),
		},
	},
}

func findReviveID(x *engine.Ctx) error {
	x.Values["retire_inventory"] = x.Value("flake")
	store, id := x.Value("delivery"), x.Value("delivery-id")
	switch {
	case store != "" && id != "":
	case store != "" || id != "":
		return errors.New("give both --delivery and --delivery-id, or neither to read them from the inventory")
	default:
		settings, err := readDeliverySettings(x, x.Value("flake"))
		if err != nil {
			return err
		}
		s, ok := settings[x.Value("host")]
		if !ok {
			return errors.New(x.Value("host") + " has no store in the inventory (conf.fleet.delivery.url): give --delivery and --delivery-id")
		}
		store, id = s.URL, s.ID
	}
	x.Values["retire_store"], x.Values["retire_id"] = store, id
	x.UI.OK(x.Value("host") + "'s id at " + store + " is " + id)
	return nil
}
