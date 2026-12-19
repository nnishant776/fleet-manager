package cli

import (
	"context"
	"errors"
	"slices"

	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/engine"
	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/ui"
)

// menuTitle is the question at the top of the menu.
const menuTitle = "What do you want to do?"

// Example is what the book's pictures of the menu show where a menu would
// read this machine: an option's value in place of its default, and the list
// an option offers.
type Example struct {
	Values  map[string]string   // by input name
	Choices map[string][]string // by input name
}

// MenuScreen is the menu after the keys given, made from the flows' real
// tree, as a terminal of width×height would show it, drawn for a dark or a
// light background: the frame, with its colours as escape codes (see
// ui.Screen). Nothing is read from this machine: there are no unfinished
// runs, nothing runs to work out a value, and the values and lists ex gives
// stand in for those that would.
func MenuScreen(flows []*engine.Flow, groups engine.Groups, menu []engine.Section, ex Example, dark bool, width, height int, keys []string) string {
	tree, entries := menuTree(flows, groups, menu, nil)
	for n, e := range entries {
		n.Form = newFlowForm(context.Background(), exampleFlow(e.flow, ex), engine.Options{}, nil, noRunner{})
	}
	look := ui.Look{Theme: "light"}
	if dark {
		look.Theme = "dark"
	}
	return ui.Screen(app(), menuTitle, tree, look, width, height, keys)
}

// exampleFlow is f with ex's values and lists in place of its own. An input
// ex gives a value is not resolved, and is asked for each time from the menu
// when it would be with nothing in the environment, such as FLEETMGR_FLAKE,
// naming it.
func exampleFlow(f *engine.Flow, ex Example) *engine.Flow {
	g := *f
	g.Inputs = slices.Clone(f.Inputs)
	for i := range g.Inputs {
		in := &g.Inputs[i]
		if v, ok := ex.Values[in.Name]; ok {
			in.Default = func(*engine.Ctx) (string, error) { return v, nil }
			in.Resolve = nil
			if in.Ask != nil {
				in.Ask = func(x *engine.Ctx) bool { return x.Options.Menu }
			}
		}
		if list, ok := ex.Choices[in.Name]; ok {
			in.Choices = func(*engine.Ctx) ([]string, error) { return list, nil }
		}
	}
	return &g
}

// noRunner runs nothing: a value that a command would work out is not worked
// out for the book's pictures.
type noRunner struct{}

func (self noRunner) Run(context.Context, engine.Spec) (engine.Result, error) {
	return engine.Result{}, errors.New("nothing runs for the book's pictures")
}
