package run

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"syscall"
	"time"
)

// A program may start commands that keep running beside it, such as an
// agent or a shared SSH connection, which hold a key or a login. None may
// outlive it: it stops them when it ends, and if it is killed, even with
// SIGKILL, or crashes, they stop too.
// On Linux the kernel sees to that (Pdeathsig, child_linux.go); elsewhere
// each such command has a time limit of its own as the backstop. They also
// run in a process group of their own, so that Ctrl+C on the terminal,
// which may have the program put back what it changed, does not stop them
// before that is done.

// A Child is a command that keeps running beside the program.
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

func (self *StartError) Error() string {
	msg := strings.TrimSpace(self.Result.Stderr)
	if i := strings.IndexByte(msg, '\n'); i >= 0 {
		msg = msg[:i]
	}
	if msg == "" {
		return fmt.Sprintf("it ended with code %d before it was ready", self.Result.Code)
	}
	return fmt.Sprintf("it ended with code %d before it was ready: %s", self.Result.Code, msg)
}

// ReadyWithin is how long Start waits for a child's Ready path: long enough
// to connect, and to touch a security key.
var ReadyWithin = 2 * time.Minute

// Start starts the command as a child of this process that ends when the
// process does (childAttrs). With s.Ready set it returns once that path
// exists, or fails if the child ends first, or ReadyWithin passes.
func (self Exec) Start(s Spec) (Child, error) {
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

func (self *process) Pid() int { return self.cmd.Process.Pid }

func (self *process) Exited() bool {
	select {
	case <-self.done:
		return true
	default:
		return false
	}
}

func (self *process) Stop() error {
	if self.Exited() {
		return nil
	}
	if err := self.cmd.Process.Signal(syscall.SIGTERM); err != nil && !self.Exited() {
		return err
	}
	select {
	case <-self.done:
	case <-time.After(5 * time.Second):
		_ = self.cmd.Process.Kill()
		<-self.done
	}
	return nil
}

// capped keeps the first max bytes written to it.
type capped struct {
	bytes.Buffer
	max int
}

func (self *capped) Write(p []byte) (int, error) {
	if room := self.max - self.Len(); room > 0 {
		if len(p) > room {
			self.Buffer.Write(p[:room])
		} else {
			self.Buffer.Write(p)
		}
	}
	return len(p), nil
}
