package cli

import (
	"context"
	"fmt"
	"io"
	"maps"
	"os/exec"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"

	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/engine"
	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/ui"
)

// The options screen of the menu (ui.Form): a flow's inputs as a form. The
// values are worked out the way a run resolves its inputs, in order, from
// the values given and the defaults, but nothing is asked and a value that
// will not do is marked rather than stopping. Secrets are not in the form:
// the run asks for them, as it does today.

// The switches every command takes, at the end of each form, and their help,
// which the command line's flags share.
const (
	helpDryRun  = "show every step and command; look, but change nothing"
	helpYes     = "run changes without asking first"
	helpVerbose = "show all of each command's output"
)

var globalFields = []ui.Field{
	{Name: "dry-run", Flag: "--dry-run", Prompt: "Only look, change nothing?", Help: helpDryRun, Kind: ui.SwitchField, Section: "Every command"},
	{Name: "yes", Flag: "-y, --yes", Prompt: "Run the changes without asking?", Help: helpYes, Kind: ui.SwitchField},
	{Name: "verbose", Flag: "--verbose", Prompt: "Show all of each command's output?", Help: helpVerbose, Kind: ui.SwitchField},
}

// flowForm is a flow's options.
type flowForm struct {
	flow  *engine.Flow
	opts  engine.Options    // what fleetmgr itself was given, such as --dry-run
	start map[string]string // values given when the screen opens
	ctx   context.Context
	// runner runs what a default or a list runs; engine.Exec unless a test has
	// another.
	runner engine.Runner

	// One thing is worked out at a time, and what was worked out is kept,
	// by what it was worked out from (remember).
	mu   sync.Mutex
	memo map[string]memoEntry
}

func newFlowForm(ctx context.Context, f *engine.Flow, opts engine.Options, start map[string]string, runner engine.Runner) *flowForm {
	if runner == nil {
		runner = engine.Exec{}
	}
	return &flowForm{flow: f, opts: opts, start: start, ctx: ctx, runner: runner, memo: map[string]memoEntry{}}
}

// quiet is a context to work values out in: nothing it says is shown, and
// it asks nothing.
func (self *flowForm) quiet() *engine.Ctx {
	return &engine.Ctx{
		Context:  self.ctx,
		UI:       ui.NewWith(io.Discard, nil),
		Runner:   self.runner,
		Options:  engine.Options{Menu: true, DryRun: self.opts.DryRun},
		Values:   map[string]string{},
		Stdin:    strings.NewReader(""),
		LookPath: exec.LookPath,
	}
}

func (self *flowForm) Fields() []ui.Field {
	x := self.quiet()
	var out []ui.Field
	for _, in := range self.flow.Inputs {
		if in.Secret {
			continue
		}
		fd := ui.Field{Name: in.Name, Flag: flagName(in), Prompt: engine.DocText(in.Prompt), Help: engine.DocText(in.Help),
			Required: !in.Optional && !in.Bool, Other: in.Other}
		set := fixedSet(in)
		switch {
		case in.Bool:
			fd.Kind = ui.SwitchField
		case in.Many:
			fd.Kind = ui.ManyField
		case len(set) > 0:
			fd.Kind, fd.Options = ui.RadioField, set
			if in.Optional {
				fd.Options = append([]string{""}, set...)
			}
		case in.Choices != nil:
			fd.Kind = ui.ChooseField
		}
		// What a run from the menu would ask each time, such as the
		// configuration, goes into the command line each time.
		fd.Always = in.Ask != nil && in.Ask(x)
		out = append(out, fd)
	}
	return append(out, globalFields...)
}

func flagName(in engine.Input) string {
	if in.Short != "" {
		return "-" + in.Short + ", --" + in.Name
	}
	return "--" + in.Name
}

// Start is what the screen opens with: the values given, and the switches
// fleetmgr itself was given.
func (self *flowForm) Start() map[string]string {
	given := maps.Clone(self.start)
	if given == nil {
		given = map[string]string{}
	}
	for name, on := range map[string]bool{"dry-run": self.opts.DryRun, "yes": self.opts.Yes, "verbose": self.opts.Verbose} {
		if on {
			given[name] = "true"
		}
	}
	return given
}

