package cli

import (
	"context"
	"io"

	"github.com/spf13/cobra"

	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/engine"
	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/ui"
)

// For the tests of every flow (flows_test.go), which live outside the
// package since the flows import it.

// MenuTree is the menu of the flows, and the flow each command runs.
func MenuTree(flows []*engine.Flow, groups engine.Groups, menu []engine.Section) ([]*ui.MenuNode, map[*ui.MenuNode]*engine.Flow) {
	tree, entries := menuTree(flows, groups, menu, nil)
	runs := map[*ui.MenuNode]*engine.Flow{}
	for n, e := range entries {
		runs[n] = e.flow
	}
	return tree, runs
}

// NewForm is a flow's options screen, which runs what it works out with
// runner.
func NewForm(f *engine.Flow, runner engine.Runner) ui.Form {
	return newFlowForm(context.Background(), f, engine.Options{}, nil, runner)
}

// Parse reads a command line, without "fleetmgr", the way fleetmgr does,
// and gives the flow it names with the values and switches it gives,
// running nothing.
func Parse(flows []*engine.Flow, groups engine.Groups, args []string) (*engine.Flow, map[string]string, engine.Options, error) {
	root := &cobra.Command{Use: "fleetmgr", SilenceUsage: true, SilenceErrors: true}
	root.SetOut(io.Discard)
	root.SetErr(io.Discard)
	var (
		got   *engine.Flow
		given map[string]string
		opts  engine.Options
	)
	mount(root, flows, groups, nil, func(_ context.Context, f *engine.Flow, o engine.Options, g map[string]string) error {
		got, given, opts = f, g, o
		return nil
	})
	root.SetArgs(args)
	err := root.Execute()
	return got, given, opts, err
}

// FixedSet is the values an input's radio buttons offer, if it has them.
var FixedSet = fixedSet
