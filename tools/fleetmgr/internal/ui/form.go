package ui

import (
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

// The options screen: a command's inputs as a form, one row each, with the
// command they make at the bottom. The engine describes the form (Form); ui
// draws it and asks the engine to work out what depends on what.

// FieldKind is how a field is shown and changed.
type FieldKind int

const (
	TextField   FieldKind = iota // a line of text
	SwitchField                  // a checkbox
	RadioField                   // radio buttons: one of Options
	ChooseField                  // one of a list worked out when it opens, as the prompts offer it
	ManyField                    // values, one a line
)

// Field is one row of a command's options.
type Field struct {
	Name     string // the flag's name, without its dashes
	Flag     string // the flag as the guide shows it, such as "-H, --host"
	Prompt   string // what it is, as a question or a name
	Help     string // more about it
	Kind     FieldKind
	Options  []string // a radio field's values; "" is "not given"
	Other    string   // a chooser's last row, which takes a typed value instead
	Required bool     // an empty value will not do
	// Always puts the value in the command line even when it is the default:
	// a choice worth seeing each time, such as the configuration.
	Always  bool
	Section string // set on the first field of a part of its own
}

// FieldState is a field as the values given make it.
type FieldState struct {
	Hidden  bool   // it does not apply, given the other values
	Default string // its value when none is given
	Err     string // what is wrong with its value; empty when it will do
	Prompt  string // the prompt and the help, with the values they name filled in
	Help    string
}

// Form is a command's options, as the options screen shows them. Work and
// Choices may be slow, since they may run commands such as nix eval: the
// menu runs them in the background, never more than one at a time, and Work
// only after a value has changed, never as it is typed.
type Form interface {
	// Fields are the rows, in order.
	Fields() []Field
	// Start is the values given when the screen opens.
	Start() map[string]string
	// Work works out each field, in the order of Fields, from the values given.
	Work(given map[string]string) []FieldState
	// Check says, at once, whether a value will do for a field.
	Check(name, value string) error
	// Choices are what a chooser offers, worked out from the values given.
	Choices(name string, given map[string]string) ([]string, error)
	// Line is the command the answers make: the values that differ from their
	// defaults, and those of the fields that are Always.
	Line(answers map[string]string) string
	// Plan is what a run with the values given would do. It may be slow, like
	// Work.
	Plan(given map[string]string) Plan
}

// Plan is what a run would do, for the confirmation before it.
type Plan struct {
	Steps []string // the titles of the steps it will show, in order
	Asks  []string // the secrets it will ask for as it runs
	Note  string   // said under them, such as how the steps ask before they change anything
}

// formIDs tells forms apart, so that what is worked out for a form left
// behind does not land in another.
var formIDs int

// workedMsg brings what Work worked out for the values of generation gen.
type workedMsg struct {
	id, gen int
	state   []FieldState
}

// choicesMsg brings a chooser's choices.
type choicesMsg struct {
	id      int
	name    string
	options []string
	err     error
}

// planMsg brings a run's plan, for the confirmation.
type planMsg struct {
	id   int
	plan Plan
}

// formAction is what a key does beyond the form itself.
type formAction int

const (
	stay  formAction = iota
	leave            // back to the tree
	run              // on to the confirmation
)

type formModel struct {
	id     int
	node   *MenuNode
	form   Form
	fields []Field
	given  map[string]string // the values set on the screen, by name

	state     []FieldState // from the last Work; nil until the first comes
	gen       int          // the values' generation: each change adds one
	workedGen int          // the generation state is for
	working   bool         // a Work is running
	pending   bool         // the values changed while it ran

	cur int // the highlighted row: a field's index, or len(fields) for Run
	top int // the first line of the rows in view

	edit   *editor  // a field being typed in
	choose *chooser // a list open for a field
}

// editor is a field being typed in: one line, or one a value for a field of
// several.
type editor struct {
	field int
	lines [][]rune
	line  int // the line typed in
	pos   int // the cursor, in that line
}

func (e *editor) text() string {
	if len(e.lines) == 1 {
		return string(e.lines[0])
	}
	var parts []string
	for _, l := range e.lines {
		if len(l) > 0 {
			parts = append(parts, string(l))
		}
	}
	return strings.Join(parts, "\n")
}

// chooser is the list a chooser field opens.
type chooser struct {
	field   int
	loading bool
	options []string
	err     string
	other   string // the last row's label, which types a value instead; none when ""
	cursor  int
}

func (c *chooser) rows() int {
	if c.other != "" {
		return len(c.options) + 1
	}
	return len(c.options)
}

func newForm(node *MenuNode) *formModel {
	formIDs++
	f := &formModel{id: formIDs, node: node, form: node.Form, fields: node.Form.Fields(), given: map[string]string{}}
	maps.Copy(f.given, node.Form.Start())
	return f
}

// work has the values worked out in the background, or again once the run
// under way ends.
func (f *formModel) work() tea.Cmd {
	if f.working {
		f.pending = true
		return nil
	}
	f.working, f.pending = true, false
	id, gen, given, form := f.id, f.gen, maps.Clone(f.given), f.form
	return func() tea.Msg { return workedMsg{id: id, gen: gen, state: form.Work(given)} }
}

// changed is a value set: the rest is worked out again.
func (f *formModel) changed() tea.Cmd {
	f.gen++
	return f.work()
}

func (f *formModel) worked(msg workedMsg) tea.Cmd {
	f.working = false
	f.state, f.workedGen = msg.state, msg.gen
	if f.pending || msg.gen != f.gen {
		return f.work()
	}
	return nil
}

// current says whether what is shown was worked out from the values as they
// are.
func (f *formModel) current() bool { return f.state != nil && !f.working && f.workedGen == f.gen }

func (f *formModel) st(i int) FieldState {
	if i < len(f.state) {
		return f.state[i]
	}
	return FieldState{}
}

// rows are the fields that apply, then Run.
func (f *formModel) rows() []int {
	var out []int
	for i := range f.fields {
		if !f.st(i).Hidden {
			out = append(out, i)
		}
	}
	return append(out, len(f.fields))
}

func (f *formModel) runRow() bool { return f.cur == len(f.fields) }

func (f *formModel) given1(i int) (string, bool) {
	v, ok := f.given[f.fields[i].Name]
	return v, ok
}

// value is a field's value: the one given, else its default.
func (f *formModel) value(i int) string {
	if v, ok := f.given1(i); ok {
		return v
	}
	return f.st(i).Default
}

// isDefault says whether a field shows its default.
func (f *formModel) isDefault(i int) bool {
	v, ok := f.given1(i)
	return !ok || v == f.st(i).Default
}

// errOf is what is wrong with a field's value, if anything: as it is typed,
// then as Work found it; nothing before Work has said what the defaults are.
func (f *formModel) errOf(i int) string {
	name := f.fields[i].Name
	switch {
	case f.edit != nil && f.edit.field == i:
		if err := f.form.Check(name, f.edit.text()); err != nil {
			return err.Error()
		}
		return ""
	case f.state == nil:
		return ""
	case f.current():
		return f.st(i).Err
	}
	if err := f.form.Check(name, f.value(i)); err != nil {
		return err.Error()
	}
	return ""
}

// answers are the values the command line takes: those given that differ
// from their defaults, and those that always go in. A value being typed
// counts as given, so that the line follows the typing.
func (f *formModel) answers() map[string]string {
	out := map[string]string{}
	for _, i := range f.rows() {
		if i == len(f.fields) {
			continue
		}
		v := f.value(i)
		_, given := f.given1(i)
		if f.edit != nil && f.edit.field == i {
			v, given = f.edit.text(), true
		}
		switch {
		case f.fields[i].Always && v != "":
			out[f.fields[i].Name] = v
		case given && v != f.st(i).Default:
			out[f.fields[i].Name] = v
		}
	}
	return out
}

// problems counts the fields that apply whose value will not do.
func (f *formModel) problems() int {
	n := 0
	for _, i := range f.rows() {
		if i < len(f.fields) && f.errOf(i) != "" {
			n++
		}
	}
	return n
}

func (f *formModel) ready() bool {
	return f.current() && f.edit == nil && f.choose == nil && f.problems() == 0
}

func (f *formModel) move(d int) {
	rows := f.rows()
	at := slices.Index(rows, f.cur)
	if at < 0 {
		at = 0
	}
	f.cur = rows[min(max(at+d, 0), len(rows)-1)]
}

// settle keeps the highlight on a row that applies: the next one when its
// field stops applying.
func (f *formModel) settle() {
	rows := f.rows()
	if slices.Contains(rows, f.cur) {
		return
	}
	for _, r := range rows {
		if r > f.cur {
			f.cur = r
			return
		}
	}
	f.cur = rows[len(rows)-1]
}

func (f *formModel) startEdit(i int) {
	e := &editor{field: i}
	v := f.value(i)
	if f.fields[i].Kind == ManyField {
		for _, l := range strings.Split(v, "\n") {
			if l != "" {
				e.lines = append(e.lines, []rune(l))
			}
		}
		// A new line to type the next value in.
		e.lines = append(e.lines, nil)
	} else {
		e.lines = [][]rune{[]rune(v)}
	}
	e.line = len(e.lines) - 1
	e.pos = len(e.lines[e.line])
	f.edit = e
}

func (f *formModel) commit() tea.Cmd {
	e := f.edit
	f.edit = nil
	return f.set(e.field, e.text())
}

// set gives a field a value; nothing changes when it has it already.
func (f *formModel) set(i int, v string) tea.Cmd {
	if old, ok := f.given1(i); ok && old == v || !ok && v == f.st(i).Default && f.state != nil {
		return nil
	}
	f.given[f.fields[i].Name] = v
	return f.changed()
}

// reset puts a field back to its default.
func (f *formModel) reset(i int) tea.Cmd {
	if _, ok := f.given1(i); !ok {
		return nil
	}
	delete(f.given, f.fields[i].Name)
	return f.changed()
}

func (f *formModel) toggle(i int) tea.Cmd {
	return f.set(i, strconv.FormatBool(f.value(i) != "true"))
}

// radio moves a radio field's choice by d, around the ends when wrap.
func (f *formModel) radio(i, d int, wrap bool) tea.Cmd {
	opts := f.fields[i].Options
	if len(opts) == 0 {
		return nil
	}
	at := slices.Index(opts, f.value(i))
	switch n := at + d; {
	case at < 0:
		at = 0
	case wrap:
		at = (n + len(opts)) % len(opts)
	default:
		at = min(max(n, 0), len(opts)-1)
	}
	return f.set(i, opts[at])
}

func (f *formModel) openChooser(i int) tea.Cmd {
	f.choose = &chooser{field: i, loading: true, other: f.fields[i].Other}
	id, name, given, form := f.id, f.fields[i].Name, maps.Clone(f.given), f.form
	return func() tea.Msg {
		options, err := form.Choices(name, given)
		return choicesMsg{id: id, name: name, options: options, err: err}
	}
}

func (f *formModel) chosen(msg choicesMsg) {
	c := f.choose
	if c == nil || f.fields[c.field].Name != msg.name {
		return
	}
	c.loading, c.options = false, msg.options
	if msg.err != nil {
		c.err = msg.err.Error()
	}
	if c.other == "" && (c.err != "" || len(c.options) == 0) {
		c.other = "Type a value"
	}
	if at := slices.Index(c.options, f.value(c.field)); at >= 0 {
		c.cursor = at
	}
}

// key handles a key on the options screen, but for those the whole menu
// has (Tab, the docs, ? and q), which come here only while a field is typed
// in or a list is open.
func (f *formModel) key(msg tea.KeyPressMsg) (tea.Cmd, formAction) {
	k := msg.String()
	switch {
	case f.edit != nil:
		return f.editKey(msg), stay
	case f.choose != nil:
		return f.chooseKey(k), stay
	}
	i := f.cur
	field := Field{}
	if !f.runRow() {
		field = f.fields[i]
	}
	switch k {
	case "esc":
		return nil, leave
	case "up", "k", "shift+tab":
		f.move(-1)
	case "down", "j":
		f.move(1)
	case "home":
		f.cur = f.rows()[0]
	case "end":
		f.cur = len(f.fields)
	case "r":
		if f.ready() {
			return nil, run
		}
	case "x", "delete":
		if !f.runRow() {
			return f.reset(i), stay
		}
	case "enter", " ", "space", "left", "right", "h", "l":
		if f.runRow() {
			if (k == "enter" || k == " " || k == "space") && f.ready() {
				return nil, run
			}
			return nil, stay
		}
		switch field.Kind {
		case SwitchField:
			if k == "enter" || k == " " || k == "space" {
				return f.toggle(i), stay
			}
		case RadioField:
			switch k {
			case "left", "h":
				return f.radio(i, -1, false), stay
			case "right", "l":
				return f.radio(i, 1, false), stay
			default:
				return f.radio(i, 1, true), stay
			}
		case ChooseField:
			if k == "enter" {
				return f.openChooser(i), stay
			}
		default:
			if k == "enter" {
				f.startEdit(i)
			}
		}
	}
	return nil, stay
}

func (f *formModel) editKey(msg tea.KeyPressMsg) tea.Cmd {
	e := f.edit
	many := f.fields[e.field].Kind == ManyField
	line := e.lines[e.line]
	switch msg.String() {
	case "esc":
		f.edit = nil
	case "tab":
		return f.commit()
	case "enter":
		if !many || len(line) == 0 {
			return f.commit()
		}
		// Another value, on a new line after this one.
		e.lines = slices.Insert(e.lines, e.line+1, []rune(nil))
		e.line, e.pos = e.line+1, 0
	case "up", "down":
		d := 1
		if msg.String() == "up" {
			d = -1
		}
		if !many {
			cmd := f.commit()
			f.move(d)
			return cmd
		}
		e.line = min(max(e.line+d, 0), len(e.lines)-1)
		e.pos = min(e.pos, len(e.lines[e.line]))
	case "left":
		e.pos = max(e.pos-1, 0)
	case "right":
		e.pos = min(e.pos+1, len(line))
	case "home", "ctrl+a":
		e.pos = 0
	case "end", "ctrl+e":
		e.pos = len(line)
	case "backspace":
		switch {
		case e.pos > 0:
			e.lines[e.line] = slices.Delete(line, e.pos-1, e.pos)
			e.pos--
		case e.line > 0:
			// Join it to the line before.
			prev := e.lines[e.line-1]
			e.pos = len(prev)
			e.lines[e.line-1] = append(prev, line...)
			e.lines = slices.Delete(e.lines, e.line, e.line+1)
			e.line--
		}
	case "delete":
		if e.pos < len(line) {
			e.lines[e.line] = slices.Delete(line, e.pos, e.pos+1)
		}
	case "ctrl+u":
		e.lines[e.line], e.pos = nil, 0
	default:
		if t := msg.Key().Text; t != "" && msg.Key().Mod&^tea.ModShift == 0 {
			f.insert(t)
		}
	}
	return nil
}

// insert types text at the cursor; a field of several values takes each line
// of it as a value.
func (f *formModel) insert(text string) {
	e := f.edit
	many := f.fields[e.field].Kind == ManyField
	for n, part := range strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n") {
		if n > 0 {
			if !many {
				break
			}
			rest := slices.Clone(e.lines[e.line][e.pos:])
			e.lines[e.line] = e.lines[e.line][:e.pos]
			e.lines = slices.Insert(e.lines, e.line+1, rest)
			e.line, e.pos = e.line+1, 0
		}
		r := []rune(part)
		e.lines[e.line] = slices.Insert(e.lines[e.line], e.pos, r...)
		e.pos += len(r)
	}
}

