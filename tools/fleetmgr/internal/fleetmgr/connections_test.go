package fleetmgr

import (
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/engine"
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
		{Title: "b", Do: OnHostAs("{{.admin}}", "true")},
		{Title: "c", Do: FreshLogin("sudo -n id -u")},
		{Title: "d", Do: engine.Func(func(x *engine.Ctx) error {
			dir = filepath.Dir(x.Value(controlValue))
			st, err := os.Stat(dir)
			if err != nil {
				return err
			}
			if st.Mode().Perm() != 0o700 {
				t.Errorf("the directory is %v, want readable by this account alone", st.Mode().Perm())
			}
			// What a shared connection leaves while it is open.
			l, err := net.Listen("unix", filepath.Join(dir, "0123456789abcdef"))
			if err != nil {
				return err
			}
			t.Cleanup(func() { l.Close() })
			return nil
		})},
	}}
	if err := engine.RunWith(x, f, nil); err != nil {
		t.Fatal(err)
	}
	if filepath.Dir(dir) != runtime || !strings.HasPrefix(filepath.Base(dir), "fleetmgr-ssh-") {
		t.Errorf("the connections were kept in %s, want a directory of the run's own in %s", dir, runtime)
	}
	a, b, c := fake.Ran[0], fake.Ran[1], fake.Ran[2]
	if option(a, "ControlMaster") != "auto" || option(a, "ControlPath") != filepath.Join(dir, "%C") || option(a, "ControlPersist") != "300" {
		t.Errorf("a host login does not share: %s", a)
	}
	if option(b, "ControlPath") != option(a, "ControlPath") || b.Args[len(b.Args)-2] != "alice@laptop1" {
		t.Errorf("a second login does not share the run's directory: %s", b)
	}
	if option(c, "ControlMaster") != "no" || option(c, "ControlPath") != "none" {
		t.Errorf("a fresh login shares: %s", c)
	}
	if !slices.Contains(a.Args, "BatchMode=yes") {
		t.Errorf("a host login asks: %s", a)
	}
	// The run closed what it kept open and took its directory away.
	last := fake.Ran[len(fake.Ran)-1]
	if want := "ssh -o ControlPath=" + filepath.Join(dir, "0123456789abcdef") + " -O exit shared"; last.String() != want {
		t.Errorf("at its end the run ran %q, want %q", last, want)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Errorf("%s is still there", dir)
	}
	if _, ok := x.Values[controlValue]; ok {
		t.Error("the next run would take this run's directory")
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

func TestTheRunbookShowsWhereConnectionsAreShared(t *testing.T) {
	f := &engine.Flow{Path: []string{"t"}, Title: "t", Short: "t", Steps: []engine.Step{{Title: "a", Do: OnHost("id -un")}}}
	page := engine.Runbook(f)
	if !strings.Contains(page, "-o ControlMaster=auto -o ControlPath=SSH_CONTROL -o ControlPersist=300") {
		t.Errorf("the runbook says:\n%s", page)
	}
}
