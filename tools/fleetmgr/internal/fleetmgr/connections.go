package fleetmgr

import (
	"io/fs"
	"os"
	"path/filepath"

	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/engine"
)

// Host logins share one SSH connection per host for the length of a run:
// the first login to a host opens it, the next ones go through it, and the
// run closes it when it ends, however it ends. With a key on a security key
// that is one touch per host per run, not one per command.
//
// The connections live in a directory of the run's own, readable by this
// account alone, under XDG_RUNTIME_DIR where there is one. A connection left
// behind by a run that was killed closes by itself once it has been idle for
// ControlPersist. A fleetmgr command a flow runs, such as host check after an
// enrollment, is a run of its own, so it logs in anew: a check that support
// can log in proves it.
//
// Logins that test whether a key works, or whether a host lets support in
// after a change, never share: they use FreshLogin's options.

// controlValue is the value OnHost's ControlPath is filled in from: the
// run's directory and %C, or none outside a run.
const controlValue = "ssh_control"

// shareOptions make a login share the run's connection to its host. A
// connection whose host stopped answering is noticed within half a minute
// (ServerAliveInterval), so that a login through it fails rather than hangs.
var shareOptions = []string{
	"-o", "ControlMaster=auto",
	"-o", "ControlPath={{." + controlValue + "}}",
	"-o", "ControlPersist=300",
	"-o", "ServerAliveInterval=10",
}

// FreshOptions make a login open a connection of its own, never one a run
// shares nor one your own SSH settings keep: for a login that tests a key, or
// that the host lets someone in now, with the keys it has now.
var FreshOptions = []string{"-o", "ControlMaster=no", "-o", "ControlPath=none"}

// shareConnections makes the run's directory for shared connections the
// first time a run needs it, and has the run close them when it ends.
// Outside a run, where nothing would close them, logins do not share.
func shareConnections(x *engine.Ctx) error {
	if x.Values[controlValue] != "" {
		return nil
	}
	x.Values[controlValue] = "none"
	dir := controlDir()
	if dir == "" {
		return nil
	}
	if !x.AtEnd("close shared ssh connections", func(x *engine.Ctx) { closeConnections(x, dir) }) {
		_ = os.Remove(dir)
		return nil
	}
	x.Values[controlValue] = filepath.Join(dir, "%C")
	return nil
}

// controlDir makes a private directory for the run's connections, or returns
// "" if none can be made. A socket's path must fit in 104 bytes on macOS and
// 108 on Linux, and %C is 40 characters, so a base whose path is too long
// for that is passed over.
func controlDir() string {
	for _, base := range []string{os.Getenv("XDG_RUNTIME_DIR"), os.TempDir(), "/tmp"} {
		if !filepath.IsAbs(base) || len(base)+len("/fleetmgr-ssh-")+10+1+40 >= 100 {
			continue
		}
		if dir, err := os.MkdirTemp(base, "fleetmgr-ssh-"); err == nil {
			return dir
		}
	}
	return ""
}

// closeConnections asks every connection the run kept open to close, and
// removes the directory.
func closeConnections(x *engine.Ctx, dir string) {
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if e.Type()&fs.ModeSocket == 0 {
			continue
		}
		sock := filepath.Join(dir, e.Name())
		// The host named is not used: the socket is the connection.
		if _, err := x.Runner.Run(x.Context, engine.Spec{Name: "ssh", Args: []string{"-o", "ControlPath=" + sock, "-O", "exit", "shared"}}); err != nil {
			x.UI.Skip("could not close an SSH connection this run kept open; it closes by itself within five minutes")
		}
	}
	_ = os.RemoveAll(dir)
	delete(x.Values, controlValue)
}