func (f *formModel) chooseKey(k string) tea.Cmd {
	c := f.choose
	switch k {
	case "esc":
		f.choose = nil
	case "up", "k":
		c.cursor = max(c.cursor-1, 0)
	case "down", "j":
		c.cursor = min(c.cursor+1, max(c.rows()-1, 0))
	case "home":
		c.cursor = 0
	case "end":
		c.cursor = max(c.rows()-1, 0)
	case "enter":
		if c.loading || c.rows() == 0 {
			return nil
		}
		f.choose = nil
		if c.cursor >= len(c.options) {
			f.startEdit(c.field)
			return nil
		}
		return f.set(c.field, c.options[c.cursor])
	}
	return nil
}

// ---- drawing ----

// formCrumbs is the command the screen is for: fleetmgr › host › check.
func (m *menuModel) formCrumbs() string { return m.path(strings.Fields(m.form.node.Path)) }

// commandLines is the command the values make, wrapped to the width, at most
// three lines.
func (m *menuModel) commandLines() []string {
	line := m.form.form.Line(m.form.answers())
	w := max(m.width-4, 8)
	parts := wrap(line, w)
	if len(parts) > 3 {
		parts = parts[:3]
		parts[2] = m.cut(parts[2]+" "+m.look.Glyphs().Ellipsis, w)
	}
	accent := lipgloss.NewStyle().Foreground(m.look.Accent()).Bold(true)
	out := make([]string, len(parts))
	for i, p := range parts {
		lead := "   "
		if i == 0 {
			lead = " " + accent.Render("$") + " "
		}
		out[i] = lead + p
	}
	return out
}

