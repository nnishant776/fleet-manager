package ui

import (
	"fmt"
	"image/color"
	"io"
	"os"
	"strings"
	"time"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/charmbracelet/x/term"
)

// detectFancy says whether out gets the decorated output: it is a terminal
// and neither NO_COLOR nor the variable plainEnv names is set (or they are
// empty).
func detectFancy(out io.Writer, getenv func(string) string, plainEnv string) bool {
	f, ok := out.(*os.File)
	if !ok || !term.IsTerminal(f.Fd()) {
		return false
	}
	return getenv("NO_COLOR") == "" && (plainEnv == "" || getenv(plainEnv) == "")
}

// NewFancy returns a UI that draws the decorated output into out at the given
// width with the given look, whatever out is, with the colour codes left in;
// for tests. now is its clock (time.Now when nil).
func NewFancy(out io.Writer, look Look, width int, now func() time.Time) *UI {
	u := NewWith(out, nil)
	u.look, u.fancy, u.width, u.raw = look, true, width, true
	if now != nil {
		u.now = now
	}
	return u
}

// termWidth is the width to draw at: the terminal's, at most 100; 80 when
// unknown.
func (self *UI) termWidth() int {
	if self.width > 0 {
		return self.width
	}
	if f, ok := self.out.(*os.File); ok {
		if w, _, err := term.GetSize(f.Fd()); err == nil && w > 0 {
			return min(w, 100)
		}
	}
	return 80
}

// stepRec is what the summary remembers of a step.
type stepRec struct {
	n       int
	title   string
	status  string // "" until the step ends
	started time.Time
	took    time.Duration
}

// Plan tells the UI the titles of all the steps before the first starts, so
// that the summary can name those a run never reached.
func (self *UI) Plan(titles []string) {
	self.steps = self.steps[:0]
	for i, t := range titles {
		self.steps = append(self.steps, stepRec{n: i + 1, title: t})
	}
}

func (self *UI) recordStep(n, total int, title string) {
	for len(self.steps) < total {
		self.steps = append(self.steps, stepRec{n: len(self.steps) + 1})
	}
	if n >= 1 && n <= len(self.steps) {
		self.steps[n-1].title = title
		self.steps[n-1].started = self.now()
		self.steps[n-1].status = ""
		self.cur = n - 1
		self.open = true
	}
}

// StepEnd ends the step that was started last, with status "ok", "failed",
// "skipped", "stopped" or "interrupted". On a terminal a step that took a
// second or more says so.
func (self *UI) StepEnd(status string) {
	if !self.open || self.cur >= len(self.steps) {
		return
	}
	self.open = false
	s := &self.steps[self.cur]
	s.status = status
	s.took = self.now().Sub(s.started)
	if self.fancy && s.took >= time.Second {
		self.println(Indent + self.dim.Render(fmt.Sprintf("took %.1fs", s.took.Seconds())))
	}
}

// Summary closes a run on a terminal with a box listing every step. outcome
// is "done", "failed", "stopped" or "interrupted"; err is the run's error, if
// any. Nothing is printed when the output is plain.
func (self *UI) Summary(outcome string, err error) {
	if !self.fancy {
		return
	}
	g := self.look.Glyphs()
	b := g.Border
	var col color.Color
	var word string
	switch outcome {
	case "done":
		col, word = Good, "Done"
	case "failed":
		col, word = Bad, "Failed"
	case "stopped":
		col, word = Warn, "Stopped"
	default:
		col, word = Warn, "Interrupted"
	}
	edge := lipgloss.NewStyle().Foreground(col)
	w := self.termWidth()
	iw := max(w-2, 0)

	heading := " " + word + " · " + self.title0 + " · " + fmt.Sprintf("%.1fs", self.now().Sub(self.started).Seconds())
	for _, t := range self.tags {
		heading += " · " + t
	}
	heading += " "
	heading = ansi.Truncate(heading, max(w-4, 0), g.Ellipsis)
	fill := max(iw-ansi.StringWidth(heading)-1, 0)
	self.println(edge.Render(b.TopLeft+b.Top) + lipgloss.NewStyle().Bold(true).Foreground(col).Render(heading) + edge.Render(strings.Repeat(b.Top, fill)+b.TopRight))

	for _, s := range self.steps {
		var glyph, right string
		style := self.dim
		switch s.status {
		case "ok":
			glyph, style = g.Ok, self.good
		case "failed":
			glyph, style = g.Fail, self.bad
		case "skipped":
			glyph, right = g.Skip, "skipped"
		case "stopped", "interrupted":
			glyph, style = g.Skip, self.warn
		default:
			glyph, right = g.Skip, "not run"
		}
		if right == "" && s.took >= 100*time.Millisecond {
			right = fmt.Sprintf("%.1fs", s.took.Seconds())
		}
		prefix := " " + style.Render(glyph) + " " + fmt.Sprintf("%d", s.n) + "  "
		room := max(iw-ansi.StringWidth(prefix)-ansi.StringWidth(right)-2, 0)
		title := s.title
		if ansi.StringWidth(title) > room {
			title = ansi.Truncate(title, room, g.Ellipsis)
		}
		gap := max(iw-ansi.StringWidth(prefix)-ansi.StringWidth(title)-ansi.StringWidth(right)-1, 0)
		line := prefix + title + strings.Repeat(" ", gap) + self.dim.Render(right) + " "
		self.println(edge.Render(b.Left) + line + edge.Render(b.Right))
	}
	self.println(edge.Render(b.BottomLeft + strings.Repeat(b.Bottom, iw) + b.BottomRight))
}
