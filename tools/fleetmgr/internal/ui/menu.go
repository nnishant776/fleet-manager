package ui

import (
	"errors"
	"fmt"
	"image/color"
	"slices"
	"strconv"
	"strings"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

// MenuNode is one row of the menu's command tree: a group, whose rows are a
// level below it, or a command.
type MenuNode struct {
	Section  string      // set on the first row of a section
	Name     string      // its word on the command line, such as "check"
	Label    string      // what it is: a command's title, a group's description
	Path     string      // the whole command, such as "host check"; the filter matches it
	Guide    Guide       // shown beside the list while the row is highlighted
	Children []*MenuNode // a group's rows, the group's own command first when it is one too
	// Shortcut marks a second way to a command found elsewhere in the tree,
	// such as an unfinished run of it: the filter leaves it out.
	Shortcut bool
	// Form is a command's options, which open when it is chosen; without
	// one, choosing it is running it.
	Form Form
	// Forget, when set, lets x take the row out of the menu once the person
	// says yes: an unfinished run's row, whose kept answers it drops.
	Forget *Forget
}

// Forget is what x does on a row that has one: Ask is the question, and Do
// does it and says what it did.
type Forget struct {
	Ask string
	Do  func() (string, error)
}

// group says whether the node has rows below it.
func (n *MenuNode) group() bool { return len(n.Children) > 0 }

// MenuChoice is what the menu returns: the command chosen, and the values
// its options were given that the command line takes (see Form.Line).
type MenuChoice struct {
	Node    *MenuNode
	Answers map[string]string
}

// Menu is a full-screen walk down the command tree: the rows of one level on
// the left, the highlighted row's guide on the right, and a breadcrumb at the
// top. A command with options opens them, as a form, with the command they
// make at the bottom. It returns the command chosen and its answers, or
// ErrCancelled. start is the path of the command to highlight first, such as
// "host check". The screen is restored when it returns, so the command then
// runs in the normal scrollback.
func (u *UI) Menu(title string, tree []*MenuNode, start string) (MenuChoice, error) {
	if !u.tty || u.in == nil {
		return MenuChoice{}, ErrNoTerminal
	}
	if u.menuPrefs == nil {
		p := LoadMenuPrefs(u.app.StateDir)
		u.menuPrefs = &p
	}
	m := newMenu(title, tree, start, u.look)
	m.name = u.app.Name
	m.prefs = *u.menuPrefs
	p := tea.NewProgram(m, tea.WithContext(u.ctx), tea.WithInput(u.in), tea.WithOutput(u.out))
	_, err := p.Run()
	if m.prefs != *u.menuPrefs {
		*u.menuPrefs = m.prefs
		m.prefs.Save(u.app.StateDir)
	}
	if err != nil {
		if u.ctx.Err() != nil || errors.Is(err, tea.ErrInterrupted) || errors.Is(err, tea.ErrProgramKilled) {
			return MenuChoice{}, ErrCancelled
		}
		return MenuChoice{}, err
	}
	return m.result()
}

// The model of the menu (a bubbletea model). Everything it draws is a pure
// function of its state and the terminal's size, so tests drive it with
// messages and read View.
type menuModel struct {
	name  string // the program's, first on the path (App.Name)
	title string
	tree  []*MenuNode
	look  Look

	answeredDark bool // what the terminal said its background is; dark until it does
	width        int
	height       int

	stack      []*MenuNode // the groups walked down into, from the root
	sel        *MenuNode   // the highlighted row; nil when there is none
	listTop    int         // first entry shown in the list
	scroll     int         // first line shown of the guide
	guideFocus bool
	filtering  bool
	filter     string
	prefs      MenuPrefs // the commands panel's width, and the docs hidden or not
	showKeys   bool      // the list of keys (?) covers the screen
	asking     *MenuNode // the row x asks about, until the next key
	note       string    // what the last x did, until the next key

	form    *formModel               // the options of the command opened, if one is
	forms   map[*MenuNode]*formModel // each command's options as they were left
	confirm *confirmModel            // the confirmation before the command runs
	choice  *MenuChoice

	done      bool
	cancelled bool
}

func newMenu(title string, tree []*MenuNode, start string, look Look) *menuModel {
	m := &menuModel{title: title, tree: tree, look: look, answeredDark: true, forms: map[*MenuNode]*formModel{}}
	m.goTo(start)
	return m
}

// goTo highlights the node whose path is path, a level down in its groups:
// the command rather than a group of the same name, and never a shortcut. The
// root's first row when there is none.
func (m *menuModel) goTo(path string) {
	m.stack, m.sel = nil, nil
	trail := find(m.tree, path, true)
	if trail == nil {
		trail = find(m.tree, path, false)
	}
	if len(trail) > 0 {
		m.stack, m.sel = trail[:len(trail)-1], trail[len(trail)-1]
	}
	if rows := m.rows(); m.sel == nil && len(rows) > 0 {
		m.sel = rows[0]
	}
}

// find is the way from the root to the node whose path is path: its groups,
// then the node; with leaf, only a command will do.
func find(nodes []*MenuNode, path string, leaf bool) []*MenuNode {
	if path == "" {
		return nil
	}
	for _, n := range nodes {
		if n.Shortcut {
			continue
		}
		if n.Path == path && (!leaf || !n.group()) {
			return []*MenuNode{n}
		}
		if t := find(n.Children, path, leaf); t != nil {
			return append([]*MenuNode{n}, t...)
		}
	}
	return nil
}

func (m *menuModel) result() (MenuChoice, error) {
	switch {
	case !m.done || m.cancelled:
	case m.choice != nil:
		return *m.choice, nil
	case m.sel != nil && !m.sel.group() && m.sel.Form == nil:
		return MenuChoice{Node: m.sel}, nil
	}
	return MenuChoice{}, ErrCancelled
}

// Init asks the terminal for its background colour.
func (m *menuModel) Init() tea.Cmd { return tea.RequestBackgroundColor }

func (m *menuModel) dark() bool { return m.look.Dark(m.answeredDark) }

// level is the rows of the group walked into, or the root's.
func (m *menuModel) level() []*MenuNode {
	if len(m.stack) == 0 {
		return m.tree
	}
	return m.stack[len(m.stack)-1].Children
}

// rows are the rows the list shows: the level's, or, while there is a
// filter, every command of the tree that matches it.
func (m *menuModel) rows() []*MenuNode {
	if m.filter == "" {
		return m.level()
	}
	f := strings.ToLower(m.filter)
	var out []*MenuNode
	var walk func([]*MenuNode)
	walk = func(nodes []*MenuNode) {
		for _, n := range nodes {
			switch {
			case n.Shortcut:
			case n.group():
				walk(n.Children)
			case strings.Contains(strings.ToLower(n.Path), f) || strings.Contains(strings.ToLower(n.Label), f):
				out = append(out, n)
			}
		}
	}
	walk(m.tree)
	return out
}

// entry is one line of the list: a section's name, or a row.
type entry struct {
	section string
	node    *MenuNode
}

// entries is the list as shown: the rows, each section's name before its
// first one. The filter's matches come from all over the tree, so they have
// no sections.
func (m *menuModel) entries() []entry {
	var out []entry
	for _, n := range m.rows() {
		if n.Section != "" && m.filter == "" {
			out = append(out, entry{section: n.Section})
		}
		out = append(out, entry{node: n})
	}
	return out
}

type geometry struct {
	wide   bool
	left   int // outer widths of the panels
	right  int
	height int // outer height of a panel
}

// The narrowest the two panels get side by side.
const (
	minListWidth = 24
	minDocsWidth = 32
)

func (m *menuModel) geometry() geometry {
	if m.form != nil {
		return m.formGeometry()
	}
	g := geometry{wide: m.width >= 72 && m.height >= 16 && !m.prefs.DocsHidden, height: max(m.height-2, 3)}
	if !g.wide {
		g.left, g.right = m.width, m.width
		return g
	}
	g.left = m.prefs.ListWidth
	if g.left == 0 {
		g.left = min(max(m.fitWidth(), 28), 52, m.width*45/100)
	}
	g.left = min(max(g.left, minListWidth), m.width-minDocsWidth)
	g.right = m.width - g.left
	return g
}

// fitWidth is the commands panel's width that shows every row of every level
// whole.
func (m *menuModel) fitWidth() int {
	longest := 0
	var walk func([]*MenuNode)
	walk = func(nodes []*MenuNode) {
		for _, n := range nodes {
			longest = max(longest, lipgloss.Width(rowText(n))+lipgloss.Width(m.more(n)))
			walk(n.Children)
		}
	}
	walk(m.tree)
	return longest + 4
}

// resize sets the commands panel's width, within what leaves room for the
// docs.
func (m *menuModel) resize(w int) {
	if m.width > 0 {
		w = min(max(w, minListWidth), m.width-minDocsWidth)
	}
	m.prefs.ListWidth = max(w, minListWidth)
}

func (g geometry) inner() int { return max(g.height-2, 1) }

// guideWidth is the width the guide is wrapped to.
func (m *menuModel) guideWidth() int {
	g := m.geometry()
	if g.wide {
		return max(g.right-2, 1)
	}
	return max(m.width-2, 1)
}

func (m *menuModel) setSel(n *MenuNode) {
	if n != m.sel {
		m.scroll = 0
	}
	m.sel = n
}

// index is where n is among the rows, or -1.
func index(rows []*MenuNode, n *MenuNode) int {
	for i, r := range rows {
		if r == n {
			return i
		}
	}
	return -1
}

func (m *menuModel) move(delta int) {
	rows := m.rows()
	if len(rows) == 0 {
		return
	}
	i := index(rows, m.sel)
	if i < 0 {
		m.setSel(rows[0])
		return
	}
	m.setSel(rows[min(max(i+delta, 0), len(rows)-1)])
}

// open goes down into the highlighted group, or opens the highlighted
// command's options, as they were left if they were opened before; a command
// without options is chosen at once.
func (m *menuModel) open() tea.Cmd {
	switch {
	case m.sel == nil:
		return nil
	case m.sel.group():
		m.stack = append(m.stack, m.sel)
		m.filtering, m.filter = false, ""
		m.setSel(m.sel.Children[0])
		m.listTop = 0
		return nil
	case m.sel.Form != nil:
		m.scroll, m.guideFocus = 0, false
		if f := m.forms[m.sel]; f != nil {
			m.form = f
			return nil
		}
		m.form = newForm(m.sel)
		m.forms[m.sel] = m.form
		return m.form.work()
	}
	m.done = true
	return tea.Quit
}

// formByID is the form a result is for, open or left.
func (m *menuModel) formByID(id int) *formModel {
	for _, f := range m.forms {
		if f.id == id {
			return f
		}
	}
	return nil
}

// up goes back to the group above, with the one it leaves highlighted.
func (m *menuModel) up() {
	if len(m.stack) == 0 {
		return
	}
	g := m.stack[len(m.stack)-1]
	m.stack = m.stack[:len(m.stack)-1]
	m.setSel(g)
}

// settle keeps the highlighted row one that is shown and the list scrolled
// to it.
func (m *menuModel) settle() {
	if m.form != nil {
		m.form.settle()
		m.scroll = min(max(m.scroll, 0), m.maxScroll())
		return
	}
	rows := m.rows()
	if index(rows, m.sel) < 0 {
		if len(rows) > 0 {
			m.setSel(rows[0])
		} else {
			m.setSel(nil)
		}
	}
	entries := m.entries()
	ci := -1
	for i, e := range entries {
		if e.node != nil && e.node == m.sel {
			ci = i
		}
	}
	ih := m.geometry().inner()
	if ci >= 0 {
		if ci < m.listTop {
			m.listTop = ci
		}
		if ci >= m.listTop+ih {
			m.listTop = ci - ih + 1
		}
		// The name of the section stays with its first row.
		if ci > 0 && entries[ci-1].node == nil && m.listTop > ci-1 {
			m.listTop = ci - 1
		}
	}
	m.listTop = min(max(m.listTop, 0), max(len(entries)-ih, 0))
	m.scroll = min(max(m.scroll, 0), m.maxScroll())
}

func (m *menuModel) maxScroll() int {
	if m.form != nil {
		_, lines := m.formGuide(m.guideWidth())
		return max(len(lines)-m.geometry().inner(), 0)
	}
	if m.sel == nil {
		return 0
	}
	return max(len(m.guideLines(m.sel.Guide, m.guideWidth()))-m.geometry().inner(), 0)
}

func (m *menuModel) scrollBy(d int) { m.scroll = min(max(m.scroll+d, 0), m.maxScroll()) }

// Update handles a message.
func (m *menuModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	var cmd tea.Cmd
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
	case tea.BackgroundColorMsg:
		m.answeredDark = msg.IsDark()
	case workedMsg:
		if f := m.formByID(msg.id); f != nil {
			cmd = f.worked(msg)
		}
	case choicesMsg:
		if f := m.formByID(msg.id); f != nil {
			f.chosen(msg)
		}
	case planMsg:
		if c := m.confirm; c != nil && c.form.id == msg.id {
			c.plan = &msg.plan
		}
	case tea.PasteMsg:
		if m.form != nil && m.form.edit != nil {
			m.form.insert(msg.Content)
		}
	case tea.KeyPressMsg:
		cmd = m.key(msg)
	}
	m.settle()
	return m, cmd
}

