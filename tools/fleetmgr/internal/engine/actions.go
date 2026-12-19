package engine

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/run"
)

// Command is a step that runs one command. Build it with Cmd and the methods
// below; every string is templated from the flow's values.
type Command struct {
	name        string
	args        []string
	dir         string
	env         []string
	stdinFrom   string // an input whose value goes to stdin, never shown
	stdinText   string
	capture     string // keep the trimmed stdout as this value
	readOnly    bool   // changes nothing: runs without asking
	interactive bool
	quiet       bool
	ok          string
	expect      func(Result) error
	prompts     bool                   // asks on the terminal by itself; no spinner
	secret      bool                   // its output is never shown
	hidden      func(string) HiddenEnv // keep the output as hidden environment, as this makes it
	stdinNote   string                 // what the shown command says about its stdin
	stdinFirst  string                 // a secret value whose line goes before the stdin, never shown
	firstNote   string                 // what the shown command says about that line
	explain     func(Result) string
	prepare     func(*Ctx) error // runs before the command is filled in, every time
	before      func(*Ctx) error // runs just before the command does, and only if it does
	after       func(*Ctx) error // runs when the command has succeeded
	liveOnly    map[int]bool     // args left out of the runbooks and of what a dry run shows (LiveOnly)
}

// LiveOnly marks args, found in that order among the command's own, as
// mattering to a live run only: the runbooks, and what a dry run shows, leave
// them out, since there they would only puzzle a reader, as the socket of a
// run's shared SSH connection does. A live run shows them: they are run.
func (self *Command) LiveOnly(args ...string) *Command {
	for i := 0; i+len(args) <= len(self.args); i++ {
		if len(args) > 0 && slices.Equal(self.args[i:i+len(args)], args) {
			if self.liveOnly == nil {
				self.liveOnly = map[int]bool{}
			}
			for j := range args {
				self.liveOnly[i+j] = true
			}
			return self
		}
	}
	panic(fmt.Sprintf("LiveOnly: %q are not among the arguments of %s", args, self.name))
}

// Prepare runs f before the command is filled in from the values, each time
// it is run or shown: to make a value only a running command needs, such as
// a directory, and set it for the command's {{.name}}.
func (self *Command) Prepare(f func(*Ctx) error) *Command { self.prepare = f; return self }

// A Watcher sees every command a run starts for real, just before it starts,
// after any question: it may say something first, such as that a security key
// will blink, and it may return a hint, said when the command fails, or nil.
// Watchers must be quick, and change nothing.
type Watcher func(x *Ctx, s Spec) (hint func(Result) string)

var watchers []Watcher

// Watch adds a watcher for every run in this process. Call it from an init
// function: watchers are not meant to come and go.
func Watch(w Watcher) { watchers = append(watchers, w) }

// Before runs f just before the command, once it is sure to run: to
// register how to put back what it is about to change, for one. A command
// may have several, run in the order they were added: a wrapper such as
// StillRunning adds its own to what the command does already.
func (self *Command) Before(f func(*Ctx) error) *Command {
	if prev := self.before; prev != nil {
		self.before = func(x *Ctx) error {
			if err := prev(x); err != nil {
				return err
			}
			return f(x)
		}
	} else {
		self.before = f
	}
	return self
}

// After runs f once the command has succeeded.
func (self *Command) After(f func(*Ctx) error) *Command { self.after = f; return self }

// Explain sets how a failure of the command is said: given the result, the
// reason in plain words and what to try, templated like the rest, or "" to
// keep the plain error.
func (self *Command) Explain(f func(Result) string) *Command { self.explain = f; return self }

// Cmd starts a command step.
func Cmd(name string, args ...string) *Command { return &Command{name: name, args: args} }

func (self *Command) In(dir string) *Command               { self.dir = dir; return self }
func (self *Command) Env(kv ...string) *Command            { self.env = append(self.env, kv...); return self }
func (self *Command) StdinFrom(input string) *Command      { self.stdinFrom = input; return self }
func (self *Command) Stdin(text string) *Command           { self.stdinText = text; return self }
func (self *Command) Capture(name string) *Command         { self.capture = name; return self }
func (self *Command) ReadOnly() *Command                   { self.readOnly = true; return self }
func (self *Command) Interactive() *Command                { self.interactive = true; return self }
func (self *Command) Quiet() *Command                      { self.quiet = true; return self }
func (self *Command) OK(msg string) *Command               { self.ok = msg; return self }
func (self *Command) Expect(f func(Result) error) *Command { self.expect = f; return self }