func (m *menuModel) formGeometry() geometry {
	g := geometry{height: max(m.height-2-len(m.commandLines()), 3)}
	g.wide = m.width >= 72 && g.height >= 12 && !m.prefs.DocsHidden
	if !g.wide {
		g.left, g.right = m.width, m.width
		return g
	}
	g.left = min(max(m.width*55/100, minListWidth), m.width-minDocsWidth)
	g.right = m.width - g.left
	return g
}

func (m *menuModel) renderForm() string {
	f := m.form
	bold := lipgloss.NewStyle().Bold(true)
	dim := lipgloss.NewStyle().Foreground(Dim)
	g := m.geometry()

	lines := []string{bold.Render(padRight(ansi.Truncate(m.formCrumbs(), m.width, ""), m.width))}
	showList := g.wide || !m.guideFocus
	showGuide := g.wide || m.guideFocus
	var list, guide []string
	if showList {
		title, body := f.node.Label, []string(nil)
		if f.choose != nil {
			title = f.st(f.choose.field).Prompt
			if title == "" {
				title = f.fields[f.choose.field].Prompt
			}
			body = m.chooserBody(g)
		} else {
			all, spans := m.formBody(max(g.left-2, 1))
			body = window(all, spans, f, g.inner())
		}
		list = m.panel(title, body, g.left, g.height, !m.guideFocus)
	}
	if showGuide {
		title, all := m.formGuide(m.guideWidth())
		guide = m.panel(title, m.guideBody(all, g.inner()), g.right, g.height, m.guideFocus)
	}
	switch {
	case m.showKeys:
		lines = append(lines, m.panel("Keys", m.formKeysBody(), m.width, g.height, true)...)
	case g.wide:
		for i := range list {
			lines = append(lines, list[i]+guide[i])
		}
	case m.guideFocus:
		lines = append(lines, guide...)
	default:
		lines = append(lines, list...)
	}
	lines = append(lines, m.commandLines()...)
	lines = append(lines, dim.Render(padRight(m.formKeyLine(), m.width)))
	return m.finish(lines)
}

