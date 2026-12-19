// Package ui is the one place that decides how fleetmgr looks: a header per
// command, numbered steps with a line saying why, the exact command dimmed,
// its output indented, and a ✓ or ✗. Colour is used sparingly and drops away
// by itself when the output is not a terminal or NO_COLOR is set.
package ui

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"charm.land/huh/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/charmbracelet/x/term"

	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/report"
)

// ErrNoTerminal and ErrCancelled are report's, which every Frontend returns.
var (
	ErrNoTerminal = report.ErrNoTerminal
	ErrCancelled  = report.ErrCancelled
)

// A UI is a report.Frontend.
var _ report.Frontend = (*UI)(nil)

// Indent lines up everything under a step with the step's title.
const Indent = "      "

// Palette: a few colours, used sparingly. Exported so the help pages (fang)
// and the prompts (huh) use the same ones.
var (
	Accent = lipgloss.Blue
	Dim    = lipgloss.BrightBlack
	Good   = lipgloss.Green
	Bad    = lipgloss.Red
	Warn   = lipgloss.Yellow
)

// UI writes to out and asks questions on in, when in is a terminal.
type UI struct {
	app    App
	out    io.Writer
	in     *os.File
	tty    bool
	reader *bufio.Reader
	ctx    context.Context // see Bind
	look   Look
	// menuPrefs is the menu's layout, read once from where it is kept.
	menuPrefs *MenuPrefs

	// fancy: out is a terminal and colour is wanted (see detectFancy).
	fancy bool
	// width, when not 0, replaces the terminal's (tests).
	width int
	// raw writes colour codes as they are, not adapted to out (tests).
	raw bool
	// now is the clock, replaceable in tests.
	now func() time.Time

	title0  string
	tags    []string
	started time.Time
	steps   []stepRec
	open    bool
	cur     int

	title, step, dim, good, bad, warn lipgloss.Style
}

// New returns a UI for app on the process's own terminal, its look chosen by
// the terminal and app's variables.
func New(app App) *UI { return newUI(app, os.Stdout, os.Stdin) }

// NewWith returns a UI writing to out, for no program in particular (App).
// Prompts are only possible when in is a terminal; tests pass a buffer and
// nil.
func NewWith(out io.Writer, in *os.File) *UI { return newUI(App{}, out, in) }

// WithApp names the program for a UI that NewWith, NewScripted or NewFancy
// made, as tests make them; its look stays as it is.
func (self *UI) WithApp(app App) *UI {
	self.app = app
	return self
}

func newUI(app App, out io.Writer, in *os.File) *UI {
	tty := in != nil && term.IsTerminal(in.Fd())
	u := &UI{app: app, out: out, in: in, tty: tty, ctx: context.Background(), look: DetectLook(nil, app.ThemeEnv), now: time.Now}
	u.fancy = detectFancy(out, os.Getenv, app.PlainEnv)
	if in != nil {
		u.reader = bufio.NewReader(in)
	}
	u.title = lipgloss.NewStyle().Bold(true)
	u.step = lipgloss.NewStyle().Bold(true).Foreground(Accent)
	u.dim = lipgloss.NewStyle().Foreground(Dim)
	u.good = lipgloss.NewStyle().Foreground(Good)
	u.bad = lipgloss.NewStyle().Foreground(Bad)
	u.warn = lipgloss.NewStyle().Foreground(Warn)
	return u
}

// NewScripted returns a UI that behaves as on a terminal, answering its
// questions from in; for tests, which feed it the lines a person would type.
func NewScripted(out io.Writer, in io.Reader) *UI {
	u := NewWith(out, nil)
	u.tty = true
	u.reader = bufio.NewReader(in)
	return u
}

// Interactive reports whether prompts can be shown.
func (self *UI) Interactive() bool { return self.tty }

func (self *UI) println(s string) {
	if self.raw {
		_, _ = fmt.Fprintln(self.out, s)
		return
	}
	_, _ = lipgloss.Fprintln(self.out, s)
}

