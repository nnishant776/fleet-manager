package ui

import (
	"errors"
	"regexp"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

// fakeForm stands in for a flow's options: the address follows the host,
// pin-file applies only to a software key, and the line is written the way
// the engine writes one.
type fakeForm struct {
	start      map[string]string
	works      int
	choices    []string
	choicesErr error
	plans      int
}

func (f *fakeForm) Fields() []Field {
	return []Field{
		{Name: "flake", Flag: "--flake", Prompt: "Configuration flake", Help: "A checkout or a flake reference", Kind: ChooseField, Other: "Another: a checkout", Required: true, Always: true},
		{Name: "host", Flag: "-H, --host", Prompt: "Which host?", Help: "A host of the configuration", Required: true},
		{Name: "address", Flag: "--address", Prompt: "Address to reach it at", Required: true},
		{Name: "kind", Flag: "--kind", Prompt: "Kind of new key", Kind: RadioField, Options: []string{"hardware", "software"}, Required: true},
		{Name: "pin-file", Flag: "--pin-file", Prompt: "PIN file"},
		{Name: "disk", Flag: "--disk", Prompt: "Disks", Kind: ManyField},
		{Name: "sync", Flag: "--sync", Prompt: "Sync it afterwards?", Kind: SwitchField},
		{Name: "dry-run", Flag: "--dry-run", Prompt: "Only look?", Kind: SwitchField, Section: "Every command"},
	}
}

func (f *fakeForm) Start() map[string]string { return f.start }

func (f *fakeForm) Work(given map[string]string) []FieldState {
	f.works++
	var out []FieldState
	for _, fd := range f.Fields() {
		st := FieldState{Prompt: fd.Prompt, Help: fd.Help}
		switch fd.Name {
		case "flake":
			st.Default = "/etc/nixos"
		case "address":
			st.Default = given["host"]
			st.Prompt = "Address to reach " + given["host"] + " at"
		case "kind":
			st.Default = "hardware"
		case "pin-file":
			kind, ok := given["kind"]
			st.Hidden = !ok || kind != "software"
		case "sync":
			st.Default = "true"
		case "dry-run":
			st.Default = "false"
		}
		v, ok := given[fd.Name]
		if !ok {
			v = st.Default
		}
		if err := f.Check(fd.Name, v); err != nil {
			st.Err = err.Error()
		}
		out = append(out, st)
	}
	return out
}

var hostName = regexp.MustCompile(`^[a-z0-9-]+$`)

func (f *fakeForm) Check(name, v string) error {
	for _, fd := range f.Fields() {
		if fd.Name == name && fd.Required && v == "" {
			return errors.New(name + " must not be empty")
		}
	}
	if name == "host" && v != "" && !hostName.MatchString(v) {
		return errors.New(`host: "` + v + `" does not match ^[a-z0-9-]+$`)
	}
	return nil
}

func (f *fakeForm) Choices(string, map[string]string) ([]string, error) {
	return f.choices, f.choicesErr
}

func (f *fakeForm) Line(answers map[string]string) string {
	words := []string{"fleetmgr", "host", "check"}
	if h, ok := answers["host"]; ok {
		words = append(words, h)
	}
	for _, fd := range f.Fields() {
		v, ok := answers[fd.Name]
		switch {
		case !ok || fd.Name == "host":
		case fd.Kind == SwitchField && v == "true":
			words = append(words, fd.Flag)
		case fd.Kind == SwitchField:
			words = append(words, fd.Flag+"=false")
		case fd.Kind == ManyField:
			for _, l := range strings.Split(v, "\n") {
				words = append(words, fd.Flag, l)
			}
		default:
			if strings.Contains(v, " ") {
				v = "'" + v + "'"
			}
			words = append(words, strings.TrimPrefix(fd.Flag, "-H, "), v)
		}
	}
	return strings.Join(words, " ")
}

func (f *fakeForm) Plan(given map[string]string) Plan {
	f.plans++
	p := Plan{Steps: []string{"Reach " + given["host"], "Read its state"}}
	if given["kind"] == "software" {
		p.Asks = []string{"PIN for the new key"}
	}
	return p
}

// formTree is a tree whose host check has options.
func formTree(ff *fakeForm) []*MenuNode {
	check := &MenuNode{Name: "check", Label: "Check a host", Path: "host check", Form: ff,
		Guide: Guide{Usage: "fleetmgr host check [HOST]", About: []string{"Logs in to the host."}}}
	host := &MenuNode{Section: "Hosts", Name: "host", Label: "Work on one host", Path: "host", Children: []*MenuNode{check}}
	return []*MenuNode{host}
}

// drive presses keys and lets what they start run to its end, as the
// program would: the values worked out, a chooser's list.
func drive(m *menuModel, keys ...string) {
	for _, k := range keys {
		feed(m, key(k))
	}
}

func feed(m *menuModel, msg tea.Msg) {
	_, cmd := m.Update(msg)
	runCmd(m, cmd)
}

func runCmd(m *menuModel, cmd tea.Cmd) {
	if cmd == nil {
		return
	}
	switch msg := cmd().(type) {
	case workedMsg, choicesMsg, planMsg:
		feed(m, msg)
	case tea.BatchMsg:
		for _, c := range msg {
			runCmd(m, c)
		}
	}
}

func typeIn(m *menuModel, s string) {
	for _, r := range s {
		drive(m, string(r))
	}
}

// openForm opens host check's options at the given size.
func openForm(t *testing.T, ff *fakeForm, w, h int, look Look) *menuModel {
	t.Helper()
	m := newMenu("What do you want to do?", formTree(ff), "host check", look)
	m.Update(tea.WindowSizeMsg{Width: w, Height: h})
	drive(m, "enter")
	if m.form == nil {
		t.Fatal("the options did not open")
	}
	return m
}

// last is the line above the key line: the command.
func commandLine(m *menuModel) string {
	lines := screen(m)
	return strings.TrimSpace(lines[len(lines)-2])
}

func TestFormShowsEachOption(t *testing.T) {
	ff := &fakeForm{}
	m := openForm(t, ff, 100, 30, Look{})
	lines := screen(m)
	has(t, lines, " fleetmgr › host › check")
	has(t, lines, "╭ Check a host")
	has(t, lines, "› flake*    /etc/nixos (default) ▾")
	has(t, lines, "  host*     needed")
	has(t, lines, "  address*  needed")
	has(t, lines, "  kind*     (•) hardware  ( ) software")
	has(t, lines, "  disk      –")
	has(t, lines, "  sync      [x]")
	has(t, lines, " Every command")
	has(t, lines, "  dry-run   [ ]")
	has(t, lines, "Run · 2 values to fix first")
	lacks(t, lines, "pin-file")
	// The guide is the highlighted option's: its prompt, help, flag, default.
	has(t, lines, "╭ Configuration flake")
	has(t, lines, "A checkout or a flake reference")
	has(t, lines, "--flake")
	has(t, lines, "Enter opens the list to choose from.")
	has(t, lines, "Default: /etc/nixos")
	// The command, always: the flake goes in each time.
	if got := commandLine(m); got != "$ fleetmgr host check --flake /etc/nixos" {
		t.Errorf("command %q", got)
	}
	has(t, lines, "↑↓ move · enter choose · x default · r run · esc back")
	for _, l := range lines {
		if ansi.StringWidth(l) > 100 {
			t.Errorf("too wide: %q", l)
		}
	}
}

// Typing changes the line as it goes; what depends on the value is worked
// out once it is entered, not at each key.
func TestFormTyping(t *testing.T) {
	ff := &fakeForm{}
	m := openForm(t, ff, 100, 30, Look{})
	works := ff.works
	drive(m, "down", "enter")
	typeIn(m, "pi1")
	has(t, screen(m), "› host*     pi1 ")
	if got := commandLine(m); got != "$ fleetmgr host check pi1 --flake /etc/nixos" {
		t.Errorf("the line does not follow the typing: %q", got)
	}
	if ff.works != works {
		t.Errorf("worked out %d times while typing", ff.works-works)
	}
	has(t, screen(m), "enter done · esc undo")
	drive(m, "enter")
	if ff.works != works+1 {
		t.Errorf("worked out %d times for one value", ff.works-works)
	}
	lines := screen(m)
	has(t, lines, "› host*     pi1")
	has(t, lines, "  address*  pi1 (default)")
	has(t, lines, "  Run")
	lacks(t, lines, "to fix first")
	if got := commandLine(m); got != "$ fleetmgr host check pi1 --flake /etc/nixos" {
		t.Errorf("command %q", got)
	}
	// Esc while typing puts the value back.
	drive(m, "enter", "backspace", "backspace", "x", "esc")
	has(t, screen(m), "› host*     pi1")
	// The cursor moves; ctrl+u clears.
	drive(m, "enter", "home", "x", "enter")
	has(t, screen(m), "› host*     xpi1")
	drive(m, "enter", "ctrl+u")
	typeIn(m, "nas")
	drive(m, "enter")
	has(t, screen(m), "› host*     nas")
	// A pasted value is typed in whole, on one line.
	drive(m, "enter", "ctrl+u")
	feed(m, tea.PasteMsg{Content: "laptop3\n"})
	drive(m, "enter")
	has(t, screen(m), "› host*     laptop3")
	// The address given is a flag of its own; x puts its default back.
	drive(m, "down", "enter", "ctrl+u")
	typeIn(m, "192.0.2.10")
	drive(m, "enter")
	if got := commandLine(m); got != "$ fleetmgr host check laptop3 --flake /etc/nixos --address 192.0.2.10" {
		t.Errorf("command %q", got)
	}
	drive(m, "x")
	has(t, screen(m), "› address*  laptop3 (default)")
	if got := commandLine(m); got != "$ fleetmgr host check laptop3 --flake /etc/nixos" {
		t.Errorf("command %q", got)
	}
}

// A value that will not do is marked as it is typed, and Run waits for it.
func TestFormValidation(t *testing.T) {
	ff := &fakeForm{}
	m := openForm(t, ff, 100, 30, Look{})
	drive(m, "down", "enter")
	typeIn(m, "Pi 1")
	has(t, screen(m), "› host*   ✗ Pi 1")
	drive(m, "enter")
	lines := screen(m)
	has(t, lines, "› host*   ✗ Pi 1")
	has(t, lines, `✗ host: "Pi 1" does not match`)
	has(t, lines, "Run · 1 value to fix first")
	drive(m, "r", "end", "enter")
	if m.done {
		t.Fatal("ran with a value that will not do")
	}
	drive(m, "home", "down", "enter", "ctrl+u")
	typeIn(m, "pi1")
	drive(m, "enter", "r", "enter")
	c, err := m.result()
	if err != nil || c.Node.Path != "host check" {
		t.Fatalf("chose %+v, %v", c, err)
	}
	if want := map[string]string{"flake": "/etc/nixos", "host": "pi1"}; !equalMaps(c.Answers, want) {
		t.Errorf("answers %v, want %v", c.Answers, want)
	}
}

func equalMaps(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if b[k] != v {
			return false
		}
	}
	return true
}

