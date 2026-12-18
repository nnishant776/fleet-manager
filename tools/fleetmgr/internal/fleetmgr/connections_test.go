package fleetmgr

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/engine"
	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/runbook"
)

// option is the value of ssh's -o name=value in a command, or "".
func option(s engine.Spec, name string) string {
	for i, a := range s.Args {
		if a == "-o" && i+1 < len(s.Args) {
			if v, ok := strings.CutPrefix(s.Args[i+1], name+"="); ok {
				return v
			}
		}
	}
	return ""
}

// shortTemp is a directory with a short path, as a socket path needs, which
// t.TempDir's are not.
func shortTemp(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "fm-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	return dir
}

func TestHostLoginsShareOneConnectionPerRun(t *testing.T) {
	runtime := shortTemp(t)
	t.Setenv("XDG_RUNTIME_DIR", runtime)
	x, fake, _ := adminCtx(t, engine.Options{Yes: true}, nil)
	x.Values["user"] = "support"
	var dir string
	f := &engine.Flow{Title: "t", Steps: []engine.Step{
		{Title: "a", Do: OnHost("id -un")},
		{Title: "b", Do: OnHost("true")},
		{Title: "c", Do: OnHostAs("{{.admin}}", "true")},
		{Title: "d", Do: FreshLogin("sudo -n id -u")},
		{Title: "e", Do: engine.Func(func(x *engine.Ctx) error {
			dir = filepath.Dir(x.Value(controlValue))
			st, err := os.Stat(dir)
			if err != nil {
				return err
			}
			if st.Mode().Perm() != 0o700 {
				t.Errorf("the directory is %v, want readable by this account alone", st.Mode().Perm())
			}
			return nil
		})},
	}}
	if err := engine.RunWith(x, f, nil); err != nil {
		t.Fatal(err)
	}
	if filepath.Dir(dir) != runtime || !strings.HasPrefix(filepath.Base(dir), "fleetmgr-ssh-") {
		t.Errorf("the connections were kept in %s, want a directory of the run's own in %s", dir, runtime)
	}
	var cmds []string
	for _, s := range fake.Ran {
		cmds = append(cmds, s.String())
	}
	sock := func(dest string) string { return (&shared{dir: dir}).socket(dest) }
	want := []string{
		"ssh -N -M -S " + sock("support@laptop1") + " -o ControlPersist=no -o ForwardAgent=no -o ClearAllForwardings=yes -o BatchMode=yes -o ConnectTimeout=10 -o ServerAliveInterval=10 support@laptop1",
		"ssh -o ForwardAgent=no -o BatchMode=yes -o ConnectTimeout=10 -o ControlMaster=no -o ControlPath=" + sock("support@laptop1") + " support@laptop1 'id -un'",
		"ssh -o ForwardAgent=no -o BatchMode=yes -o ConnectTimeout=10 -o ControlMaster=no -o ControlPath=" + sock("support@laptop1") + " support@laptop1 true",
		"ssh -N -M -S " + sock("alice@laptop1") + " -o ControlPersist=no -o ForwardAgent=no -o ClearAllForwardings=yes -o BatchMode=yes -o ConnectTimeout=10 -o ServerAliveInterval=10 alice@laptop1",
		"ssh -o ForwardAgent=no -o BatchMode=yes -o ConnectTimeout=10 -o ControlMaster=no -o ControlPath=" + sock("alice@laptop1") + " alice@laptop1 true",
		"ssh -o ForwardAgent=no -o BatchMode=yes -o ConnectTimeout=10 -o ControlMaster=no -o ControlPath=none support@laptop1 'sudo -n id -u'",
	}
	if !slices.Equal(cmds[:len(want)], want) {
		t.Errorf("ran:\n%s\nwant:\n%s", strings.Join(cmds, "\n"), strings.Join(want, "\n"))
	}
	// The run closed both connections, and took their directory away.
	end := strings.Join(cmds[len(want):], "\n")
	for _, w := range []string{
		"ssh -o ControlPath=" + sock("support@laptop1") + " -O exit support@laptop1", "kill 4242",
		"ssh -o ControlPath=" + sock("alice@laptop1") + " -O exit alice@laptop1", "kill 4243",
	} {
		if !strings.Contains(end, w) {
			t.Errorf("at its end the run did not %q:\n%s", w, end)
		}
	}
	for _, c := range fake.Started {
		if !c.Stopped {
			t.Errorf("connection %d is still open", c.Pid())
		}
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Errorf("%s is still there", dir)
	}
	if sharedOf(x, false) != nil {
		t.Error("the next run would take this run's connections")
	}
}

func TestAConnectionThatEndedIsOpenedAgain(t *testing.T) {
	t.Setenv("XDG_RUNTIME_DIR", shortTemp(t))
	x, fake, _ := adminCtx(t, engine.Options{Yes: true}, nil)
	x.Values["user"] = "support"
	f := &engine.Flow{Title: "t", Steps: []engine.Step{
		{Title: "a", Do: OnHost("true")},
		{Title: "drop", Do: engine.Func(func(*engine.Ctx) error { fake.Started[0].Ended = true; return nil })},
		{Title: "b", Do: OnHost("true")},
	}}
	if err := engine.RunWith(x, f, nil); err != nil {
		t.Fatal(err)
	}
	if len(fake.Started) != 2 {
		t.Errorf("opened %d connections, want a new one after the first ended", len(fake.Started))
	}
}

