package ui

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/fsx"
)

// MenuPrefs are how the menu was last laid out: the commands panel's width,
// and whether the docs panel is hidden. They are kept between runs in the
// file menu of the App's state folder, a line each.
type MenuPrefs struct {
	ListWidth  int  // the commands panel's outer width; 0 sizes it by itself
	DocsHidden bool // the docs panel is hidden, and the commands fill the screen
}

// menuPrefsPath is the file in dir; none when there is no folder.
func menuPrefsPath(dir string) string {
	if dir == "" {
		return ""
	}
	return filepath.Join(dir, "menu")
}

// LoadMenuPrefs reads the layout kept in dir; anything missing or unreadable
// is the default.
func LoadMenuPrefs(dir string) MenuPrefs {
	var p MenuPrefs
	path := menuPrefsPath(dir)
	if path == "" {
		return p
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return p
	}
	for _, line := range strings.Split(string(data), "\n") {
		f := strings.Fields(line)
		if len(f) != 2 {
			continue
		}
		switch f[0] {
		case "list-width":
			if n, err := strconv.Atoi(f[1]); err == nil && n > 0 {
				p.ListWidth = n
			}
		case "docs":
			p.DocsHidden = f[1] == "hidden"
		}
	}
	return p
}

// Save keeps the layout in dir for the next run. A layout that cannot be
// kept is no reason to fail, so errors are dropped.
func (self MenuPrefs) Save(dir string) {
	path := menuPrefsPath(dir)
	if path == "" {
		return
	}
	docs := "shown"
	if self.DocsHidden {
		docs = "hidden"
	}
	data := "list-width " + strconv.Itoa(self.ListWidth) + "\ndocs " + docs + "\n"
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return
	}
	_ = fsx.WriteFile(path, []byte(data), 0o600)
}