// A switch is a checkbox; a fixed set is radio buttons; a field that applies
// only to one of them comes and goes with it.
func TestFormSwitchesAndRadioButtons(t *testing.T) {
	ff := &fakeForm{start: map[string]string{"host": "pi1"}}
	m := openForm(t, ff, 100, 30, Look{})
	drive(m, "down", "down", "down", "down", "down")
	has(t, screen(m), "› sync      [x]")
	has(t, screen(m), "space tick")
	drive(m, "space")
	has(t, screen(m), "› sync      [ ]")
	if got := commandLine(m); got != "$ fleetmgr host check pi1 --flake /etc/nixos --sync=false" {
		t.Errorf("command %q", got)
	}
	drive(m, "enter")
	has(t, screen(m), "› sync      [x]")
	if got := commandLine(m); got != "$ fleetmgr host check pi1 --flake /etc/nixos" {
		t.Errorf("command %q", got)
	}
	drive(m, "up", "up")
	has(t, screen(m), "› kind*     (•) hardware  ( ) software")
	drive(m, "right")
	lines := screen(m)
	has(t, lines, "› kind*     ( ) hardware  (•) software")
	has(t, lines, "  pin-file  –")
	if got := commandLine(m); got != "$ fleetmgr host check pi1 --flake /etc/nixos --kind software" {
		t.Errorf("command %q", got)
	}
	drive(m, "right")
	has(t, screen(m), "(•) software")
	drive(m, "space")
	has(t, screen(m), "(•) hardware")
	lacks(t, screen(m), "pin-file")
	drive(m, "l", "h")
	has(t, screen(m), "(•) hardware")
}

