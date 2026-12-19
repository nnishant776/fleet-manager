package flows

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/delivery"
	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/nixedit"
)

// conf.fleet.delivery leaves a host's folder: delivery.nix as host enroll
// --delivery writes it goes altogether; elsewhere each binding goes, and the
// rest of the file stays.
func TestDeliveryRemoval(t *testing.T) {
	written := deliveryModule("desk1", "oci://acme.test/example-org/fleet-delivery", "0123456789abcdef0123456789abcdef", false)
	nested := `{ ... }:
{
  conf.fleet = {
    repo.url = "ssh://git@forge/inventory.git";
    # It takes its configuration from this registry.
    delivery = {
      url = "oci://acme.test/example-org/fleet-delivery";
      id = "0123456789abcdef0123456789abcdef";
    };
  };
}
`
	dotted := `{ ... }:
{
  conf.host.name = "desk1";
  conf.fleet.delivery.url = "oci://acme.test/example-org/fleet-delivery";
  conf.fleet.delivery.id = "0123456789abcdef0123456789abcdef";
}
`
	other := `{ ... }:
{
  conf.fleet.delivery.url = "oci://acme.test/example-org/fleet-delivery";
  conf.fleet.delivery.id = "0123456789abcdef0123456789abcdef";
  services.openssh.enable = true;
}
`
	ch, maybes, err := deliveryRemoval(map[string][]byte{
		"delivery.nix": []byte(written), "conf.nix": []byte(nested), "default.nix": []byte(dotted), "hardware.nix": []byte("{ ... }: { }\n"),
	})
	if err != nil || len(maybes) != 0 {
		t.Fatalf("%v %v", err, maybes)
	}
	if len(ch) != 3 {
		t.Fatalf("%d changes, want 3: %+v", len(ch), ch)
	}
	byName := map[string]folderChange{}
	for _, c := range ch {
		byName[c.name] = c
	}
	if !byName["delivery.nix"].remove {
		t.Error("delivery.nix as fleetmgr writes it is not removed")
	}
	for _, name := range []string{"conf.nix", "default.nix"} {
		c := byName[name]
		if c.remove || strings.Contains(string(c.text), "delivery") || strings.Contains(string(c.text), "this registry") {
			t.Errorf("%s:\n%s", name, c.text)
		}
		f, err := nixedit.Parse(c.text)
		if err != nil {
			t.Errorf("%s does not parse: %v", name, err)
		} else if len(f.Find([]string{"conf", "fleet", "delivery"})) != 0 {
			t.Errorf("%s still sets it", name)
		}
	}
	if !strings.Contains(string(byName["conf.nix"].text), `repo.url = "ssh://git@forge/inventory.git";`) ||
		!strings.Contains(string(byName["default.nix"].text), `conf.host.name = "desk1";`) {
		t.Errorf("the rest went too:\n%s\n%s", byName["conf.nix"].text, byName["default.nix"].text)
	}

	// The fleet's registry: delivery.nix and conf.nix set the id alone.
	s := goldenSettings
	s.DeliveryURL, s.DeliveryID, s.DeliveryInherited = "oci://acme.test/example-org/fleet-delivery", "0123456789abcdef0123456789abcdef", true
	conf := newHostFiles(goldenFacts("desk1", nil), newHostDisk{Device: "/dev/vda"}, s)["conf.nix"]
	ch, maybes, err = deliveryRemoval(map[string][]byte{
		"delivery.nix": []byte(deliveryModule("desk1", s.DeliveryURL, s.DeliveryID, true)), "conf.nix": conf,
	})
	byName = map[string]folderChange{}
	for _, c := range ch {
		byName[c.name] = c
	}
	if err != nil || len(maybes) != 0 || len(ch) != 2 || !byName["delivery.nix"].remove ||
		byName["conf.nix"].remove || strings.Contains(string(byName["conf.nix"].text), "delivery") {
		t.Errorf("the fleet's registry: %v %v %+v", err, maybes, ch)
	}

	// A delivery.nix that sets something else as well is edited, not removed.
	ch, _, err = deliveryRemoval(map[string][]byte{"delivery.nix": []byte(other)})
	if err != nil || len(ch) != 1 || ch[0].remove || !strings.Contains(string(ch[0].text), "services.openssh.enable = true;") {
		t.Errorf("%v %+v", err, ch)
	}

	// What the scan does not follow is named, for a folder that sets it
	// nowhere it can see.
	ch, maybes, err = deliveryRemoval(map[string][]byte{"default.nix": []byte("{ common, ... }:\n{\n  conf.fleet = common;\n}\n")})
	if err != nil || len(ch) != 0 || len(maybes) != 1 || maybes[0] != "default.nix, line 3" {
		t.Errorf("%v %+v %v", err, ch, maybes)
	}
}

func TestEmptyModule(t *testing.T) {
	for src, want := range map[string]bool{
		"{ ... }:\n{\n}\n":                        true,
		"# a comment\n{ ... }:\n{\n  # more\n}\n": true,
		"_: { }":                      true,
		"{ }":                         true,
		"{ lib, ... }: { }":           true,
		"{ ... }: { a = 1; }":         false,
		"{ ... }: { imports = [ ]; }": false,
	} {
		if got := emptyModule([]byte(src)); got != want {
			t.Errorf("%q: %v", src, got)
		}
	}
}