func (m *menuModel) quit() tea.Cmd {
	m.cancelled, m.done = true, true
	return tea.Quit
}

func (m *menuModel) key(msg tea.KeyPressMsg) tea.Cmd {
	half := max(m.geometry().inner()/2, 1)
	k := msg.String()
	m.note = ""
	if m.showKeys && k != "ctrl+c" {
		// Any key closes the list of keys.
		m.showKeys = false
		return nil
	}
	if n := m.asking; n != nil {
		// y forgets the row; any other key keeps it.
		m.asking = nil
		switch k {
		case "y":
			m.forget(n)
		case "ctrl+c":
			return m.quit()
		}
		return nil
	}
	if m.confirm != nil {
		return m.confirmKey(k)
	}
	if m.form != nil && k != "ctrl+c" {
		return m.formKey(msg)
	}
	switch k {
	case "ctrl+c":
		return m.quit()
	case "esc":
		switch {
		case m.filtering:
			m.filtering, m.filter = false, ""
		case len(m.stack) > 0:
			m.up()
		default:
			return m.quit()
		}
		return nil
	case "enter", "right":
		return m.open()
	case "left":
		if !m.filtering {
			m.up()
		}
	case "tab":
		m.guideFocus = !m.guideFocus && !m.prefs.DocsHidden
	case "up":
		m.step(-1)
	case "down":
		m.step(1)
	case "home":
		if m.guideFocus {
			m.scroll = 0
		} else if rows := m.rows(); len(rows) > 0 {
			m.setSel(rows[0])
		}
	case "end":
		if m.guideFocus {
			m.scroll = m.maxScroll()
		} else if rows := m.rows(); len(rows) > 0 {
			m.setSel(rows[len(rows)-1])
		}
	case "pgup", "ctrl+u":
		m.scrollBy(-half)
	case "pgdown", "ctrl+d":
		m.scrollBy(half)
	case "backspace":
		switch {
		case m.filtering && m.filter == "":
			m.filtering = false
		case m.filtering:
			r := []rune(m.filter)
			m.filter = string(r[:len(r)-1])
		default:
			m.up()
		}
	default:
		if m.filtering {
			if msg.Key().Text != "" && msg.Key().Mod == 0 {
				m.filter += msg.Key().Text
			}
			return nil
		}
		switch k {
		case "q":
			return m.quit()
		case "/":
			m.filtering = true
		case "?":
			m.showKeys = true
		case "d":
			m.prefs.DocsHidden = !m.prefs.DocsHidden
			m.guideFocus = false
		case "x", "delete":
			if m.sel != nil && m.sel.Forget != nil {
				m.asking = m.sel
			}
		case "<", ">", "=":
			if g := m.geometry(); g.wide {
				switch k {
				case "<":
					m.resize(g.left - 4)
				case ">":
					m.resize(g.left + 4)
				default:
					m.resize(m.fitWidth())
				}
			}
		case "k":
			m.step(-1)
		case "j":
			m.step(1)
		case "l":
			return m.open()
		case "h":
			m.up()
		}
	}
	return nil
}