// A field of several values takes one a line.
func TestFormManyValues(t *testing.T) {
	ff := &fakeForm{start: map[string]string{"host": "pi1"}}
	m := openForm(t, ff, 100, 30, Look{})
	drive(m, "down", "down", "down", "down", "enter")
	typeIn(m, "main=/dev/sda")
	drive(m, "enter")
	typeIn(m, "data=/dev/sdb")
	has(t, screen(m), "enter next line · enter on an empty line: done")
	drive(m, "enter", "enter")
	lines := screen(m)
	has(t, lines, "› disk      main=/dev/sda")
	has(t, lines, "            data=/dev/sdb")
	if got := commandLine(m); got != "$ fleetmgr host check pi1 --flake /etc/nixos --disk main=/dev/sda --disk data=/dev/sdb" {
		t.Errorf("command %q", got)
	}
	// Backspace at the start of a line joins it to the one before.
	drive(m, "enter", "up", "backspace", "enter", "enter")
	lines = screen(m)
	has(t, lines, "› disk      main=/dev/sdadata=/dev/sdb")
}

// A chooser opens its list with enter, as the prompts offer it; its last row
// takes a typed value instead.
func TestFormChooser(t *testing.T) {
	ff := &fakeForm{choices: []string{"/etc/nixos", "inventory"}}
	m := openForm(t, ff, 100, 30, Look{})
	drive(m, "enter")
	lines := screen(m)
	has(t, lines, "╭ Configuration flake")
	has(t, lines, "› /etc/nixos")
	has(t, lines, "  inventory")
	has(t, lines, "  Another: a checkout")
	has(t, lines, "enter choose · esc back")
	drive(m, "down", "enter")
	has(t, screen(m), "› flake*    inventory ▾")
	if got := commandLine(m); got != "$ fleetmgr host check --flake inventory" {
		t.Errorf("command %q", got)
	}
	drive(m, "enter", "end", "enter")
	has(t, screen(m), "enter done · esc undo")
	drive(m, "ctrl+u")
	typeIn(m, "/home/me/fleet")
	drive(m, "enter")
	has(t, screen(m), "› flake*    /home/me/fleet ▾")
	// Esc closes the list and changes nothing.
	drive(m, "enter", "esc")
	has(t, screen(m), "› flake*    /home/me/fleet ▾")
	// When the list cannot be worked out, it says why, and a value can be
	// typed.
	ff.choicesErr = errors.New("listing hosts: no flake")
	ff.choices = nil
	drive(m, "enter")
	lines = screen(m)
	has(t, lines, "listing hosts: no flake")
	has(t, lines, "Another: a checkout")
}