// Header starts a command: "NAME · <title>", the App's name. On a terminal it is a bar across
// the width with the tags (such as "dry run") on the right; otherwise the tags
// are left out.
func (self *UI) Header(title string, tags ...string) {
	self.title0, self.tags = title, tags
	self.started = self.now()
	self.steps, self.open = nil, false
	if !self.fancy {
		self.println(self.title.Render(self.app.title("·", title)))
		self.println("")
		return
	}
	w := self.termWidth()
	left := " " + self.app.title("·", title)
	right := ""
	if len(tags) > 0 {
		right = strings.Join(tags, " · ") + " "
	}
	if ansi.StringWidth(left)+ansi.StringWidth(right)+1 > w {
		left = ansi.Truncate(left, max(w-ansi.StringWidth(right)-1, 0), self.look.Glyphs().Ellipsis)
	}
	gap := max(w-ansi.StringWidth(left)-ansi.StringWidth(right), 0)
	fg := lipgloss.BrightWhite
	if self.look.Console {
		fg = lipgloss.Black
	}
	bar := lipgloss.NewStyle().Bold(true).Foreground(fg).Background(self.look.Accent())
	self.println(bar.Render(left + strings.Repeat(" ", gap) + right))
	self.println("")
}

// Step starts step n of total.
func (self *UI) Step(n, total int, title, why string) {
	self.recordStep(n, total, title)
	if self.fancy {
		badge := lipgloss.NewStyle().Bold(true).Foreground(self.look.Accent()).Render(fmt.Sprintf(" %d/%d ", n, total))
		self.println(badge + " " + self.title.Render(title))
	} else {
		label := fmt.Sprintf("[%d/%d]", n, total)
		self.println(self.step.Render(label) + " " + self.title.Render(title))
	}
	if why != "" {
		for _, line := range wrap(why, 72) {
			self.println(Indent + line)
		}
	}
}

// Command shows a command exactly as it will run.
func (self *UI) Command(cmd string) {
	if self.fancy {
		self.println(Indent + lipgloss.NewStyle().Foreground(self.look.Accent()).Render("$") + " " + self.dim.Render(cmd))
		return
	}
	self.println(Indent + self.dim.Render("$ "+cmd))
}

// Output shows what a command printed, indented and dimmed. Only the last
// max lines are shown when max > 0; the rest are counted.
func (self *UI) Output(text string, max int) {
	text = strings.TrimRight(text, "\n")
	if text == "" {
		return
	}
	g := self.look.Glyphs()
	lines := strings.Split(text, "\n")
	if max > 0 && len(lines) > max {
		ell := "…"
		if self.fancy {
			ell = g.Ellipsis
		}
		cut := fmt.Sprintf("%s %d earlier lines", ell, len(lines)-max)
		if self.app.FullOutput != "" {
			cut += " (" + self.app.FullOutput + " shows them)"
		}
		self.println(Indent + self.dim.Render(cut))
		lines = lines[len(lines)-max:]
	}
	for _, l := range lines {
		if self.fancy {
			self.println(Indent + self.dim.Render(g.Gutter) + " " + self.dim.Render(l))
			continue
		}
		self.println(Indent + "  " + self.dim.Render(l))
	}
}

// glyph is the tier's glyph on a terminal, and the rich one otherwise.
func (self *UI) glyph(pick func(Glyphs) string) string {
	if self.fancy {
		return pick(self.look.Glyphs())
	}
	return pick(Look{}.Glyphs())
}

// OK, Fail, Skip and Note end a step or report a check.
func (self *UI) OK(msg string) {
	self.println(Indent + self.good.Render(self.glyph(func(g Glyphs) string { return g.Ok })+" "+msg))
}
func (self *UI) Fail(msg string) {
	self.println(Indent + self.bad.Render(self.glyph(func(g Glyphs) string { return g.Fail })+" "+msg))
}
func (self *UI) Skip(msg string) {
	self.println(Indent + self.dim.Render(self.glyph(func(g Glyphs) string { return g.Skip })+" "+msg))
}
func (self *UI) Note(msg string) {
	for i, line := range wrap(msg, 72) {
		if self.fancy {
			if i == 0 {
				line = self.look.Glyphs().Note + " " + line
			} else {
				line = "  " + line
			}
		}
		self.println(Indent + self.warn.Render(line))
	}
}

// Text prints plain lines under the current step, such as a snippet to copy.
func (self *UI) Text(s string) {
	for _, l := range strings.Split(strings.TrimRight(s, "\n"), "\n") {
		self.println(Indent + "  " + l)
	}
}

// Blank separates steps.
func (self *UI) Blank() { self.println("") }

// Confirm asks a yes/no question on one line, the way the steps show it:
// "Run it? [Y/n]".
func (self *UI) Confirm(question string, def bool) (bool, error) {
	if !self.tty {
		return false, ErrNoTerminal
	}
	hint := "[Y/n]"
	if !def {
		hint = "[y/N]"
	}
	_, _ = lipgloss.Fprint(self.out, Indent+question+" "+self.dim.Render(hint)+" ")
	line, err := self.readLine()
	if err != nil {
		return false, err
	}
	switch strings.ToLower(strings.TrimSpace(line)) {
	case "":
		return def, nil
	case "y", "yes":
		return true, nil
	default:
		return false, nil
	}
}

