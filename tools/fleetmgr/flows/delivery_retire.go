package flows

// fleetmgr secrets host-retire, for a host that took its configuration from a
// registry: in this order, its manifest, delivery/<host>, goes from the
// inventory, so that nothing more is delivered to it; its branch goes, as for
// any host; its tag stays at the registry, since deleting it needs the
// package's Admin role, which nothing of the fleet holds (the step says so,
// and changes nothing there); and what to rotate includes its last file, which
// stays on its disk and which its key opens for good. A host that took no
// deliveries, or a run with no inventory known, gets none of this.

import (
	"errors"
	"strings"

	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/engine"
	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/fleetmgr"
)

// noRetireInventory leaves the registry steps out when no inventory is known to
// tell whether the host took deliveries.
func noRetireInventory(x *engine.Ctx) bool {
	path, _ := deliveryInventory(x)
	return path == ""
}

var retireDeliveryTagStep = engine.Step{
	Title: "Remove {{.host}}'s manifest, delivery/{{.host}}",
	Why: "A host that took its configuration from a registry has a manifest in the inventory, which names what it may take. " +
		"It goes from origin first, so that nothing more is delivered to the host: CI uploads only under a manifest. " +
		"A host the inventory has no manifest of took no deliveries, and nothing is done.",
	Hide: noRetireInventory,
	Do:   engine.Func(removeDeliveryTag),
}

var retireDeliveryIDStep = engine.Step{
	Title: "Leave {{.host}}'s tag at its registry",
	Why: "Nothing is sent. Nothing of the fleet can delete the tag: this run holds no registry credential, and the inventory's workflow " +
		"has the package's Write role, not Admin. Its old, encrypted version stays until you delete it in the package's settings; " +
		"nothing new is delivered to the host, its manifest being gone.",
	Hide: noRetireInventory,
	When: func(x *engine.Ctx) (bool, string) {
		if x.Value("retire_id") == "" {
			return false, "it took no deliveries"
		}
		return true, ""
	},
	Do: engine.Func(forgetRegistryTag),
}

var retireDeliveryRotateStep = engine.Step{
	Title: "Also to rotate, as it took deliveries",
	Why:   "What the host could decrypt includes the files its registry gave it.",
	Hide:  noRetireInventory,
	When: func(x *engine.Ctx) (bool, string) {
		if x.Value("retire_id") == "" {
			return false, "it took no deliveries"
		}
		return true, ""
	},
	Do: engine.Show("  4. Its last file from {{.retire_registry}} stays on its disk, and its bundle key opens it for good: it holds host/{{.host}} of the\n" +
		"     inventory and of the secrets, and the branches of the users it lists, as they were then. Rotate what\n" +
		"     their files held for {{.host}}, as in 3, and keep in mind that its configuration as of then is known.\n" +
		"  5. Remove {{.host}}'s folder from the inventory, and publish, so that no deliver asks for it again."),
}

// retireInventory is the inventory checkout the registry steps work in, and the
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

// removeDeliveryTag reads the host's manifest, as retire_registry and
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
	obj, _ := engine.Silently(x, nil, "git", "-C", inv, "rev-parse", "-q", "--verify", kept)
	if obj == "" {
		x.UI.Skip("the inventory has no manifest of " + host + ": it took no deliveries")
		return nil
	}
	r := &deliveryRun{x: x, flake: inv, signers: signers}
	h := &deliveryHost{name: host}
	if err := r.checkTag(h, kept); err != nil {
		return errors.New("delivery/" + host + ": " + err.Error())
	}
	m := h.tag.Manifest
	x.Values["retire_registry"], x.Values["retire_id"], x.Values["retire_inventory"] = m.Store, m.ID, inv
	x.UI.OK(host + " took its configuration from " + m.Store + ", as id " + m.ID)
	if !onOrigin {
		x.UI.OK("origin has no delivery/" + host + " any more")
		return nil
	}
	if ok, err := x.Approve("Delete delivery/" + host + " on origin?"); !ok || err != nil {
		return err
	}
	if _, err := engine.Cmd("git", "-C", inv, "push", "--force-with-lease=refs/tags/delivery/"+host+":"+obj, "origin", ":refs/tags/delivery/"+host).
		Explain(func(res engine.Result) string {
			if strings.Contains(res.Stderr, "stale info") {
				return "origin's delivery/" + host + " changed since this run read it: run this again"
			}
			return ""
		}).OK("deleted on origin").Run(x); err != nil {
		return err
	}
	if out, _ := engine.Silently(x, nil, "git", "-C", inv, "rev-parse", "-q", "--verify", "refs/tags/delivery/"+host); out != "" {
		_, err = engine.Cmd("git", "-C", inv, "tag", "-d", "delivery/"+host).Quiet().OK("and in your clone").Run(x)
	}
	return err
}

// forgetRegistryTag is the retire of a host on an oci:// registry, which can
// delete nothing there: the workflow pushes with Write, never Admin, so its
// tag, and the versions under it, stay until deleted in the package's
// settings. Nothing new reaches it, since its manifest is gone; the copy
// kept here is forgotten.
func forgetRegistryTag(x *engine.Ctx) error {
	x.UI.Note("The tag " + x.Value("retire_id") + " stays at " + x.Value("retire_registry") + ": deleting it needs the package's Admin role, which the inventory's workflow is never given. " +
		"Its old, encrypted version stays until you delete it in the package's settings; nothing new is delivered to " + x.Value("host") +
		", whose manifest is gone.")
	if x.Options.DryRun {
		return nil
	}
	_, err := fleetmgr.GitRead(x.Value("retire_inventory"), "update-ref", "-d", "refs/fleet/delivery/"+x.Value("host")).OK("forgot its manifest").Run(x)
	return err
}