// forget does what x was asked to do on the row n and takes the row out of
// the menu, with the one after it highlighted. What it did, or why it could
// not, is said on the key line.
func (m *menuModel) forget(n *MenuNode) {
	said, err := n.Forget.Do()
	if err != nil {
		m.note = "Could not: " + err.Error()
		return
	}
	m.note = said
	i := index(m.rows(), n)
	var walk func([]*MenuNode) []*MenuNode
	walk = func(nodes []*MenuNode) []*MenuNode {
		nodes = without(nodes, n)
		for _, c := range nodes {
			if c.group() {
				c.Children = walk(c.Children)
			}
		}
		return nodes
	}
	m.tree = walk(m.tree)
	delete(m.forms, n)
	if rows := m.rows(); m.sel == n && len(rows) > 0 {
		m.setSel(rows[min(max(i, 0), len(rows)-1)])
	}
}

// without is nodes less n. When n begins a section, the row after it begins
// it instead, unless that row begins one of its own.
func without(nodes []*MenuNode, n *MenuNode) []*MenuNode {
	i := index(nodes, n)
	if i < 0 {
		return nodes
	}
	if n.Section != "" && i+1 < len(nodes) && nodes[i+1].Section == "" {
		nodes[i+1].Section = n.Section
	}
	return slices.Delete(slices.Clone(nodes), i, i+1)
}

