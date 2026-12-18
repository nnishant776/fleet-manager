package flows

import (
	"strings"
	"testing"

	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/engine"
)

// enrollInventory answers host enroll's first step as an inventory whose
// lib.mkFleet sets deliveryUrl to fleet (none when empty), and whose pi
// takes the registry settings given (none when empty).
func enrollInventory(fleet, settings string) func(engine.Spec) (engine.Result, error) {
	return func(s engine.Spec) (engine.Result, error) {
		args := strings.Join(s.Args, " ")
		switch {
		case strings.Contains(args, "#fleetLayout"):
			url := "null"
			if fleet != "" {
				url = `"` + fleet + `"`
			}
			return engine.Result{Stdout: `{"hostBranches":true,"hosts":"hosts","users":null,"shared":[],"deliveryUrl":` + url + `}`}, nil
		case strings.Contains(args, "#nixosConfigurations"):
			if settings == "" {
				return engine.Result{Stdout: `{"pi":null}`}, nil
			}
			return engine.Result{Stdout: `{"pi":` + settings + `}`}, nil
		}
		return engine.Result{}, nil
	}
}

// A host whose definition gives it a registry keeps it: the inventory is only
// read, and need not even be a checkout.
func TestEnrollKeepsTheRegistryItsDefinitionGives(t *testing.T) {
	x, fake, _ := newFakeCtx(enrollInventory(fleetDeliveryURL,
		`{"url":"`+fleetDeliveryURL+`","id":"`+dlID+`","windowDays":14,"maxBytes":33554432,"secretsUrl":null}`))
	x.Values["host"], x.Values["flake"] = "pi", "/no/such/flake"
	if err := writeEnrollDelivery(x); err != nil {
		t.Fatal(err)
	}
	if x.Value("delivery_url") != fleetDeliveryURL || x.Value("delivery_id") != dlID || x.Value("delivery_written") == "true" {
		t.Errorf("settled %q %q, written %q", x.Value("delivery_url"), x.Value("delivery_id"), x.Value("delivery_written"))
	}
	if git := ranMatching(fake, "git "); len(git) != 0 {
		t.Errorf("looked at the checkout: %v", git)
	}

	// --delivery naming another registry moves the host there
	// (delivery_move.go): the run goes on to the checkout it writes in.
	x, _, _ = newFakeCtx(enrollInventory(fleetDeliveryURL,
		`{"url":"`+fleetDeliveryURL+`","id":"`+dlID+`","windowDays":14,"maxBytes":33554432,"secretsUrl":null}`))
	x.Values["host"], x.Values["flake"], x.Values["delivery"] = "pi", "/no/such/flake", "oci://registry.example.org/fleet"
	if err := writeEnrollDelivery(x); err == nil || !strings.Contains(err.Error(), "/no/such/flake is not a git checkout") {
		t.Errorf("another registry: %v", err)
	}
}

// Without --delivery and without a fleet registry, the run stops at once,
// before it looks at the checkout, and says what to do.
func TestEnrollStopsWithoutARegistryToGive(t *testing.T) {
	x, fake, _ := newFakeCtx(enrollInventory("", ""))
	x.Values["host"], x.Values["flake"] = "pi", "/no/such/flake"
	err := writeEnrollDelivery(x)
	if err == nil || !strings.Contains(err.Error(), "sets no deliveryUrl") || !strings.Contains(err.Error(), "--forge") {
		t.Fatalf("got %v", err)
	}
	if git := ranMatching(fake, "git "); len(git) != 0 {
		t.Errorf("looked at the checkout: %v", git)
	}
}

// Without --delivery, the fleet's registry is chosen; the checkout is then
// checked before anything is written (here it is not a checkout at all).
func TestEnrollTakesTheFleetsRegistryByDefault(t *testing.T) {
	x, _, _ := newFakeCtx(enrollInventory(fleetDeliveryURL, ""))
	x.Values["host"], x.Values["flake"] = "pi", t.TempDir()
	err := writeEnrollDelivery(x)
	if err == nil || !strings.Contains(err.Error(), "not a git checkout") {
		t.Fatalf("got %v", err)
	}
	if x.Value("delivery_url") != fleetDeliveryURL || x.Value("delivery_inherited") != "true" || len(x.Value("delivery_id")) != 32 {
		t.Errorf("settled %q %q, inherited %q", x.Value("delivery_url"), x.Value("delivery_id"), x.Value("delivery_inherited"))
	}
}

// With --forge, host new, host enroll and host adopt take --forge alone.
func TestForgeIsGivenAlone(t *testing.T) {
	for _, extra := range []map[string]string{{"delivery": fleetDeliveryURL}, {"delivery-id": dlID}} {
		x, _, _ := newFakeCtx(nil)
		for k, v := range extra {
			x.Values[k] = v
		}
		if _, err := forgeInput.Resolve(x, "true"); err == nil {
			t.Errorf("--forge with %v: taken", extra)
		}
	}
	for _, f := range []*engine.Flow{HostNew, HostEnroll, HostAdopt} {
		found := false
		for _, in := range f.Inputs {
			found = found || in.Name == "forge"
		}
		if !found {
			t.Errorf("%s has no --forge", strings.Join(f.Path, " "))
		}
	}
}
