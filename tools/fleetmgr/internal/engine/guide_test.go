package engine

import (
	"reflect"
	"testing"

	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/ui"
)

func TestGuideOf(t *testing.T) {
	f := &Flow{
		Path: []string{"repo", "add"}, Title: "Add a repository",
		Short: "Adds repositories", Long: "First paragraph\nstill the first.\n\nSecond.",
		Example: "  fleetmgr repo add a\n  fleetmgr repo add b",
		Args:    []string{"name"}, Rest: true,
		Needs: []string{"git", "sops"},
		Inputs: []Input{
			{Name: "name", Prompt: "Which repository?", Help: "the name", Many: true, Short: "n"},
			{Name: "token", Help: "the token", Secret: true},
			{Name: "force", Bool: true, Prompt: "Force it?"},
		},
		Steps: []Step{
			{Title: "Clone {{.url}}", Why: "So that {{index . \"url\"}} is here."},
			{Title: "Check"},
		},
	}
	got := guideOf(f)
	want := ui.Guide{
		Usage:    "fleetmgr repo add [NAME]...",
		Examples: []string{"  fleetmgr repo add a", "  fleetmgr repo add b"},
		About:    []string{"Adds repositories.", "First paragraph\nstill the first.", "Second."},
		Steps:    []ui.GuideItem{{Name: "Clone URL", Text: "So that URL is here."}, {Name: "Check"}},
		Flags: []ui.GuideItem{
			{Name: "-n, --name", Text: "the name; may be given more than once"},
			{Name: "--token-stdin", Text: "read the token from standard input, instead of being asked. the token"},
			{Name: "--force", Text: "Force it?"},
		},
		Needs: []string{"git", "sops"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got  %#v\nwant %#v", got, want)
	}
}

// A step written in Go shows no commands, unless it names them (Documented),
// and then they run only as the step decides.
func TestDocumentedStepsShowTheirCommands(t *testing.T) {
	ran := false
	plain := Func(func(*Ctx) error { return nil })
	named := Documented(func(*Ctx) error { ran = true; return nil },
		Cmd("ssh", "-i", "{{.key}}", "support@{{.address}}", "true"), Cmd("ssh-add", "-L"))
	if got := commands(plain); got != nil {
		t.Errorf("a plain step written in Go showed %q", got)
	}
	want := []string{"ssh -i KEY support@ADDRESS true", "ssh-add -L"}
	if got := commands(named); !reflect.DeepEqual(got, want) {
		t.Errorf("commands = %q, want %q", got, want)
	}
	if err := named.run(&Ctx{}); err != nil || !ran {
		t.Errorf("run: %v, ran %v", err, ran)
	}
}

// A runbook page shows a command that sends a value first on stdin, with no
// run to read the value from.
func TestARunbookShowsACommandWithAFirstStdinValue(t *testing.T) {
	c := Cmd("ssh", "{{.host}}", "script").StdinFrom("data").StdinSecretFirst("pw", "the sudo password")
	want := []string{"ssh HOST script   # data on stdin"}
	if got := commands(c); !reflect.DeepEqual(got, want) {
		t.Errorf("commands = %q, want %q", got, want)
	}
}
