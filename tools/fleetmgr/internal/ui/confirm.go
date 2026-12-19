package ui

import (
	"fmt"
	"maps"
	"strconv"
	"strings"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

// The confirmation: before a command runs from the menu, the command line its
// options make and the steps it will take; then Run, or Back to the options.

type confirmModel struct {
	form    *formModel
	answers map[string]string
	line    string
	plan    *Plan // nil while it is worked out
	back    bool  // Back has the focus, not Run
	top     int   // the first line in view
}

// confirmOpen opens the confirmation for the form's values, and has the
// plan worked out.
func (self *menuModel) confirmOpen() tea.Cmd {
	f := self.form
	c := &confirmModel{form: f, answers: f.answers()}
	c.line = f.form.Line(c.answers)
	self.confirm = c
	id, given, form := f.id, maps.Clone(f.given), f.form
	return func() tea.Msg { return planMsg{id: id, plan: form.Plan(given)} }
}

func (self *menuModel) confirmKey(k string) tea.Cmd {
	c := self.confirm
	switch k {
	case "ctrl+c", "q":
		return self.quit()
	case "esc", "n", "b", "backspace":
		self.confirm = nil
	case "left", "right", "tab", "shift+tab", "h", "l":
		c.back = !c.back
	case "y", "r":
		c.back = false
		return self.confirmed()
	case "enter", " ", "space":
		if c.back {
			self.confirm = nil
			return nil
		}
		return self.confirmed()
	case "up", "k":
		c.top = max(c.top-1, 0)
	case "down", "j":
		c.top++
	case "pgup", "ctrl+u":
		c.top = max(c.top-self.height/2, 0)
	case "pgdown", "ctrl+d":
		c.top += self.height / 2
	}
	return nil
}

func (self *menuModel) confirmed() tea.Cmd {
	c := self.confirm
	self.choice = &MenuChoice{Node: c.form.node, Answers: c.answers}
	self.done = true
	return tea.Quit
}

// confirmLines is what the confirmation says, before its buttons.
func (self *menuModel) confirmLines(w int) []string {
	c := self.confirm
	bold := lipgloss.NewStyle().Bold(true)
	dim := lipgloss.NewStyle().Foreground(Dim)
	accent := lipgloss.NewStyle().Foreground(self.look.Accent()).Bold(true)
	hang := func(first, rest, text string) []string {
		var out []string
		for n, l := range wrap(text, max(w-ansi.StringWidth(first), 1)) {
			if n == 0 {
				out = append(out, first+l)
			} else {
				out = append(out, rest+l)
			}
		}
		return out
	}
	lines := []string{"", " " + bold.Render("This runs")}
	for n, l := range wrap(c.line, max(w-6, 1)) {
		if n == 0 {
			lines = append(lines, "   "+accent.Render("$")+" "+l)
		} else {
			lines = append(lines, "     "+l)
		}
	}
	lines = append(lines, "", " "+bold.Render("Its steps"))
	if c.plan == nil {
		return append(lines, dim.Render("   working them out"+self.look.Glyphs().Ellipsis))
	}
	digits := len(strconv.Itoa(len(c.plan.Steps)))
	for n, s := range c.plan.Steps {
		lead := fmt.Sprintf("   %*d ", digits, n+1)
		lines = append(lines, hang(lead, strings.Repeat(" ", len(lead)), s)...)
	}
	if len(c.plan.Steps) == 0 {
		lines = append(lines, dim.Render("   none"))
	}
	if len(c.plan.Asks) > 0 {
		lines = append(lines, "")
		for _, l := range hang(" ", " ", "It asks as it runs for: "+strings.Join(c.plan.Asks, "; ")+".") {
			lines = append(lines, dim.Render(l))
		}
	}
	if c.plan.Note != "" {
		lines = append(lines, "")
		for _, l := range hang(" ", " ", c.plan.Note) {
			lines = append(lines, dim.Render(l))
		}
	}
	return lines
}

func (self *menuModel) renderConfirm() string {
	c := self.confirm
	bold := lipgloss.NewStyle().Bold(true)
	dim := lipgloss.NewStyle().Foreground(Dim)
	h := max(self.height-2, 5)
	iw := max(self.width-2, 1)
	all := self.confirmLines(iw)
	// The buttons stay at the bottom of the panel; what is above scrolls.
	room := max(h-2-2, 1)
	c.top = min(c.top, max(len(all)-room, 0))
	body := append([]string(nil), all[c.top:min(c.top+room, len(all))]...)
	for len(body) < room {
		body = append(body, "")
	}
	button := func(label string, focused bool) string {
		if focused {
			return self.look.Highlight(self.dark()).Render(" " + label + " ")
		}
		return "[" + label + "]"
	}
	body = append(body, "", "   "+button("Run", !c.back)+"   "+button("Back", c.back))
	lines := []string{bold.Render(padRight(ansi.Truncate(self.formCrumbs(), self.width, ""), self.width))}
	lines = append(lines, self.panel("Run "+c.form.node.Label+"?", body, self.width, h, true)...)
	act := "enter run"
	if c.back {
		act = "enter back"
	}
	hints := []hint{{act, 0}, {self.ascii("← →", "left/right") + " choose", 1}, {"y run", 3}, {"esc back", 0}}
	if len(all) > room {
		hints = append(hints, hint{"pgup/pgdn scroll", 2})
	}
	hints = append(hints, hint{"q quit", 0})
	lines = append(lines, dim.Render(padRight(self.fitHints(hints), self.width)))
	return self.finish(lines)
}