// window is the part of the form's lines in view, scrolled so that the
// highlighted row shows whole when it can.
func window(lines []string, spans map[int][2]int, f *formModel, ih int) []string {
	if s, ok := spans[f.cur]; ok {
		if s[0] < f.top {
			f.top = s[0]
		}
		if s[1] > f.top+ih {
			f.top = min(s[1]-ih, s[0])
		}
	}
	f.top = min(max(f.top, 0), max(len(lines)-ih, 0))
	return lines[f.top:min(f.top+ih, len(lines))]
}

// formBody lays out the rows: each field's name, a mark when its value will
// not do, and its value; then Run. spans says which lines each row takes.
func (m *menuModel) formBody(iw int) ([]string, map[int][2]int) {
	f := m.form
	bad := lipgloss.NewStyle().Foreground(Bad)
	section := m.look.Section(m.dark())
	nameW := 0
	for _, i := range f.rows() {
		if i < len(f.fields) {
			nameW = max(nameW, ansi.StringWidth(fieldName(f.fields[i])))
		}
	}
	nameW = min(nameW, max(iw/3, 6))
	valueW := max(iw-2-nameW-2, 4)
	var lines []string
	spans := map[int][2]int{}
	for _, i := range f.rows() {
		start := len(lines)
		if i == len(f.fields) {
			lines = append(lines, "", m.runLine(iw))
			spans[i] = [2]int{start, len(lines)}
			continue
		}
		fd := f.fields[i]
		if fd.Section != "" {
			if len(lines) > 0 {
				lines = append(lines, "")
			}
			lines = append(lines, section.Render(" "+fd.Section))
		}
		plainName := padRight(m.cut(fieldName(fd), nameW), nameW)
		name := plainName
		if fd.Required && f.state != nil && f.value(i) == "" {
			// Still needed.
			name = lipgloss.NewStyle().Foreground(Warn).Render(plainName)
		}
		mark, plainMark := "  ", "  "
		if e := f.errOf(i); e != "" && (f.value(i) != "" || f.edit != nil && f.edit.field == i) {
			mark, plainMark = bad.Render(m.look.Glyphs().Fail)+" ", m.look.Glyphs().Fail+" "
		}
		var plain, styled []string
		if f.edit != nil && f.edit.field == i {
			plain = m.editLines(valueW)
			styled = plain
		} else {
			plain, styled = m.fieldValue(i, valueW)
		}
		pad := strings.Repeat(" ", 2+nameW+2)
		for n := range plain {
			switch {
			case i == f.cur && f.edit == nil && !m.guideFocus:
				lead := pad
				if n == 0 {
					lead = m.look.Selector() + plainName + plainMark
				}
				lines = append(lines, m.look.Highlight(m.dark()).Render(padRight(lead+plain[n], iw)))
			case n == 0:
				sel := "  "
				if i == f.cur {
					sel = m.look.Selector()
				}
				lines = append(lines, sel+name+mark+styled[n])
			default:
				lines = append(lines, pad+styled[n])
			}
		}
		spans[i] = [2]int{start, len(lines)}
	}
	return lines, spans
}