// Prompts marks a command that asks on the terminal itself, such as age
// asking for a passphrase, while its output is still captured.
func (self *Command) Prompts() *Command { self.prompts = true; return self }

// CaptureSecret keeps the output as a value, like Capture, but never shows
// it, not even with --verbose.
func (self *Command) CaptureSecret(name string) *Command {
	self.capture, self.secret = name, true
	return self
}

// CaptureHidden keeps the output as hidden environment, as entry makes it,
// for the later commands that entry names and no other, passed on but
// never shown: an identity unlocked for sops, for example, which so never
// reaches git, whose hooks come from the repository, or ssh.
func (self *Command) CaptureHidden(entry func(output string) HiddenEnv) *Command {
	self.hidden, self.secret = entry, true
	return self
}

// CaptureEnv keeps the output as environment NAME=output for the later
// commands named in to (CaptureHidden).
func (self *Command) CaptureEnv(name string, to ...string) *Command {
	return self.CaptureHidden(func(out string) HiddenEnv { return HiddenEnv{Entry: name + "=" + out, To: to} })
}

// StdinNote says what goes to stdin, for the shown command.
func (self *Command) StdinNote(note string) *Command { self.stdinNote = note; return self }

// StdinSecretFirst puts the value of name, a secret such as a password, on
// the first line of stdin, before what the command gets on it otherwise. It
// is never shown; note says what it is, on the shown line. An empty value
// adds nothing.
func (self *Command) StdinSecretFirst(name, note string) *Command {
	self.stdinFirst, self.firstNote = name, note
	return self
}

// spec expands the command against the values.
func (self *Command) spec(x *Ctx) (Spec, error) {
	s := Spec{Interactive: self.interactive, Prompts: self.prompts, Changes: !self.readOnly}
	var err error
	if s.Name, err = x.Expand(self.name); err != nil {
		return s, err
	}
	s.Hidden, s.HiddenFiles = x.hiddenFor(s.Name)
	for _, a := range self.args {
		e, err := x.Expand(a)
		if err != nil {
			return s, err
		}
		s.Args = append(s.Args, e)
	}
	if s.Dir, err = x.Expand(self.dir); err != nil {
		return s, err
	}
	for _, kv := range self.env {
		e, err := x.Expand(kv)
		if err != nil {
			return s, err
		}
		s.Env = append(s.Env, e)
	}
	switch {
	case self.stdinFrom != "":
		s.Stdin = x.Values[self.stdinFrom]
	case self.stdinText != "":
		if s.Stdin, err = x.Expand(self.stdinText); err != nil {
			return s, err
		}
	}
	if v := x.Values[self.stdinFirst]; self.stdinFirst != "" && v != "" {
		s.Stdin = v + "\n" + s.Stdin
	}
	s.StdinNote, s.LiveOnly = self.noteFor(x), self.liveOnly
	return s, nil
}

// noteFor is what the line a person reads says goes on stdin. A runbook
// page has no run, so x is nil there, and a value that would come first on
// stdin is not known.
func (self *Command) noteFor(x *Ctx) string {
	var on []string
	if self.stdinFirst != "" && x != nil && x.Values[self.stdinFirst] != "" {
		on = append(on, self.firstNote)
	}
	switch {
	case self.stdinNote != "":
		on = append(on, self.stdinNote)
	case self.stdinFrom != "":
		on = append(on, self.stdinFrom)
	}
	return strings.Join(on, ", then ")
}

func (self *Command) run(x *Ctx) error {
	_, err := self.exec(x, false)
	return err
}

