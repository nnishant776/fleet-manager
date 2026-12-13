package engine

import (
	"errors"
	"slices"
	"strings"
	"testing"
)

func TestPrepareSetsAValueBeforeTheCommandIsFilledIn(t *testing.T) {
	x, fake, _ := newCtx(Options{Yes: true}, nil)
	made := 0
	cmd := Cmd("ssh", "-o", "ControlPath={{.control}}", "pi1").Prepare(func(x *Ctx) error {
		made++
		x.Values["control"] = "/run/x/%C"
		return nil
	})
	f := &Flow{Title: "t", Steps: []Step{{Title: "a", Do: cmd}, {Title: "b", Do: cmd}}}
	if err := RunWith(x, f, nil); err != nil {
		t.Fatal(err)
	}
	if made != 2 {
		t.Errorf("prepared %d times, want each time it ran", made)
	}
	if got := fake.Commands(); len(got) != 2 || got[0] != "ssh -o ControlPath=/run/x/%C pi1" {
		t.Errorf("ran %q", got)
	}
	if got := cmd.doc(); got != "ssh -o ControlPath=CONTROL pi1" {
		t.Errorf("the runbook shows %q", got)
	}
}

func TestPrepareFailingStopsTheCommand(t *testing.T) {
	x, fake, out := newCtx(Options{Yes: true}, nil)
	f := &Flow{Title: "t", Steps: []Step{{Title: "a", Do: Cmd("true").Prepare(func(*Ctx) error { return errors.New("no room") })}}}
	if err := RunWith(x, f, nil); err == nil || !strings.Contains(out.String(), "no room") {
		t.Fatalf("err = %v", err)
	}
	if len(fake.Ran) != 0 {
		t.Errorf("ran %q", fake.Commands())
	}
}

func TestAtEndRunsOnceAfterCleanupAndUndo(t *testing.T) {
	x, _, _ := newCtx(Options{Yes: true}, func(s Spec) (Result, error) {
		if s.Name == "false" {
			return Result{Code: 1}, errors.New("exited with code 1")
		}
		return Result{}, nil
	})
	var order []string
	if x.AtEnd("outside", func(*Ctx) { order = append(order, "outside") }) {
		t.Error("AtEnd registered outside a run")
	}
	register := Func(func(x *Ctx) error {
		for i := 0; i < 2; i++ {
			if !x.AtEnd("close", func(x *Ctx) {
				if x.Context.Err() != nil {
					order = append(order, "cancelled")
				}
				order = append(order, "end")
			}) {
				t.Error("AtEnd did not register within a run")
			}
		}
		x.Undo("u", Func(func(*Ctx) error { order = append(order, "undo"); return nil }))
		return nil
	})
	f := &Flow{Title: "t",
		Cleanup: func(*Ctx) { order = append(order, "cleanup") },
		Steps:   []Step{{Title: "a", Do: register}, {Title: "b", Do: Cmd("false")}}}
	if err := RunWith(x, f, nil); err == nil {
		t.Fatal("the run did not fail")
	}
	if want := []string{"undo", "cleanup", "end"}; !slices.Equal(order, want) {
		t.Errorf("order = %q, want %q", order, want)
	}
	if x.AtEnd("after", func(*Ctx) {}) {
		t.Error("AtEnd registered after the run")
	}
}

func TestWatchersSpeakBeforeAndHintOnFailure(t *testing.T) {
	defer func(w []Watcher) { watchers = w }(watchers)
	var saw []string
	watchers = []Watcher{func(x *Ctx, s Spec) func(Result) string {
		saw = append(saw, s.String())
		if s.Name != "sign" {
			return nil
		}
		x.UI.Note("Touch your security key when it blinks")
		return func(r Result) string {
			if r.Code == 255 {
				return "load it with ssh-add -K"
			}
			return ""
		}
	}}
	fail := false
	x, _, out := newCtx(Options{Yes: true}, func(s Spec) (Result, error) {
		if fail && s.Name == "sign" {
			return Result{Code: 255, Stderr: "agent refused operation"}, errors.New("exited with code 255")
		}
		return Result{}, nil
	})
	f := &Flow{Title: "t", Steps: []Step{{Title: "a", Do: Cmd("sign", "commit")}, {Title: "b", Do: Cmd("other")}}}
	if err := RunWith(x, f, nil); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(saw, []string{"sign commit", "other"}) {
		t.Errorf("watcher saw %q", saw)
	}
	if !strings.Contains(out.String(), "Touch your security key") || strings.Contains(out.String(), "ssh-add -K") {
		t.Errorf("a success says:\n%s", out)
	}
	out.Reset()
	fail = true
	if err := RunWith(x, f, nil); err == nil {
		t.Fatal("the run did not fail")
	}
	if s := out.String(); !strings.Contains(s, "load it with ssh-add -K") || strings.Index(s, "Touch") > strings.Index(s, "ssh-add -K") {
		t.Errorf("a failure says:\n%s", s)
	}
}

func TestWatchersDoNotSeeWhatADryRunLeavesOut(t *testing.T) {
	defer func(w []Watcher) { watchers = w }(watchers)
	var saw []string
	watchers = []Watcher{func(x *Ctx, s Spec) func(Result) string { saw = append(saw, s.Name); return nil }}
	x, _, _ := newCtx(Options{DryRun: true}, nil)
	f := &Flow{Title: "t", Steps: []Step{{Title: "a", Do: Cmd("change")}, {Title: "b", Do: Cmd("look").ReadOnly()}}}
	if err := RunWith(x, f, nil); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(saw, []string{"look"}) {
		t.Errorf("watcher saw %q", saw)
	}
}
