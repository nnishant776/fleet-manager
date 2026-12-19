package ui

import (
	"strings"

	"charm.land/lipgloss/v2"
)

// Pause asks for nothing but a decision to go on: an empty line is back; q or
// quit is not. Anything else is taken as back.
func (self *UI) Pause(prompt string) (back bool, err error) {
	if !self.tty {
		return false, ErrNoTerminal
	}
	_, _ = lipgloss.Fprint(self.out, self.dim.Render(prompt)+" ")
	line, err := self.readLine()
	if err != nil {
		return false, err
	}
	switch strings.ToLower(strings.TrimSpace(line)) {
	case "q", "quit":
		return false, nil
	}
	return true, nil
}
