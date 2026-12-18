// Package engine runs flows. A flow declares its inputs and its steps; the
// engine takes each input from its flag or, on a terminal, from a prompt,
// then runs the steps one by one: heading, why, the exact command, a question
// before anything changes (unless --yes), the command's output, and ✓ or ✗.
// --dry-run shows every step and command, and still runs the read-only ones
// (it looks), but changes nothing.
package engine

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"text/template"

	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/report"
)

// Input is one value a flow needs.
type Input struct {
	Name     string // flag name and template key
	Prompt   string
	Help     string
	Default  func(*Ctx) (string, error)
	Choices  func(*Ctx) ([]string, error)
	Pattern  string // the value must match it, when set
	Secret   bool   // hidden prompt; without a terminal it comes from --NAME-stdin
	Twice    bool   // a secret asked for twice, for a new password
	Optional bool   // an empty value is fine
	Bool     bool   // a yes/no switch: --NAME, asked as a yes/no question; "true" or "false"
	Short    string // a one-letter flag as well, such as "H" for -H
	Many     bool   // the flag may be given more than once; the values are joined by newlines
	// OneOf, when set, is every value the input may take, a fixed set such as
	// uefi and bios: the value must be one of them. A prompt offers them as a
	// list, and the menu as radio buttons.
	OneOf []string
	// Skip, if set, leaves the input out when it does not apply, such as a
	// value that will be read from the host instead.
	Skip func(*Ctx) bool
	// Resolve, if set, maps the value given to the one the flow works with,
	// such as a repository's name to the tool's clone of it. It runs after the
	// value is checked.
	Resolve func(*Ctx, string) (string, error)
	// Ask, if set and true, has the input asked on a terminal even when it has
	// a default, which is offered first: a choice worth making each time, such
	// as which configuration a run from the menu works on.
	Ask func(*Ctx) bool
	// Other, when set, labels a last row of Choices that asks for a value
	// typed instead: the choices are suggestions, not the only answers.
	Other string
}

// Step is one numbered step of a flow.
type Step struct {
	Title string // templated
	Why   string // templated
	Do    Action
	// When, if set, decides whether the step runs; the reason is shown when
	// it does not.
	When func(*Ctx) (bool, string)
	// Required marks a step the ones after it cannot do without, such as
	// reaching the host: when it fails, even a Report flow stops there.
	Required bool
	// Hide, if set, leaves the step out of the run altogether when it says so:
	// not numbered, not shown, not in the summary. It is asked once, after the
	// inputs are known and before the first step, so it may look only at them.
	Hide func(*Ctx) bool
}

// Action is what a step does.
type Action interface {
	run(*Ctx) error
}

// Flow is one command: its place in the command tree, its inputs and steps.
type Flow struct {
	Path    []string // e.g. {"host", "check"}
	Title   string   // shown in the header and the menu
	Short   string   // one line for the help page
	Long    string   // the help page's description
	Example string
	Args    []string // inputs that may also be given as positional arguments, in order
	// Rest lets the last of Args take every word that remains, as the values of
	// its input, which may be given more than once (Many) as well as by flag.
	Rest   bool
	Inputs []Input
	Needs  []string // tools on PATH the flow cannot work without
	// Report marks a read-only flow: every step runs, and the flow fails at
	// the end if any found a problem, instead of stopping at the first.
	Report bool
	// Cleanup runs when the flow ends, however it ends: to stop an agent the
	// flow started, for example.
	Cleanup func(*Ctx)
	// KeepsNothing leaves the flow's runs out of what is kept to go on from
	// (resume.go): a run of fleetmgr unfinished forget that is stopped should
	// not leave an unfinished run of its own.
	KeepsNothing bool
	Steps        []Step
}

