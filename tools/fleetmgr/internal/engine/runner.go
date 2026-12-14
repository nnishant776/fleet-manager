package engine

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
}

// String renders the command the way a person would type it.
func (s Spec) String() string {
	var b strings.Builder
	for _, e := range s.Env {
		b.WriteString(quote(e) + " ")
	}
	b.WriteString(quote(s.Name))
	for _, a := range s.Args {
		b.WriteString(" " + quote(a))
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

// Exec runs commands for real.
type Exec struct{}

func (Exec) Run(ctx context.Context, s Spec) (Result, error) {
	name := s.Name
	// A flow runs another fleetmgr command as "fleetmgr", which is how it is
	// shown and typed; this binary runs it, whether or not it is on the PATH.
	self := name == "fleetmgr"
	if self {
		if exe, err := os.Executable(); err == nil {
			name = exe
		}
	}
	cmd := exec.CommandContext(ctx, name, s.Args...)
	// An interrupted run asks the command to stop, rather than killing it, and
	// gives it a moment: a fleet command run from a flow puts back what it
	// changed, ssh closes its connection.
	cmd.Cancel = func() error { return cmd.Process.Signal(syscall.SIGTERM) }
	cmd.WaitDelay = 10 * time.Second
	cmd.Dir = s.Dir
	fileEnv, files, err := hiddenFiles(s.HiddenFiles)
	if err != nil {
		return Result{Code: -1}, err
	}
	defer closeAll(files)
	cmd.ExtraFiles = files
	if len(s.Env) > 0 || len(s.Hidden) > 0 || len(fileEnv) > 0 || self {
		cmd.Env = append(append(append(os.Environ(), s.Env...), s.Hidden...), fileEnv...)
	}
	if self {
		// It is part of the flow that runs it, which alone keeps the answers
		// of an unfinished run and prints the line that goes on.
		cmd.Env = append(cmd.Env, SubrunEnv+"=1")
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

// Fake records commands instead of running them, and answers with Respond.
type Fake struct {
	Ran     []Spec
	Respond func(Spec) (Result, error)
	Started []*FakeChild // see Start
}

func (f *Fake) Run(ctx context.Context, s Spec) (Result, error) {
	// As exec does: a cancelled context starts nothing.
	if err := ctx.Err(); err != nil {
		return Result{Code: -1}, err
	}
	f.Ran = append(f.Ran, s)
	if f.Respond == nil {
		return Result{}, nil
	}
	return f.Respond(s)
}

// Commands lists what the fake ran, one string per command.
func (f *Fake) Commands() []string {
	out := make([]string, len(f.Ran))
	for i, s := range f.Ran {
		out[i] = s.String()
	}
	return out
}

// Quote is quote, for commands a flow writes for a shell itself, such as one
// run on a host over ssh.
func Quote(s string) string { return quote(s) }

// quote leaves plain words alone and single-quotes the rest.
func quote(s string) string {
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
