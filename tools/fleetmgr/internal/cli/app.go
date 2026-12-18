package cli

import (
	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/appdirs"
	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/ui"
)

// app is how the terminal UI names fleetmgr: its name, the variables that
// change its look, the folder that keeps the menu's layout (none when there
// is no home), and the flag that shows a command's whole output.
func app() ui.App {
	state, err := appdirs.State()
	if err != nil {
		state = ""
	}
	return ui.App{Name: "fleetmgr", PlainEnv: "FLEETMGR_PLAIN", ThemeEnv: "FLEETMGR_THEME", StateDir: state, FullOutput: "--verbose"}
}