func (self *flowForm) Work(given map[string]string) []ui.FieldState {
	self.mu.Lock()
	defer self.mu.Unlock()
	states := self.pass(self.quiet(), given, "")
	fields := self.Fields()
	out := make([]ui.FieldState, len(fields))
	for i, fd := range fields {
		if st, ok := states[fd.Name]; ok {
			out[i] = st
		} else {
			out[i] = ui.FieldState{Default: "false", Prompt: fd.Prompt, Help: fd.Help}
		}
	}
	return out
}

// pass works out the inputs in order, as a run resolves them, up to the one
// named stop if it is given: whether each applies, its default, and whether
// its value will do. The values go into x as a run's would.
func (self *flowForm) pass(x *engine.Ctx, given map[string]string, stop string) map[string]ui.FieldState {
	states := map[string]ui.FieldState{}
	for _, in := range self.flow.Inputs {
		if in.Name == stop {
			break
		}
		if in.Skip != nil && self.remember(x, "skip "+in.Name, func() memoEntry { return memoEntry{b: in.Skip(x)} }).b {
			states[in.Name] = ui.FieldState{Hidden: true}
			continue
		}
		if in.Secret {
			// Asked when the run reaches it; empty until then.
			x.Values[in.Name] = ""
			continue
		}
		st := ui.FieldState{Prompt: engine.FillIn(x.Values, in.Prompt), Help: engine.FillIn(x.Values, in.Help)}
		v, isGiven := given[in.Name]
		var defErr error
		if in.Default != nil {
			e := self.remember(x, "default "+in.Name, func() memoEntry {
				d, err := in.Default(x)
				return memoEntry{s: d, err: err}
			})
			st.Default, defErr = e.s, e.err
		}
		if in.Bool && st.Default == "" {
			st.Default = "false"
		}
		if !isGiven {
			v = st.Default
		}
		err := in.Check(v)
		if !isGiven && defErr != nil {
			err = fmt.Errorf("its default could not be worked out: %w", defErr)
		}
		if err == nil && in.Resolve != nil {
			e := self.remember(x, "resolve "+in.Name+"="+v, func() memoEntry {
				r, err := in.Resolve(x, v)
				return memoEntry{s: r, err: err}
			})
			if e.err != nil {
				err = fmt.Errorf("%s: %w", in.Name, e.err)
			} else {
				v = e.s
			}
		}
		if err != nil {
			st.Err = err.Error()
		}
		x.Values[in.Name] = v
		states[in.Name] = st
	}
	return states
}

// Plan is what a run with the values given would do: the titles of its
// steps, as the run will show them, leaving out those it hides; and the
// secrets it will ask for.
func (self *flowForm) Plan(given map[string]string) ui.Plan {
	self.mu.Lock()
	defer self.mu.Unlock()
	x := self.quiet()
	_, opts := splitAnswers(given)
	x.Options.DryRun, x.Options.Yes, x.Options.Verbose = opts.DryRun, opts.Yes, opts.Verbose
	states := self.pass(x, given, "")
	var p ui.Plan
	for _, in := range self.flow.Inputs {
		if in.Secret && !in.Optional && !states[in.Name].Hidden {
			p.Asks = append(p.Asks, engine.FillIn(x.Values, in.Prompt))
		}
	}
	for i, s := range self.flow.Steps {
		if s.Hide != nil && self.remember(x, fmt.Sprintf("hide %d", i), func() memoEntry { return memoEntry{b: s.Hide(x)} }).b {
			continue
		}
		p.Steps = append(p.Steps, engine.FillIn(x.Values, s.Title))
	}
	p.Note = "Each step shows its command, and asks before it changes anything" + map[bool]string{true: ", unless --yes is given.", false: "."}[opts.Yes]
	return p
}

func (self *flowForm) input(name string) (engine.Input, bool) {
	for _, in := range self.flow.Inputs {
		if in.Name == name {
			return in, true
		}
	}
	return engine.Input{}, false
}

