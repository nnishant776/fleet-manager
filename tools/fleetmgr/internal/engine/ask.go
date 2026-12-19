package engine

import (
	"errors"

	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/run"
)

// A Question is what a step asks a person, as a value: what it asks, the
// answer it takes, and what happens when no one can answer it. Ask and Agree
// put it under one policy for every flow: on a terminal it is asked; with no
// one to ask, it fails with Otherwise, or takes Default.
type Question struct {
	Prompt string
	Help   string
	// The answer it takes, for Ask: one of Choices when they are given, even
	// none; a value never shown when Secret; otherwise a value typed, which
	// Check checks. For Agree: Word typed, when there is one; otherwise yes or no.
	Choices []string
	Secret  bool
	Word    string
	Check   func(string) error
	// Default is offered first, and taken when no one can answer and
	// Otherwise is empty. For Agree, "yes" or empty, for no.
	Default string
	// Otherwise is the error when no one can answer: it says how to give the
	// answer instead, such as the flag that gives it.
	Otherwise string
	// SkipWithYes: under --yes no one answers it either, since the run asks
	// nothing then, or since --yes must not answer it, as for trusting a key.
	// Without it, --yes does not stop a question for a value, as it does not
	// stop the question for a missing input.
	SkipWithYes bool
}

// CanAsk is whether a person can answer q now: on a terminal, and not under
// --yes when q SkipWithYes. A step that says something before it asks, or
// asks several things, checks it first.
func (self *Ctx) CanAsk(q Question) bool {
	return self.UI.Interactive() && !(q.SkipWithYes && self.AgreesToAll())
}

// Ask asks q for a value.
func (self *Ctx) Ask(q Question) (string, error) {
	if !self.CanAsk(q) {
		if q.Otherwise != "" {
			return "", errors.New(q.Otherwise)
		}
		return q.Default, nil
	}
	switch {
	case q.Choices != nil:
		return self.UI.Choose(q.Prompt, q.Help, q.Choices)
	case q.Secret:
		return self.UI.Secret(q.Prompt, q.Help, q.Check)
	default:
		return self.UI.Input(q.Prompt, q.Help, q.Default, q.Check)
	}
}

// Agree asks q for yes or no, or for its Word to be typed.
func (self *Ctx) Agree(q Question) (bool, error) {
	if !self.CanAsk(q) {
		if q.Otherwise != "" {
			return false, errors.New(q.Otherwise)
		}
		return q.Default == "yes", nil
	}
	if q.Word != "" {
		return self.UI.Typed(q.Prompt, q.Word)
	}
	return self.UI.Confirm(q.Prompt, q.Default == "yes")
}

// Approve asks before a change that Go code makes itself, such as writing a
// file, the way a command step asks "Run it?". It returns false without
// asking in a dry run, after saying so, and true without asking when the run
// agrees to every change.
func (self *Ctx) Approve(question string) (bool, error) {
	if self.Options.DryRun {
		self.UI.Skip("dry run: not done")
		return false, nil
	}
	if self.AgreesToAll() {
		return true, nil
	}
	if !self.UI.Interactive() {
		return false, errors.New("this step changes things: run on a terminal to be asked, or give --yes")
	}
	ok, err := self.UI.Confirm(question, true)
	if err != nil {
		return false, err
	}
	if !ok {
		return false, ErrStopped
	}
	return true, nil
}

// ApproveAll asks question once for everything do changes: the commands it
// runs are not asked about again.
func (self *Ctx) ApproveAll(question string, do func() error) error {
	ok, err := self.Approve(question)
	if err != nil || !ok {
		return err
	}
	defer func(was bool) { self.agreed = was }(self.agreed)
	self.agreed = true
	return do()
}

// AgreeToAll makes the rest of the run take every change without asking, as
// --yes does: for a run that a job makes, not a person.
func (self *Ctx) AgreeToAll() { self.agreed = true }

// AgreesToAll is whether the run takes every change without asking: under
// --yes, or once it agreed to all (AgreeToAll, ApproveAll).
func (self *Ctx) AgreesToAll() bool { return self.Options.Yes || self.agreed }

// Gate is the run's gate over its runner (run.Gate), for code that runs
// commands outside a step, such as a library: a dry run shows a change and
// runs nothing, and a live run asks "Run it?" about it first, unless the run
// agrees to all. Putting back what the run changed asks nothing: it is what
// the person agreed to, undone.
func (self *Ctx) Gate() run.Gate {
	g := run.Gate{
		Runner: self.Runner,
		DryRun: self.Options.DryRun,
		Approve: func(run.Spec) error {
			if self.undoing {
				return nil
			}
			_, err := self.Approve("Run it?")
			return err
		},
	}
	// A context made for a test may have no UI; its commands are silent.
	if self.UI != nil {
		g.Show = self.UI.Command
	}
	return g
}
