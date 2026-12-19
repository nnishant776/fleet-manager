package run

import (
	"context"
	"errors"
)

// ErrNotRun is what a Gate returns, in a dry run, for a command that changes
// something: its line was shown, and it was not run. Code that runs commands
// through a gate takes it as the end of what a dry run can do there.
var ErrNotRun = errors.New("dry run: not run")

// Gate is a Runner that keeps a run's two rules for the commands that change
// something (Spec.Changes): a dry run shows them and runs nothing, and a live
// run has each one approved first. A command that only reads runs at once, in
// a dry run too, so that the dry run shows what would really happen. Every
// command's line is shown before anything else, unless it is Silent.
type Gate struct {
	Runner Runner
	DryRun bool
	// Show shows the line a person reads (Display); nil shows nothing.
	Show func(line string)
	// Approve is asked about each change before it runs; an error, such as
	// a no, stops it. Nil approves every change.
	Approve func(Spec) error
}

// Admit keeps the rules for s without running it: it shows the line, and
// returns ErrNotRun for a change in a dry run, or what Approve returns. Code
// that does more around a command than run it, as the engine's steps do,
// calls Admit and then runs the command itself.
func (self Gate) Admit(s Spec) error {
	if self.Show != nil && !s.Silent {
		self.Show(Display(s, self.DryRun))
	}
	if !s.Changes {
		return nil
	}
	if self.DryRun {
		return ErrNotRun
	}
	if self.Approve != nil {
		return self.Approve(s)
	}
	return nil
}

// Run runs s once Admit lets it.
func (self Gate) Run(ctx context.Context, s Spec) (Result, error) {
	if err := self.Admit(s); err != nil {
		return Result{}, err
	}
	return self.Runner.Run(ctx, s)
}