// formKey handles a key on the options screen: the keys the whole menu has,
// unless a field is typed in or a list is open, then the form's own.
func (m *menuModel) formKey(msg tea.KeyPressMsg) tea.Cmd {
	f := m.form
	k := msg.String()
	if f.edit == nil && f.choose == nil {
		half := max(m.geometry().inner()/2, 1)
		switch k {
		case "tab":
			m.guideFocus = !m.guideFocus && !m.prefs.DocsHidden
			return nil
		case "pgup", "ctrl+u":
			m.scrollBy(-half)
			return nil
		case "pgdown", "ctrl+d":
			m.scrollBy(half)
			return nil
		case "?":
			m.showKeys = true
			return nil
		case "d":
			m.prefs.DocsHidden = !m.prefs.DocsHidden
			m.guideFocus = false
			return nil
		case "q":
			return m.quit()
		}
		if m.guideFocus {
			switch k {
			case "up", "k":
				m.scrollBy(-1)
			case "down", "j":
				m.scrollBy(1)
			case "home":
				m.scroll = 0
			case "end":
				m.scroll = m.maxScroll()
			case "esc":
				m.guideFocus = false
			}
			return nil
		}
	}
	was := f.cur
	cmd, act := f.key(msg)
	if f.cur != was {
		m.scroll = 0
	}
	switch act {
	case leave:
		m.form, m.scroll = nil, 0
	case run:
		return m.confirmOpen()
	}
	return cmd
}

