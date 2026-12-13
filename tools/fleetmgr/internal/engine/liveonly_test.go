package engine

import (
	"strings"
	"testing"
)

// TestLiveOnlyArgs: args marked LiveOnly are always run, shown in a live run,
// and left out of the runbook and of what a dry run shows.
func TestLiveOnlyArgs(t *testing.T) {
	share := []string{"-o", "ControlMaster=no", "-o", "ControlPath={{.control}}"}
	mk := func() *Command {
		args := append([]string{"-o", "BatchMode=yes"}, share...)
		return Cmd("ssh", append(args, "pi1", "id")...).LiveOnly(share...).ReadOnly().
			Prepare(func(x *Ctx) error { x.Values["control"] = "/run/x/sock"; return nil })
	}
	const all = "ssh -o BatchMode=yes -o ControlMaster=no -o ControlPath=/run/x/sock pi1 id"

	if got := mk().doc(); got != "ssh -o BatchMode=yes pi1 id" {
		t.Errorf("the runbook shows %q", got)
	}
	for _, dry := range []bool{false, true} {
		x, fake, out := newCtx(Options{Yes: true, DryRun: dry}, nil)
		if err := RunWith(x, &Flow{Title: "t", Steps: []Step{{Title: "a", Do: mk()}}}, nil); err != nil {
			t.Fatal(err)
		}
		if got := fake.Commands(); len(got) != 1 || got[0] != all {
			t.Errorf("dry run %v: ran %q, want every argument", dry, got)
		}
		shownAll := strings.Contains(out.String(), "ControlPath=")
		if dry && shownAll {
			t.Errorf("a dry run shows the live-only arguments:\n%s", out)
		}
		if !dry && !shownAll {
			t.Errorf("a live run hides the arguments it runs:\n%s", out)
		}
	}
}

// TestLiveOnlyNotFound: marking args the command does not have is a mistake
// in the flow, caught where it is made.
func TestLiveOnlyNotFound(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Error("no panic for args the command does not have")
		}
	}()
	Cmd("ssh", "pi1").LiveOnly("-o", "ControlPath=none")
}
