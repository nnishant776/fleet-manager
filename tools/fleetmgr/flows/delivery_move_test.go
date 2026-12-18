package flows

import (
	"strings"
	"testing"

	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/delivery"
)

const (
	oldRegistry = "oci://registry.example.org/example-org/fleet"
	newRegistry = "oci://registry2.example.org/example-org/fleet"
)

// A host's files give it the new registry: the url changed where it is set,
// added beside an id that took the fleet's, or taken out when the new one is
// the fleet's; what fleetmgr reads back is the new registry, with the id.
func TestRegistryMoveEdits(t *testing.T) {
	f, d := goldenFacts("desk1", nil), newHostDisk{Device: "/dev/vda"}
	own, inherits := goldenSettings, goldenSettings
	own.DeliveryURL, own.DeliveryID = oldRegistry, dlID
	inherits.DeliveryURL, inherits.DeliveryID, inherits.DeliveryInherited = fleetDeliveryURL, dlID, true
	plain := newHostFiles(f, d, goldenSettings)["conf.nix"]
	for name, c := range map[string]struct {
		files       map[string][]byte
		fleet, to   string
		wantChanged string
	}{
		"delivery.nix, its own url":           {map[string][]byte{"default.nix": plain, "delivery.nix": []byte(deliveryModule("desk1", oldRegistry, dlID, false))}, fleetDeliveryURL, newRegistry, "delivery.nix"},
		"delivery.nix, the fleet's":           {map[string][]byte{"default.nix": plain, "delivery.nix": []byte(deliveryModule("desk1", fleetDeliveryURL, dlID, true))}, fleetDeliveryURL, newRegistry, "delivery.nix"},
		"delivery.nix, to the fleet's":        {map[string][]byte{"default.nix": plain, "delivery.nix": []byte(deliveryModule("desk1", oldRegistry, dlID, false))}, fleetDeliveryURL, fleetDeliveryURL, "delivery.nix"},
		"conf.nix of host new, its own url":   {newHostFiles(f, d, own), fleetDeliveryURL, newRegistry, "conf.nix"},
		"conf.nix of host new, the fleet's":   {newHostFiles(f, d, inherits), fleetDeliveryURL, newRegistry, "conf.nix"},
		"conf.nix of host adopt, the fleet's": {skeletonFiles(f, inherits), fleetDeliveryURL, newRegistry, "conf.nix"},
	} {
		ch, err := registryMoveEdits(c.files, c.to, c.fleet)
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		if len(ch) != 1 || ch[0].name != c.wantChanged || ch[0].remove {
			t.Errorf("%s: %+v", name, ch)
			continue
		}
		after := map[string][]byte{}
		for k, v := range c.files {
			after[k] = v
		}
		after[ch[0].name] = ch[0].text
		url, id, ok := writtenDelivery(after, c.fleet)
		if !ok || url != c.to || id != dlID {
			t.Errorf("%s: reads back %q %q %v:\n%s", name, url, id, ok, ch[0].text)
		}
		if c.to == c.fleet && strings.Contains(string(ch[0].text), "url =") {
			t.Errorf("%s: the fleet's registry is written out:\n%s", name, ch[0].text)
		}
	}

	// What it cannot change is said, and nothing is changed.
	for name, files := range map[string]map[string][]byte{
		"set elsewhere": {"default.nix": []byte("{ common, ... }:\n{\n  conf.fleet = common;\n  conf.fleet.delivery.id = \"" + dlID + "\";\n}\n")},
		"set twice": {
			"a.nix": []byte("{ ... }:\n{\n  conf.fleet.delivery.url = \"" + oldRegistry + "\";\n}\n"),
			"b.nix": []byte("{ ... }:\n{\n  conf.fleet.delivery.url = \"" + oldRegistry + "\";\n  conf.fleet.delivery.id = \"" + dlID + "\";\n}\n"),
		},
		"no id": {"default.nix": plain},
	} {
		if ch, err := registryMoveEdits(files, newRegistry, fleetDeliveryURL); err == nil {
			t.Errorf("%s: changed %+v", name, ch)
		}
	}
}

// A host whose configuration names another registry than its manifest, with
// the same id, takes its delivery from the one its manifest names, until
// --moved says it has switched.
func TestFindMoving(t *testing.T) {
	tag := func(store, id string) *delivery.Tag {
		return &delivery.Tag{Manifest: delivery.Manifest{Host: "laptop3", Store: store, ID: id}}
	}
	for name, c := range map[string]struct {
		old            *delivery.Tag
		url            string
		moved, leaving bool
		wantURL, to    string
	}{
		"moving":                {tag(oldRegistry, dlID), newRegistry, false, false, oldRegistry, newRegistry},
		"moved":                 {tag(oldRegistry, dlID), newRegistry, true, false, newRegistry, ""},
		"the same registry":     {tag(newRegistry, dlID), newRegistry, false, false, newRegistry, ""},
		"another id":            {tag(oldRegistry, strings.Repeat("f", 32)), newRegistry, false, false, newRegistry, ""},
		"no manifest":           {nil, newRegistry, false, false, newRegistry, ""},
		"leaving for the forge": {tag(oldRegistry, dlID), newRegistry, false, true, newRegistry, ""},
	} {
		x, _, out := newFakeCtx(nil)
		h := &deliveryHost{name: "laptop3", settings: deliverySettings{URL: c.url, ID: dlID}, old: c.old, leaving: c.leaving}
		r := &deliveryRun{x: x, moved: c.moved, hosts: []*deliveryHost{h}}
		r.findMoving()
		if h.settings.URL != c.wantURL || h.movingTo != c.to {
			t.Errorf("%s: delivers to %s, moving to %q", name, h.settings.URL, h.movingTo)
		}
		if c.to != "" && !strings.Contains(out.String(), "fleetmgr host enroll laptop3 finishes the move") {
			t.Errorf("%s: not said:\n%s", name, out)
		}
	}
}

// --moved goes only with hosts named.
func TestDeliverMovedNamesTheHosts(t *testing.T) {
	for _, extra := range []map[string]string{{"all": "true"}, {"host": "laptop3", "ci": "true"}} {
		x, _, _ := newFakeCtx(nil)
		x.Values["moved"], x.Values["protocol"] = "true", "oci"
		for k, v := range extra {
			x.Values[k] = v
		}
		if err := deliverStart(x); err != errMovedAll {
			t.Errorf("%v: %v", extra, err)
		}
		forgetDeliveryRun(x)
	}
}

// A switched host whose sync found no file at its new registry yet has
// moved; another notice is a gap.
func TestMoveGaps(t *testing.T) {
	tg := &delivery.Tag{Manifest: delivery.Manifest{Config: strings.Repeat("a", 40), Secrets: strings.Repeat("b", 40)}}
	s := hostDelivery{accepted: strings.Repeat("a", 40), acceptedHost: strings.Repeat("b", 40), notice: "delivery-missing"}
	if g := s.moveGaps("laptop3", tg); len(g) != 0 {
		t.Errorf("delivery-missing: %v", g)
	}
	s.notice = "delivery-refused"
	if g := s.moveGaps("laptop3", tg); len(g) != 1 {
		t.Errorf("delivery-refused: %v", g)
	}
	s.notice, s.accepted = "", strings.Repeat("c", 40)
	if g := s.moveGaps("laptop3", tg); len(g) != 1 || !strings.Contains(g[0], "its configuration is at") {
		t.Errorf("not switched: %v", g)
	}
}
