package engine

import (
	"reflect"
	"testing"
)

// Describe gives a flow's text as written, placeholders and all, with the
// flags as the command line takes them and the commands as a person types
// them.
func TestDescribeIsTheFlowAsData(t *testing.T) {
	f := &Flow{
		Path: []string{"repo", "add"}, Short: "Adds repositories", Long: "More.",
		Example: "  fleetmgr repo add a",
		Args:    []string{"name"}, Rest: true, Report: true,
		Needs: []string{"git"},
		Inputs: []Input{
			{Name: "name", Prompt: "Which repository?", Help: "the {{.kind}} name", Many: true, Short: "n"},
			{Name: "token", Help: "the token", Secret: true, Short: "t"},
			{Name: "force", Bool: true, Prompt: "Force it?"},
		},
		Steps: []Step{
			{Title: "Clone {{.url}}", Why: "So that it is here.", Do: Seq(Cmd("git", "clone", "{{.url}}"), Show("Cloned {{.url}}."))},
			{Title: "Check"},
		},
	}
	want := Doc{
		Name: "repo add", Usage: "repo add [NAME]...", Short: "Adds repositories", Long: "More.",
		Example: "  fleetmgr repo add a", Report: true, Needs: []string{"git"},
		Flags: []FlagDoc{
			{Long: "--name", Short: "n", Help: "the {{.kind}} name; may be given more than once"},
			{Long: "--token-stdin", Help: "read the token from standard input, instead of being asked. the token"},
			{Long: "--force", Help: "Force it?"},
		},
		Steps: []StepDoc{
			{Title: "Clone {{.url}}", Why: "So that it is here.", Commands: []string{"git clone URL"}, Shows: []string{"Cloned {{.url}}."}},
			{Title: "Check"},
		},
	}
	if got := Describe(f); !reflect.DeepEqual(got, want) {
		t.Errorf("got  %#v\nwant %#v", got, want)
	}
}

func TestFillInWritesUnknownValuesAsNames(t *testing.T) {
	s := `{{.host}} at {{index . "address"}}`
	if got := FillIn(map[string]string{"host": "pi1"}, s); got != "pi1 at ADDRESS" {
		t.Errorf("FillIn = %q", got)
	}
	if got := DocText(s); got != "HOST at ADDRESS" {
		t.Errorf("DocText = %q", got)
	}
}