// Options are the switches every flow shares.
type Options struct {
	Yes     bool // run changes without asking
	DryRun  bool // show, run nothing
	Verbose bool // show all output, not only its end
	Resume  bool // take the answers an earlier, unfinished run kept, without asking
	Forget  bool // drop the answers an earlier, unfinished run kept
	Menu    bool // run from the menu: inputs with Ask are asked
}

// Ctx is a flow while it runs.
type Ctx struct {
	context.Context
	UI      report.Frontend
	Runner  Runner
	Options Options
	Values  map[string]string
	Stdin   io.Reader // for --NAME-stdin inputs
	// LookPath finds a tool on PATH; exec.LookPath unless a test replaces it.
	LookPath func(string) (string, error)
	// Hidden is environment some commands get but nobody sees; see
	// Command.CaptureHidden.
	Hidden []HiddenEnv
	// Resumable runs keep an unfinished run's answers and print the line that
	// goes on (resume.go): a command run from the command line or the menu,
	// not a test, nor a fleetmgr command a flow runs.
	Resumable bool

	flags   map[string]string // from the command line
	answers map[string]string // what the person gave, from flags or prompts
	n       int
	total   int

	undos   []undo // see undo.go
	kept    []note
	undoing bool // putting back: commands run without asking

	running bool  // within Run
	ends    []end // see AtEnd
}

type end struct {
	key string
	do  func(*Ctx)
}

// AtEnd registers f to run when the run ends, however it ends, after the
// flow's own cleanup and anything put back: to close what the run kept open
// for its length, such as shared SSH connections. A key registered already
// stays as it is. Outside a run nothing is registered, and AtEnd says so by
// returning false, so that the caller keeps nothing open.
func (c *Ctx) AtEnd(key string, f func(*Ctx)) bool {
	if !c.running {
		return false
	}
	for _, e := range c.ends {
		if e.key == key {
			return true
		}
	}
	c.ends = append(c.ends, end{key, f})
	return true
}

// HiddenEnv is one entry of hidden environment, KEY=value, and the names of
// the commands it goes to. With File, the command gets the value in a sealed
// file in memory instead, and KEY names it (/dev/fd/N). A process's
// environment is what ps eww shows and what tools that list processes,
// crash reports and the command's own children read; the file is in none of
// them. A program of the same account can still open it through
// /proc/PID/fd while the command runs. Linux only.
type HiddenEnv struct {
	Entry string
	To    []string
	File  bool
}

// hiddenFor is the hidden environment the command name gets, and the hidden
// files, each KEY=content.
func (c *Ctx) hiddenFor(name string) (env, files []string) {
	for _, h := range c.Hidden {
		if !slices.Contains(h.To, filepath.Base(name)) {
			continue
		}
		if h.File {
			files = append(files, h.Entry)
		} else {
			env = append(env, h.Entry)
		}
	}
	return env, files
}

// Value returns an input's value, or a value a step captured.
func (c *Ctx) Value(name string) string { return c.Values[name] }

// Say shows text with its {{.name}} placeholders filled in, from Go code.
func (c *Ctx) Say(s string) {
	if t, err := c.Expand(s); err == nil {
		s = t
	}
	c.UI.Text(s)
}

// Expand fills {{.name}} placeholders from the values.
func (c *Ctx) Expand(s string) (string, error) {
	if !strings.Contains(s, "{{") {
		return s, nil
	}
	// Input names may have hyphens, like their flags (--from-host), which
	// text/template does not accept after a dot.
	for _, m := range hyphenated.FindAllStringSubmatch(s, -1) {
		if _, ok := c.Values[m[1]]; !ok {
			return "", fmt.Errorf("template: no value named %q", m[1])
		}
	}
	s = hyphenated.ReplaceAllString(s, `{{index . "$1"}}`)
	t, err := template.New("").Option("missingkey=error").Parse(s)
	if err != nil {
		return "", err
	}
	var b strings.Builder
	if err := t.Execute(&b, c.Values); err != nil {
		return "", err
	}
	return b.String(), nil
}

