package engine

import (
	"errors"
	"strings"
	"testing"

	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/run"
)

// A library's own call that changes something is not made in a dry run, and
// the skip is said.
func TestAdmitKeepsAChangeFromBeingMadeInADryRun(t *testing.T) {
	x, fake, out := newCtx(Options{DryRun: true}, nil)
	err := x.Admit(Spec{Name: "POST", Args: []string{"https://forge.example.org/api/v1/repos/o/r/keys"}, Changes: true})
	if !errors.Is(err, run.ErrNotRun) || len(fake.Ran) != 0 {
		t.Fatalf("%v, ran %v", err, fake.Commands())
	}
	if !strings.Contains(out.String(), "dry run: not run") {
		t.Errorf("the skip is not said:\n%s", out.String())
	}
}

func TestAdmitLetsAnApprovedChangeBeMade(t *testing.T) {
	x, fake, _ := newCtx(Options{Yes: true}, nil)
	if err := x.Admit(Spec{Name: "POST", Args: []string{"https://forge.example.org/api/v1/repos/o/r/keys"}, Changes: true}); err != nil {
		t.Fatal(err)
	}
	if len(fake.Ran) != 0 {
		t.Fatalf("the gate ran %v", fake.Commands())
	}
}