// step is up or down: through the list, or through the guide when it has the
// focus.
func (m *menuModel) step(d int) {
	if m.guideFocus {
		m.scrollBy(d)
		return
	}
	m.move(d)
}

// ---- drawing ----

// View draws the whole screen.
func (m *menuModel) View() tea.View {
	v := tea.NewView(m.render())
	v.AltScreen = true
	return v
}

func (m *menuModel) ascii(unicode, plain string) string {
	if m.look.Console {
		return plain
	}
	return unicode
}

func (m *menuModel) cut(s string, w int) string {
	if ansi.StringWidth(s) <= w {
		return s
	}
	return ansi.Truncate(s, w, m.look.Glyphs().Ellipsis)
}

func padRight(s string, w int) string {
	if n := ansi.StringWidth(s); n < w {
		return s + strings.Repeat(" ", w-n)
	}
	return s
}

// crumbs is where the menu is: the program and the groups walked into.
func (m *menuModel) crumbs() string {
	if len(m.stack) == 0 {
		return " " + App{Name: m.name}.title(m.ascii("·", "-"), m.title)
	}
	var words []string
	for _, g := range m.stack {
		words = append(words, g.Name)
	}
	return m.path(words)
}

// path is the program's name, then words, with › between them.
func (m *menuModel) path(words []string) string {
	if m.name != "" {
		words = append([]string{m.name}, words...)
	}
	return " " + strings.Join(words, " "+m.ascii("›", ">")+" ")
}

