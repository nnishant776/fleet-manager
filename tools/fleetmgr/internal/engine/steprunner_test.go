package engine

import (
	"errors"
	"strings"
	"testing"

	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/run"
)

func TestStepRunnerRunsALibrarysCommandAsAStepRunsItsOwn(t *testing.T) {
	x, fake, out := newCtx(Options{Yes: true}, func(s Spec) (Result, error) { return Result{Stdout: "it printed this\n"}, nil })
	x.Hidden = []HiddenEnv{{To: []string{"gh"}, Entry: "GH_SECRET=s"}}
	r := x.StepRunner()
	for _, s := range []Spec{
		{Name: "gh", Args: []string{"repo", "list"}},
		{Name: "gh", Args: []string{"api", "repos/o/r/keys"}, Quiet: true},
		{Name: "gh", Args: []string{"auth", "status"}, Silent: true},
		{Name: "gh", Args: []string{"repo", "deploy-key", "add"}, Changes: true},
	} {
		if _, err := r.Run(x.Context, s); err != nil {
			t.Fatalf("%s: %v", s, err)
		}
	}
	got := out.String()
	for _, want := range []string{"gh repo list", "gh api repos/o/r/keys", "gh repo deploy-key add"} {
		if !strings.Contains(got, want) {
			t.Errorf("the line %q is not shown:\n%s", want, got)
		}
	}
	if strings.Contains(got, "auth status") {
		t.Errorf("a silent command is shown:\n%s", got)
	}
	if n := strings.Count(got, "it printed this"); n != 2 {
		t.Errorf("what was printed is shown %d times, not for the two commands that are neither quiet nor silent:\n%s", n, got)
	}
	if len(fake.Ran) != 4 || len(fake.Ran[0].Hidden) != 1 || fake.Ran[0].Hidden[0] != "GH_SECRET=s" {
		t.Errorf("ran %+v", fake.Ran)
	}
}

func TestStepRunnerKeepsAChangeFromRunningInADryRun(t *testing.T) {
	x, fake, out := newCtx(Options{DryRun: true}, nil)
	_, err := x.StepRunner().Run(x.Context, Spec{Name: "gh", Args: []string{"repo", "deploy-key", "add"}, Changes: true})
	if !errors.Is(err, run.ErrNotRun) || len(fake.Ran) != 0 {
		t.Fatalf("%v, ran %v", err, fake.Commands())
	}
	if !strings.Contains(out.String(), "dry run: not run") {
		t.Errorf("the skip is not said:\n%s", out.String())
	}
	if _, err := x.StepRunner().Run(x.Context, Spec{Name: "gh", Args: []string{"api", "x"}}); err != nil || len(fake.Ran) != 1 {
		t.Errorf("a read in a dry run: %v, ran %v", err, fake.Commands())
	}
}

func TestStepRunnerShowsTheOutputOfAQuietCommandThatFails(t *testing.T) {
	x, _, out := newCtx(Options{}, func(s Spec) (Result, error) {
		return Result{Stderr: "HTTP 404: Not Found", Code: 1}, errors.New("exit status 1")
	})
	if _, err := x.StepRunner().Run(x.Context, Spec{Name: "gh", Args: []string{"api", "x"}, Quiet: true}); err == nil {
		t.Fatal("no error")
	}
	if !strings.Contains(out.String(), "HTTP 404") {
		t.Errorf("what it said is not shown:\n%s", out.String())
	}
}