// exec runs the command; asQuietCheck is used by Check, which reports the
// result itself.
func (self *Command) exec(x *Ctx, asQuietCheck bool) (Result, error) {
	if self.prepare != nil {
		if err := self.prepare(x); err != nil {
			return Result{}, err
		}
	}
	s, err := self.spec(x)
	if err != nil {
		return Result{}, err
	}
	// The gate shows the line, and has a change approved, or in a dry run
	// keeps it from running; a dry run still looks, so that it shows what
	// would really happen.
	if err := x.Gate().Admit(s); errors.Is(err, run.ErrNotRun) {
		if self.capture != "" {
			x.Values[self.capture] = "<" + self.capture + ">"
		}
		if !asQuietCheck {
			x.UI.Skip(err.Error())
		}
		return Result{}, nil
	} else if err != nil {
		return Result{}, err
	}
	if self.before != nil {
		if err := self.before(x); err != nil {
			return Result{}, err
		}
	}
	var hints []func(Result) string
	for _, w := range watchers {
		if h := w(x, s); h != nil {
			hints = append(hints, h)
		}
	}
	stop := func() {}
	if !s.Interactive && !s.Prompts {
		stop = x.UI.Spinner(s.Name)
	}
	res, err := x.Runner.Run(x.Context, s)
	stop()
	x.showOutput(res, err, self.quiet, self.secret)
	if err == nil && self.expect != nil {
		err = self.expect(res)
	}
	if err != nil && x.Context.Err() == nil {
		for _, h := range hints {
			if msg := h(res); msg != "" {
				x.UI.Note(msg)
			}
		}
	}
	if err != nil && self.explain != nil {
		if why := self.explain(res); why != "" {
			if why, xerr := x.Expand(why); xerr == nil {
				err = errors.New(why)
			}
		}
	}
	if err != nil {
		return res, err
	}
	if self.capture != "" {
		x.Values[self.capture] = strings.TrimSpace(res.Stdout)
	}
	if self.hidden != nil {
		x.Hidden = append(x.Hidden, self.hidden(strings.TrimSpace(res.Stdout)))
	}
	if self.after != nil {
		if err := self.after(x); err != nil {
			return res, err
		}
	}
	if !asQuietCheck {
		msg := self.ok
		if msg == "" {
			msg = "done"
		}
		if msg, err = x.Expand(msg); err != nil {
			return res, err
		}
		x.UI.OK(msg)
	}
	return res, nil
}

// Seq runs actions in order, under one step.
func Seq(actions ...Action) Action { return seq(actions) }

type seq []Action

func (self seq) run(x *Ctx) error {
	for _, a := range self {
		if err := a.run(x); err != nil {
			return err
		}
	}
	return nil
}

// Probe is one read-only check: what it checks, the command, and how to read
// its output. Expect returns a detail to show on success, or an error.
type Probe struct {
	What   string
	Cmd    *Command
	Expect func(out string) (string, error)
}

// Checks runs read-only probes without asking, reports each as ✓ or ✗, and
// fails the step only after all of them ran.
func Checks(probes ...Probe) Action { return checks(probes) }

type checks []Probe

func (self checks) run(x *Ctx) error {
	failed := 0
	for _, p := range self {
		what, err := x.Expand(p.What)
		if err != nil {
			return err
		}
		res, err := p.Cmd.ReadOnly().Quiet().exec(x, true)
		detail := ""
		if err == nil && p.Expect != nil {
			detail, err = p.Expect(res.Stdout)
		}
		if err != nil && x.Context.Err() != nil {
			// Interrupted while it looked: that is all there is to say.
			return err
		}
		if err != nil {
			failed++
			x.UI.Fail(what + ": " + err.Error())
			continue
		}
		if detail != "" {
			what += ": " + detail
		}
		x.UI.OK(what)
	}
	if failed > 0 {
		err := fmt.Errorf("%d of %d checks failed", failed, len(self))
		if len(self) == 1 {
			// The one ✗ above says it all.
			return alreadyShown{err}
		}
		return err
	}
	return nil
}

// Func is a step written in Go, for logic that is not a command. It reports
// with x.UI itself; returning an error fails the step.
func Func(f func(x *Ctx) error) Action { return fn(f) }

type fn func(*Ctx) error

func (self fn) run(x *Ctx) error { return self(x) }

// Documented is a step written in Go whose commands are known ahead: it runs
// f, and its runbook shows cmds as what it runs, as Func's cannot.
func Documented(f func(x *Ctx) error, cmds ...*Command) Action { return documented{f, cmds} }

type documented struct {
	f    func(*Ctx) error
	cmds []*Command
}

func (self documented) run(x *Ctx) error { return self.f(x) }

// Show prints text to copy, such as configuration lines, under the step.
func Show(text string) Action { return show(text) }

type show string

func (self show) run(x *Ctx) error {
	t, err := x.Expand(string(self))
	if err != nil {
		return err
	}
	x.UI.Text(t)
	return nil
}

// Wait asks the person to do something outside fleetmgr, such as a click on a
// web page, and continues when they confirm. With --yes it does not wait.
func Wait(question string) Action { return wait(question) }

type wait string

