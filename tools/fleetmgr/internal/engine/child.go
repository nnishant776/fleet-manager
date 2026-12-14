package engine

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// A run may start commands that keep running beside it, such as the
// one-key agent or a shared SSH connection, which hold a key or a login.
// None may outlive fleetmgr: the run stops them when it ends, and if
// fleetmgr itself is killed, even with SIGKILL, or crashes, they stop too.
// On Linux the kernel sees to that (Pdeathsig, child_linux.go); elsewhere
// each such command has a time limit of its own as the backstop. They also
// run in a process group of their own, so that Ctrl+C on the terminal,
// which stops the run and has it put back what it changed, does not stop
// them before that is done.

// A Child is a command that keeps running beside the run.
type Child interface {
	Pid() int
	// Exited says whether it has ended by itself.
	Exited() bool
	// Stop asks it to end (SIGTERM), waits a moment, then kills it.
	Stop() error
}

// A Starter is a runner that can also start children. Exec and Fake are.
type Starter interface {
	Start(s Spec) (Child, error)
}

// StartError is a child that ended before it was ready, with what it said.
type StartError struct{ Result Result }

func (e *StartError) Error() string {
	msg := strings.TrimSpace(e.Result.Stderr)
	if i := strings.IndexByte(msg, '\n'); i >= 0 {
		msg = msg[:i]
	}
	if msg == "" {
		return fmt.Sprintf("it ended with code %d before it was ready", e.Result.Code)
	}
	return fmt.Sprintf("it ended with code %d before it was ready: %s", e.Result.Code, msg)
}

// ReadyWithin is how long Start waits for a child's Ready path: long enough
// to connect, and to touch a security key.
var ReadyWithin = 2 * time.Minute

// Start starts a child through the run's runner, after the watchers have
// seen it, as they see every command; if it fails, their hints are said.
// It is not shown: the caller says what it started. It is not tied to the
// run's context, so that an interrupted run can still use it while it puts
// back what it changed: stop it with Stop, from the flow's cleanup or AtEnd.
func (c *Ctx) Start(s Spec) (Child, error) {
	st, ok := c.Runner.(Starter)
	if !ok {
		return nil, errors.New("this runner cannot start a command that keeps running")
	}
	var hints []func(Result) string
	for _, w := range watchers {
		if h := w(c, s); h != nil {
			hints = append(hints, h)
		}
	}
	ch, err := st.Start(s)
	if err != nil {
		res := Result{Code: -1, Stderr: err.Error()}
		var se *StartError
		if errors.As(err, &se) {
			res = se.Result
		}
		for _, h := range hints {
			if msg := h(res); msg != "" {
				c.UI.Note(msg)
			}
		}
	}
	return ch, err
}

// Start starts the command as a child of this process that ends when the
// process does (childAttrs). With s.Ready set it returns once that path
// exists, or fails if the child ends first, or ReadyWithin passes.
func (Exec) Start(s Spec) (Child, error) {
	cmd := exec.Command(s.Name, s.Args...)
	cmd.Dir = s.Dir
	fileEnv, files, err := hiddenFiles(s.HiddenFiles)
	if err != nil {
		return nil, err
	}
	// The child has its own copies once it has started.
	defer closeAll(files)
	cmd.ExtraFiles = files
	if len(s.Env) > 0 || len(s.Hidden) > 0 || len(fileEnv) > 0 {
		cmd.Env = append(append(append(os.Environ(), s.Env...), s.Hidden...), fileEnv...)
	}
	stderr := &capped{max: 4096}
	cmd.Stderr = stderr
	cmd.SysProcAttr = childAttrs()
	ch := &process{cmd: cmd, done: make(chan struct{})}
	started := make(chan error, 1)
	go func() {
		// The kernel's signal on the parent's death follows the thread that
		// started the child, not the process: this goroutine keeps the thread
		// for as long as the child lives, and never gives it back, so that
		// the thread ends after the child, or with the process.
		runtime.LockOSThread()
		if err := cmd.Start(); err != nil {
			started <- err
			return
		}
		started <- nil
		_ = cmd.Wait()
		close(ch.done)
	}()
	if err := <-started; err != nil {
		return nil, err
	}
	if s.Ready == "" {
		return ch, nil
	}
	deadline := time.After(ReadyWithin)
	for {
		if _, err := os.Stat(s.Ready); err == nil {
			return ch, nil
		}
		select {
		case <-ch.done:
			return nil, &StartError{Result{Code: cmd.ProcessState.ExitCode(), Stderr: stderr.String()}}
		case <-deadline:
			_ = ch.Stop()
			return nil, &StartError{Result{Code: -1, Stderr: "not ready after " + ReadyWithin.String() + "\n" + stderr.String()}}
		case <-time.After(20 * time.Millisecond):
		}
	}
}

type process struct {
	cmd  *exec.Cmd
	done chan struct{}
}

func (c *process) Pid() int { return c.cmd.Process.Pid }

func (c *process) Exited() bool {
	select {
	case <-c.done:
		return true
	default:
		return false
	}
}

func (c *process) Stop() error {
	if c.Exited() {
		return nil
	}
	if err := c.cmd.Process.Signal(syscall.SIGTERM); err != nil && !c.Exited() {
		return err
	}
	select {
	case <-c.done:
	case <-time.After(5 * time.Second):
		_ = c.cmd.Process.Kill()
		<-c.done
	}
	return nil
}

// capped keeps the first max bytes written to it.
type capped struct {
	bytes.Buffer
	max int
}

func (c *capped) Write(p []byte) (int, error) {
	if room := c.max - c.Len(); room > 0 {
		if len(p) > room {
			c.Buffer.Write(p[:room])
		} else {
			c.Buffer.Write(p)
		}
	}
	return len(p), nil
}

// Start records the child like a command, answers with Respond, and returns
// a fake child, pid 4242 for the first, whose Stop is recorded as kill PID.
func (f *Fake) Start(s Spec) (Child, error) {
	f.Ran = append(f.Ran, s)
	if f.Respond != nil {
		if res, err := f.Respond(s); err != nil {
			return nil, &StartError{res}
		}
	}
	c := &FakeChild{pid: 4242 + len(f.Started), fake: f}
	f.Started = append(f.Started, c)
	return c, nil
}

// FakeChild is a child Fake started.
type FakeChild struct {
	pid     int
	fake    *Fake
	Ended   bool // set by a test: it ended by itself
	Stopped bool
}

func (c *FakeChild) Pid() int     { return c.pid }
func (c *FakeChild) Exited() bool { return c.Ended || c.Stopped }
func (c *FakeChild) Stop() error {
	if !c.Exited() {
		c.fake.Ran = append(c.fake.Ran, Spec{Name: "kill", Args: []string{strconv.Itoa(c.pid)}})
	}
	c.Stopped = true
	return nil
}
