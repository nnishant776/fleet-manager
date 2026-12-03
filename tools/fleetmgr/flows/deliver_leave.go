package flows

// A host moving back from its store to the forge. It fetches only from the
// store, so the inventory commit that unsets its conf.fleet.delivery.url
// reaches it only in a delivery: when a host has a manifest, delivery/<host>,
// and its definition no longer sets the url, the maintainer's deliver (and
// publish, which runs it) makes it one last delivery, with the id and store of
// that manifest, which the host still has until it switches, and the tips of
// now. It takes it at its next sync, switches, and fetches from the forge
// from then on.
//
// The manifest stays while that last delivery is inside its window, so that
// a host that is off for a while still finds it there, and a change made in
// the meantime is delivered too; it is never signed anew for time alone
// (--renew, or half a window left). Once a run finds it past its window with
// nothing new, it removes delivery/<host> on origin, and later runs skip the
// host as one without a store. A host that missed that window runs on what
// it has, and shows as stale in host check. CI never does any of this: it
// cannot sign.

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/delivery"
	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/engine"
)

// noStoreReason is why a host without conf.fleet.delivery.url is skipped.
const noStoreReason = "it does not deliver through a store (conf.fleet.delivery.url is not set)"

// findLeaving settles, once the manifests are fetched, which hosts without a
// store get a last delivery: those named that have a manifest, and with
// --all every host that has one. The others named are skipped, as before.
func (r *deliveryRun) findLeaving() {
	if r.ci {
		return
	}
	for _, h := range r.hosts {
		if !h.noStore || h.done() {
			continue
		}
		if !r.hasManifest(h.name) {
			if r.publishing {
				h.outcome = "none"
			} else {
				r.skip(h, noStoreReason)
			}
			continue
		}
		r.leave(h)
	}
	if !r.all {
		return
	}
	out, _ := engine.Silently(r.x, nil, "git", "-C", r.flake, "for-each-ref", "--format=%(refname:lstrip=3)", "refs/fleet/delivery/")
	for _, name := range strings.Fields(out) {
		if slices.ContainsFunc(r.hosts, func(h *deliveryHost) bool { return h.name == name }) {
			continue
		}
		h := &deliveryHost{name: name, noStore: true}
		r.hosts = append(r.hosts, h)
		r.leave(h)
	}
}

// hasManifest says whether origin has delivery/<name>, as the fetch left it.
func (r *deliveryRun) hasManifest(name string) bool {
	out, err := engine.Silently(r.x, nil, "git", "-C", r.flake, "rev-parse", "-q", "--verify", "refs/fleet/delivery/"+name)
	return err == nil && out != ""
}

// leave makes h a host moving back to the forge, with the store, the id and
// the window of its manifest.
func (r *deliveryRun) leave(h *deliveryHost) {
	if !delivery.ValidHost(h.name) {
		r.fail(h, fmt.Errorf("%q is not a name a manifest can hold", h.name))
		return
	}
	if err := r.checkTag(h, "refs/fleet/delivery/"+h.name); err != nil {
		r.fail(h, fmt.Errorf("its conf.fleet.delivery.url is not set, and delivery/%s on origin is not a manifest you can build on: %w", h.name, err))
		return
	}
	t := *h.tag
	m := t.Manifest
	h.tag = nil
	if _, err := engine.Silently(r.x, nil, "git", "-C", r.flake, "rev-parse", "-q", "--verify", "refs/remotes/origin/host/"+h.name); err != nil {
		r.skip(h, "its manifest delivery/"+h.name+" is on origin, but the inventory has no host/"+h.name+
			": if it was retired, delete the tag (git -C "+r.flake+" push origin :refs/tags/delivery/"+h.name+")")
		return
	}
	days := int(m.NotAfter.Sub(t.Tagger) / (24 * time.Hour))
	if days < 1 {
		days = defaultWindowDays
	}
	h.settings = deliverySettings{URL: m.Store, ID: m.ID, WindowDays: days}
	if r.repo == "" {
		h.settings.SecretsURL, _ = engine.Silently(r.x, nil, "nix", "eval", "--raw",
			r.flake+"#nixosConfigurations."+h.name+".config.conf.secrets.repo.url")
	}
	h.leaving, h.noStore = true, false
	r.x.UI.Note(h.name + " no longer sets conf.fleet.delivery.url, and has a manifest: it gets a last delivery from " + m.Store +
		", which moves it back to the forge.")
}

// manifestLeaving is the manifest step of a host moving back to the forge:
// a new manifest when a tip moved, the one there while it is inside its
// window, and once it is past it with nothing new, no manifest at all.
func (r *deliveryRun) manifestLeaving(h *deliveryHost) error {
	m := h.old.Manifest
	bad, err := r.rewritten(h, m)
	if err != nil {
		return err
	}
	if bad != "" {
		r.skip(h, bad+", so its manifest stays as it is; look at it with the user before going on")
		return nil
	}
	var why []string
	if m.Config != h.config {
		why = append(why, "host/"+h.name+" of the inventory moved")
	}
	if m.Secrets != h.secrets {
		why = append(why, "host/"+h.name+" of the secrets moved")
	}
	if !slices.Equal(m.Users, h.users) {
		why = append(why, "its users' branches moved")
	}
	if len(why) > 0 {
		return r.sign(h, "it moves back to the forge, and "+strings.Join(why, "; "))
	}
	if r.now.Before(m.NotAfter) {
		h.tag, h.tagObj, h.signed = h.old, h.oldObj, false
		r.x.UI.OK(h.name + ": its last delivery's manifest names the tips, good until " + delivery.FormatTime(m.NotAfter))
		return nil
	}
	return r.forgetManifest(h)
}

// forgetManifest removes delivery/<host> on origin, once the host's last
// delivery has run its window: later runs skip the host.
func (r *deliveryRun) forgetManifest(h *deliveryHost) error {
	x, tag := r.x, delivery.TagPrefix+h.name
	x.UI.Note(h.name + "'s last delivery ran its window, to " + delivery.FormatTime(h.old.Manifest.NotAfter) +
		": its manifest goes, and it is a host without a store from now on.")
	if ok, err := x.Approve("Delete " + tag + " on origin?"); !ok || err != nil {
		return err
	}
	if x.Options.DryRun {
		h.outcome, h.reason = "dry", "dry run: its manifest would be deleted on origin"
		return nil
	}
	if _, err := engine.Cmd("git", "-C", r.flake, "push", "--force-with-lease=refs/tags/"+tag+":"+h.oldObj, "origin",
		":refs/tags/"+tag).OK("deleted " + tag + " on origin").Run(x); err != nil {
		return err
	}
	for _, ref := range []string{"refs/fleet/delivery/" + h.name, "refs/tags/" + tag} {
		if out, _ := engine.Silently(x, nil, "git", "-C", r.flake, "rev-parse", "-q", "--verify", ref); out != "" {
			if _, err := gitRead(r.flake, "update-ref", "-d", ref).Run(x); err != nil {
				return err
			}
		}
	}
	h.outcome = "moved"
	return nil
}
