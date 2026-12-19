package run

import (
	"context"
	"errors"
	"slices"
	"testing"
)

// gateFor is a gate over a fake runner that records what it shows and what
// it was asked to approve, and approves with approve's answer.
func gateFor(dryRun bool, approve error) (*Gate, *Fake, *[]string, *[]string) {
	fake := &Fake{}
	var shown, asked []string
	g := &Gate{
		Runner: fake,
		DryRun: dryRun,
		Show:   func(line string) { shown = append(shown, line) },
		Approve: func(s Spec) error {
			asked = append(asked, s.String())
			return approve
		},
	}
	return g, fake, &shown, &asked
}

var (
	look   = Spec{Name: "git", Args: []string{"status"}}
	change = Spec{Name: "git", Args: []string{"push"}, Changes: true}
)

func TestAGateRunsAReadAtOnceInADryRunToo(t *testing.T) {
	for _, dryRun := range []bool{false, true} {
		g, fake, shown, asked := gateFor(dryRun, nil)
		if _, err := g.Run(context.Background(), look); err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(fake.Commands(), []string{"git status"}) || len(*asked) != 0 {
			t.Errorf("dry run %v: ran %q, asked %q; want the read run, nothing asked", dryRun, fake.Commands(), *asked)
		}
		if !slices.Equal(*shown, []string{"git status"}) {
			t.Errorf("dry run %v: showed %q", dryRun, *shown)
		}
	}
}

func TestADryRunShowsAChangeAndRunsNothing(t *testing.T) {
	g, fake, shown, asked := gateFor(true, nil)
	_, err := g.Run(context.Background(), change)
	if !errors.Is(err, ErrNotRun) {
		t.Fatalf("err = %v, want ErrNotRun", err)
	}
	if len(fake.Ran) != 0 || len(*asked) != 0 {
		t.Errorf("ran %q, asked %q; want neither", fake.Commands(), *asked)
	}
	if !slices.Equal(*shown, []string{"git push"}) {
		t.Errorf("showed %q, want the change's line", *shown)
	}
}

func TestALiveRunHasAChangeApprovedFirst(t *testing.T) {
	g, fake, _, asked := gateFor(false, nil)
	if _, err := g.Run(context.Background(), change); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(*asked, []string{"git push"}) || !slices.Equal(fake.Commands(), []string{"git push"}) {
		t.Errorf("asked %q, ran %q; want it asked about, then run", *asked, fake.Commands())
	}

	no := errors.New("stopped")
	g, fake, _, _ = gateFor(false, no)
	if _, err := g.Run(context.Background(), change); !errors.Is(err, no) {
		t.Errorf("err = %v, want the refusal", err)
	}
	if len(fake.Ran) != 0 {
		t.Errorf("a refused change ran: %q", fake.Commands())
	}
}

func TestASilentCommandIsNotShown(t *testing.T) {
	g, fake, shown, _ := gateFor(false, nil)
	s := look
	s.Silent = true
	if _, err := g.Run(context.Background(), s); err != nil {
		t.Fatal(err)
	}
	if len(*shown) != 0 || len(fake.Ran) != 1 {
		t.Errorf("showed %q, ran %q; want it run unshown", *shown, fake.Commands())
	}
}

func TestAGateWithNoHooksRunsEveryChange(t *testing.T) {
	fake := &Fake{}
	if _, err := (Gate{Runner: fake}).Run(context.Background(), change); err != nil {
		t.Fatal(err)
	}
	if len(fake.Ran) != 1 {
		t.Errorf("ran %q, want the change", fake.Commands())
	}
}
