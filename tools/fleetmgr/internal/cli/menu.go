package cli

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/engine"
	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/ui"
)

// menuEntry is what a command of the menu runs: a flow, and for a row that
// goes on with an unfinished run, that run.
type menuEntry struct {
	flow       *engine.Flow
	unfinished *engine.Unfinished
}

// runMenu is fleetmgr run alone on a terminal: walk down the command tree,
// set a command's options, run it, and come back to the menu where it was,
// until the person quits. The command runs as the line its options make
// would, typed: the values are its flags, and nothing kept from an earlier
// run is taken unless it asks, as typed it would.
func runMenu(cmd *cobra.Command, flows []*engine.Flow, groups engine.Groups, menu []engine.Section, opts *engine.Options) error {
	u := ui.New(app())
	u.Bind(cmd.Context())
	if !u.Interactive() {
		return cmd.Help()
	}
	place := ""
	for {
		// The tree is made again each time, since a run may leave, or finish,
		// an unfinished one. Its options work their values out until the menu
		// is left.
		ctx, stop := context.WithCancel(cmd.Context())
		tree, entries := menuTree(flows, groups, menu, engine.ListUnfinished(time.Now()))
		attachForms(ctx, entries, *opts)
		choice, err := u.Menu(menuTitle, tree, place)
		stop()
		if errors.Is(err, ui.ErrCancelled) {
			return nil
		}
		if err != nil {
			return err
		}
		l := entries[choice.Node]
		place = strings.Join(l.flow.Path, " ")
		flags, chosen := splitAnswers(choice.Answers)
		run := *opts
		run.DryRun, run.Yes, run.Verbose = chosen.DryRun, chosen.Yes, chosen.Verbose
		err = runFlow(cmd.Context(), l.flow, run, flags)
		if cmd.Context().Err() != nil {
			return err
		}
		if err != nil {
			u.Fail(err.Error())
		}
		back, perr := u.Pause("Enter: back to the menu · q: quit")
		if perr != nil || !back {
			return nil
		}
	}
}

// menuTree is the menu: the command tree, made from each flow's path, the
// same tree as the command line's. Its root holds the groups and the
// commands that stand alone, in the menu's order, each in the section of its
// first command; flows that are not on the menu come last. A command that is
// also a group, such as install with install prep under it, is its group's
// first row. The unfinished runs come first, in a section of their own.
func menuTree(flows []*engine.Flow, groups engine.Groups, menu []engine.Section, unfinished []engine.Unfinished) ([]*ui.MenuNode, map[*ui.MenuNode]menuEntry) {
	entries := map[*ui.MenuNode]menuEntry{}
	byPath := map[string]*engine.Flow{}
	for _, f := range flows {
		byPath[strings.Join(f.Path, " ")] = f
	}
	var root []*ui.MenuNode
	for _, u := range unfinished {
		f := byPath[u.Flow]
		if f == nil {
			continue
		}
		label := "Go on: " + f.Title
		if u.Subject != "" {
			label += ", " + u.Subject
		}
		g := guideOf(f)
		g.About = append([]string{fmt.Sprintf("An earlier run %s at step %d of %d, %s, on %s. x forgets the answers it kept.",
			u.Outcome, u.Step, u.Of, u.Title, u.When.Local().Format("2006-01-02 15:04"))}, g.About...)
		n := &ui.MenuNode{Name: u.Flow, Label: label, Path: u.Flow, Guide: g, Shortcut: true}
		n.Forget = &ui.Forget{
			Ask: "Forget the answers this run kept?",
			Do: func() (string, error) {
				if err := u.Forget(); err != nil {
					return "", err
				}
				return "Forgot the answers kept for " + strings.TrimPrefix(label, "Go on: ") + ".", nil
			},
		}
		if len(root) == 0 {
			n.Section = "Unfinished"
		}
		root = append(root, n)
		entries[n] = menuEntry{flow: f, unfinished: &u}
	}

	type placed struct {
		section string
		flow    *engine.Flow
	}
	var order []placed
	seen := map[*engine.Flow]bool{}
	for _, s := range menu {
		for _, f := range s.Flows {
			if !seen[f] {
				order, seen[f] = append(order, placed{s.Name, f}), true
			}
		}
	}
	for _, f := range flows {
		if !seen[f] {
			order, seen[f] = append(order, placed{"More", f}), true
		}
	}
	// A path that begins another is a group, whether or not it is a command
	// too.
	isGroup := map[string]bool{}
	for _, p := range order {
		for i := 1; i < len(p.flow.Path); i++ {
			isGroup[strings.Join(p.flow.Path[:i], " ")] = true
		}
	}

	section := ""
	addRoot := func(n *ui.MenuNode, s string) {
		if s != section {
			n.Section, section = s, s
		}
		root = append(root, n)
	}
	groupNodes := map[string]*ui.MenuNode{}
	var groupOf func(path []string, s string) *ui.MenuNode
	groupOf = func(path []string, s string) *ui.MenuNode {
		key := strings.Join(path, " ")
		if g := groupNodes[key]; g != nil {
			return g
		}
		d := groups[path[len(path)-1]]
		label := d.Title
		if label == "" {
			label = d.About
		}
		g := &ui.MenuNode{Name: path[len(path)-1], Path: key, Label: label}
		groupNodes[key] = g
		if len(path) == 1 {
			addRoot(g, s)
		} else {
			parent := groupOf(path[:len(path)-1], s)
			parent.Children = append(parent.Children, g)
		}
		return g
	}
	for _, p := range order {
		f := p.flow
		key := strings.Join(f.Path, " ")
		n := &ui.MenuNode{Name: f.Path[len(f.Path)-1], Label: f.Title, Path: key, Guide: guideOf(f)}
		entries[n] = menuEntry{flow: f}
		switch {
		case isGroup[key]:
			g := groupOf(f.Path, p.section)
			g.Children = append([]*ui.MenuNode{n}, g.Children...)
			if g.Label == "" {
				g.Label = f.Title
			}
		case len(f.Path) == 1:
			addRoot(n, p.section)
		default:
			g := groupOf(f.Path[:len(f.Path)-1], p.section)
			g.Children = append(g.Children, n)
		}
	}
	for _, g := range groupNodes {
		about := groups[g.Name].About
		if about == "" {
			about = g.Label
		}
		g.Guide = groupGuide(g, about)
	}
	return root, entries
}

// attachForms gives each command of the menu its options: an unfinished
// run's start with the answers it kept.
func attachForms(ctx context.Context, entries map[*ui.MenuNode]menuEntry, opts engine.Options) {
	for n, e := range entries {
		var start map[string]string
		if e.unfinished != nil {
			start = maps.Clone(e.unfinished.Answers)
		}
		n.Form = newFlowForm(ctx, e.flow, opts, start, nil)
	}
}

// groupGuide is what the menu shows of a group beside the list: how to run
// its commands, what it is for, and each of them, what it does first and its
// command under it.
func groupGuide(g *ui.MenuNode, about string) ui.Guide {
	usage := "fleetmgr " + g.Path + " COMMAND"
	if g.Children[0].Path == g.Path {
		usage = "fleetmgr " + g.Path + " [COMMAND]"
	}
	gd := ui.Guide{Usage: usage}
	if about != "" {
		gd.About = []string{about + "."}
	}
	for _, c := range g.Children {
		name := c.Label
		if name == "" {
			name = c.Path
		}
		gd.Commands = append(gd.Commands, ui.GuideItem{Name: name, Text: "fleetmgr " + c.Path})
	}
	return gd
}
