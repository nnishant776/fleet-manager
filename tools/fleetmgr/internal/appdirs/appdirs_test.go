package appdirs

import (
	"path/filepath"
	"testing"
)

func TestTheFoldersFollowXDGAndFallBackUnderHome(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", "/state")
	t.Setenv("XDG_DATA_HOME", "/data")
	if d, err := State(); err != nil || d != "/state/fleet" {
		t.Errorf("State = %q, %v", d, err)
	}
	if d, err := Data(); err != nil || d != "/data/fleet" {
		t.Errorf("Data = %q, %v", d, err)
	}
	// Unset, or not absolute: under the home folder.
	home := t.TempDir()
	t.Setenv("HOME", home)
	for _, v := range []string{"", "relative"} {
		t.Setenv("XDG_STATE_HOME", v)
		t.Setenv("XDG_DATA_HOME", v)
		if d, _ := State(); d != filepath.Join(home, ".local", "state", "fleet") {
			t.Errorf("XDG_STATE_HOME=%q: State = %q", v, d)
		}
		if d, _ := Data(); d != filepath.Join(home, ".local", "share", "fleet") {
			t.Errorf("XDG_DATA_HOME=%q: Data = %q", v, d)
		}
	}
}