// Esc goes back to the commands, with the command highlighted; its options
// are as they were left when it opens again.
func TestFormBackAndAgain(t *testing.T) {
	ff := &fakeForm{}
	m := openForm(t, ff, 100, 30, Look{})
	drive(m, "down", "enter")
	typeIn(m, "pi1")
	drive(m, "enter", "esc")
	if m.form != nil || path(m) != "host check" || m.done {
		t.Fatalf("esc: form %v, at %q", m.form != nil, path(m))
	}
	has(t, screen(m), "› Check a host")
	drive(m, "enter")
	has(t, screen(m), "› host*     pi1")
	drive(m, "q")
	if _, err := m.result(); err != ErrCancelled {
		t.Errorf("q: %v", err)
	}
}

// Values changed while they are worked out are worked out again after, and
// Run waits for that.
func TestFormWorksOutTheLatestValues(t *testing.T) {
	ff := &fakeForm{start: map[string]string{"host": "pi1"}}
	m := openForm(t, ff, 100, 30, Look{})
	_, first := m.Update(key("down"))
	runCmd(m, first)
	_, first = m.Update(key("enter"))
	runCmd(m, first)
	typeIn(m, "x")
	_, cmd := m.Update(key("enter")) // host is now pi1x; its Work is under way
	if !m.form.working || m.form.ready() {
		t.Fatalf("working %v, ready %v", m.form.working, m.form.ready())
	}
	has(t, screen(m), "Run · working out the defaults…")
	drive(m, "down", "down", "down", "down", "space") // a second change while it runs
	if !m.form.pending {
		t.Fatal("the second change is not pending")
	}
	runCmd(m, cmd)
	if !m.form.current() {
		t.Fatal("not current after the second Work")
	}
	has(t, screen(m), "  address*  pi1x (default)")
}

