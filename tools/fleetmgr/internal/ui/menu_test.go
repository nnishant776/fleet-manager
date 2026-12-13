package ui

import (
	"bytes"
	"fmt"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

// testTree is a small command tree: a group with a command, a command whose
// title is long, and a group below it; a command alone; and a group that is
// a command too.
func testTree() []*MenuNode {
	long := Guide{Usage: "fleetmgr host check [HOST]", About: []string{"Logs in to the host."}}
	for i := 1; i <= 12; i++ {
		long.Steps = append(long.Steps, GuideItem{
			Name: fmt.Sprintf("Step number %d", i),
			Text: "Because this is the reason for the step and it is long enough to wrap around the panel.",
		})
	}
	check := &MenuNode{Name: "check", Label: "Check a host", Path: "host check", Guide: long}
	set := &MenuNode{Name: "set", Label: "Add or change a host secret that has a long title", Path: "host set",
		Guide: Guide{Usage: "fleetmgr host set", Flags: []GuideItem{{Name: "--secret-stdin", Text: "read it"}}}}
	rotate := &MenuNode{Name: "rotate", Label: "Rotate a secret", Path: "host secret rotate", Guide: Guide{Usage: "fleetmgr host secret rotate"}}
	secret := &MenuNode{Name: "secret", Label: "A host's secrets", Path: "host secret", Children: []*MenuNode{rotate},
		Guide: Guide{Usage: "fleetmgr host secret COMMAND"}}
	host := &MenuNode{Section: "Hosts", Name: "host", Label: "Work on one host", Path: "host", Children: []*MenuNode{check, set, secret},
		Guide: Guide{Usage: "fleetmgr host COMMAND", About: []string{"Work on one host."},
			Commands: []GuideItem{{Name: "Check a host", Text: "fleetmgr host check"}}}}
	status := &MenuNode{Section: "This machine", Name: "status", Label: "Show the status", Path: "status", Guide: Guide{Usage: "fleetmgr status"}}
	install := &MenuNode{Name: "install", Label: "Install a host", Path: "install", Guide: Guide{Usage: "fleetmgr install [HOST]"}}
	prep := &MenuNode{Name: "prep", Label: "Prepare an install", Path: "install prep", Guide: Guide{Usage: "fleetmgr install prep"}}
	installs := &MenuNode{Name: "install", Label: "Install a host", Path: "install", Children: []*MenuNode{install, prep},
		Guide: Guide{Usage: "fleetmgr install [COMMAND]"}}
	return []*MenuNode{host, status, installs}
}

// path is the highlighted row's path.
func path(m *menuModel) string {
	if m.sel == nil {
		return ""
	}
	return m.sel.Path
}

func key(s string) tea.KeyPressMsg {
	switch s {
	case "up":
		return tea.KeyPressMsg{Code: tea.KeyUp}
	case "down":
		return tea.KeyPressMsg{Code: tea.KeyDown}
	case "home":
		return tea.KeyPressMsg{Code: tea.KeyHome}
	case "end":
		return tea.KeyPressMsg{Code: tea.KeyEnd}
	case "pgdown":
		return tea.KeyPressMsg{Code: tea.KeyPgDown}
	case "pgup":
		return tea.KeyPressMsg{Code: tea.KeyPgUp}
	case "tab":
		return tea.KeyPressMsg{Code: tea.KeyTab}
	case "enter":
		return tea.KeyPressMsg{Code: tea.KeyEnter}
	case "esc":
		return tea.KeyPressMsg{Code: tea.KeyEscape}
	case "backspace":
		return tea.KeyPressMsg{Code: tea.KeyBackspace}
	case "delete":
		return tea.KeyPressMsg{Code: tea.KeyDelete}
	case "ctrl+c":
		return tea.KeyPressMsg{Code: 'c', Mod: tea.ModCtrl}
	}
	r := []rune(s)[0]
	return tea.KeyPressMsg{Code: r, Text: s}
}

func newTest(w, h int, look Look) *menuModel {
	m := newMenu("What do you want to do?", testTree(), "", look)
	m.Update(tea.WindowSizeMsg{Width: w, Height: h})
	return m
}

func send(m *menuModel, keys ...string) {
	for _, k := range keys {
		m.Update(key(k))
	}
}

func typeText(m *menuModel, s string) {
	for _, r := range s {
		send(m, string(r))
	}
}

func screen(m *menuModel) []string {
	return strings.Split(ansi.Strip(m.View().Content), "\n")
}

func has(t *testing.T, lines []string, want string) {
	t.Helper()
	if !strings.Contains(strings.Join(lines, "\n"), want) {
		t.Errorf("missing %q in:\n%s", want, strings.Join(lines, "\n"))
	}
}

func lacks(t *testing.T, lines []string, want string) {
	t.Helper()
	if strings.Contains(strings.Join(lines, "\n"), want) {
		t.Errorf("unexpected %q in:\n%s", want, strings.Join(lines, "\n"))
	}
}

func TestMenuTwoPanels(t *testing.T) {
	for _, size := range [][2]int{{80, 25}, {120, 40}} {
		m := newTest(size[0], size[1], Look{})
		lines := screen(m)
		if len(lines) != size[1] {
			t.Errorf("%v: %d lines", size, len(lines))
		}
		for _, l := range lines {
			if w := ansi.StringWidth(l); w > size[0] {
				t.Errorf("%v: line of width %d: %q", size, w, l)
			}
		}
		has(t, lines, " fleetmgr · What do you want to do?")
		has(t, lines, "╭ Commands")
		has(t, lines, "╭ Work on one host ")
		has(t, lines, "› Work on one host ›")
		has(t, lines, "  Show the status")
		has(t, lines, "fleetmgr host COMMAND")
		has(t, lines, "Commands")
		want := "↑↓ move · enter open · / filter · d hide docs · < > width · ? keys · q quit"
		if size[0] >= 100 {
			want = "↑↓ move · enter open · / filter · d hide docs · tab docs · pgup/pgdn scroll · < > width · ? keys · q quit"
		}
		if !strings.Contains(lines[len(lines)-1], want) {
			t.Errorf("key line: %q, want %q", lines[len(lines)-1], want)
		}
		if !m.View().AltScreen {
			t.Error("not on the alternate screen")
		}
		// A level down, the breadcrumb says where, and a command's guide shows.
		send(m, "enter")
		lines = screen(m)
		has(t, lines, " fleetmgr › host")
		has(t, lines, "› Check a host")
		has(t, lines, "╭ Check a host")
		has(t, lines, "fleetmgr host check [HOST]")
		has(t, lines, "Steps")
		has(t, lines, "enter run · esc back")
	}
}

func TestMenuNarrowShowsOnePanel(t *testing.T) {
	m := newTest(60, 20, Look{})
	send(m, "enter")
	lines := screen(m)
	if len(lines) != 20 {
		t.Errorf("%d lines", len(lines))
	}
	for _, l := range lines {
		if ansi.StringWidth(l) > 60 {
			t.Errorf("too wide: %q", l)
		}
	}
	has(t, lines, "╭ Commands")
	lacks(t, lines, "fleetmgr host check [HOST]")
	send(m, "tab")
	lines = screen(m)
	has(t, lines, "fleetmgr host check [HOST]")
	lacks(t, lines, "╭ Commands")
	send(m, "tab")
	has(t, screen(m), "╭ Commands")
}

func TestMenuMovesPastSections(t *testing.T) {
	m := newTest(80, 25, Look{})
	send(m, "down") // skips the "This machine" line
	if path(m) != "status" {
		t.Fatalf("at %q", path(m))
	}
	send(m, "down")
	if path(m) != "install" || !m.sel.group() {
		t.Fatalf("at %q", path(m))
	}
	send(m, "up", "up", "up")
	if path(m) != "host" {
		t.Fatalf("no wrap at the top: at %q", path(m))
	}
	send(m, "end")
	if path(m) != "install" {
		t.Fatalf("end: at %q", path(m))
	}
	send(m, "down")
	if path(m) != "install" {
		t.Fatalf("no wrap at the bottom: at %q", path(m))
	}
	send(m, "home")
	if path(m) != "host" {
		t.Fatalf("home: at %q", path(m))
	}
	send(m, "j", "j", "k")
	if path(m) != "status" {
		t.Fatalf("j/k: at %q", path(m))
	}
}

// Enter or → goes down a level, esc, ← or backspace back up, with the group
// left highlighted; h and l too.
func TestMenuWalksTheTree(t *testing.T) {
	m := newTest(100, 30, Look{})
	send(m, "right")
	if path(m) != "host check" || len(m.stack) != 1 {
		t.Fatalf("→: at %q, %d deep", path(m), len(m.stack))
	}
	send(m, "end", "enter")
	if path(m) != "host secret rotate" {
		t.Fatalf("at %q", path(m))
	}
	lines := screen(m)
	has(t, lines, " fleetmgr › host › secret")
	has(t, lines, "› Rotate a secret")
	lacks(t, lines, "Check a host")
	for _, back := range []string{"left", "backspace", "esc"} {
		m := newTest(100, 30, Look{})
		send(m, "enter", "end", "enter", back)
		if path(m) != "host secret" || len(m.stack) != 1 {
			t.Errorf("%s: at %q, %d deep", back, path(m), len(m.stack))
		}
		send(m, back)
		if path(m) != "host" || len(m.stack) != 0 || m.done {
			t.Errorf("%s again: at %q, %d deep, done %v", back, path(m), len(m.stack), m.done)
		}
		has(t, screen(m), " fleetmgr · What do you want to do?")
	}
	send(m, "h", "h")
	if path(m) != "host" || len(m.stack) != 0 {
		t.Errorf("h: at %q", path(m))
	}
	send(m, "l")
	if path(m) != "host check" {
		t.Errorf("l: at %q", path(m))
	}
	// A group that is a command too has that command first.
	m = newTest(100, 30, Look{})
	send(m, "end", "enter")
	lines = screen(m)
	has(t, lines, " fleetmgr › install")
	has(t, lines, "› Install a host")
	has(t, lines, "  Prepare an install")
}

func TestMenuEnterAndQuit(t *testing.T) {
	m := newTest(80, 25, Look{})
	send(m, "enter", "enter")
	if c, err := m.result(); err != nil || c.Node.Path != "host check" {
		t.Errorf("chose %+v, %v", c, err)
	}
	for _, k := range []string{"q", "esc", "ctrl+c"} {
		m := newTest(80, 25, Look{})
		_, cmd := m.Update(key(k))
		if _, err := m.result(); err != ErrCancelled || cmd == nil {
			t.Errorf("%s: err %v, cmd %v", k, err, cmd)
		}
	}
	// q quits from a level down too; esc only goes up.
	m = newTest(80, 25, Look{})
	send(m, "enter", "q")
	if _, err := m.result(); err != ErrCancelled || !m.done {
		t.Errorf("q a level down: %v", err)
	}
}

// The menu starts on the command it is given: a level down in its groups,
// the command rather than a group of the same path.
func TestMenuStartsWhereItWasLeft(t *testing.T) {
	for _, tc := range []struct{ start, at, crumbs string }{
		{"host secret rotate", "host secret rotate", " fleetmgr › host › secret"},
		{"install", "install", " fleetmgr › install"},
		{"status", "status", " fleetmgr · What"},
		{"gone", "host", " fleetmgr · What"},
	} {
		m := newMenu("What do you want to do?", testTree(), tc.start, Look{})
		m.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
		if path(m) != tc.at || (tc.start == "install" && m.sel.group()) {
			t.Errorf("%s: at %q", tc.start, path(m))
		}
		has(t, screen(m), tc.crumbs)
	}
}

// / filters every command of the tree by its path or its title, whatever
// level the menu is at, and shows each match by its title.
func TestMenuFilter(t *testing.T) {
	m := newTest(80, 25, Look{})
	send(m, "/")
	typeText(m, "secret")
	lines := screen(m)
	has(t, lines, "filter: secret▏ · esc clear")
	has(t, lines, "› Add or change a host")
	has(t, lines, "  Rotate a secret")
	lacks(t, lines, "Check a host")
	lacks(t, lines, "Show the status")
	lacks(t, lines, "Hosts")
	if path(m) != "host set" {
		t.Errorf("the highlight did not move to the first match: %q", path(m))
	}
	// The path matches, the title too, and case does not matter.
	send(m, "backspace", "backspace", "backspace", "backspace", "backspace", "backspace")
	typeText(m, "HOST CH")
	has(t, screen(m), "› Check a host")
	lacks(t, screen(m), "Rotate")
	send(m, "backspace", "backspace", "backspace", "backspace", "backspace", "backspace", "backspace")
	typeText(m, "the status")
	has(t, screen(m), "› Show the status")
	// q is text while filtering.
	send(m, "esc")
	if m.done || m.filter != "" {
		t.Fatalf("esc did not clear the filter: %+v", m)
	}
	has(t, screen(m), "This machine")
	send(m, "/")
	typeText(m, "rotate")
	send(m, "enter")
	if c, err := m.result(); err != nil || c.Node.Path != "host secret rotate" {
		t.Errorf("chose %+v, %v", c, err)
	}
	m = newTest(80, 25, Look{})
	send(m, "/")
	typeText(m, "q")
	if m.done {
		t.Error("q quit while filtering")
	}
	send(m, "esc", "esc")
	if _, err := m.result(); err != ErrCancelled {
		t.Errorf("second esc: %v", err)
	}
	m = newTest(80, 25, Look{})
	send(m, "/")
	typeText(m, "zzz")
	has(t, screen(m), "no match")
}

// An unfinished run is a shortcut at the top: the filter leaves it out, and
// the menu never starts on it.
func TestMenuShortcuts(t *testing.T) {
	tree := testTree()
	again := &MenuNode{Section: "Unfinished", Name: "host check", Label: "Go on: Check a host, nas", Path: "host check",
		Guide: Guide{Usage: "fleetmgr host check [HOST]"}, Shortcut: true}
	m := newMenu("What do you want to do?", append([]*MenuNode{again}, tree...), "", Look{})
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
	lines := screen(m)
	has(t, lines, " Unfinished")
	has(t, lines, "› Go on: Check a host, nas")
	send(m, "/")
	typeText(m, "check")
	if rows := m.rows(); len(rows) != 1 || rows[0].Shortcut {
		t.Errorf("filter: %+v", rows)
	}
	m = newMenu("What do you want to do?", append([]*MenuNode{again}, tree...), "host check", Look{})
	if m.sel == again || len(m.stack) != 1 {
		t.Errorf("started on the shortcut")
	}
}

// x on a row that can be forgotten asks, and y takes the row out of the
// menu: its section passes to the row after it, which is highlighted, and the
// key line says what was done until the next key.
func TestMenuForgetsARow(t *testing.T) {
	forgot := map[string]int{}
	forget := func(name string, err error) *Forget {
		return &Forget{Ask: "Forget the answers this run kept?", Do: func() (string, error) {
			if err != nil {
				return "", err
			}
			forgot[name]++
			return "Forgot the answers kept for " + name + ".", nil
		}}
	}
	nas := &MenuNode{Section: "Unfinished", Name: "host check", Label: "Go on: Check a host, nas", Path: "host check",
		Shortcut: true, Forget: forget("nas", nil)}
	pi := &MenuNode{Name: "host check", Label: "Go on: Check a host, pi1", Path: "host check",
		Shortcut: true, Forget: forget("pi1", nil)}
	m := newMenu("What do you want to do?", append([]*MenuNode{nas, pi}, testTree()...), "", Look{})
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
	if m.sel != nas {
		t.Fatalf("highlighted %q", path(m))
	}
	has(t, screen(m), "x forget")

	send(m, "x")
	has(t, screen(m), "Forget the answers this run kept? y yes · any other key: no")
	send(m, "n")
	if len(forgot) != 0 || m.tree[0] != nas || m.asking != nil {
		t.Fatalf("n forgot: %v", forgot)
	}
	lacks(t, screen(m), "Forget the answers")

	send(m, "x", "y")
	if forgot["nas"] != 1 || m.tree[0] != pi || m.sel != pi || pi.Section != "Unfinished" {
		t.Fatalf("y: forgot %v, first row %q, section %q", forgot, m.tree[0].Label, pi.Section)
	}
	lines := screen(m)
	has(t, lines, " Unfinished")
	has(t, lines, "› Go on: Check a host, pi1")
	lacks(t, lines, "Go on: Check a host, nas")
	has(t, lines, "Forgot the answers kept for nas.")
	send(m, "down", "up")
	lacks(t, screen(m), "Forgot the answers")

	send(m, "delete", "y")
	lines = screen(m)
	if forgot["pi1"] != 1 || path(m) != "host" {
		t.Fatalf("delete: forgot %v, highlighted %q", forgot, path(m))
	}
	lacks(t, lines, " Unfinished")
	has(t, lines, " Hosts")

	// A row without Forget is not asked about.
	send(m, "x")
	if m.asking != nil {
		t.Error("x asked about a row that cannot be forgotten")
	}
	lacks(t, screen(m), "x forget")
}

// When forgetting fails, the row stays and the key line says why.
func TestMenuForgetFails(t *testing.T) {
	bad := &MenuNode{Section: "Unfinished", Name: "host check", Label: "Go on: Check a host, nas", Path: "host check", Shortcut: true,
		Forget: &Forget{Ask: "Forget?", Do: func() (string, error) { return "", fmt.Errorf("permission denied") }}}
	m := newMenu("What do you want to do?", append([]*MenuNode{bad}, testTree()...), "", Look{})
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
	send(m, "x", "y")
	if m.tree[0] != bad || m.sel != bad {
		t.Fatal("the row went")
	}
	has(t, screen(m), "Could not: permission denied")
}

func TestMenuGuideScrolls(t *testing.T) {
	m := newTest(80, 25, Look{})
	send(m, "enter")
	lines := screen(m)
	has(t, lines, "Step number 1")
	has(t, lines, "↓ more (pgdn)")
	lacks(t, lines, "↑ (pgup)")
	send(m, "pgdown")
	lines = screen(m)
	lacks(t, lines, "Step number 1\n")
	has(t, lines, "↑ (pgup)")
	if m.scroll == 0 {
		t.Fatal("did not scroll")
	}
	send(m, "pgdown", "pgdown", "pgdown", "pgdown", "pgdown")
	lines = screen(m)
	has(t, lines, "Step number 12")
	lacks(t, lines, "↓ more")
	// Another command starts at the top.
	send(m, "down")
	if m.scroll != 0 {
		t.Errorf("scroll %d after changing command", m.scroll)
	}
	// In the guide, the arrows scroll it.
	send(m, "up", "tab", "down")
	if m.scroll != 1 || path(m) != "host check" {
		t.Errorf("scroll %d, at %q", m.scroll, path(m))
	}
}

func TestMenuLongTitles(t *testing.T) {
	m := newTest(80, 25, Look{})
	send(m, "enter")
	lines := screen(m)
	has(t, lines, "  Add or change a host secret tha…")
	lacks(t, lines, "Add or change a host secret that has")
	send(m, "down")
	has(t, screen(m), "╭ Add or change a host secret that has a … ╮")
	wide := newTest(120, 30, Look{})
	send(wide, "enter", "down")
	has(t, screen(wide), "╭ Add or change a host secret that has a long title ─")
}

func TestMenuLooks(t *testing.T) {
	console := newTest(80, 25, Look{Console: true})
	has(t, screen(console), "> Work on one host >")
	send(console, "enter")
	lines := screen(console)
	has(t, lines, " fleetmgr > host")
	has(t, lines, "┌ Commands")
	lacks(t, lines, "╭")
	has(t, lines, "> Check a host")
	has(t, lines, "up/down move | enter run | esc back | / filter | d hide docs | ? keys | q quit")
	has(t, lines, "v more (pgdn)")
	has(t, lines, "  Add or change a host secret t...")
	for _, l := range lines {
		for _, r := range l {
			if r > 0x7f && !strings.ContainsRune("┌┐└┘─│", r) {
				t.Errorf("non-ASCII %q on the console: %q", r, l)
			}
		}
	}
	rich := screen(newTest(80, 25, Look{}))
	has(t, rich, "╭")
}

func TestMenuHighlightBar(t *testing.T) {
	bar := func(m *menuModel) string {
		for _, l := range strings.Split(m.View().Content, "\n") {
			if strings.Contains(ansi.Strip(l), "› Work on one host ›") {
				return l
			}
		}
		t.Fatal("no highlighted row")
		return ""
	}
	m := newTest(80, 25, Look{})
	if l := bar(m); !strings.Contains(l, "48;5;238") {
		t.Errorf("dark bar missing: %q", l)
	}
	m.Update(tea.BackgroundColorMsg{Color: lightColour{}})
	if l := bar(m); !strings.Contains(l, "48;5;252") {
		t.Errorf("light bar missing: %q", l)
	}
	// FLEETMGR_THEME wins over the answer.
	m = newTest(80, 25, Look{Theme: "dark"})
	m.Update(tea.BackgroundColorMsg{Color: lightColour{}})
	if l := bar(m); !strings.Contains(l, "48;5;238") {
		t.Errorf("FLEETMGR_THEME ignored: %q", l)
	}
}

type lightColour struct{}

func (lightColour) RGBA() (r, g, b, a uint32) { return 0xffff, 0xffff, 0xffff, 0xffff }

func TestMenuWithoutTerminal(t *testing.T) {
	u := NewWith(&bytes.Buffer{}, nil)
	if _, err := u.Menu("x", testTree(), ""); err != ErrNoTerminal {
		t.Errorf("got %v", err)
	}
}

// d hides the docs, and the commands then fill the screen, titles whole; d
// shows them again.
func TestMenuHidesAndShowsTheDocs(t *testing.T) {
	m := newTest(120, 30, Look{})
	send(m, "enter")
	long := "Add or change a host secret that has a long title"
	m.prefs.ListWidth = 28
	m.settle()
	lacks(t, screen(m), long)
	send(m, "d")
	lines := screen(m)
	has(t, lines, long)
	lacks(t, lines, "fleetmgr host check [HOST]")
	has(t, lines, "d show docs")
	lacks(t, lines, "tab docs")
	if !m.prefs.DocsHidden {
		t.Error("hiding the docs is not kept")
	}
	send(m, "tab")
	if m.guideFocus {
		t.Error("tab moved into hidden docs")
	}
	send(m, "d")
	has(t, screen(m), "fleetmgr host check [HOST]")
}

// < and > narrow and widen the commands panel, within what leaves the docs
// room; = fits it to the longest row.
func TestMenuResizesTheCommandsPanel(t *testing.T) {
	m := newTest(120, 30, Look{})
	send(m, "enter")
	start := m.geometry().left
	send(m, ">")
	if got := m.geometry().left; got != start+4 {
		t.Errorf("> made it %d, want %d", got, start+4)
	}
	send(m, "<", "<")
	if got := m.geometry().left; got != start-4 {
		t.Errorf("< < made it %d, want %d", got, start-4)
	}
	for i := 0; i < 40; i++ {
		send(m, "<")
	}
	if got := m.geometry().left; got != minListWidth {
		t.Errorf("narrowest is %d, want %d", got, minListWidth)
	}
	for i := 0; i < 40; i++ {
		send(m, ">")
	}
	if got := m.geometry(); got.right != minDocsWidth {
		t.Errorf("widest leaves the docs %d, want %d", got.right, minDocsWidth)
	}
	send(m, "=")
	has(t, screen(m), "Add or change a host secret that has a long title")
	for _, l := range screen(m) {
		if w := ansi.StringWidth(l); w > 120 {
			t.Errorf("a line is %d wide: %q", w, l)
		}
	}
}

// ? covers the screen with every key; any key goes back.
func TestMenuListsItsKeys(t *testing.T) {
	m := newTest(100, 30, Look{})
	send(m, "?")
	lines := screen(m)
	has(t, lines, "Keys")
	has(t, lines, "fit the commands panel to its longest row")
	has(t, lines, "back up to the group above")
	has(t, lines, "any key: back")
	send(m, "x")
	lacks(t, screen(m), "any key: back")
	if m.done {
		t.Error("closing the keys did something else")
	}
}

// The key line fits, dropping the least needed keys first; ? and q stay.
func TestMenuKeyLineFits(t *testing.T) {
	for _, w := range []int{72, 80, 100, 140} {
		m := newTest(w, 30, Look{})
		last := screen(m)[29]
		if ansi.StringWidth(last) > w || !strings.Contains(last, "? keys") || !strings.Contains(last, "q quit") {
			t.Errorf("at %d: %q", w, last)
		}
	}
}

// The layout is kept between runs.
func TestMenuPrefsAreKept(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	if p := LoadMenuPrefs(); p != (MenuPrefs{}) {
		t.Errorf("nothing kept yet, but %+v", p)
	}
	MenuPrefs{ListWidth: 52, DocsHidden: true}.Save()
	if p := LoadMenuPrefs(); p != (MenuPrefs{ListWidth: 52, DocsHidden: true}) {
		t.Errorf("read back %+v", p)
	}
	MenuPrefs{}.Save()
	if p := LoadMenuPrefs(); p != (MenuPrefs{}) {
		t.Errorf("reset read back %+v", p)
	}
}