// fieldName is a field's name in its row, with * when it needs a value.
func fieldName(fd Field) string {
	if fd.Required {
		return fd.Name + "*"
	}
	return fd.Name
}

// fieldValue is a field's value as its row shows it, plain and styled, a
// line each.
func (m *menuModel) fieldValue(i, w int) (plain, styled []string) {
	f := m.form
	fd := f.fields[i]
	dim := lipgloss.NewStyle().Foreground(Dim)
	warn := lipgloss.NewStyle().Foreground(Warn)
	v := f.value(i)
	one := func(p string, s lipgloss.Style) ([]string, []string) {
		p = m.cut(p, w)
		return []string{p}, []string{s.Render(p)}
	}
	if _, ok := f.given1(i); !ok && f.state == nil {
		return one(m.look.Glyphs().Ellipsis, dim)
	}
	shownDefault := f.isDefault(i) && v != ""
	switch fd.Kind {
	case SwitchField:
		box := "[ ]"
		if v == "true" {
			box = "[x]"
		}
		return []string{box}, []string{box}
	case RadioField:
		dot, none := m.ascii("(•)", "(*)"), "( )"
		var items []string
		for _, o := range fd.Options {
			label := o
			if o == "" {
				label = "not given"
			}
			mark := none
			if o == v {
				mark = dot
			}
			items = append(items, mark+" "+label)
		}
		if row := strings.Join(items, "  "); ansi.StringWidth(row) <= w {
			return []string{row}, []string{row}
		}
		for _, it := range items {
			it = m.cut(it, w)
			plain, styled = append(plain, it), append(styled, it)
		}
		return plain, styled
	case ManyField:
		if v == "" {
			if fd.Required {
				return one("needed", warn)
			}
			return one(m.ascii("–", "-"), dim)
		}
		style := lipgloss.NewStyle()
		if shownDefault {
			style = dim
		}
		for n, l := range strings.Split(v, "\n") {
			if n == 0 && shownDefault {
				l += " (default)"
			}
			l = m.cut(l, w)
			plain, styled = append(plain, l), append(styled, style.Render(l))
		}
		return plain, styled
	}
	if v == "" {
		switch {
		case fd.Required:
			return one("needed", warn)
		case fd.Kind == ChooseField:
			return one(m.ascii("– ▾", "- v"), dim)
		}
		return one(m.ascii("–", "-"), dim)
	}
	text, style := v, lipgloss.NewStyle()
	if shownDefault {
		text, style = v+" (default)", dim
	}
	if fd.Kind == ChooseField {
		text = m.cut(text, max(w-2, 1)) + " " + m.ascii("▾", "v")
	}
	return one(text, style)
}