func TestALoginGoesOnWhenItsConnectionDoesNotOpen(t *testing.T) {
	t.Setenv("XDG_RUNTIME_DIR", shortTemp(t))
	x, fake, out := adminCtx(t, engine.Options{Yes: true}, func(s engine.Spec) (engine.Result, error) {
		if slices.Contains(s.Args, "-M") {
			return engine.Result{Code: 255, Stderr: "ssh: connect to host laptop1 port 22: Connection refused\n"}, errors.New("exited with code 255")
		}
		return engine.Result{}, nil
	})
	x.Values["user"] = "support"
	f := &engine.Flow{Title: "t", Steps: []engine.Step{{Title: "a", Do: OnHost("true")}, {Title: "b", Do: OnHost("true")}}}
	if err := engine.RunWith(x, f, nil); err != nil {
		t.Fatal(err)
	}
	masters, logins := 0, 0
	for _, s := range fake.Ran {
		switch {
		case slices.Contains(s.Args, "-M"):
			masters++
		case strings.HasSuffix(s.String(), "support@laptop1 true"):
			logins++
		}
	}
	if masters != 1 || logins != 2 {
		t.Errorf("tried %d connections and %d logins, want 1 and 2:\n%s", masters, logins, strings.Join(fake.Commands(), "\n"))
	}
	if !strings.Contains(out.String(), "no shared connection to support@laptop1") {
		t.Errorf("said:\n%s", out)
	}
}

func TestADeclinedLoginOpensNothing(t *testing.T) {
	t.Setenv("XDG_RUNTIME_DIR", shortTemp(t))
	x, fake, _ := adminCtx(t, engine.Options{DryRun: true}, nil)
	x.Values["user"] = "support"
	f := &engine.Flow{Title: "t", Steps: []engine.Step{{Title: "a", Do: OnHost("sudo -n systemctl start config-auto-update")}}}
	if err := engine.RunWith(x, f, nil); err != nil {
		t.Fatal(err)
	}
	if len(fake.Started) != 0 {
		t.Errorf("a login the dry run left out opened a connection: %q", fake.Commands())
	}
}

func TestLoginsOutsideARunDoNotShare(t *testing.T) {
	runtime := shortTemp(t)
	t.Setenv("XDG_RUNTIME_DIR", runtime)
	x, fake, _ := adminCtx(t, engine.Options{Yes: true}, nil)
	x.Values["user"] = "support"
	if _, err := OnHost("true").RunQuiet(x); err != nil {
		t.Fatal(err)
	}
	if got := option(fake.Ran[0], "ControlPath"); got != "none" {
		t.Errorf("ControlPath = %q outside a run, where nothing would close it", got)
	}
	if left, _ := os.ReadDir(runtime); len(left) != 0 {
		t.Errorf("left %v behind", left)
	}
}

func TestTheConnectionsDirectoryFitsASocketPath(t *testing.T) {
	long := filepath.Join(t.TempDir(), strings.Repeat("d", 60))
	if err := os.MkdirAll(long, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("XDG_RUNTIME_DIR", long)
	short := shortTemp(t)
	t.Setenv("TMPDIR", short)
	dir := controlDir()
	defer os.RemoveAll(dir)
	if filepath.Dir(dir) != short {
		t.Errorf("made %s, want it in %s: a socket under %s would not fit", dir, short, long)
	}
	if n := len(filepath.Join(dir, strings.Repeat("c", 40))); n >= 100 {
		t.Errorf("a socket path would be %d bytes", n)
	}
}

// TestTheRunbookLeavesOutTheSharing: the options that share the run's
// connection only puzzle a reader, so the runbook shows the login without them,
// while a live run, which runs them, shows them (TestHostLoginsShareOneConnectionPerRun).
func TestTheRunbookLeavesOutTheSharing(t *testing.T) {
	f := &engine.Flow{Path: []string{"t"}, Title: "t", Short: "t", Steps: []engine.Step{{Title: "a", Do: OnHost("id -un")}}}
	page := runbook.Page(f)
	if strings.Contains(page, "Control") || !strings.Contains(page, "-o ConnectTimeout=10 USER@ADDRESS 'id -un'") {
		t.Errorf("the runbook says:\n%s", page)
	}
}

func TestAConnectionThatCannotEndWithFleetmgrEndsWithinTheHour(t *testing.T) {
	linux := strings.Join(masterArgs("/s", "support@pi1", true), " ")
	other := strings.Join(masterArgs("/s", "support@pi1", false), " ")
	if !strings.HasPrefix(linux, "-N -M -S /s ") || strings.Contains(linux, "sleep") {
		t.Errorf("on Linux: %s", linux)
	}
	if strings.Contains(other, "-N") || !strings.HasSuffix(other, "support@pi1 exec sleep 3600") || !strings.Contains(other, "ControlPersist=no") {
		t.Errorf("elsewhere: %s", other)
	}
}
