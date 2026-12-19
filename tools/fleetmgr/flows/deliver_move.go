package flows

// A host moving from one registry to another. It fetches only from the
// registry its running configuration names, and refuses a manifest that names
// another, so the inventory commit that gives it its new registry reaches it
// only from its old one. While its configuration names another registry than
// its manifest, with the same id, its deliveries keep going to the registry
// its manifest names, with the tips of now, which carry the change. Once it
// runs the configuration with the new registry, host deliver --moved, which
// fleetmgr host enroll runs when it has seen the switch, signs its manifest
// for the new registry, and its file goes there. CI pushes under the
// maintainer's manifest, as for any host, so it follows the same registry.

import (
	"errors"

	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/delivery"
	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/engine"
)

// movedInput is --moved, for host deliver.
var movedInput = engine.Input{Name: "moved", Prompt: "Have the hosts named switched to their new registry?", Bool: true,
	Help: "For a host whose registry changed: it runs the configuration with the new one, so its manifest is signed for it and its file goes there. " +
		"fleetmgr host enroll gives it once it has seen the host switch; without it such a host gets its deliveries from its old registry, which carry the change. " +
		"Only with hosts named, not --all or --ci"}

// errMovedAll refuses --moved for more than the hosts named.
var errMovedAll = errors.New("--moved says that the hosts named have switched to their new registry, each once it is seen: name them, without --all or --ci")

// findMoving settles which hosts are moving to another registry: those whose
// configuration names another registry than their manifest, with the same
// id. Without --moved each takes its delivery from the registry its manifest
// names; with it, the hosts named have switched, and their manifests are
// signed for their new registry.
func (self *deliveryRun) findMoving() {
	for _, h := range self.live() {
		if h.leaving || h.old == nil {
			continue
		}
		m := h.old.Manifest
		if m.Store == h.settings.URL || m.ID != h.settings.ID || !delivery.IsOCI(m.Store) {
			continue
		}
		if self.moved {
			self.x.UI.Note(h.name + " runs the configuration with its new registry, " + h.settings.URL + " (--moved): its manifest is signed for it, and its file goes there, no longer to " + m.Store + ".")
			continue
		}
		h.movingTo, h.settings.URL = h.settings.URL, m.Store
		self.x.UI.Note(h.name + "'s registry changed, from " + m.Store + " to " + h.movingTo + ". It fetches from " + m.Store +
			" until it runs the configuration that names the new one, so its delivery goes there, and carries the change; " +
			"fleetmgr host enroll " + h.name + " finishes the move.")
	}
}