// --forge and --delivery ask for opposite things; --forge turns a host whose
// definition gives it a registry into one that leaves it.
func TestForgeInput(t *testing.T) {
	x, _, _ := newFakeCtx(nil)
	x.Values["delivery"] = "oci://acme.test/example-org/fleet-delivery"
	if _, err := forgeInput.Resolve(x, "true"); err == nil {
		t.Error("--forge with --delivery taken")
	}
	if v, err := forgeInput.Resolve(x, "false"); err != nil || v != "false" {
		t.Errorf("%q %v", v, err)
	}
	x.Values["delivery"], x.Values["delivery_url"] = "", "oci://acme.test/example-org/fleet-delivery"
	if !takesDeliveries(x) {
		t.Error("a host with a registry does not take deliveries")
	}
	x.Values["forge"] = "true"
	if takesDeliveries(x) {
		t.Error("--forge: still takes deliveries")
	}
	if ok, why := movesToForge(x); ok || why != "it fetches from the forge already" {
		t.Errorf("no registry, origin the forge: %v %q", ok, why)
	}
	x.Values["origin"] = deliveryMirror
	if ok, _ := movesToForge(x); !ok {
		t.Error("a host on its delivery mirror does not move")
	}
	for _, s := range forgeSteps {
		x.Values["forge"] = "false"
		if !s.Hide(x) {
			t.Errorf("%q shown without --forge", s.Title)
		}
		x.Values["forge"] = "true"
		if s.Hide(x) {
			t.Errorf("%q hidden with --forge", s.Title)
		}
	}
}

// The forge steps come after the keys are registered and before the finish
// steps, whose sync is then the host's first from the forge.
func TestEnrollMovesToTheForgeBeforeItsFinish(t *testing.T) {
	var titles []string
	for _, s := range HostEnroll.Steps {
		titles = append(titles, s.Title)
	}
	at := func(title string) int {
		for i, t := range titles {
			if t == title {
				return i
			}
		}
		return -1
	}
	reg, move, sync := at(registerConfigKeyStep.Title), at("Move {{.host}} to the forge"), at("Sync {{.host}}")
	if reg < 0 || move < 0 || sync < 0 || !(reg < move && move < sync) {
		t.Errorf("register %d, move %d, sync %d:\n%s", reg, move, sync, strings.Join(titles, "\n"))
	}
}

// The host's sync after the move: it fetches from the forge, at its last
// delivery's commits, with no notice.
func TestForgeGaps(t *testing.T) {
	tag := &delivery.Tag{Manifest: delivery.Manifest{Config: "c1", Secrets: "s1"}}
	url := "ssh://git@forge/inventory.git"
	if g := (hostDelivery{origin: url, accepted: "c1", acceptedHost: "s1"}).forgeGaps("desk1", url, tag); len(g) != 0 {
		t.Errorf("moved: %v", g)
	}
	g := (hostDelivery{origin: deliveryMirror, accepted: "c0", acceptedHost: "s1", notice: "fetch"}).forgeGaps("desk1", url, tag)
	if len(g) != 3 || !strings.Contains(g[0], "not from the forge, "+url) || !strings.Contains(g[1], "the commit its last delivery names") ||
		!strings.Contains(g[2], "its sync has a notice, fetch") {
		t.Errorf("%q", g)
	}
}

// A host moving back to the forge whose record names no deploy key gets no
// last delivery: it would have nothing to fetch with there. Once its record
// names its keys, it gets it.
func TestALeavingHostWithoutDeployKeysGetsNoLastDelivery(t *testing.T) {
	f, o := newOCIRun(t)
	t.Setenv("FLEETMGR_REGISTRY_USERNAME", "maintainer")
	t.Setenv("FLEETMGR_REGISTRY_PASSWORD", "registry-password-1")
	if err := o.deliver(map[string]string{"host": "desk1", "yes": "true"}); err != nil {
		t.Fatalf("%v\n%s\n%v", err, f.out, o.reg.Log())
	}
	f.commitOn(f.inv, "host/desk1", "desk1 fetches from the forge again")
	o.settings = `{"desk1":null}`
	keyless := "version: 1\nhost: desk1\nage_recipient: " + f.recipient + "\nbundle_recipient: " + f.bundleRecipient + "\n"
	f.setEnroll(keyless)
	f.now = f.now.Add(time.Hour)
	err := o.deliver(map[string]string{"host": "desk1", "yes": "true"})
	var exit *ExitError
	if err != nil && !errors.As(err, &exit) {
		t.Fatalf("%v\n%s", err, f.out)
	}
	if !strings.Contains(flat(f.out.String()), "its enrollment record names no deploy keys to fetch from there with: fleetmgr host enroll desk1 --forge makes and registers them first") {
		t.Errorf("not skipped for its keys:\n%s", f.out)
	}
	if n := len(o.reg.Versions(dlID)); n != 1 {
		t.Errorf("%d versions: a last delivery was sent", n)
	}

	f.setEnroll(keyless + "secrets_deploy_pubkey: ssh-ed25519 AAAA desk1\n")
	f.now = f.now.Add(time.Hour)
	if err := o.deliver(map[string]string{"host": "desk1", "yes": "true"}); err != nil {
		t.Fatalf("%v\n%s", err, f.out)
	}
	if n := len(o.reg.Versions(dlID)); n != 2 || !strings.Contains(f.out.String(), "its last: it moves back to the forge") {
		t.Errorf("%d versions, no last delivery:\n%s", n, f.out)
	}
}

// In a dry run nothing is written, so the push and the publish are skipped.
func TestForgeDryRunSkipsPushAndPublish(t *testing.T) {
	x, _, _ := newFakeCtx(nil)
	x.Options.DryRun = true
	x.Values["forge"] = "true"
	n := 0
	for _, s := range forgeSteps {
		if s.Title != "Push it" && s.Title != "Publish its branch" {
			continue
		}
		n++
		if run, why := s.When(x); run || why != "nothing was written" {
			t.Errorf("%q: run %v, %q", s.Title, run, why)
		}
	}
	if n != 2 {
		t.Fatalf("found %d of the push and publish steps", n)
	}
}