// ErrStopped means the person answered no; the flow ends without an error
// of its own.
var ErrStopped = errors.New("stopped")

// RunWith runs a flow with the values its command line gave, by input name,
// such as host, or key-stdin for a secret read from standard input.
func RunWith(x *Ctx, f *Flow, flags map[string]string) error {
	x.flags = flags
	return Run(x, f)
}

// Run resolves the inputs, then runs the steps in order and stops at the
// first that fails. A run that stops before its end puts back what it
// changed here (see undo.go); cleanup runs however it ends.
func Run(c *Ctx, f *Flow) (err error) {
	if c.Values == nil {
		c.Values = map[string]string{}
	}
	if f.KeepsNothing {
		c.Resumable = false
	}
	// The summary comes last, after the cleanup and anything put back, and
	// only for a run that got as far as its steps; after it, for a run that
	// did not finish, the line that goes on.
	began := false
	defer func() { c.endRun(f, err) }()
	defer func() {
		if began {
			c.UI.Summary(outcomeOf(err), err)
		}
	}()
	c.running = true
	defer func() {
		c.running = false
		c.Context = context.WithoutCancel(c.Context)
		for _, e := range c.ends {
			e.do(c)
		}
		c.ends = nil
	}()
	if f.Cleanup != nil {
		defer func() {
			// After an interruption the run's context is cancelled, and a
			// cancelled context starts no command, not even a cleanup's.
			c.Context = context.WithoutCancel(c.Context)
			f.Cleanup(c)
		}()
	}
	defer func() {
		if err != nil {
			c.unwind()
		}
	}()
	if c.LookPath == nil {
		c.LookPath = exec.LookPath
	}
	if err := checkTools(c.LookPath, f.Needs); err != nil {
		return err
	}
	var tags []string
	if c.Options.DryRun {
		tags = append(tags, "dry run")
	}
	c.UI.Header(f.Title, tags...)
	if c.Resumable {
		if err := c.offerUnfinished(f); err != nil {
			return err
		}
	}
	var used [][2]string
	for _, in := range f.Inputs {
		if err := resolve(c, in); err != nil {
			return err
		}
		if v, ok := c.Values[in.Name]; ok && !in.Secret && v != "" {
			used = append(used, [2]string{in.Name, v})
		}
	}
	if len(used) > 0 {
		c.UI.Using(used)
	}
	var steps []Step
	for _, s := range f.Steps {
		if s.Hide == nil || !s.Hide(c) {
			steps = append(steps, s)
		}
	}
	c.total = len(steps)
	began = true
	titles := make([]string, len(steps))
	for i, s := range steps {
		titles[i] = s.Title
		if t, err := c.Expand(s.Title); err == nil {
			titles[i] = t
		}
	}
	c.UI.Plan(titles)
	problems := 0
	for i, s := range steps {
		c.n = i + 1
		title, err := c.Expand(s.Title)
		if err != nil {
			return err
		}
		if c.Context.Err() != nil {
			c.UI.Skip("interrupted; nothing after this was run")
			return &StepError{N: c.n, Title: title, Err: ErrInterrupted}
		}
		why, err := c.Expand(s.Why)
		if err != nil {
			return err
		}
		c.UI.Step(c.n, c.total, title, why)
		if s.When != nil {
			if ok, reason := s.When(c); !ok {
				c.UI.Skip("skipped: " + reason)
				c.UI.StepEnd("skipped")
				c.UI.Blank()
				continue
			}
		}
		if err := s.Do.run(c); err != nil {
			switch {
			case c.Context.Err() != nil:
				// Whatever the step says, it failed because the run was
				// interrupted while it ran.
				c.UI.Skip("interrupted here; nothing after this step was run")
				c.UI.StepEnd("interrupted")
				c.UI.Blank()
				return &StepError{N: c.n, Title: title, Err: ErrInterrupted}
			case errors.Is(err, ErrStopped) || errors.Is(err, report.ErrCancelled):
				c.UI.Skip("stopped here; nothing after this step was run")
				c.UI.StepEnd("stopped")
				c.UI.Blank()
				return err
			}
			if !errors.As(err, new(alreadyShown)) {
				c.UI.Fail(err.Error())
			}
			c.UI.StepEnd("failed")
			if f.Report && !s.Required {
				problems++
				c.UI.Blank()
				continue
			}
			if f.Report && i+1 < len(steps) {
				c.UI.Skip("the steps after this one need it, so they were not run")
			}
			c.UI.Blank()
			return &StepError{N: c.n, Title: title, Err: err}
		}
		c.UI.StepEnd("ok")
		c.UI.Blank()
	}
	if c.Options.DryRun {
		c.UI.Note("Dry run: nothing was changed.")
	}
	if problems > 0 {
		return fmt.Errorf("%d of %d steps found a problem", problems, c.total)
	}
	return nil
}

