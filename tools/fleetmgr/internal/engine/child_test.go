package engine

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestChildrenStayOutOfTheTerminalsReach(t *testing.T) {
	a := childAttrs()
	if a == nil || !a.Setpgid {
		t.Errorf("Ctrl+C on the terminal would stop the children before the run puts things back: %+v", a)
	}
}

func TestAStartedChildIsReadyThenStops(t *testing.T) {
	ready := filepath.Join(t.TempDir(), "sock")
	c, err := Exec{}.Start(Spec{Name: "sh", Args: []string{"-c", "sleep 0.2; touch " + ready + "; exec sleep 30"}, Ready: ready})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(ready); err != nil {
		t.Fatalf("returned before it was ready: %v", err)
	}
	if c.Exited() {
		t.Fatal("ended by itself")
	}
	if err := c.Stop(); err != nil {
		t.Fatal(err)
	}
	if !c.Exited() || alive(c.Pid()) {
		t.Errorf("pid %d still runs", c.Pid())
	}
	if err := c.Stop(); err != nil {
		t.Errorf("stopping it again: %v", err)
	}
}

func TestAChildThatEndsBeforeItIsReadySaysWhy(t *testing.T) {
	_, err := Exec{}.Start(Spec{Name: "sh", Args: []string{"-c", "echo 'Permission denied (publickey).' >&2; exit 255"}, Ready: filepath.Join(t.TempDir(), "never")})
	var se *StartError
	if !errors.As(err, &se) || se.Result.Code != 255 || !strings.Contains(se.Result.Stderr, "Permission denied") {
		t.Fatalf("err = %v", err)
	}
	if !strings.Contains(err.Error(), "Permission denied") {
		t.Errorf("says %q", err)
	}
}

// alive says whether pid runs: neither gone nor a zombie no one has reaped.
func alive(pid int) bool {
	b, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if err != nil {
		return syscall.Kill(pid, 0) == nil
	}
	f := strings.Fields(string(b[strings.LastIndexByte(string(b), ')')+1:]))
	return len(f) > 0 && f[0] != "Z" && f[0] != "X"
}

// TestChildHelperProcess is the fleetmgr that is killed below: it starts a
// child, says its pid, and waits to be killed.
func TestChildHelperProcess(t *testing.T) {
	if os.Getenv("FLEETMGR_CHILD_HELPER") != "1" {
		t.Skip("run by TestAChildDiesWhenFleetmgrIsKilled")
	}
	c, err := Exec{}.Start(Spec{Name: "sleep", Args: []string{"60"}})
	if err != nil {
		fmt.Println("error", err)
		os.Exit(1)
	}
	fmt.Println(c.Pid())
	select {}
}

func TestAChildDiesWhenFleetmgrIsKilled(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("only Linux ends a child with its parent; elsewhere each child has a time limit")
	}
	helper := exec.Command(os.Args[0], "-test.run=^TestChildHelperProcess$")
	helper.Env = append(os.Environ(), "FLEETMGR_CHILD_HELPER=1")
	out, err := helper.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := helper.Start(); err != nil {
		t.Fatal(err)
	}
	line, err := bufio.NewReader(out).ReadString('\n')
	if err != nil {
		helper.Process.Kill()
		t.Fatalf("the helper said nothing: %v", err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(line))
	if err != nil {
		helper.Process.Kill()
		t.Fatalf("the helper said %q", line)
	}
	if !alive(pid) {
		t.Fatalf("the child %d is not running", pid)
	}
	if err := helper.Process.Signal(syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	_ = helper.Wait()
	for i := 0; i < 100 && alive(pid); i++ {
		time.Sleep(20 * time.Millisecond)
	}
	if alive(pid) {
		_ = syscall.Kill(pid, syscall.SIGKILL)
		t.Fatalf("the child %d outlived a fleetmgr killed with SIGKILL", pid)
	}
}

func TestFakeChildrenAreRecorded(t *testing.T) {
	x, fake, _ := newCtx(Options{}, nil)
	c, err := x.Start(Spec{Name: "ssh-agent", Args: []string{"-D", "-a", "/tmp/a.sock"}})
	if err != nil {
		t.Fatal(err)
	}
	if c.Pid() != 4242 || c.Exited() {
		t.Errorf("pid %d, exited %v", c.Pid(), c.Exited())
	}
	_ = c.Stop()
	_ = c.Stop()
	if got := fake.Commands(); len(got) != 2 || got[0] != "ssh-agent -D -a /tmp/a.sock" || got[1] != "kill 4242" {
		t.Errorf("recorded %q", got)
	}
	failing, _, _ := newCtx(Options{}, func(Spec) (Result, error) {
		return Result{Code: 255, Stderr: "refused"}, errors.New("exited with code 255")
	})
	if _, err := failing.Start(Spec{Name: "ssh"}); err == nil || !strings.Contains(err.Error(), "refused") {
		t.Errorf("err = %v", err)
	}
}

func TestBeforeHooksAddUp(t *testing.T) {
	x, _, _ := newCtx(Options{Yes: true}, nil)
	var order []string
	c := Cmd("true").Before(func(*Ctx) error { order = append(order, "first"); return nil }).
		Before(func(*Ctx) error { order = append(order, "second"); return nil })
	if _, err := c.Run(x); err != nil {
		t.Fatal(err)
	}
	if strings.Join(order, " ") != "first second" {
		t.Errorf("ran %q", order)
	}
}