func (m *menuModel) render() string {
	if m.width <= 0 || m.height <= 0 {
		return ""
	}
	if m.confirm != nil {
		return m.renderConfirm()
	}
	if m.form != nil {
		return m.renderForm()
	}
	bold := lipgloss.NewStyle().Bold(true)
	dim := lipgloss.NewStyle().Foreground(Dim)
	g := m.geometry()

	var lines []string
	lines = append(lines, bold.Render(padRight(ansi.Truncate(m.crumbs(), m.width, ""), m.width)))

	showList := g.wide || !m.guideFocus
	showGuide := g.wide || m.guideFocus
	var list, guide []string
	if showList {
		list = m.panel("Commands", m.listBody(g), g.left, g.height, !m.guideFocus)
	}
	if showGuide {
		title, body := "", []string(nil)
		if m.sel != nil {
			title = rowText(m.sel)
			body = m.guideBody(m.guideLines(m.sel.Guide, m.guideWidth()), g.inner())
		}
		guide = m.panel(title, body, g.right, g.height, m.guideFocus)
	}
	switch {
	case m.showKeys:
		lines = append(lines, m.panel("Keys", m.keysBody(), m.width, g.height, true)...)
	case g.wide:
		for i := range list {
			lines = append(lines, list[i]+guide[i])
		}
	case m.guideFocus:
		lines = append(lines, guide...)
	default:
		lines = append(lines, list...)
	}
	lines = append(lines, dim.Render(padRight(m.keyLine(), m.width)))
	return m.finish(lines)
}

// finish fits the screen's lines to the terminal: none too wide, as many as
// it is high.
func (m *menuModel) finish(lines []string) string {
	for i, l := range lines {
		if ansi.StringWidth(l) > m.width {
			lines[i] = ansi.Truncate(l, m.width, "")
		}
	}
	for len(lines) < m.height {
		lines = append(lines, "")
	}
	return strings.Join(lines[:m.height], "\n")
}

// hint is a key the key line shows, with its rank: when the line is too
// long, the lowest ranked go first.
type hint struct {
	text string
	rank int
}

// fitHints joins the hints that fit in the width, dropping the lowest ranked
// first; those of rank 0 always stay. ? lists every key.
func (m *menuModel) fitHints(hints []hint) string {
	sep := " " + m.ascii("·", "|") + " "
	for drop := 6; ; drop-- {
		var shown []string
		for _, h := range hints {
			if h.rank <= drop {
				shown = append(shown, h.text)
			}
		}
		line := " " + strings.Join(shown, sep)
		if ansi.StringWidth(line) <= m.width || drop == 0 {
			return line
		}
	}
}

func (m *menuModel) keyLine() string {
	sep := " " + m.ascii("·", "|") + " "
	if m.filtering {
		return " filter: " + m.filter + m.ascii("▏", "_") + sep + "esc clear"
	}
	if m.showKeys {
		return " any key: back"
	}
	if m.asking != nil {
		return " " + m.asking.Forget.Ask + " y yes" + sep + "any other key: no"
	}
	if m.note != "" {
		return " " + m.note
	}
	docs := "d hide docs"
	if m.prefs.DocsHidden {
		docs = "d show docs"
	}
	open := "enter open"
	if m.sel != nil && !m.sel.group() {
		open = "enter run"
	}
	hints := []hint{{m.ascii("↑↓", "up/down") + " move", 0}, {open, 0}}
	if len(m.stack) > 0 {
		hints = append(hints, hint{"esc back", 0})
	}
	if m.sel != nil && m.sel.Forget != nil {
		hints = append(hints, hint{"x forget", 1})
	}
	hints = append(hints, hint{"/ filter", 3}, hint{docs, 2})
	if !m.prefs.DocsHidden {
		hints = append(hints, hint{"tab docs", 5}, hint{"pgup/pgdn scroll", 6})
	}
	if m.geometry().wide {
		hints = append(hints, hint{"< > width", 4})
	}
	hints = append(hints, hint{"? keys", 1}, hint{"q quit", 0})
	return m.fitHints(hints)
}

