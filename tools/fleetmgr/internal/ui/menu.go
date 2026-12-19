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
func (self *MenuNode) group() bool { return len(self.Children) > 0 }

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
func (self *UI) Menu(title string, tree []*MenuNode, start string) (MenuChoice, error) {
	if !self.tty || self.in == nil {
		return MenuChoice{}, ErrNoTerminal
	}
	if self.menuPrefs == nil {
		p := LoadMenuPrefs(self.app.StateDir)
		self.menuPrefs = &p
	}
	m := newMenu(title, tree, start, self.look)
	m.name = self.app.Name
	m.prefs = *self.menuPrefs
	p := tea.NewProgram(m, tea.WithContext(self.ctx), tea.WithInput(self.in), tea.WithOutput(self.out))
	_, err := p.Run()
	if m.prefs != *self.menuPrefs {
		*self.menuPrefs = m.prefs
		m.prefs.Save(self.app.StateDir)
	}
	if err != nil {
		if self.ctx.Err() != nil || errors.Is(err, tea.ErrInterrupted) || errors.Is(err, tea.ErrProgramKilled) {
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
func (self *menuModel) goTo(path string) {
	self.stack, self.sel = nil, nil
	trail := find(self.tree, path, true)
	if trail == nil {
		trail = find(self.tree, path, false)
	}
	if len(trail) > 0 {
		self.stack, self.sel = trail[:len(trail)-1], trail[len(trail)-1]
	}
	if rows := self.rows(); self.sel == nil && len(rows) > 0 {
		self.sel = rows[0]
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

func (self *menuModel) result() (MenuChoice, error) {
	switch {
	case !self.done || self.cancelled:
	case self.choice != nil:
		return *self.choice, nil
	case self.sel != nil && !self.sel.group() && self.sel.Form == nil:
		return MenuChoice{Node: self.sel}, nil
	}
	return MenuChoice{}, ErrCancelled
}

// Init asks the terminal for its background colour.
func (self *menuModel) Init() tea.Cmd { return tea.RequestBackgroundColor }

func (self *menuModel) dark() bool { return self.look.Dark(self.answeredDark) }

// level is the rows of the group walked into, or the root's.
func (self *menuModel) level() []*MenuNode {
	if len(self.stack) == 0 {
		return self.tree
	}
	return self.stack[len(self.stack)-1].Children
}

// rows are the rows the list shows: the level's, or, while there is a
// filter, every command of the tree that matches it.
func (self *menuModel) rows() []*MenuNode {
	if self.filter == "" {
		return self.level()
	}
	f := strings.ToLower(self.filter)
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
	walk(self.tree)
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
func (self *menuModel) entries() []entry {
	var out []entry
	for _, n := range self.rows() {
		if n.Section != "" && self.filter == "" {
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

func (self *menuModel) geometry() geometry {
	if self.form != nil {
		return self.formGeometry()
	}
	g := geometry{wide: self.width >= 72 && self.height >= 16 && !self.prefs.DocsHidden, height: max(self.height-2, 3)}
	if !g.wide {
		g.left, g.right = self.width, self.width
		return g
	}
	g.left = self.prefs.ListWidth
	if g.left == 0 {
		g.left = min(max(self.fitWidth(), 28), 52, self.width*45/100)
	}
	g.left = min(max(g.left, minListWidth), self.width-minDocsWidth)
	g.right = self.width - g.left
	return g
}

// fitWidth is the commands panel's width that shows every row of every level
// whole.
func (self *menuModel) fitWidth() int {
	longest := 0
	var walk func([]*MenuNode)
	walk = func(nodes []*MenuNode) {
		for _, n := range nodes {
			longest = max(longest, lipgloss.Width(rowText(n))+lipgloss.Width(self.more(n)))
			walk(n.Children)
		}
	}
	walk(self.tree)
	return longest + 4
}

// resize sets the commands panel's width, within what leaves room for the
// docs.
func (self *menuModel) resize(w int) {
	if self.width > 0 {
		w = min(max(w, minListWidth), self.width-minDocsWidth)
	}
	self.prefs.ListWidth = max(w, minListWidth)
}

func (self geometry) inner() int { return max(self.height-2, 1) }

// guideWidth is the width the guide is wrapped to.
func (self *menuModel) guideWidth() int {
	g := self.geometry()
	if g.wide {
		return max(g.right-2, 1)
	}
	return max(self.width-2, 1)
}

func (self *menuModel) setSel(n *MenuNode) {
	if n != self.sel {
		self.scroll = 0
	}
	self.sel = n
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

func (self *menuModel) move(delta int) {
	rows := self.rows()
	if len(rows) == 0 {
		return
	}
	i := index(rows, self.sel)
	if i < 0 {
		self.setSel(rows[0])
		return
	}
	self.setSel(rows[min(max(i+delta, 0), len(rows)-1)])
}

// open goes down into the highlighted group, or opens the highlighted
// command's options, as they were left if they were opened before; a command
// without options is chosen at once.
func (self *menuModel) open() tea.Cmd {
	switch {
	case self.sel == nil:
		return nil
	case self.sel.group():
		self.stack = append(self.stack, self.sel)
		self.filtering, self.filter = false, ""
		self.setSel(self.sel.Children[0])
		self.listTop = 0
		return nil
	case self.sel.Form != nil:
		self.scroll, self.guideFocus = 0, false
		if f := self.forms[self.sel]; f != nil {
			self.form = f
			return nil
		}
		self.form = newForm(self.sel)
		self.forms[self.sel] = self.form
		return self.form.work()
	}
	self.done = true
	return tea.Quit
}

// formByID is the form a result is for, open or left.
func (self *menuModel) formByID(id int) *formModel {
	for _, f := range self.forms {
		if f.id == id {
			return f
		}
	}
	return nil
}

// up goes back to the group above, with the one it leaves highlighted.
func (self *menuModel) up() {
	if len(self.stack) == 0 {
		return
	}
	g := self.stack[len(self.stack)-1]
	self.stack = self.stack[:len(self.stack)-1]
	self.setSel(g)
}

// settle keeps the highlighted row one that is shown and the list scrolled
// to it.
func (self *menuModel) settle() {
	if self.form != nil {
		self.form.settle()
		self.scroll = min(max(self.scroll, 0), self.maxScroll())
		return
	}
	rows := self.rows()
	if index(rows, self.sel) < 0 {
		if len(rows) > 0 {
			self.setSel(rows[0])
		} else {
			self.setSel(nil)
		}
	}
	entries := self.entries()
	ci := -1
	for i, e := range entries {
		if e.node != nil && e.node == self.sel {
			ci = i
		}
	}
	ih := self.geometry().inner()
	if ci >= 0 {
		if ci < self.listTop {
			self.listTop = ci
		}
		if ci >= self.listTop+ih {
			self.listTop = ci - ih + 1
		}
		// The name of the section stays with its first row.
		if ci > 0 && entries[ci-1].node == nil && self.listTop > ci-1 {
			self.listTop = ci - 1
		}
	}
	self.listTop = min(max(self.listTop, 0), max(len(entries)-ih, 0))
	self.scroll = min(max(self.scroll, 0), self.maxScroll())
}

func (self *menuModel) maxScroll() int {
	if self.form != nil {
		_, lines := self.formGuide(self.guideWidth())
		return max(len(lines)-self.geometry().inner(), 0)
	}
	if self.sel == nil {
		return 0
	}
	return max(len(self.guideLines(self.sel.Guide, self.guideWidth()))-self.geometry().inner(), 0)
}

func (self *menuModel) scrollBy(d int) { self.scroll = min(max(self.scroll+d, 0), self.maxScroll()) }

// Update handles a message.
func (self *menuModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	var cmd tea.Cmd
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		self.width, self.height = msg.Width, msg.Height
	case tea.BackgroundColorMsg:
		self.answeredDark = msg.IsDark()
	case workedMsg:
		if f := self.formByID(msg.id); f != nil {
			cmd = f.worked(msg)
		}
	case choicesMsg:
		if f := self.formByID(msg.id); f != nil {
			f.chosen(msg)
		}
	case planMsg:
		if c := self.confirm; c != nil && c.form.id == msg.id {
			c.plan = &msg.plan
		}
	case tea.PasteMsg:
		if self.form != nil && self.form.edit != nil {
			self.form.insert(msg.Content)
		}
	case tea.KeyPressMsg:
		cmd = self.key(msg)
	}
	self.settle()
	return self, cmd
}

func (self *menuModel) quit() tea.Cmd {
	self.cancelled, self.done = true, true
	return tea.Quit
}

func (self *menuModel) key(msg tea.KeyPressMsg) tea.Cmd {
	half := max(self.geometry().inner()/2, 1)
	k := msg.String()
	self.note = ""
	if self.showKeys && k != "ctrl+c" {
		// Any key closes the list of keys.
		self.showKeys = false
		return nil
	}
	if n := self.asking; n != nil {
		// y forgets the row; any other key keeps it.
		self.asking = nil
		switch k {
		case "y":
			self.forget(n)
		case "ctrl+c":
			return self.quit()
		}
		return nil
	}
	if self.confirm != nil {
		return self.confirmKey(k)
	}
	if self.form != nil && k != "ctrl+c" {
		return self.formKey(msg)
	}
	switch k {
	case "ctrl+c":
		return self.quit()
	case "esc":
		switch {
		case self.filtering:
			self.filtering, self.filter = false, ""
		case len(self.stack) > 0:
			self.up()
		default:
			return self.quit()
		}
		return nil
	case "enter", "right":
		return self.open()
	case "left":
		if !self.filtering {
			self.up()
		}
	case "tab":
		self.guideFocus = !self.guideFocus && !self.prefs.DocsHidden
	case "up":
		self.step(-1)
	case "down":
		self.step(1)
	case "home":
		if self.guideFocus {
			self.scroll = 0
		} else if rows := self.rows(); len(rows) > 0 {
			self.setSel(rows[0])
		}
	case "end":
		if self.guideFocus {
			self.scroll = self.maxScroll()
		} else if rows := self.rows(); len(rows) > 0 {
			self.setSel(rows[len(rows)-1])
		}
	case "pgup", "ctrl+u":
		self.scrollBy(-half)
	case "pgdown", "ctrl+d":
		self.scrollBy(half)
	case "backspace":
		switch {
		case self.filtering && self.filter == "":
			self.filtering = false
		case self.filtering:
			r := []rune(self.filter)
			self.filter = string(r[:len(r)-1])
		default:
			self.up()
		}
	default:
		if self.filtering {
			if msg.Key().Text != "" && msg.Key().Mod == 0 {
				self.filter += msg.Key().Text
			}
			return nil
		}
		switch k {
		case "q":
			return self.quit()
		case "/":
			self.filtering = true
		case "?":
			self.showKeys = true
		case "d":
			self.prefs.DocsHidden = !self.prefs.DocsHidden
			self.guideFocus = false
		case "x", "delete":
			if self.sel != nil && self.sel.Forget != nil {
				self.asking = self.sel
			}
		case "<", ">", "=":
			if g := self.geometry(); g.wide {
				switch k {
				case "<":
					self.resize(g.left - 4)
				case ">":
					self.resize(g.left + 4)
				default:
					self.resize(self.fitWidth())
				}
			}
		case "k":
			self.step(-1)
		case "j":
			self.step(1)
		case "l":
			return self.open()
		case "h":
			self.up()
		}
	}
	return nil
}

// forget does what x was asked to do on the row n and takes the row out of
// the menu, with the one after it highlighted. What it did, or why it could
// not, is said on the key line.
func (self *menuModel) forget(n *MenuNode) {
	said, err := n.Forget.Do()
	if err != nil {
		self.note = "Could not: " + err.Error()
		return
	}
	self.note = said
	i := index(self.rows(), n)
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
	self.tree = walk(self.tree)
	delete(self.forms, n)
	if rows := self.rows(); self.sel == n && len(rows) > 0 {
		self.setSel(rows[min(max(i, 0), len(rows)-1)])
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
func (self *menuModel) formKey(msg tea.KeyPressMsg) tea.Cmd {
	f := self.form
	k := msg.String()
	if f.edit == nil && f.choose == nil {
		half := max(self.geometry().inner()/2, 1)
		switch k {
		case "tab":
			self.guideFocus = !self.guideFocus && !self.prefs.DocsHidden
			return nil
		case "pgup", "ctrl+u":
			self.scrollBy(-half)
			return nil
		case "pgdown", "ctrl+d":
			self.scrollBy(half)
			return nil
		case "?":
			self.showKeys = true
			return nil
		case "d":
			self.prefs.DocsHidden = !self.prefs.DocsHidden
			self.guideFocus = false
			return nil
		case "q":
			return self.quit()
		}
		if self.guideFocus {
			switch k {
			case "up", "k":
				self.scrollBy(-1)
			case "down", "j":
				self.scrollBy(1)
			case "home":
				self.scroll = 0
			case "end":
				self.scroll = self.maxScroll()
			case "esc":
				self.guideFocus = false
			}
			return nil
		}
	}
	was := f.cur
	cmd, act := f.key(msg)
	if f.cur != was {
		self.scroll = 0
	}
	switch act {
	case leave:
		self.form, self.scroll = nil, 0
	case run:
		return self.confirmOpen()
	}
	return cmd
}

// step is up or down: through the list, or through the guide when it has the
// focus.
func (self *menuModel) step(d int) {
	if self.guideFocus {
		self.scrollBy(d)
		return
	}
	self.move(d)
}

// ---- drawing ----

// View draws the whole screen.
func (self *menuModel) View() tea.View {
	v := tea.NewView(self.render())
	v.AltScreen = true
	return v
}

func (self *menuModel) ascii(unicode, plain string) string {
	if self.look.Console {
		return plain
	}
	return unicode
}

func (self *menuModel) cut(s string, w int) string {
	if ansi.StringWidth(s) <= w {
		return s
	}
	return ansi.Truncate(s, w, self.look.Glyphs().Ellipsis)
}

func padRight(s string, w int) string {
	if n := ansi.StringWidth(s); n < w {
		return s + strings.Repeat(" ", w-n)
	}
	return s
}

// crumbs is where the menu is: the program and the groups walked into.
func (self *menuModel) crumbs() string {
	if len(self.stack) == 0 {
		return " " + App{Name: self.name}.title(self.ascii("·", "-"), self.title)
	}
	var words []string
	for _, g := range self.stack {
		words = append(words, g.Name)
	}
	return self.path(words)
}

// path is the program's name, then words, with › between them.
func (self *menuModel) path(words []string) string {
	if self.name != "" {
		words = append([]string{self.name}, words...)
	}
	return " " + strings.Join(words, " "+self.ascii("›", ">")+" ")
}

func (self *menuModel) render() string {
	if self.width <= 0 || self.height <= 0 {
		return ""
	}
	if self.confirm != nil {
		return self.renderConfirm()
	}
	if self.form != nil {
		return self.renderForm()
	}
	bold := lipgloss.NewStyle().Bold(true)
	dim := lipgloss.NewStyle().Foreground(Dim)
	g := self.geometry()

	var lines []string
	lines = append(lines, bold.Render(padRight(ansi.Truncate(self.crumbs(), self.width, ""), self.width)))

	showList := g.wide || !self.guideFocus
	showGuide := g.wide || self.guideFocus
	var list, guide []string
	if showList {
		list = self.panel("Commands", self.listBody(g), g.left, g.height, !self.guideFocus)
	}
	if showGuide {
		title, body := "", []string(nil)
		if self.sel != nil {
			title = rowText(self.sel)
			body = self.guideBody(self.guideLines(self.sel.Guide, self.guideWidth()), g.inner())
		}
		guide = self.panel(title, body, g.right, g.height, self.guideFocus)
	}
	switch {
	case self.showKeys:
		lines = append(lines, self.panel("Keys", self.keysBody(), self.width, g.height, true)...)
	case g.wide:
		for i := range list {
			lines = append(lines, list[i]+guide[i])
		}
	case self.guideFocus:
		lines = append(lines, guide...)
	default:
		lines = append(lines, list...)
	}
	lines = append(lines, dim.Render(padRight(self.keyLine(), self.width)))
	return self.finish(lines)
}

// finish fits the screen's lines to the terminal: none too wide, as many as
// it is high.
func (self *menuModel) finish(lines []string) string {
	for i, l := range lines {
		if ansi.StringWidth(l) > self.width {
			lines[i] = ansi.Truncate(l, self.width, "")
		}
	}
	for len(lines) < self.height {
		lines = append(lines, "")
	}
	return strings.Join(lines[:self.height], "\n")
}

// hint is a key the key line shows, with its rank: when the line is too
// long, the lowest ranked go first.
type hint struct {
	text string
	rank int
}

// fitHints joins the hints that fit in the width, dropping the lowest ranked
// first; those of rank 0 always stay. ? lists every key.
func (self *menuModel) fitHints(hints []hint) string {
	sep := " " + self.ascii("·", "|") + " "
	for drop := 6; ; drop-- {
		var shown []string
		for _, h := range hints {
			if h.rank <= drop {
				shown = append(shown, h.text)
			}
		}
		line := " " + strings.Join(shown, sep)
		if ansi.StringWidth(line) <= self.width || drop == 0 {
			return line
		}
	}
}

func (self *menuModel) keyLine() string {
	sep := " " + self.ascii("·", "|") + " "
	if self.filtering {
		return " filter: " + self.filter + self.ascii("▏", "_") + sep + "esc clear"
	}
	if self.showKeys {
		return " any key: back"
	}
	if self.asking != nil {
		return " " + self.asking.Forget.Ask + " y yes" + sep + "any other key: no"
	}
	if self.note != "" {
		return " " + self.note
	}
	docs := "d hide docs"
	if self.prefs.DocsHidden {
		docs = "d show docs"
	}
	open := "enter open"
	if self.sel != nil && !self.sel.group() {
		open = "enter run"
	}
	hints := []hint{{self.ascii("↑↓", "up/down") + " move", 0}, {open, 0}}
	if len(self.stack) > 0 {
		hints = append(hints, hint{"esc back", 0})
	}
	if self.sel != nil && self.sel.Forget != nil {
		hints = append(hints, hint{"x forget", 1})
	}
	hints = append(hints, hint{"/ filter", 3}, hint{docs, 2})
	if !self.prefs.DocsHidden {
		hints = append(hints, hint{"tab docs", 5}, hint{"pgup/pgdn scroll", 6})
	}
	if self.geometry().wide {
		hints = append(hints, hint{"< > width", 4})
	}
	hints = append(hints, hint{"? keys", 1}, hint{"q quit", 0})
	return self.fitHints(hints)
}

// keysBody is the list of every key, for ?.
func (self *menuModel) keysBody() []string {
	keys := [][2]string{
		{self.ascii("↑ ↓", "up down") + "  j k", "move through the list"},
		{"home end", "the first or the last row"},
		{"enter " + self.ascii("→", "right") + "  l", "open the highlighted group, or run the highlighted command"},
		{"esc " + self.ascii("←", "left") + " backspace  h", "back up to the group above"},
		{"x delete", "forget the highlighted unfinished run, after asking: the answers it kept are dropped"},
		{"/", "filter every command by its path or its title; esc clears"},
		{"tab", "move into the docs to scroll them with " + self.ascii("↑ ↓", "up down") + ", and back"},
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
func (self *menuModel) panel(title string, body []string, w, h int, focused bool) []string {
	b := self.look.Glyphs().Border
	var colour color.Color = Dim
	if focused {
		colour = self.look.Accent()
	}
	edge := lipgloss.NewStyle().Foreground(colour)
	iw, ih := max(w-2, 0), max(h-2, 0)

	title = self.cut(title, max(w-4, 0))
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
func (self *menuModel) more(n *MenuNode) string {
	if n.group() {
		return " " + self.ascii("›", ">")
	}
	return ""
}

func (self *menuModel) listBody(g geometry) []string {
	iw := max(g.left-2, 1)
	entries := self.entries()
	dim := lipgloss.NewStyle().Foreground(Dim)
	if len(entries) == 0 {
		return []string{dim.Render("  no match")}
	}
	section := self.look.Section(self.dark())
	var out []string
	for _, e := range entries[min(self.listTop, len(entries)):] {
		if len(out) >= g.inner() {
			break
		}
		if e.node == nil {
			out = append(out, section.Render(self.cut(" "+e.section, iw)))
			continue
		}
		// The words are cut to leave room for a group's mark.
		more := self.more(e.node)
		text := self.cut(rowText(e.node), max(iw-2-ansi.StringWidth(more), 1)) + more
		if e.node == self.sel {
			out = append(out, self.look.Highlight(self.dark()).Render(padRight(self.look.Selector()+text, iw)))
		} else {
			out = append(out, "  "+text)
		}
	}
	return out
}

// guideBody is the part of the guide in view, with a marker on the first or
// last line when there is more above or below.
func (self *menuModel) guideBody(lines []string, ih int) []string {
	n := len(lines)
	if n <= ih {
		return lines
	}
	dim := lipgloss.NewStyle().Foreground(Dim)
	s := min(max(self.scroll, 0), n-ih)
	out := append([]string(nil), lines[s:s+ih]...)
	if s > 0 {
		out[0] = dim.Render(self.ascii("↑", "^") + " (pgup)")
	}
	if s+ih < n {
		out[ih-1] = dim.Render(self.ascii("↓", "v") + " more (pgdn)")
	}
	return out
}

// guideLines lays the guide out in lines of at most w columns.
func (self *menuModel) guideLines(g Guide, w int) []string {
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
		blocks = append(blocks, styled(lipgloss.NewStyle().Bold(true).Foreground(self.look.Accent()), wrap(g.Usage, w)))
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
