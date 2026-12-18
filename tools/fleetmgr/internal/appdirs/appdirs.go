// Package appdirs is where the fleet's tools keep their files on a person's
// machine, by the XDG base directory rules, on macOS as on Linux. Every tool
// shares one folder name, fleet: the trust records, the clones and the
// unfinished runs are one store, whichever tool wrote them.
package appdirs

import (
	"os"
	"path/filepath"
)

// name is the folder every fleet tool keeps its files in.
const name = "fleet"

// State is $XDG_STATE_HOME/fleet, or ~/.local/state/fleet when it is unset
// or not absolute.
func State() (string, error) { return dir("XDG_STATE_HOME", ".local/state") }

// Data is $XDG_DATA_HOME/fleet, or ~/.local/share/fleet when it is unset or
// not absolute.
func Data() (string, error) { return dir("XDG_DATA_HOME", ".local/share") }

func dir(env, underHome string) (string, error) {
	if d := os.Getenv(env); filepath.IsAbs(d) {
		return filepath.Join(d, name), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, filepath.FromSlash(underHome), name), nil
}