// editLines are the lines of the field being typed in, the cursor shown as a
// block, each scrolled so that the cursor stays in view.
func (m *menuModel) editLines(w int) []string {
	e := m.form.edit
	block := lipgloss.NewStyle().Reverse(true)
	var out []string
	for n, l := range e.lines {
		if n != e.line {
			out = append(out, m.cut(string(l), w))
			continue
		}
		start := max(e.pos-(w-1), 0)
		before := string(l[start:e.pos])
		at, after := " ", ""
		if e.pos < len(l) {
			at, after = string(l[e.pos]), string(l[e.pos+1:])
		}
		out = append(out, ansi.Truncate(before+block.Render(at)+after, w, ""))
	}
	return out
}

// runLine is the last row: Run, or why it cannot yet.
func (m *menuModel) runLine(iw int) string {
	f := m.form
	text := "Run"
	switch n := f.problems(); {
	case f.state == nil || !f.current():
		text += " " + m.ascii("·", "-") + " working out the defaults" + m.look.Glyphs().Ellipsis
	case n == 1:
		text += " " + m.ascii("·", "-") + " 1 value to fix first"
	case n > 1:
		text += fmt.Sprintf(" %s %d values to fix first", m.ascii("·", "-"), n)
	}
	if f.runRow() && f.edit == nil && !m.guideFocus {
		return m.look.Highlight(m.dark()).Render(padRight(m.look.Selector()+text, iw))
	}
	if !f.ready() {
		return "  " + lipgloss.NewStyle().Foreground(Dim).Render(text)
	}
	return "  " + lipgloss.NewStyle().Bold(true).Render(text)
}

