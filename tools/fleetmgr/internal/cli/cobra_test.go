package cli

import (
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/engine"
)

func TestShortAndRepeatedFlags(t *testing.T) {
	var got map[string]string
	f := &engine.Flow{Path: []string{"t"}, Title: "t",
		Inputs: []engine.Input{{Name: "host", Short: "H"}, {Name: "disk", Short: "d", Many: true, Pattern: `^\S+$`}},
		Steps: []engine.Step{{Title: "s", Do: engine.Func(func(x *engine.Ctx) error {
			got = map[string]string{"host": x.Value("host"), "disk": x.Value("disk")}
			return nil
		})}},
	}
	run := func(args ...string) error {
		root := &cobra.Command{Use: "fleetmgr", SilenceUsage: true, SilenceErrors: true}
		Mount(root, []*engine.Flow{f}, nil, nil)
		root.SetArgs(args)
		return root.Execute()
	}
	if err := run("t", "-H", "a", "-d", "main=x", "--disk", "y"); err != nil {
		t.Fatal(err)
	}
	if got["host"] != "a" || got["disk"] != "main=x\ny" {
		t.Errorf("got %q", got)
	}
	// The pattern holds for each value, not for them joined.
	if err := run("t", "-H", "a", "-d", "x", "-d", "y z"); err == nil || !strings.Contains(err.Error(), `"y z"`) {
		t.Errorf("a value off the pattern was taken: %v", err)
	}
}

// A flow with Rest takes every word after its other arguments as values of
// its last input, together with the ones given by flag.
func TestRestArgumentTakesTheWordsThatRemain(t *testing.T) {
	var got []string
	f := &engine.Flow{
		Path: []string{"change"}, Title: "t", Args: []string{"name", "host"}, Rest: true,
		Inputs: []engine.Input{
			{Name: "name", Prompt: "name"},
			{Name: "host", Prompt: "host", Many: true, Optional: true},
		},
		Steps: []engine.Step{{Title: "s", Do: engine.Func(func(x *engine.Ctx) error {
			got = []string{x.Value("name"), x.Value("host")}
			return nil
		})}},
	}
	for _, tc := range []struct {
		args []string
		want []string
	}{
		{[]string{"change", "token", "nas", "pi"}, []string{"token", "nas\npi"}},
		{[]string{"change", "token"}, []string{"token", ""}},
		{[]string{"change", "token", "pi", "--host", "nas"}, []string{"token", "nas\npi"}},
	} {
		root := &cobra.Command{Use: "fleetmgr", SilenceUsage: true, SilenceErrors: true}
		Mount(root, []*engine.Flow{f}, nil, nil)
		root.SetArgs(tc.args)
		got = nil
		if err := root.Execute(); err != nil {
			t.Fatalf("%v: %v", tc.args, err)
		}
		if strings.Join(got, "|") != strings.Join(tc.want, "|") {
			t.Errorf("%v: got %q, want %q", tc.args, got, tc.want)
		}
	}
	// Without Rest, a second word is too many.
	f.Rest = false
	root := &cobra.Command{Use: "fleetmgr", SilenceUsage: true, SilenceErrors: true}
	Mount(root, []*engine.Flow{f}, nil, nil)
	root.SetArgs([]string{"change", "token", "nas", "pi"})
	if err := root.Execute(); err == nil {
		t.Error("three words were accepted for two arguments")
	}
}
