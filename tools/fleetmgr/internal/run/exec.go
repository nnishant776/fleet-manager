// Package run runs commands: a Spec is one command, fully expanded; a Runner
// runs it. Exec runs commands for real, and Fake records them for tests.
// It knows nothing of flows, steps or what a command is for.
package run

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"time"
)

// Spec is one command, fully expanded.
type Spec struct {
	Name        string
	Args        []string
	Dir         string
	Env         []string // extra KEY=value entries
	Stdin       string
	Interactive bool // attached to the terminal, for commands that ask themselves
	// Prompts: the command asks on the terminal by itself (age for a
	// passphrase) while its output is still captured, so no spinner runs.
	Prompts bool
	// Hidden is extra environment that is passed on but never shown, such as
	// an unlocked identity.
	Hidden []string
	// HiddenFiles are KEY=content entries, each passed as a sealed file in
	// memory that KEY names (/dev/fd/N), never in the environment; see
	// HiddenEnv.File.
	HiddenFiles []string
	// Ready is, for a child (Start), a path whose appearance means it is
	// ready, such as its socket.
	Ready string
	// Changes says that the command changes something: a Gate shows it and
	// does not run it in a dry run, and has it approved first in a live one.
	// A command that only reads, as most do, runs at once.
	Changes bool
	// Silent: a Gate does not show the command's line. It is for facts the
	// code decides on, such as whether a step runs at all, not for the
	// work itself, which is always shown.
	Silent bool
	// Quiet: a step shows the command's line, but not what it prints
	// unless it fails (Ctx.StepRunner).
	Quiet bool

	// What the line a person reads says (Display), and not what runs:
	// StdinNote says what goes on stdin, such as "the key, then the plan";
	// LiveOnly marks, by index, the arguments that matter to a live run
	// only, such as the socket of a shared SSH connection.
	StdinNote string
	LiveOnly  map[int]bool
}

// String renders the command the way a person would type it.
func (self Spec) String() string {
	var b strings.Builder
	for _, e := range self.Env {
		b.WriteString(Quote(e) + " ")
	}
	b.WriteString(Quote(self.Name))
	for _, a := range self.Args {
		b.WriteString(" " + Quote(a))
	}
	return b.String()
}

// Result is what a command did.
type Result struct {
	Stdout, Stderr string
	Code           int
}

// Runner runs commands. The real one runs them; tests use Fake.
type Runner interface {
	Run(ctx context.Context, s Spec) (Result, error)
}

// Exec runs commands for real. A command named Self, when Self is set, is
// this program itself, run as the binary that is running, whether or not it
// is on the PATH; SelfEnv, when set, is set to 1 in its environment.
type Exec struct {
	Self    string
	SelfEnv string
}

func (self Exec) Run(ctx context.Context, s Spec) (Result, error) {
	name := s.Name
	runsSelf := self.Self != "" && name == self.Self
	if runsSelf {
		if exe, err := os.Executable(); err == nil {
			name = exe
		}
	}
	cmd := exec.CommandContext(ctx, name, s.Args...)
	// A cancelled context asks the command to stop, rather than killing it,
	// and gives it a moment to end cleanly: to put back what it changed, or
	// to close its connection, as ssh does.
	cmd.Cancel = func() error { return cmd.Process.Signal(syscall.SIGTERM) }
	cmd.WaitDelay = 10 * time.Second
	cmd.Dir = s.Dir
	fileEnv, files, err := hiddenFiles(s.HiddenFiles)
	if err != nil {
		return Result{Code: -1}, err
	}
	defer closeAll(files)
	cmd.ExtraFiles = files
	if len(s.Env) > 0 || len(s.Hidden) > 0 || len(fileEnv) > 0 || runsSelf {
		cmd.Env = append(append(append(os.Environ(), s.Env...), s.Hidden...), fileEnv...)
	}
	if runsSelf && self.SelfEnv != "" {
		cmd.Env = append(cmd.Env, self.SelfEnv+"=1")
	}
	var out, errOut bytes.Buffer
	if s.Interactive {
		cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	} else {
		cmd.Stdin = strings.NewReader(s.Stdin)
		cmd.Stdout, cmd.Stderr = &out, &errOut
	}
	err = cmd.Run()
	// A command that exited well but left its output open, as one that starts
	// a daemon may, succeeded.
	if errors.Is(err, exec.ErrWaitDelay) && cmd.ProcessState != nil && cmd.ProcessState.Success() {
		err = nil
	}
	res := Result{Stdout: out.String(), Stderr: errOut.String()}
	var exitErr *exec.ExitError
	switch {
	case err == nil:
	case errors.As(err, &exitErr):
		res.Code = exitErr.ExitCode()
		err = fmt.Errorf("exited with code %d", res.Code)
	default:
		res.Code = -1
	}
	return res, err
}

// Quote leaves plain words alone and single-quotes the rest, as a shell
// would need: for a command line shown to a person, or written for a shell,
// such as one run on a host over ssh.
func Quote(s string) string {
	if s == "" {
		return "''"
	}
	if strings.IndexFunc(s, func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("-_./=:@,+%^", r))
	}) < 0 {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}