// readLine reads one line the person types. It reads in the background, so
// that an interrupted run does not wait for Enter. The reader left behind
// ends with the process.
func (self *UI) readLine() (string, error) {
	type answer struct {
		line string
		err  error
	}
	answers := make(chan answer, 1)
	go func() {
		line, err := self.reader.ReadString('\n')
		answers <- answer{line, err}
	}()
	select {
	case a := <-answers:
		if a.err != nil && a.line == "" {
			return "", a.err
		}
		return a.line, nil
	case <-self.ctx.Done():
		self.println("")
		return "", ErrCancelled
	}
}

// Typed asks the person to type want, exactly, to confirm something that
// should not be a mere yes: it returns whether they did.
func (self *UI) Typed(question, want string) (bool, error) {
	if !self.tty {
		return false, ErrNoTerminal
	}
	_, _ = lipgloss.Fprint(self.out, Indent+question+" "+self.dim.Render("(type "+want+")")+" ")
	line, err := self.readLine()
	if err != nil {
		return false, err
	}
	return strings.TrimSpace(line) == want, nil
}

// Input asks for a line of text.
func (self *UI) Input(title, help, def string, validate func(string) error) (string, error) {
	if !self.tty {
		return "", ErrNoTerminal
	}
	value := def
	field := huh.NewInput().Title(title).Description(help).Value(&value)
	if validate != nil {
		field = field.Validate(validate)
	}
	return value, self.run(field)
}

// Secret asks for a value without showing it.
func (self *UI) Secret(title, help string, validate func(string) error) (string, error) {
	if !self.tty {
		return "", ErrNoTerminal
	}
	var value string
	field := huh.NewInput().Title(title).Description(help).Value(&value).EchoMode(huh.EchoModePassword)
	if validate != nil {
		field = field.Validate(validate)
	}
	return value, self.run(field)
}

// Choose asks for one of options.
func (self *UI) Choose(title, help string, options []string) (string, error) {
	if !self.tty {
		return "", ErrNoTerminal
	}
	var value string
	labels := padded(options)
	opts := make([]huh.Option[string], len(options))
	for i, o := range options {
		opts[i] = huh.NewOption(labels[i], o)
	}
	field := huh.NewSelect[string]().Title(title).Description(help).
		Options(opts...).Value(&value)
	return value, self.run(field)
}

// other is the value of Pick's last row, which no option can be.
const other = "\x00other"

// Pick asks for one of options, starting on def, or for a value typed
// instead: the last row, labelled otherLabel, asks for it. A scripted UI
// reads a line: empty for def, else the value.
func (self *UI) Pick(title, help string, options []string, def, otherLabel string, validate func(string) error) (string, error) {
	if !self.tty {
		return "", ErrNoTerminal
	}
	if self.in == nil {
		_, _ = lipgloss.Fprint(self.out, Indent+title+" "+self.dim.Render("["+def+"]")+" ")
		line, err := self.readLine()
		if err != nil {
			return "", err
		}
		v := strings.TrimSpace(line)
		if v == "" {
			v = def
		}
		if validate != nil {
			if err := validate(v); err != nil {
				return "", err
			}
		}
		return v, nil
	}
	value := def
	labels := padded(slices.Concat(options, []string{otherLabel}))
	opts := make([]huh.Option[string], len(options)+1)
	for i, o := range options {
		opts[i] = huh.NewOption(labels[i], o)
	}
	opts[len(options)] = huh.NewOption(labels[len(options)], other)
	field := huh.NewSelect[string]().Title(title).Description(help).
		Options(opts...).Value(&value)
	if err := self.run(field); err != nil {
		return "", err
	}
	if value != other {
		return value, nil
	}
	return self.Input(title, help, "", validate)
}

func (self *UI) run(field huh.Field) error { return self.form(field, false) }

func (self *UI) form(field huh.Field, help bool) error {
	err := huh.NewForm(huh.NewGroup(field)).
		WithTheme(huh.ThemeFunc(self.theme)).
		WithShowHelp(help).
		WithInput(self.in).
		WithOutput(self.out).
		RunWithContext(self.ctx)
	if errors.Is(err, huh.ErrUserAborted) || self.ctx.Err() != nil {
		return ErrCancelled
	}
	return err
}

