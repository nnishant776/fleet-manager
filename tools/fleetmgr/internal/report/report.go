// Package report is the line between what a run does and how it is shown.
// A run says what happened and asks what it needs through a Frontend. The
// terminal UI is one Frontend; plain text, JSON, or nothing at all can be
// others. The engine and the flows speak to a Frontend, never to a
// particular one.
package report

import (
	"context"
	"errors"
)

// ErrNoTerminal is returned by a question when there is no terminal to ask on.
var ErrNoTerminal = errors.New("no terminal to ask on")

// ErrCancelled is returned by a question left with Ctrl+C.
var ErrCancelled = errors.New("cancelled")

// A Frontend shows a run and asks its questions.
type Frontend interface {
	// What happened, a line each.
	OK(msg string)
	Fail(msg string)
	Skip(msg string)
	Note(msg string)
	Text(s string)
	Blank()
	Command(cmd string)
	Output(text string, max int)
	Using(values [][2]string)

	// Where the run is.
	Header(title string, tags ...string)
	Plan(titles []string)
	Step(n, total int, title, why string)
	StepEnd(status string)
	Section(label, title, why string)
	Summary(outcome string, err error)
	Spinner(label string) (stop func())
	Bind(ctx context.Context)

	// Questions. Each returns ErrNoTerminal when no one can answer, and
	// ErrCancelled when the person leaves it.
	Interactive() bool
	Confirm(question string, def bool) (bool, error)
	Typed(question, want string) (bool, error)
	Input(title, help, def string, validate func(string) error) (string, error)
	Secret(title, help string, validate func(string) error) (string, error)
	Choose(title, help string, options []string) (string, error)
	Pick(title, help string, options []string, def, otherLabel string, validate func(string) error) (string, error)
}
