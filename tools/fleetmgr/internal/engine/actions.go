package engine

import (
	"errors"
	"fmt"
	"slices"
	"strings"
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
func (c *Command) LiveOnly(args ...string) *Command {
	for i := 0; i+len(args) <= len(c.args); i++ {
		if len(args) > 0 && slices.Equal(c.args[i:i+len(args)], args) {
			if c.liveOnly == nil {
				c.liveOnly = map[int]bool{}
			}
			for j := range args {
				c.liveOnly[i+j] = true
			}
			return c
		}
	}
	panic(fmt.Sprintf("LiveOnly: %q are not among the arguments of %s", args, c.name))
}

// withoutLiveOnly is args, which line up with the command's own, without
// those LiveOnly marked.
func (c *Command) withoutLiveOnly(args []string) []string {
	if len(c.liveOnly) == 0 {
		return args
	}
	var kept []string
	for i, a := range args {
		if !c.liveOnly[i] {
			kept = append(kept, a)
		}
	}
	return kept
}

// Prepare runs f before the command is filled in from the values, each time
// it is run or shown: to make a value only a running command needs, such as
// a directory, and set it for the command's {{.name}}.
func (c *Command) Prepare(f func(*Ctx) error) *Command { c.prepare = f; return c }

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
func (c *Command) Before(f func(*Ctx) error) *Command {
	if prev := c.before; prev != nil {
		c.before = func(x *Ctx) error {
			if err := prev(x); err != nil {
				return err
			}
			return f(x)
		}
	} else {
		c.before = f
	}
	return c
}

// After runs f once the command has succeeded.
func (c *Command) After(f func(*Ctx) error) *Command { c.after = f; return c }

// Explain sets how a failure of the command is said: given the result, the
// reason in plain words and what to try, templated like the rest, or "" to
// keep the plain error.
func (c *Command) Explain(f func(Result) string) *Command { c.explain = f; return c }

// Cmd starts a command step.
func Cmd(name string, args ...string) *Command { return &Command{name: name, args: args} }

func (c *Command) In(dir string) *Command               { c.dir = dir; return c }
func (c *Command) Env(kv ...string) *Command            { c.env = append(c.env, kv...); return c }
func (c *Command) StdinFrom(input string) *Command      { c.stdinFrom = input; return c }
func (c *Command) Stdin(text string) *Command           { c.stdinText = text; return c }
func (c *Command) Capture(name string) *Command         { c.capture = name; return c }
func (c *Command) ReadOnly() *Command                   { c.readOnly = true; return c }
func (c *Command) Interactive() *Command                { c.interactive = true; return c }
func (c *Command) Quiet() *Command                      { c.quiet = true; return c }
func (c *Command) OK(msg string) *Command               { c.ok = msg; return c }
func (c *Command) Expect(f func(Result) error) *Command { c.expect = f; return c }

// Prompts marks a command that asks on the terminal itself, such as age
// asking for a passphrase, while its output is still captured.
func (c *Command) Prompts() *Command { c.prompts = true; return c }

// CaptureSecret keeps the output as a value, like Capture, but never shows
// it, not even with --verbose.
func (c *Command) CaptureSecret(name string) *Command { c.capture, c.secret = name, true; return c }

// CaptureHidden keeps the output as hidden environment, as entry makes it,
// for the later commands that entry names and no other, passed on but
// never shown: an identity unlocked for sops, for example, which so never
// reaches git, whose hooks come from the repository, or ssh.
func (c *Command) CaptureHidden(entry func(output string) HiddenEnv) *Command {
	c.hidden, c.secret = entry, true
	return c
}

// CaptureEnv keeps the output as environment NAME=output for the later
// commands named in to (CaptureHidden).
func (c *Command) CaptureEnv(name string, to ...string) *Command {
	return c.CaptureHidden(func(out string) HiddenEnv { return HiddenEnv{Entry: name + "=" + out, To: to} })
}

// StdinNote says what goes to stdin, for the shown command.
func (c *Command) StdinNote(note string) *Command { c.stdinNote = note; return c }

// StdinSecretFirst puts the value of name, a secret such as a password, on
// the first line of stdin, before what the command gets on it otherwise. It
// is never shown; note says what it is, on the shown line. An empty value
// adds nothing.
func (c *Command) StdinSecretFirst(name, note string) *Command {
	c.stdinFirst, c.firstNote = name, note
	return c
}

// spec expands the command against the values.
func (c *Command) spec(x *Ctx) (Spec, error) {
	s := Spec{Interactive: c.interactive, Prompts: c.prompts}
	var err error
	if s.Name, err = x.Expand(c.name); err != nil {
		return s, err
	}
	s.Hidden, s.HiddenFiles = x.hiddenFor(s.Name)
	for _, a := range c.args {
		e, err := x.Expand(a)
		if err != nil {
			return s, err
		}
		s.Args = append(s.Args, e)
	}
	if s.Dir, err = x.Expand(c.dir); err != nil {
		return s, err
	}
	for _, kv := range c.env {
		e, err := x.Expand(kv)
		if err != nil {
			return s, err
		}
		s.Env = append(s.Env, e)
	}
	switch {
	case c.stdinFrom != "":
		s.Stdin = x.Values[c.stdinFrom]
	case c.stdinText != "":
		if s.Stdin, err = x.Expand(c.stdinText); err != nil {
			return s, err
		}
	}
	if v := x.Values[c.stdinFirst]; c.stdinFirst != "" && v != "" {
		s.Stdin = v + "\n" + s.Stdin
	}
	return s, nil
}

// shown is the command as a person reads it. A runbook page has no run, so
// x is nil there, and a value that would come first on stdin is not known.
func (c *Command) shown(x *Ctx, s Spec) string {
	line := s.String()
	if s.Dir != "" && s.Dir != "." {
		line = "cd " + quote(s.Dir) + " && " + line
	}
	var on []string
	if c.stdinFirst != "" && x != nil && x.Values[c.stdinFirst] != "" {
		on = append(on, c.firstNote)
	}
	switch {
	case c.stdinNote != "":
		on = append(on, c.stdinNote)
	case c.stdinFrom != "":
		on = append(on, c.stdinFrom)
	}
	if len(on) > 0 {
		line += "   # " + strings.Join(on, ", then ") + " on stdin"
	}
	return line
}

func (c *Command) run(x *Ctx) error {
	_, err := c.exec(x, false)
	return err
}

// exec runs the command; asQuietCheck is used by Check, which reports the
// result itself.
func (c *Command) exec(x *Ctx, asQuietCheck bool) (Result, error) {
	if c.prepare != nil {
		if err := c.prepare(x); err != nil {
			return Result{}, err
		}
	}
	s, err := c.spec(x)
	if err != nil {
		return Result{}, err
	}
	if shown := s; x.Options.DryRun {
		shown.Args = c.withoutLiveOnly(s.Args)
		x.UI.Command(c.shown(x, shown))
	} else {
		x.UI.Command(c.shown(x, s))
	}
	// A dry run still looks, so that it shows what would really happen; it
	// only leaves out what changes something.
	if x.Options.DryRun && !c.readOnly {
		if c.capture != "" {
			x.Values[c.capture] = "<" + c.capture + ">"
		}
		if !asQuietCheck {
			x.UI.Skip("dry run: not run")
		}
		return Result{}, nil
	}
	// Putting back what this run changed asks nothing: it is what the person
	// agreed to, undone.
	if !c.readOnly && !x.Options.Yes && !x.undoing {
		if !x.UI.Interactive() {
			return Result{}, errors.New("this step changes things: run on a terminal to be asked, or give --yes")
		}
		ok, err := x.UI.Confirm("Run it?", true)
		if err != nil {
			return Result{}, err
		}
		if !ok {
			return Result{}, ErrStopped
		}
	}
	if c.before != nil {
		if err := c.before(x); err != nil {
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
	if !c.quiet || err != nil || x.Options.Verbose {
		max := 20
		if x.Options.Verbose {
			max = 0
		}
		shown := strings.TrimRight(res.Stdout, "\n")
		if shown != "" && res.Stderr != "" {
			shown += "\n"
		}
		shown += res.Stderr
		if c.secret {
			shown = res.Stderr
		}
		x.UI.Output(shown, max)
	}
	if err == nil && c.expect != nil {
		err = c.expect(res)
	}
	if err != nil && x.Context.Err() == nil {
		for _, h := range hints {
			if msg := h(res); msg != "" {
				x.UI.Note(msg)
			}
		}
	}
	if err != nil && c.explain != nil {
		if why := c.explain(res); why != "" {
			if why, xerr := x.Expand(why); xerr == nil {
				err = errors.New(why)
			}
		}
	}
	if err != nil {
		return res, err
	}
	if c.capture != "" {
		x.Values[c.capture] = strings.TrimSpace(res.Stdout)
	}
	if c.hidden != nil {
		x.Hidden = append(x.Hidden, c.hidden(strings.TrimSpace(res.Stdout)))
	}
	if c.after != nil {
		if err := c.after(x); err != nil {
			return res, err
		}
	}
	if !asQuietCheck {
		msg := c.ok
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

func (s seq) run(x *Ctx) error {
	for _, a := range s {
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

func (cs checks) run(x *Ctx) error {
	failed := 0
	for _, p := range cs {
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
		err := fmt.Errorf("%d of %d checks failed", failed, len(cs))
		if len(cs) == 1 {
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

func (f fn) run(x *Ctx) error { return f(x) }

// Documented is a step written in Go whose commands are known ahead: it runs
// f, and its runbook shows cmds as what it runs, as Func's cannot.
func Documented(f func(x *Ctx) error, cmds ...*Command) Action { return documented{f, cmds} }

type documented struct {
	f    func(*Ctx) error
	cmds []*Command
}

func (d documented) run(x *Ctx) error { return d.f(x) }

// Show prints text to copy, such as configuration lines, under the step.
func Show(text string) Action { return show(text) }

type show string

func (s show) run(x *Ctx) error {
	t, err := x.Expand(string(s))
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

func (w wait) run(x *Ctx) error {
	q, err := x.Expand(string(w))
	if err != nil {
		return err
	}
	if x.Options.DryRun || x.Options.Yes {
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
func (c *Command) Run(x *Ctx) (Result, error) { return c.exec(x, false) }

// RunQuiet runs a read-only command from Go code and returns its result
// without reporting ✓; for reading state.
func (c *Command) RunQuiet(x *Ctx) (Result, error) { return c.ReadOnly().Quiet().exec(x, true) }

// WaitFor is Wait from Go code.
func WaitFor(x *Ctx, question string) error { return wait(question).run(x) }

// Silently runs a read-only command through the runner without showing it,
// for facts a step decides on (whether it runs at all), not for the steps'
// own work, which is always shown. It returns the trimmed output.
func Silently(x *Ctx, env []string, name string, args ...string) (string, error) {
	hidden, files := x.hiddenFor(name)
	res, err := x.Runner.Run(x.Context, Spec{Name: name, Args: args, Env: env, Hidden: hidden, HiddenFiles: files})
	return strings.TrimSpace(res.Stdout), err
}

// alreadyShown is an error the step has already shown in full, so that
// Run does not show it again.
type alreadyShown struct{ error }

func (e alreadyShown) Unwrap() error { return e.error }