func TestFormLooks(t *testing.T) {
	ff := &fakeForm{start: map[string]string{"host": "pi1"}}
	m := openForm(t, ff, 80, 25, Look{Console: true})
	lines := screen(m)
	has(t, lines, " fleetmgr > host > check")
	has(t, lines, "> flake*    /etc/nixos (default) v")
	has(t, lines, "(*) hardware  ( ) software")
	for _, l := range lines {
		for _, r := range l {
			if r > 0x7f && !strings.ContainsRune("┌┐└┘─│", r) {
				t.Errorf("non-ASCII %q on the console: %q", r, l)
			}
		}
	}
	// Narrow, one panel at a time, the command still at the bottom.
	m = openForm(t, ff, 60, 24, Look{})
	lines = screen(m)
	has(t, lines, "╭ Check a host")
	lacks(t, lines, "Enter opens the list")
	if got := commandLine(m); got != "$ fleetmgr host check pi1 --flake /etc/nixos" {
		t.Errorf("command %q", got)
	}
	drive(m, "tab")
	has(t, screen(m), "Enter opens the list")
	// The keys list is the form's.
	drive(m, "tab", "?")
	has(t, screen(m), "put the value back to its default")
}

// A form opened with values, such as an unfinished run's answers, shows them
// as given; the switches fleetmgr itself was given too.
func TestFormStartsWithValues(t *testing.T) {
	ff := &fakeForm{start: map[string]string{"host": "nas", "dry-run": "true"}}
	m := openForm(t, ff, 100, 30, Look{})
	has(t, screen(m), "  dry-run   [x]")
	if got := commandLine(m); got != "$ fleetmgr host check nas --flake /etc/nixos --dry-run" {
		t.Errorf("command %q", got)
	}
}

// Run shows the command and its steps first; Run runs it, Back goes back to
// the options as they were.
func TestFormConfirmation(t *testing.T) {
	ff := &fakeForm{start: map[string]string{"host": "pi1"}}
	m := openForm(t, ff, 100, 30, Look{})
	drive(m, "down", "down", "down", "right", "end", "enter")
	if m.confirm == nil {
		t.Fatal("no confirmation")
	}
	lines := screen(m)
	has(t, lines, " fleetmgr › host › check")
	has(t, lines, "╭ Run Check a host?")
	has(t, lines, "This runs")
	has(t, lines, "$ fleetmgr host check pi1 --flake /etc/nixos --kind software")
	has(t, lines, "Its steps")
	has(t, lines, "1 Reach pi1")
	has(t, lines, "2 Read its state")
	has(t, lines, "It asks as it runs for: PIN for the new key.")
	has(t, lines, "asks before it changes anything.")
	has(t, lines, "enter run · ← → choose · y run · esc back · q quit")
	if m.done {
		t.Fatal("ran before it was confirmed")
	}
	// Back, to the options as they were.
	drive(m, "right")
	has(t, screen(m), "enter back")
	drive(m, "enter")
	if m.confirm != nil || m.form == nil || m.done {
		t.Fatalf("back: confirm %v, form %v", m.confirm != nil, m.form != nil)
	}
	has(t, screen(m), "(•) software")
	drive(m, "r", "esc")
	if m.confirm != nil || m.form == nil {
		t.Fatal("esc did not go back")
	}
	// Run.
	drive(m, "r", "left", "left", "enter")
	c, err := m.result()
	if err != nil || c.Node.Path != "host check" {
		t.Fatalf("chose %+v, %v", c, err)
	}
	if want := map[string]string{"flake": "/etc/nixos", "host": "pi1", "kind": "software"}; !equalMaps(c.Answers, want) {
		t.Errorf("answers %v, want %v", c.Answers, want)
	}
	// y runs at once.
	m = openForm(t, ff, 100, 30, Look{})
	drive(m, "r", "y")
	if _, err := m.result(); err != nil {
		t.Errorf("y: %v", err)
	}
}

// The steps are worked out in the background; the screen says so meanwhile.
func TestFormConfirmationWhileItsStepsAreWorkedOut(t *testing.T) {
	ff := &fakeForm{start: map[string]string{"host": "pi1"}}
	m := openForm(t, ff, 80, 25, Look{Console: true})
	_, cmd := m.Update(key("r"))
	lines := screen(m)
	has(t, lines, "working them out...")
	has(t, lines, "[Back]")
	for _, l := range lines {
		for _, r := range l {
			if r > 0x7f && !strings.ContainsRune("┌┐└┘─│", r) {
				t.Errorf("non-ASCII %q on the console: %q", r, l)
			}
		}
	}
	runCmd(m, cmd)
	has(t, screen(m), "1 Reach pi1")
	if ff.plans != 1 {
		t.Errorf("planned %d times", ff.plans)
	}
}