// keysBody is the list of every key, for ?.
func (m *menuModel) keysBody() []string {
	keys := [][2]string{
		{m.ascii("↑ ↓", "up down") + "  j k", "move through the list"},
		{"home end", "the first or the last row"},
		{"enter " + m.ascii("→", "right") + "  l", "open the highlighted group, or run the highlighted command"},
		{"esc " + m.ascii("←", "left") + " backspace  h", "back up to the group above"},
		{"x delete", "forget the highlighted unfinished run, after asking: the answers it kept are dropped"},
		{"/", "filter every command by its path or its title; esc clears"},
		{"tab", "move into the docs to scroll them with " + m.ascii("↑ ↓", "up down") + ", and back"},
		{"pgup pgdn", "scroll the docs (ctrl+u ctrl+d too)"},
		{"d", "hide or show the docs; hidden, the commands fill the screen"},
		{"< >", "narrow or widen the commands panel"},
		{"=", "fit the commands panel to its longest row"},
		{"?", "this list"},
		{"q", "quit; esc too, at the top"},
	}
	return append(keyRows(keys), "", "  The width and whether the docs are shown are kept for the next time.")
}

// keyRows lays out keys and what each does in two columns, after a blank
// line.
func keyRows(keys [][2]string) []string {
	bold := lipgloss.NewStyle().Bold(true)
	width := 0
	for _, k := range keys {
		width = max(width, ansi.StringWidth(k[0]))
	}
	out := []string{""}
	for _, k := range keys {
		out = append(out, "  "+bold.Render(padRight(k[0], width))+"   "+k[1])
	}
	return out
}

// panel draws a box with title in its top border; body lines are cut or
// padded to the inside.
func (m *menuModel) panel(title string, body []string, w, h int, focused bool) []string {
	b := m.look.Glyphs().Border
	var colour color.Color = Dim
	if focused {
		colour = m.look.Accent()
	}
	edge := lipgloss.NewStyle().Foreground(colour)
	iw, ih := max(w-2, 0), max(h-2, 0)

	title = m.cut(title, max(w-4, 0))
	var top string
	if title == "" {
		top = edge.Render(b.TopLeft + strings.Repeat(b.Top, iw) + b.TopRight)
	} else {
		fill := max(w-4-ansi.StringWidth(title), 0)
		top = edge.Render(b.TopLeft) + " " + lipgloss.NewStyle().Bold(true).Render(title) + " " +
			edge.Render(strings.Repeat(b.Top, fill)+b.TopRight)
	}
	out := []string{top}
	for i := 0; i < ih; i++ {
		l := ""
		if i < len(body) {
			l = body[i]
		}
		if ansi.StringWidth(l) > iw {
			l = ansi.Truncate(l, iw, "")
		}
		out = append(out, edge.Render(b.Left)+padRight(l, iw)+edge.Render(b.Right))
	}
	out = append(out, edge.Render(b.BottomLeft+strings.Repeat(b.Bottom, iw)+b.BottomRight))
	return out
}

// rowText is a row as the list shows it: what it is for, in words, since
// most who use the menu look for a task, not a command. The command it runs
// is in the guide beside the list, on the options screen and in the
// confirmation. A row with no words of its own shows its command.
func rowText(n *MenuNode) string {
	if n.Label != "" {
		return n.Label
	}
	return n.Path
}

// more is the mark after a group's row that there is more below it.
func (m *menuModel) more(n *MenuNode) string {
	if n.group() {
		return " " + m.ascii("›", ">")
	}
	return ""
}