func (self *flowForm) Check(name, value string) error {
	in, ok := self.input(name)
	if !ok {
		return nil
	}
	return in.Check(value)
}

// Choices are what a prompt for the input would offer, worked out from the
// values before it; with a row for a value typed instead, the default comes
// first when it is not among them.
func (self *flowForm) Choices(name string, given map[string]string) ([]string, error) {
	self.mu.Lock()
	defer self.mu.Unlock()
	in, ok := self.input(name)
	if !ok || in.Choices == nil {
		return nil, nil
	}
	x := self.quiet()
	self.pass(x, given, name)
	e := self.remember(x, "choices "+name, func() memoEntry {
		list, err := in.Choices(x)
		return memoEntry{list: list, err: err}
	})
	if e.err != nil {
		return nil, e.err
	}
	options := slices.Clone(e.list)
	if in.Other != "" && in.Default != nil {
		d := self.remember(x, "default "+in.Name, func() memoEntry {
			d, err := in.Default(x)
			return memoEntry{s: d, err: err}
		})
		if d.s != "" && !slices.Contains(options, d.s) {
			options = append([]string{d.s}, options...)
		}
	}
	return options, nil
}

// Line is the command a person would type for the answers: the arguments,
// then the flags, then the switches every command takes.
func (self *flowForm) Line(answers map[string]string) string {
	flags, opts := splitAnswers(answers)
	return engine.GoOnLine(self.flow, flags, opts)
}

// splitAnswers parts the answers into the flow's flags and the switches
// every command takes.
func splitAnswers(answers map[string]string) (map[string]string, engine.Options) {
	flags := map[string]string{}
	var opts engine.Options
	for k, v := range answers {
		switch k {
		case "dry-run":
			opts.DryRun = v == "true"
		case "yes":
			opts.Yes = v == "true"
		case "verbose":
			opts.Verbose = v == "true"
		default:
			flags[k] = v
		}
	}
	return flags, opts
}

// memoEntry is something worked out: a default, a list, whether an input
// or a step is left out. set is what it added to the values, played back
// when it is taken from memory, such as the case host adopt works out once.
type memoEntry struct {
	s    string
	b    bool
	list []string
	err  error
	set  map[string]string
}

// remember works something out once for the values it is worked out from:
// a default that runs nix eval, for instance, runs again only when a value
// before it changes, not when one after it does. A panic in it is an error,
// so that a bad default cannot take the screen down.
func (self *flowForm) remember(x *engine.Ctx, what string, work func() memoEntry) memoEntry {
	key := what + "\x00" + snapshot(x.Values)
	if e, ok := self.memo[key]; ok {
		maps.Copy(x.Values, e.set)
		return e
	}
	before := maps.Clone(x.Values)
	var e memoEntry
	func() {
		defer func() {
			if r := recover(); r != nil {
				e = memoEntry{err: fmt.Errorf("%v", r)}
			}
		}()
		e = work()
	}()
	e.set = map[string]string{}
	for k, v := range x.Values {
		if old, ok := before[k]; !ok || old != v {
			e.set[k] = v
		}
	}
	self.memo[key] = e
	return e
}

// snapshot writes the values in a fixed order.
func snapshot(values map[string]string) string {
	keys := slices.Collect(maps.Keys(values))
	sort.Strings(keys)
	var b strings.Builder
	for _, k := range keys {
		b.WriteString(k + "=" + values[k] + "\x00")
	}
	return b.String()
}

// fixedSet is the values an input may take when they are a fixed set: its
// OneOf, or the words of a pattern that is nothing but a list of them, such
// as ^(hardware|software)$, which a form shows as radio buttons all the same.
func fixedSet(in engine.Input) []string {
	if len(in.OneOf) > 0 {
		return in.OneOf
	}
	if m := wordList.FindStringSubmatch(in.Pattern); m != nil {
		return strings.Split(m[1], "|")
	}
	return nil
}

var wordList = regexp.MustCompile(`^\^\(([A-Za-z0-9_-]+(?:\|[A-Za-z0-9_-]+)+)\)\$$`)