func (self wait) run(x *Ctx) error {
	q, err := x.Expand(string(self))
	if err != nil {
		return err
	}
	if x.Options.DryRun || x.AgreesToAll() {
		x.UI.Skip(q + " (not waiting: " + map[bool]string{true: "dry run", false: "--yes"}[x.Options.DryRun] + ")")
		return nil
	}
	if !x.UI.Interactive() {
		return errors.New("this step waits for you: run on a terminal, or give --yes once it is done")
	}
	ok, err := x.UI.Confirm(q, true)
	if err != nil {
		return err
	}
	if !ok {
		return ErrStopped
	}
	return nil
}

// Run runs the command from Go code, such as a Func step, the same way a
// step would: shown, asked about if it changes things, its output shown.
func (self *Command) Run(x *Ctx) (Result, error) { return self.exec(x, false) }

// RunQuiet runs a read-only command from Go code and returns its result
// without reporting ✓; for reading state.
func (self *Command) RunQuiet(x *Ctx) (Result, error) { return self.ReadOnly().Quiet().exec(x, true) }

// WaitFor is Wait from Go code.
func WaitFor(x *Ctx, question string) error { return wait(question).run(x) }

// Silently runs a read-only command through the runner without showing it,
// for facts a step decides on (whether it runs at all), not for the steps'
// own work, which is always shown. It returns the trimmed output.
func Silently(x *Ctx, env []string, name string, args ...string) (string, error) {
	hidden, files := x.hiddenFor(name)
	s := Spec{Name: name, Args: args, Env: env, Hidden: hidden, HiddenFiles: files, Silent: true}
	res, err := x.Gate().Run(x.Context, s)
	return strings.TrimSpace(res.Stdout), err
}

// alreadyShown is an error the step has already shown in full, so that
// Run does not show it again.
type alreadyShown struct{ error }

func (self alreadyShown) Unwrap() error { return self.error }

// showOutput shows what a command printed, as a step does: unless quiet,
// but always when it failed or the run is verbose; at most 20 lines unless
// verbose. A secret command's output is kept, and what it said on stderr
// shown.
func (self *Ctx) showOutput(res Result, err error, quiet, secret bool) {
	if quiet && err == nil && !self.Options.Verbose {
		return
	}
	max := 20
	if self.Options.Verbose {
		max = 0
	}
	shown := strings.TrimRight(res.Stdout, "\n")
	if shown != "" && res.Stderr != "" {
		shown += "\n"
	}
	shown += res.Stderr
	if secret {
		shown = res.Stderr
	}
	self.UI.Output(shown, max)
}

// StepRunner runs a library's commands as a step runs its own: the gate
// shows the line and has a change approved, a spinner turns while it runs,
// and what it printed is shown, unless the Spec is Quiet or Silent. What the
// run keeps hidden for the command is passed to it. A change in a dry run is
// said to be skipped, and comes back as run.ErrNotRun. The ✓ line is the
// caller's, who knows what was done.
func (self *Ctx) StepRunner() run.Runner { return stepRunner{self} }

type stepRunner struct{ x *Ctx }

func (self stepRunner) Run(ctx context.Context, s Spec) (Result, error) {
	x := self.x
	// What the run keeps hidden for this command goes with it, as with a
	// step's own.
	hidden, files := x.hiddenFor(s.Name)
	s.Hidden, s.HiddenFiles = append(slices.Clip(s.Hidden), hidden...), append(slices.Clip(s.HiddenFiles), files...)
	if err := x.Admit(s); err != nil {
		return Result{}, err
	}
	var hints []func(Result) string
	for _, w := range watchers {
		if h := w(x, s); h != nil {
			hints = append(hints, h)
		}
	}
	stop := func() {}
	if !s.Interactive && !s.Prompts && !s.Silent {
		stop = x.UI.Spinner(s.Name)
	}
	res, err := x.Runner.Run(ctx, s)
	stop()
	if !s.Silent {
		x.showOutput(res, err, s.Quiet, false)
	}
	if err != nil && ctx.Err() == nil {
		for _, h := range hints {
			if msg := h(res); msg != "" {
				x.UI.Note(msg)
			}
		}
	}
	return res, err
}

// Admit has s through the run's gate for a library that does the work
// itself, such as a call to a forge's API, which s describes: the gate shows
// it and has a change approved. A change in a dry run is said to be skipped,
// and comes back as run.ErrNotRun.
func (self *Ctx) Admit(s Spec) error {
	err := self.Gate().Admit(s)
	if errors.Is(err, run.ErrNotRun) {
		self.UI.Skip(err.Error())
	}
	return err
}
