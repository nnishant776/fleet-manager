package ui

import (
	tea "charm.land/bubbletea/v2"
)

// Screen is the menu as it looks after the keys given, for the book's
// pictures: the frame a terminal of width×height would show, with its colours
// as escape codes. look says how to draw, its Theme light or dark; the kept
// layout (MenuPrefs) is left out, so the panels have their first widths. The
// keys are named as key names them, such as "enter", "down" or "/", and
// what each starts, such as working out an option's values, runs to its end
// before the next.
func Screen(app App, title string, tree []*MenuNode, look Look, width, height int, keys []string) string {
	m := newMenu(title, tree, "", look)
	m.name = app.Name
	m.Update(tea.WindowSizeMsg{Width: width, Height: height})
	drive(m, keys...)
	return m.View().Content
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

// runCmd runs what the menu asked for and gives it the answer, as the
// program would; anything else, such as quitting, is left undone.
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

// key is the key press a name stands for: "enter", "down", "esc" and the
// like, or the one character typed.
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
