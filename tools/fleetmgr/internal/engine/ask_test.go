package engine

import (
	"bytes"
	"errors"
	"strings"
	"testing"

	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/run"
	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/ui"
)

// With no one to answer, a question fails with Otherwise, or takes its
// Default; --yes stops only a question that SkipWithYes.
func TestAQuestionWithNoOneToAnswer(t *testing.T) {
	need := Question{Prompt: "Which host?", Otherwise: "give --host"}
	guess := Question{Prompt: "Its role?", Default: "desktop"}
	trust := Question{Prompt: "Same fingerprint?", Otherwise: "give --host-key", SkipWithYes: true}

	x, _, _ := newCtx(Options{}, nil)
	if _, err := x.Ask(need); err == nil || err.Error() != "give --host" {
		t.Errorf("no terminal: %v", err)
	}
	if v, err := x.Ask(guess); err != nil || v != "desktop" {
		t.Errorf("no terminal, a default: %q, %v", v, err)
	}
	if ok, err := x.Agree(Question{Prompt: "Keep it?"}); err != nil || ok {
		t.Errorf("no terminal, Agree: %v, %v", ok, err)
	}

	// A scripted terminal answers only yes or no and typed words, so the
	// value question is checked by whether it would be asked.
	x, _, _ = newCtx(Options{Yes: true}, nil)
	x.UI = ui.NewScripted(&bytes.Buffer{}, strings.NewReader(""))
	if !x.CanAsk(need) {
		t.Error("--yes on a terminal stopped a question for a value")
	}
	if x.CanAsk(trust) {
		t.Error("--yes answered a question it must not")
	}
	if ok, err := x.Agree(trust); err == nil || ok || err.Error() != "give --host-key" {
		t.Errorf("--yes, SkipWithYes: %v, %v", ok, err)
	}
}

func TestAgreeTakesYesNoOrTheTypedWord(t *testing.T) {
	x, _, _ := newCtx(Options{}, nil)
	x.UI = ui.NewScripted(&bytes.Buffer{}, strings.NewReader("y\nmain\nmian\n"))
	if ok, err := x.Agree(Question{Prompt: "Keep them all?"}); err != nil || !ok {
		t.Errorf("y: %v, %v", ok, err)
	}
	branch := Question{Prompt: "Accept the rewrite of main?", Word: "main"}
	if ok, err := x.Agree(branch); err != nil || !ok {
		t.Errorf("main typed: %v, %v", ok, err)
	}
	if ok, err := x.Agree(branch); err != nil || ok {
		t.Errorf("another word typed: %v, %v", ok, err)
	}
}

// ApproveAll asks once for everything it runs; afterwards a change is asked
// about again.
func TestApproveAllAsksOnce(t *testing.T) {
	x, fake, _ := newCtx(Options{}, nil)
	x.UI = ui.NewScripted(&bytes.Buffer{}, strings.NewReader("y\n"))
	err := x.ApproveAll("Change both?", func() error {
		for _, name := range []string{"one", "two"} {
			if _, err := Cmd(name).Run(x); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil || strings.Join(fake.Commands(), ",") != "one,two" {
		t.Fatalf("ran %q, %v", fake.Commands(), err)
	}
	if x.AgreesToAll() {
		t.Error("the approval outlived ApproveAll")
	}
	// No answer left: the next change asks, and finds no answer.
	if _, err := Cmd("three").Run(x); err == nil || len(fake.Ran) != 2 {
		t.Error("a change after ApproveAll ran without asking")
	}
}

// A run that agrees to all asks about no change, and stops no question that
// SkipWithYes.
func TestAgreeToAll(t *testing.T) {
	x, fake, _ := newCtx(Options{}, nil)
	x.AgreeToAll()
	if _, err := Cmd("change").Run(x); err != nil || len(fake.Ran) != 1 {
		t.Fatalf("ran %q, %v", fake.Commands(), err)
	}
	if ok, err := x.Approve("Write it?"); err != nil || !ok {
		t.Errorf("Approve: %v, %v", ok, err)
	}
	x.UI = ui.NewScripted(&bytes.Buffer{}, strings.NewReader(""))
	if x.CanAsk(Question{SkipWithYes: true}) {
		t.Error("a question --yes skips was asked")
	}
}

// The run's gate keeps a step's rules for code that runs commands outside a
// step: a dry run shows a change and runs nothing, a read runs unasked, and
// a change refused does not run.
func TestTheGateKeepsAStepsRulesOutsideOne(t *testing.T) {
	push := Spec{Name: "git", Args: []string{"push"}, Changes: true}
	x, fake, out := newCtx(Options{DryRun: true}, nil)
	if _, err := x.Gate().Run(x.Context, push); !errors.Is(err, run.ErrNotRun) || len(fake.Ran) != 0 {
		t.Fatalf("dry run: ran %q, %v; want nothing run, and ErrNotRun", fake.Commands(), err)
	}
	if !strings.Contains(out.String(), "git push") {
		t.Errorf("the dry run did not show the change:\n%s", out)
	}

	x, fake, _ = newCtx(Options{}, nil)
	x.UI = ui.NewScripted(&bytes.Buffer{}, strings.NewReader("n\n"))
	if _, err := x.Gate().Run(x.Context, Spec{Name: "git", Args: []string{"status"}}); err != nil || len(fake.Ran) != 1 {
		t.Fatalf("a read: ran %q, %v; want it run unasked", fake.Commands(), err)
	}
	if _, err := x.Gate().Run(x.Context, push); !errors.Is(err, ErrStopped) || len(fake.Ran) != 1 {
		t.Errorf("a change refused: ran %q, %v; want it stopped", fake.Commands(), err)
	}
}