// outcomeOf names how a run ended, for the summary.
func outcomeOf(err error) string {
	switch {
	case err == nil:
		return "done"
	case errors.Is(err, ErrInterrupted):
		return "interrupted"
	case errors.Is(err, ErrStopped) || errors.Is(err, report.ErrCancelled):
		return "stopped"
	}
	return "failed"
}

func resolve(c *Ctx, in Input) error {
	if in.Skip != nil && in.Skip(c) {
		return nil
	}
	value, given := c.flags[in.Name]
	switch {
	case given:
	case in.Secret && c.flags[in.Name+"-stdin"] == "true":
		b, err := io.ReadAll(c.Stdin)
		if err != nil {
			return fmt.Errorf("--%s-stdin: %w", in.Name, err)
		}
		value, given = strings.TrimRight(string(b), "\n"), true
	}
	var def string
	if !given && in.Default != nil {
		d, err := in.Default(c)
		if err != nil {
			return fmt.Errorf("%s: %w", in.Name, err)
		}
		def = d
	}
	asked := false
	if !given {
		// Only what has no good answer is asked for: a value with a default,
		// or one that may be empty, is taken as it is, and shown with the
		// others under the header, so a flag can override it. An input that
		// says to Ask is asked all the same, on a terminal.
		askAnyway := in.Ask != nil && c.UI.Interactive() && in.Ask(c)
		switch {
		case !askAnyway && (def != "" || in.Optional || in.Bool):
			value = def
			if in.Bool && value == "" {
				value = "false"
			}
		case !c.UI.Interactive():
			flag := "--" + in.Name
			if in.Secret {
				flag += "-stdin"
			}
			return fmt.Errorf("%s is needed: give %s, or run on a terminal to be asked", in.Name, flag)
		default:
			var err error
			value, err = ask(c, in, def)
			if err != nil {
				return err
			}
			asked = true
		}
	}
	if err := in.Check(value); err != nil {
		return err
	}
	if given || asked {
		c.answer(in, value)
	}
	if in.Resolve != nil {
		v, err := in.Resolve(c, value)
		if err != nil {
			return fmt.Errorf("%s: %w", in.Name, err)
		}
		value = v
	}
	c.Values[in.Name] = value
	return nil
}