// chooserBody is a chooser's list, in place of the rows while it is open.
func (m *menuModel) chooserBody(g geometry) []string {
	c := m.form.choose
	iw := max(g.left-2, 1)
	dim := lipgloss.NewStyle().Foreground(Dim)
	bad := lipgloss.NewStyle().Foreground(Bad)
	if c.loading {
		return []string{dim.Render("  working out the choices" + m.look.Glyphs().Ellipsis)}
	}
	var head []string
	if c.err != "" {
		for _, l := range wrap(c.err, max(iw-2, 1)) {
			head = append(head, "  "+bad.Render(l))
		}
		head = append(head, "")
	} else if len(c.options) == 0 {
		head = append(head, dim.Render("  nothing to choose from"), "")
	}
	labels := append(slices.Clone(c.options), c.other)[:c.rows()]
	ih := max(g.inner()-len(head), 1)
	top := min(max(c.cursor-ih+1, 0), max(len(labels)-ih, 0))
	out := head
	for n := top; n < len(labels) && n < top+ih; n++ {
		label := m.cut(labels[n], max(iw-2, 1))
		if n == c.cursor {
			out = append(out, m.look.Highlight(m.dark()).Render(padRight(m.look.Selector()+label, iw)))
		} else {
			out = append(out, "  "+label)
		}
	}
	return out
}

