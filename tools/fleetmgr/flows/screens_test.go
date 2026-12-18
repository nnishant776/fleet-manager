package flows

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"

	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/termsvg"
)

// The pictures in the guide are the ones the menu draws. The package's build
// has only tools/fleetmgr, not the guide; there the docs check sees to them.
func TestScreensAreCurrent(t *testing.T) {
	top := filepath.Join("..", "..", "..")
	if _, err := os.Stat(filepath.Join(top, GuideDir, "SUMMARY.md")); err != nil {
		t.Skip("the guide is not here")
	}
	changed, gone := stale(filepath.Join(top, ScreenDir), screenFiles(), ".svg")
	if len(changed) > 0 || len(gone) > 0 {
		t.Errorf("the pictures are out of date (to write: %v, to remove: %v): run `go run . docs --yes` in tools/fleetmgr and commit them",
			changed, gone)
	}
}

// Each picture shows what the tour in the fleetmgr chapter says it does, so
// a change to the menu that leads its keys elsewhere fails here.
func TestScreensShowWhatTheTourSays(t *testing.T) {
	want := map[string][]string{
		"menu":            {"What do you want to do?", "› Work on a host ›", "fleetmgr host sync"},
		"menu-search":     {"› Sync a host now", "filter: sync", "fleetmgr host sync [HOST]"},
		"host-sync-hosts": {"fleetmgr › host › sync", "╭ Which host?", "› desk1", "laptop3", "pi1", "A host of the configuration"},
		"host-sync":       {"› host*     desk1", "address*  desk1 (default)", "$ fleetmgr host sync desk1 --flake /etc/nixos"},
		"host-sync-run":   {"Run Sync a host now?", "$ fleetmgr host sync desk1 --flake /etc/nixos", "Reach desk1", "Check what it runs now"},
	}
	for _, s := range screenShots() {
		name := strings.TrimSuffix(strings.TrimSuffix(s.file, ".svg"), "-"+s.palette.Name)
		text := ansi.Strip(s.frame)
		for _, w := range want[name] {
			if !strings.Contains(text, w) {
				t.Errorf("%s lacks %q:\n%s", s.file, w, text)
			}
		}
	}
}

// The pictures read nothing of the machine they are drawn on: the same with a
// configuration in the environment, a layout and unfinished runs kept, and
// from another directory.
func TestScreensReadNothingOfThisMachine(t *testing.T) {
	before := screenFiles()
	state := t.TempDir()
	if err := os.MkdirAll(filepath.Join(state, "fleet", "runs"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(state, "fleet", "menu"), []byte("list-width 30\ndocs hidden\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("XDG_STATE_HOME", state)
	t.Setenv("FLEETMGR_FLAKE", "/srv/elsewhere")
	t.Chdir(t.TempDir())
	after := screenFiles()
	for name, svg := range before {
		if after[name] != svg {
			t.Errorf("%s changes with the machine", name)
		}
	}
	home, _ := os.UserHomeDir()
	for name, svg := range after {
		if home != "" && strings.Contains(svg, home) {
			t.Errorf("%s shows the home directory", name)
		}
	}
}

// Every colour of text in the pictures can be read on its background: a
// contrast of at least 4.5:1, WCAG's AA for text.
func TestScreensAreReadable(t *testing.T) {
	for _, s := range screenShots() {
		for _, p := range termsvg.Pairs(s.frame, s.palette) {
			if p.Ratio < 4.5 {
				t.Errorf("%s: %s on %s is %.2f:1, as in %q", s.file, p.FG, p.BG, p.Ratio, p.Sample)
			}
		}
	}
}
