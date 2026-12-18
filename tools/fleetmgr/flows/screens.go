package flows

import (
	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/engine"
	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/termsvg"
)

// ScreenDir is where the book's pictures of the menu live, from the top of
// the checkout.
const ScreenDir = GuideDir + "/" + screenSub

// screenSub is the pictures' directory in the guide.
const screenSub = "screens"

// screen is one picture of the menu: its name, what it shows, the height of
// the terminal it shows, in lines, and the keys that lead to it from the top
// of the menu. Every picture is screenWidth columns wide; each is only as
// high as what it shows needs, and at least 16 lines, below which the menu
// leaves out the panel on the right.
type screen struct {
	name, title string
	height      int
	keys        []string
}

// screens are the book's pictures of the menu, in the order of its tour in
// the fleetmgr chapter: the menu, a search, a command's options with a host
// being chosen and then chosen, and what Run shows before it starts.
var screens = []screen{
	{"menu", "The fleetmgr menu", 30, nil},
	{"menu-search", "Searching the fleetmgr menu for sync", 30, []string{"/", "s", "y", "n", "c"}},
	{"host-sync-hosts", "Choosing the host for fleetmgr host sync", 16, []string{"/", "s", "y", "n", "c", "enter", "down", "enter"}},
	{"host-sync", "The options of fleetmgr host sync", 16, []string{"/", "s", "y", "n", "c", "enter", "down", "enter", "enter"}},
	{"host-sync-run", "What Run shows before fleetmgr host sync starts", 21, []string{"/", "s", "y", "n", "c", "enter", "down", "enter", "enter", "r"}},
}

// screenExample is what the pictures show where the menu would read this
// machine: the configuration in /etc/nixos, holding three hosts.
var screenExample = engine.Example{
	Values:  map[string]string{"flake": "/etc/nixos"},
	Choices: map[string][]string{"host": {"desk1", "laptop3", "pi1"}},
}

// screenWidth is the width of the terminal the pictures show, in columns.
const screenWidth = 100

// shot is one picture drawn for one background: its file, its title, the
// frame the menu shows, and the colours it is drawn in.
type shot struct {
	file, title, frame string
	palette            termsvg.Palette
}

// screenShots are the pictures, each drawn for a dark and for a light
// background.
func screenShots() []shot {
	var out []shot
	for _, s := range screens {
		for _, p := range []termsvg.Palette{termsvg.Dark, termsvg.Light} {
			frame := engine.MenuScreen(All(), Groups, Menu, screenExample, p.Name == "dark", screenWidth, s.height, s.keys)
			out = append(out, shot{file: s.name + "-" + p.Name + ".svg", title: s.title, frame: frame, palette: p})
		}
	}
	return out
}

// screenFiles are the pictures as SVG files, by file name, such as
// menu-dark.svg.
func screenFiles() map[string]string {
	files := map[string]string{}
	for _, s := range screenShots() {
		files[s.file] = termsvg.Render(s.frame, s.title, s.palette)
	}
	return files
}
