package flows

// A host moving back from its registry to the forge. It fetches only from the
// registry, so the inventory commit that unsets its conf.fleet.delivery.url
// reaches it only in a delivery: when a host has a manifest, delivery/<host>,
// and its definition no longer sets the url, the maintainer's host deliver (and
// publish, which runs it) makes it one last delivery, with the id and registry of
// that manifest, which the host still has until it switches, and the tips of
// now. It takes it at its next sync, switches, and fetches from the forge
// from then on.
//
// The manifest stays while that last delivery is inside its window, so that
// a host that is off for a while still finds it there, and a change made in
// the meantime is delivered too; it is never signed anew for time alone
// (--renew, or half a window left). Once a run finds it past its window with
// nothing new, it removes delivery/<host> on origin, and later runs skip the
// host as one without a registry. A host that missed that window runs on what
// it has, and shows as stale in host check. The manifest goes only once the
// host's registry holds its last delivery; if it never got there, a new
// manifest is signed, with a new window. CI pushes the last delivery under the
// manifest the maintainer signed, as for any host, and never signs or deletes
// a manifest.

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/delivery"
	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/engine"
	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/fleetmgr"
)

// noRegistryReason is why a host without conf.fleet.delivery.url is skipped.
const noRegistryReason = "it does not deliver through a registry (conf.fleet.delivery.url is not set)"

// findLeaving settles, once the manifests are fetched, which hosts without a
// registry get a last delivery: those named that have a manifest, and with
// --all every host that has one. The others named are skipped, as before.
func (r *deliveryRun) findLeaving() {
	for _, h := range r.hosts {
		if !h.noRegistry || h.done() {
			continue
		}
		if !r.hasManifest(h.name) {
			if r.publishing {
				h.outcome = "none"
			} else {
				r.skip(h, noRegistryReason)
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
		h := &deliveryHost{name: name, noRegistry: true}
		r.hosts = append(r.hosts, h)
		r.leave(h)
	}
}

// hasManifest says whether origin has delivery/<name>, as the fetch left it.
func (r *deliveryRun) hasManifest(name string) bool {
	out, err := engine.Silently(r.x, nil, "git", "-C", r.flake, "rev-parse", "-q", "--verify", "refs/fleet/delivery/"+name)
	return err == nil && out != ""
}

// leave makes h a host moving back to the forge, with the registry, the id and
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
	h.leaving, h.noRegistry = true, false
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
	if r.ci {
		return r.ciLeaving(h)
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
	return r.forgetWhenDelivered(h)
}

// forgetManifest removes delivery/<host> on origin, once the host's last
// delivery has run its window: later runs skip the host.
func (r *deliveryRun) forgetManifest(h *deliveryHost) error {
	x, tag := r.x, delivery.TagPrefix+h.name
	x.UI.Note(h.name + "'s last delivery ran its window, to " + delivery.FormatTime(h.old.Manifest.NotAfter) +
		": its manifest goes, and it is a host without a registry from now on.")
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

// ciLeaving is the manifest step of a host moving back to the forge, in CI:
// the manifest the maintainer signed, if it still names the tips and is
// inside its window, as for any host (a user's branch that moved on is a
// floor it still holds). CI never signs or deletes a manifest.
func (r *deliveryRun) ciLeaving(h *deliveryHost) error {
	m := h.old.Manifest
	var why []string
	if m.Config != h.config {
		why = append(why, fmt.Sprintf("its manifest names config %s, but host/%s of the inventory is at %s",
			fleetmgr.Short(m.Config), h.name, fleetmgr.Short(h.config)))
	}
	if m.Secrets != h.secrets {
		why = append(why, fmt.Sprintf("its manifest names secrets %s, but host/%s of the secrets is at %s",
			fleetmgr.Short(m.Secrets), h.name, fleetmgr.Short(h.secrets)))
	}
	if !slices.Equal(userNames(m.Users), userNames(h.users)) {
		why = append(why, "its manifest lists other users than hosts/"+h.name+".yaml")
	}
	switch {
	case len(why) > 0:
		r.skip(h, strings.Join(why, "; ")+"; the maintainer's next host deliver signs its last delivery")
	case !r.now.Before(m.NotAfter):
		r.skip(h, "its last delivery ran its window; the maintainer's next host deliver removes its manifest")
	default:
		h.tag, h.tagObj, h.signed = h.old, h.oldObj, false
		r.x.UI.OK(h.name + ": its last delivery's manifest names the tips, good until " + delivery.FormatTime(m.NotAfter))
	}
	return nil
}

func userNames(fs []delivery.Floor) []string {
	var out []string
	for _, f := range fs {
		out = append(out, f.User)
	}
	return out
}

// forgetWhenDelivered removes the manifest of a host past its window only
// once its registry holds its last delivery: a version under that manifest.
// If it never got there, as when the registry asked for credentials and the
// workflow did not run, a new manifest gives it a new window. An https registry
// is not asked: its last delivery is the maintainer's own.
func (r *deliveryRun) forgetWhenDelivered(h *deliveryHost) error {
	m, x := h.old.Manifest, r.x
	if !r.oci() {
		r.skip(h, "its last delivery ran its window; a host deliver through its registry removes its manifest")
		return nil
	}
	if !delivery.IsOCI(m.Store) {
		return r.forgetManifest(h)
	}
	if x.Options.DryRun {
		h.outcome, h.reason = "dry", "dry run: its manifest would be deleted on origin once its registry holds its last delivery"
		return nil
	}
	c, err := r.registryOf(m.Store)
	var cur *delivery.OCIVersion
	if err == nil {
		x.UI.Command("GET " + c.Address.ManifestURL(m.ID) + "   # " + h.name)
		cur, err = c.Current(x.Context, m.ID)
	}
	if err != nil {
		if x.Context.Err() != nil {
			return err
		}
		if errors.Is(err, delivery.ErrCredentialsNeeded) {
			err = fmt.Errorf("the registry lets no one read it without credentials, so its hosts cannot read it either: %w", err)
		}
		r.fail(h, fmt.Errorf("reading %s before its manifest goes: %w", m.Store, err))
		return nil
	}
	if cur == nil || cur.ManifestTime.Before(h.old.Tagger) {
		return r.sign(h, "its last delivery never reached "+m.Store)
	}
	return r.forgetManifest(h)
}
