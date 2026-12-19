package fleetmgr

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strconv"
	"sync"

	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/engine"
)

// Host logins share one SSH connection per host for the length of a run:
// before the first login to a host, fleetmgr opens a connection to it of its
// own (ssh -N -M), and that login and the next go through it. With a key on a
// security key that is one touch per host per run, not one per command.
//
// The connection is a child of fleetmgr (engine.Ctx.Start), so it never
// outlives it: the run closes it when it ends, however it ends, and on Linux
// it ends with fleetmgr even if fleetmgr is killed outright. Left open, it
// would let any program running as you run commands on the host without a
// touch. It lives in a directory of the run's own, readable by this account
// alone, under XDG_RUNTIME_DIR where there is one; and it never stays open
// on its own (ControlPersist=no). Elsewhere than Linux, where a killed
// fleetmgr cannot take it along, a connection to a host that stops answering
// still ends within half a minute (ServerAliveInterval).
//
// Elsewhere than Linux the connection runs an hour's sleep as its own
// session, and closes when that ends (masterArgs).
//
// Should the connection not open, the login goes on without it, as a login
// of its own. A fleetmgr command a flow runs, such as host check after an
// enrollment, is a run of its own, so it logs in anew: a check that support
// can log in proves it. Logins that test whether a key works, or whether a
// host lets support in after a change, never share: they use FreshOptions.

// controlValue is the value OnHost's ControlPath is filled in from: the
// socket of the run's connection to the host, or none outside a run.
const controlValue = "ssh_control"

// shareOptions make a login go through the run's connection to its host,
// if it is open, and never open one that stays.
var shareOptions = []string{"-o", "ControlMaster=no", "-o", "ControlPath={{." + controlValue + "}}"}

// FreshOptions make a login open a connection of its own, never one a run
// shares nor one your own SSH settings keep: for a login that tests a key, or
// that the host lets someone in now, with the keys it has now.
var FreshOptions = []string{"-o", "ControlMaster=no", "-o", "ControlPath=none"}

// shared is one run's connections.
type shared struct {
	dir   string
	conns map[string]*conn // by login@address
}

type conn struct {
	child  engine.Child
	failed bool // it did not open: this run logs in without one
}

var (
	sharedMu sync.Mutex
	runs     = map[*engine.Ctx]*shared{}
)

// sharedOf is the run's connections, made the first time a run needs them,
// with the run closing them when it ends; nil outside a run, where nothing
// would close them, or where no private directory can be made.
func sharedOf(x *engine.Ctx, make bool) *shared {
	sharedMu.Lock()
	defer sharedMu.Unlock()
	if s := runs[x]; s != nil || !make {
		return s
	}
	dir := controlDir()
	if dir == "" {
		return nil
	}
	if !x.AtEnd("close shared ssh connections", closeConnections) {
		_ = os.Remove(dir)
		return nil
	}
	s := &shared{dir: dir, conns: map[string]*conn{}}
	runs[x] = s
	return s
}

// socket is where the connection to dest listens: a short name, so that
// the path fits.
func (self *shared) socket(dest string) string {
	sum := sha256.Sum256([]byte(dest))
	return filepath.Join(self.dir, hex.EncodeToString(sum[:8]))
}

// controlPath fills in a login's ControlPath, before the login is shown.
func controlPath(login string) func(*engine.Ctx) error { return controlPathAs(controlValue, login) }

// controlPathAs is controlPath into the value name.
func controlPathAs(name, login string) func(*engine.Ctx) error {
	return func(x *engine.Ctx) error {
		x.Values[name] = "none"
		dest, err := x.Expand(login + "@{{.address}}")
		if err != nil {
			return err
		}
		if s := sharedOf(x, true); s != nil {
			x.Values[name] = s.socket(dest)
		}
		return nil
	}
}

// openConnection opens the run's connection to the login's host, unless it
// is open, just before a login that goes through it: after any question,
// and only for a login that does run.
func openConnection(login string) func(*engine.Ctx) error { return openConnectionWith(login) }

// openConnectionWith is openConnection, with ssh options, templated, for
// the connection it opens: the key it logs in with, for one.
func openConnectionWith(login string, opts ...string) func(*engine.Ctx) error {
	return func(x *engine.Ctx) error {
		s := sharedOf(x, false)
		if s == nil {
			return nil
		}
		dest, err := x.Expand(login + "@{{.address}}")
		if err != nil {
			return err
		}
		if c := s.conns[dest]; c != nil && (c.failed || !c.child.Exited()) {
			return nil
		}
		var extra []string
		for _, o := range opts {
			e, err := x.Expand(o)
			if err != nil {
				return err
			}
			extra = append(extra, e)
		}
		sock := s.socket(dest)
		_ = os.Remove(sock) // left by a connection that ended
		child, err := x.Start(engine.Spec{Name: "ssh", Args: masterArgs(sock, dest, engine.ChildrenEndWithParent, extra...), Ready: sock})
		if err != nil {
			s.conns[dest] = &conn{failed: true}
			x.UI.Skip("no shared connection to " + dest + " (" + err.Error() + "); logging in without one")
			return nil
		}
		s.conns[dest] = &conn{child: child}
		return nil
	}
}

// masterArgs open a connection to dest for the run's logins to share, and
// nothing else: no forwarding, and no staying open on its own. Where a
// child does not end with fleetmgr (endsWithParent false: not Linux), the
// connection's own session is an hour's sleep on the host, and it closes
// when that ends: a fleetmgr killed outright leaves it open an hour at most.
// Elsewhere it runs no command at all (-N).
func masterArgs(sock, dest string, endsWithParent bool, opts ...string) []string {
	args := []string{"-N", "-M", "-S", sock}
	if !endsWithParent {
		args = []string{"-M", "-S", sock, "-o", "RequestTTY=no"}
	}
	args = append(args, "-o", "ControlPersist=no", "-o", "ForwardAgent=no", "-o", "ClearAllForwardings=yes",
		"-o", "BatchMode=yes", "-o", "ConnectTimeout=10", "-o", "ServerAliveInterval=10")
	args = append(append(args, opts...), dest)
	if !endsWithParent {
		args = append(args, "exec sleep 3600")
	}
	return args
}

// controlDir makes a private directory for the run's connections, or returns
// "" if none can be made. A socket's path must fit in 104 bytes on macOS and
// 108 on Linux, so a base whose path is too long for that is passed over.
func controlDir() string {
	for _, base := range []string{os.Getenv("XDG_RUNTIME_DIR"), os.TempDir(), "/tmp"} {
		if !filepath.IsAbs(base) || len(base)+len("/fleetmgr-ssh-")+10+1+16 >= 100 {
			continue
		}
		if dir, err := os.MkdirTemp(base, "fleetmgr-ssh-"); err == nil {
			return dir
		}
	}
	return ""
}

// closeConnections closes every connection the run opened, and removes the
// directory.
func closeConnections(x *engine.Ctx) {
	sharedMu.Lock()
	s := runs[x]
	delete(runs, x)
	sharedMu.Unlock()
	if s == nil {
		return
	}
	for dest, c := range s.conns {
		if c.failed || c.child.Exited() {
			continue
		}
		_, _ = x.Runner.Run(x.Context, engine.Spec{Name: "ssh", Args: []string{"-o", "ControlPath=" + s.socket(dest), "-O", "exit", dest}})
		if err := c.child.Stop(); err != nil {
			x.UI.Skip("could not close the SSH connection to " + dest + " (pid " + strconv.Itoa(c.child.Pid()) + ")")
		}
	}
	_ = os.RemoveAll(s.dir)
}