// formGuide is the guide to the highlighted row: what the field is, its flag,
// how to change it, its default and what is wrong with it; on Run, the
// command's own guide.
func (m *menuModel) formGuide(w int) (string, []string) {
	f := m.form
	if f.runRow() {
		return f.node.Label, m.guideLines(f.node.Guide, w)
	}
	i := f.cur
	fd, st := f.fields[i], f.st(i)
	bold := lipgloss.NewStyle().Bold(true)
	dim := lipgloss.NewStyle().Foreground(Dim)
	bad := lipgloss.NewStyle().Foreground(Bad)
	prompt, help := st.Prompt, st.Help
	if prompt == "" {
		prompt, help = fd.Prompt, fd.Help
	}
	var lines []string
	if help != "" && help != prompt {
		lines = append(lines, wrap(help, w)...)
		lines = append(lines, "")
	}
	lines = append(lines, bold.Render(fd.Flag))
	how := map[FieldKind]string{
		TextField:   "Enter types it; x puts back the default.",
		SwitchField: "A switch: space or enter ticks it.",
		RadioField:  "One of these: " + m.ascii("← →", "left and right") + " or space choose.",
		ChooseField: "Enter opens the list to choose from.",
		ManyField:   "One value a line. Enter types them; enter on an empty line ends.",
	}[fd.Kind]
	for _, l := range wrap(how, w) {
		lines = append(lines, dim.Render(l))
	}
	empty := f.value(i) == "" && (f.edit == nil || f.edit.field != i || f.edit.text() == "")
	switch {
	case st.Default != "" && fd.Kind != SwitchField:
		for _, l := range wrap("Default: "+strings.ReplaceAll(st.Default, "\n", ", "), w) {
			lines = append(lines, dim.Render(l))
		}
	case fd.Required && empty:
		lines = append(lines, dim.Render("It needs a value."))
	}
	if e := f.errOf(i); e != "" && !(fd.Required && empty) {
		lines = append(lines, "")
		for _, l := range wrap(m.look.Glyphs().Fail+" "+e, w) {
			lines = append(lines, bad.Render(l))
		}
	}
	return prompt, lines
}

func (m *menuModel) formKeyLine() string {
	f := m.form
	sep := " " + m.ascii("·", "|") + " "
	switch {
	case m.showKeys:
		return " any key: back"
	case f.edit != nil && f.fields[f.edit.field].Kind == ManyField:
		return " enter next line" + sep + "enter on an empty line: done" + sep + "esc undo"
	case f.edit != nil:
		return " enter done" + sep + "esc undo" + sep + m.ascii("← →", "left/right") + " move"
	case f.choose != nil:
		return " " + m.ascii("↑↓", "up/down") + " move" + sep + "enter choose" + sep + "esc back"
	}
	act := ""
	if f.runRow() {
		act = "enter run"
	} else {
		act = map[FieldKind]string{
			TextField:   "enter edit",
			SwitchField: "space tick",
			RadioField:  m.ascii("← →", "left/right") + " choose",
			ChooseField: "enter choose",
			ManyField:   "enter edit",
		}[f.fields[f.cur].Kind]
	}
	hints := []hint{{m.ascii("↑↓", "up/down") + " move", 0}, {act, 0}}
	if !f.runRow() {
		hints = append(hints, hint{"x default", 3})
	}
	hints = append(hints, hint{"r run", 2}, hint{"esc back", 0})
	if !m.prefs.DocsHidden {
		hints = append(hints, hint{"tab docs", 5})
	}
	hints = append(hints, hint{"? keys", 1}, hint{"q quit", 0})
	return m.fitHints(hints)
}

// formKeysBody is every key of the options screen, for ?.
func (m *menuModel) formKeysBody() []string {
	keys := [][2]string{
		{m.ascii("↑ ↓", "up down") + "  j k", "move through the options"},
		{"enter", "type a value, open a list, tick a switch, or run"},
		{"space", "tick a switch, or choose the next radio button"},
		{m.ascii("← →", "left right") + "  h l", "choose among radio buttons"},
		{"x delete", "put the value back to its default"},
		{"r", "run, once every value will do"},
		{"esc", "back to the commands; while typing, undo"},
		{"tab", "move into the docs to scroll them, and back"},
		{"pgup pgdn", "scroll the docs (ctrl+u ctrl+d too)"},
		{"d", "hide or show the docs"},
		{"?", "this list"},
		{"q", "quit"},
	}
	return append(keyRows(keys), "",
		"  The command at the bottom is what runs: its arguments, then each flag",
		"  whose value differs from its default. Secrets are asked as it runs.")
}