func ask(c *Ctx, in Input, def string) (string, error) {
	// Prompts may name earlier values: "Password for {{.user}}".
	var err error
	if in.Prompt, err = c.Expand(in.Prompt); err != nil {
		return "", err
	}
	if in.Help, err = c.Expand(in.Help); err != nil {
		return "", err
	}
	validate := func(v string) error { return in.Check(v) }
	switch {
	case in.Bool:
		ok, err := c.UI.Confirm(in.Prompt, def == "true")
		if err != nil {
			return "", err
		}
		return fmt.Sprint(ok), nil
	case in.Secret:
		v, err := c.UI.Secret(in.Prompt, in.Help, validate)
		if err != nil || !in.Twice {
			return v, err
		}
		again, err := c.UI.Secret("Again", "Type it once more, to catch a typo.", nil)
		if err != nil {
			return "", err
		}
		if again != v {
			return "", errors.New("the two entries differ")
		}
		return v, nil
	case in.Choices != nil || len(in.OneOf) > 0:
		options := in.OneOf
		if in.Choices != nil {
			if options, err = in.Choices(c); err != nil {
				return "", fmt.Errorf("%s: %w", in.Name, err)
			}
		}
		if in.Other != "" {
			if def != "" && !slices.Contains(options, def) {
				options = append([]string{def}, options...)
			}
			return c.UI.Pick(in.Prompt, in.Help, options, def, in.Other, validate)
		}
		if len(options) > 0 {
			return c.UI.Choose(in.Prompt, in.Help, options)
		}
	}
	return c.UI.Input(in.Prompt, in.Help, def, validate)
}

// Check says whether v will do as the input's value: true or false for a
// switch, given unless optional, and each value one of OneOf and matching
// Pattern.
func (in Input) Check(v string) error {
	if in.Bool && v != "" && v != "true" && v != "false" {
		return fmt.Errorf("%s must be true or false, not %q", in.Name, v)
	}
	if v == "" {
		if in.Optional {
			return nil
		}
		return fmt.Errorf("%s must not be empty", in.Name)
	}
	values := []string{v}
	if in.Many {
		values = strings.Split(v, "\n")
	}
	for _, v := range values {
		if len(in.OneOf) > 0 && !slices.Contains(in.OneOf, v) {
			return fmt.Errorf("%s: %q is not one of %s", in.Name, v, strings.Join(in.OneOf, ", "))
		}
		if in.Pattern != "" && !regexp.MustCompile(in.Pattern).MatchString(v) {
			return fmt.Errorf("%s: %q does not match %s", in.Name, v, in.Pattern)
		}
	}
	return nil
}

// checkTools fails before the first step when a tool the flow needs is not
// on PATH, rather than halfway through.
func checkTools(lookPath func(string) (string, error), tools []string) error {
	var missing []string
	for _, t := range tools {
		if _, err := lookPath(t); err != nil {
			missing = append(missing, t)
		}
	}
	if len(missing) > 0 {
		return fmt.Errorf("not on PATH: %s (fleetmgr doctor shows how to get them)", strings.Join(missing, ", "))
	}
	return nil
}

// StepError is a failed step. The step has already shown what went wrong, so
// its message is only a summary of where the flow stopped.
type StepError struct {
	N     int
	Title string
	Err   error
}

func (e *StepError) Error() string {
	if errors.Is(e.Err, ErrInterrupted) {
		return fmt.Sprintf("interrupted at step %d, %s", e.N, e.Title)
	}
	return fmt.Sprintf("stopped at step %d, %s", e.N, e.Title)
}
func (e *StepError) Unwrap() error { return e.Err }

// Approve asks before a change that Go code makes itself, such as writing a
// file, the way a command step asks "Run it?". It returns false without
// asking in a dry run, after saying so.
func (c *Ctx) Approve(question string) (bool, error) {
	if c.Options.DryRun {
		c.UI.Skip("dry run: not done")
		return false, nil
	}
	if c.Options.Yes {
		return true, nil
	}
	if !c.UI.Interactive() {
		return false, errors.New("this step changes things: run on a terminal to be asked, or give --yes")
	}
	ok, err := c.UI.Confirm(question, true)
	if err != nil {
		return false, err
	}
	if !ok {
		return false, ErrStopped
	}
	return true, nil
}

// hyphenated matches {{.a-b}}, a value whose name has a hyphen.
var hyphenated = regexp.MustCompile(`\{\{\s*\.([A-Za-z0-9_]+(?:-[A-Za-z0-9_]+)+)\s*\}\}`)
