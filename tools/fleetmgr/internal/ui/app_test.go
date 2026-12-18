package ui

import (
	"bytes"
	"strings"
	"testing"
)

// testApp is the program the tests draw for.
var testApp = App{Name: "fleetmgr", FullOutput: "--verbose"}

// newTestMenu is newMenu, for testApp.
func newTestMenu(title string, tree []*MenuNode, start string, look Look) *menuModel {
	m := newMenu(title, tree, start, look)
	m.name = testApp.Name
	return m
}

// A UI for no program in particular names none, and no flag.
func TestTheZeroAppNamesNothing(t *testing.T) {
	var out bytes.Buffer
	u := NewWith(&out, nil)
	u.Header("Check")
	u.Output("a\nb\nc", 2)
	if want := "Check\n\n      … 1 earlier lines\n        b\n        c\n"; out.String() != want {
		t.Errorf("got %q\nwant %q", out.String(), want)
	}
	m := newMenu("What do you want to do?", testTree(), "host check", Look{})
	if got := m.crumbs(); got != " host" {
		t.Errorf("crumbs %q", got)
	}
	m.stack = nil
	if got := m.crumbs(); got != " What do you want to do?" {
		t.Errorf("crumbs at the top %q", got)
	}
	if p := LoadMenuPrefs(""); p != (MenuPrefs{}) {
		t.Errorf("no folder, but %+v", p)
	}
	MenuPrefs{ListWidth: 52}.Save("") // keeps nothing, and does not fail
	if !strings.Contains(App{Name: "x"}.title("·", "t"), "x · t") {
		t.Error("a named App's title")
	}
}