func (m *menuModel) listBody(g geometry) []string {
	iw := max(g.left-2, 1)
	entries := m.entries()
	dim := lipgloss.NewStyle().Foreground(Dim)
	if len(entries) == 0 {
		return []string{dim.Render("  no match")}
	}
	section := m.look.Section(m.dark())
	var out []string
	for _, e := range entries[min(m.listTop, len(entries)):] {
		if len(out) >= g.inner() {
			break
		}
		if e.node == nil {
			out = append(out, section.Render(m.cut(" "+e.section, iw)))
			continue
		}
		// The words are cut to leave room for a group's mark.
		more := m.more(e.node)
		text := m.cut(rowText(e.node), max(iw-2-ansi.StringWidth(more), 1)) + more
		if e.node == m.sel {
			out = append(out, m.look.Highlight(m.dark()).Render(padRight(m.look.Selector()+text, iw)))
		} else {
			out = append(out, "  "+text)
		}
	}
	return out
}

// guideBody is the part of the guide in view, with a marker on the first or
// last line when there is more above or below.
func (m *menuModel) guideBody(lines []string, ih int) []string {
	n := len(lines)
	if n <= ih {
		return lines
	}
	dim := lipgloss.NewStyle().Foreground(Dim)
	s := min(max(m.scroll, 0), n-ih)
	out := append([]string(nil), lines[s:s+ih]...)
	if s > 0 {
		out[0] = dim.Render(m.ascii("↑", "^") + " (pgup)")
	}
	if s+ih < n {
		out[ih-1] = dim.Render(m.ascii("↓", "v") + " more (pgdn)")
	}
	return out
}

// guideLines lays the guide out in lines of at most w columns.
func (m *menuModel) guideLines(g Guide, w int) []string {
	bold := lipgloss.NewStyle().Bold(true)
	dim := lipgloss.NewStyle().Foreground(Dim)
	var blocks [][]string
	styled := func(style lipgloss.Style, lines []string) []string {
		out := make([]string, len(lines))
		for i, l := range lines {
			out[i] = style.Render(l)
		}
		return out
	}
	hang := func(first, rest, text string, width int) []string {
		var out []string
		for i, l := range wrap(text, max(width-len(first), 1)) {
			if i == 0 {
				out = append(out, first+l)
			} else {
				out = append(out, rest+l)
			}
		}
		return out
	}
	items := func(title string, list []GuideItem) []string {
		out := []string{bold.Render(title)}
		for _, f := range list {
			out = append(out, bold.Render(f.Name))
			out = append(out, hang("  ", "  ", f.Text, w)...)
		}
		return out
	}

	if g.Usage != "" {
		blocks = append(blocks, styled(lipgloss.NewStyle().Bold(true).Foreground(m.look.Accent()), wrap(g.Usage, w)))
	}
	if len(g.Examples) > 0 {
		// An example too long for the panel goes on, indented, on the next lines.
		var examples []string
		for _, e := range g.Examples {
			examples = append(examples, hang("  ", "      ", strings.TrimSpace(e), w)...)
		}
		blocks = append(blocks, styled(dim, examples))
	}
	var about []string
	for _, p := range g.About {
		if len(about) > 0 {
			about = append(about, "")
		}
		about = append(about, wrap(strings.Join(strings.Fields(p), " "), w)...)
	}
	if len(about) > 0 {
		blocks = append(blocks, about)
	}
	if len(g.Commands) > 0 {
		blocks = append(blocks, items("Commands", g.Commands))
	}
	if len(g.Steps) > 0 {
		steps := []string{bold.Render("Steps")}
		digits := len(strconv.Itoa(len(g.Steps)))
		for i, s := range g.Steps {
			lead := fmt.Sprintf(" %*d ", digits, i+1)
			rest := strings.Repeat(" ", len(lead))
			steps = append(steps, hang(lead, rest, s.Name, w)...)
			if s.Text != "" {
				steps = append(steps, styled(dim, hang(rest, rest, s.Text, w))...)
			}
		}
		if g.StepsNote != "" {
			steps = append(steps, styled(dim, wrap(g.StepsNote, w))...)
		}
		blocks = append(blocks, steps)
	}
	if len(g.Flags) > 0 {
		blocks = append(blocks, items("Flags", g.Flags))
	}
	if len(g.Needs) > 0 {
		blocks = append(blocks, styled(dim, wrap("Needs: "+strings.Join(g.Needs, ", "), w)))
	}

	var lines []string
	for i, b := range blocks {
		if i > 0 {
			lines = append(lines, "")
		}
		lines = append(lines, b...)
	}
	return lines
}