// padded makes the labels of a list one width, so that the bar across the
// highlighted one is as wide as the list.
func padded(labels []string) []string {
	width := 0
	for _, l := range labels {
		width = max(width, lipgloss.Width(l))
	}
	out := make([]string, len(labels))
	for i, l := range labels {
		out[i] = l + strings.Repeat(" ", width-lipgloss.Width(l))
	}
	return out
}

// theme is huh's base theme without its focus border, in the palette above,
// with a bar across the highlighted row of a list (Look.Highlight).
func (self *UI) theme(answeredDark bool) *huh.Styles {
	dark := self.look.Dark(answeredDark)
	t := huh.ThemeBase(dark)
	t.Focused.Base = lipgloss.NewStyle().PaddingLeft(len(Indent))
	t.Focused.Card = t.Focused.Base
	t.Focused.Title = lipgloss.NewStyle().Bold(true)
	t.Focused.Description = lipgloss.NewStyle().Foreground(Dim)
	t.Focused.SelectSelector = lipgloss.NewStyle().Foreground(Accent).SetString(self.look.Selector())
	t.Focused.SelectedOption = self.look.Highlight(dark).Padding(0, 1)
	t.Focused.UnselectedOption = lipgloss.NewStyle().Padding(0, 1)
	t.Focused.ErrorIndicator = lipgloss.NewStyle().Foreground(Bad).SetString(" *")
	t.Focused.ErrorMessage = lipgloss.NewStyle().Foreground(Bad)
	t.Blurred = t.Focused
	t.Blurred.SelectSelector = lipgloss.NewStyle().SetString("  ")
	return t
}

// Spinner shows that a long command is still running, on a terminal only. It
// returns the function that stops it, which may be called more than once: a
// caller may stop it early, before it says something, and again on its way
// out.
func (self *UI) Spinner(label string) func() {
	if !self.tty {
		return func() {}
	}
	frames := []string{"⠋", "⠙", "⠹", "⠸", "⠼", "⠴", "⠦", "⠧", "⠇", "⠏"}
	done := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		// Only for commands that take a while: nothing for the first second.
		select {
		case <-done:
			return
		case <-time.After(time.Second):
		}
		start := time.Now()
		for i := 0; ; i++ {
			select {
			case <-done:
				_, _ = fmt.Fprint(self.out, "\r\033[K")
				return
			case <-time.After(100 * time.Millisecond):
				_, _ = lipgloss.Fprint(self.out, "\r"+Indent+self.dim.Render(fmt.Sprintf("%s %s (%ds)", frames[i%len(frames)], label, int(time.Since(start).Seconds()))))
			}
		}
	}()
	var once sync.Once
	return func() { once.Do(func() { close(done); wg.Wait() }) }
}

// wrap breaks s into lines of at most width runes, on spaces.
func wrap(s string, width int) []string {
	var lines []string
	for _, para := range strings.Split(s, "\n") {
		words := strings.Fields(para)
		if len(words) == 0 {
			lines = append(lines, "")
			continue
		}
		line := words[0]
		for _, w := range words[1:] {
			if len([]rune(line))+1+len([]rune(w)) > width {
				lines = append(lines, line)
				line = w
				continue
			}
			line += " " + w
		}
		lines = append(lines, line)
	}
	return lines
}

// Using shows the values a command runs with, once, under its header: what
// was given and what was assumed, so that a flag can change it. Each is a
// name and a value.
func (self *UI) Using(values [][2]string) {
	if self.fancy {
		width := 0
		for _, v := range values {
			width = max(width, ansi.StringWidth(v[0]))
		}
		for _, v := range values {
			self.println("  " + self.dim.Render(v[0]+strings.Repeat(" ", width-ansi.StringWidth(v[0]))) + "  " + v[1])
		}
		self.println("")
		return
	}
	// Lines break between values, never inside one.
	line := ""
	for _, p := range values {
		v := p[0] + " " + p[1]
		switch {
		case line == "":
			line = v
		case len([]rune(line))+3+len([]rune(v)) > 76:
			self.println("  " + self.dim.Render(line))
			line = v
		default:
			line += " · " + v
		}
	}
	if line != "" {
		self.println("  " + self.dim.Render(line))
	}
	self.println("")
}

// Bind makes the prompts give up, with ErrCancelled, when ctx is done: when
// the run is interrupted while a question waits for an answer.
func (self *UI) Bind(ctx context.Context) { self.ctx = ctx }

// Section is a heading outside the numbered steps, such as the one a run
// that does not finish shows over what it puts back.
func (self *UI) Section(label, title, why string) {
	self.println(self.warn.Render(label) + " " + self.title.Render(title))
	if why != "" {
		for _, line := range wrap(why, 72) {
			self.println(Indent + line)
		}
	}
}
