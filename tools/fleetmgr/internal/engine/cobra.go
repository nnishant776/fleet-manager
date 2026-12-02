package engine

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/ui"
)

// Groups describes the intermediate commands, such as "host", by name.
type Groups map[string]string

// Section is one part of the menu `fleetmgr` shows when run alone.
type Section struct {
	Name  string
	Flows []*Flow
}

// Mount adds a command for every flow under root, creating the intermediate
// commands from groups, and makes root itself offer the menu when it runs
// without arguments on a terminal.
func Mount(root *cobra.Command, flows []*Flow, groups Groups, menu []Section) {
	opts := &Options{}
	root.PersistentFlags().BoolVarP(&opts.Yes, "yes", "y", false, "run changes without asking first")
	root.PersistentFlags().BoolVar(&opts.DryRun, "dry-run", false, "show every step and command; look, but change nothing")
	root.PersistentFlags().BoolVar(&opts.Verbose, "verbose", false, "show all of each command's output")
	root.PersistentFlags().BoolVar(&opts.Resume, "resume", false, "go on with the answers an earlier, unfinished run of this kept, without asking")
	root.PersistentFlags().BoolVar(&opts.Forget, "forget", false, "drop the answers an earlier, unfinished run of this kept")

	for _, f := range flows {
		parent := root
		for _, name := range f.Path[:len(f.Path)-1] {
			parent = child(parent, name, groups[name])
		}
		parent.AddCommand(command(f, opts))
	}

	root.RunE = func(cmd *cobra.Command, args []string) error {
		u := ui.New()
		u.Bind(cmd.Context())
		if !u.Interactive() {
			return cmd.Help()
		}
		byPath := map[string]*Flow{}
		for _, f := range flows {
			byPath[strings.Join(f.Path, " ")] = f
		}
		// Choose, run, and come back to the menu, until the person quits. The
		// rows are made again each time, since a run may leave, or finish,
		// an unfinished one.
		choice := 0
		for {
			rows, listed := menuRows(menu, byPath, time.Now())
			if choice >= len(rows) {
				choice = 0
			}
			var err error
			choice, err = u.Menu("What do you want to do?", rows, choice)
			if errors.Is(err, ui.ErrCancelled) {
				return nil
			}
			if err != nil {
				return err
			}
			run := *opts
			run.Menu = true
			flags := map[string]string{}
			if l := listed[choice]; l.unfinished != nil {
				run.Resume = true
				if len(l.flow.Args) > 0 && l.unfinished.Subject != "" {
					flags[l.flow.Args[0]] = l.unfinished.Subject
				}
			}
			err = runFlow(cmd.Context(), listed[choice].flow, run, flags)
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
}

// menuEntry is what a menu row runs: a flow, and for a row that goes on with
// an unfinished run, that run.
type menuEntry struct {
	flow       *Flow
	unfinished *Unfinished
}

// menuRows are the menu's rows: the unfinished runs first, in a section of
// their own, then the menu's sections.
func menuRows(menu []Section, byPath map[string]*Flow, now time.Time) ([]ui.MenuRow, []menuEntry) {
	var rows []ui.MenuRow
	var listed []menuEntry
	for _, u := range ListUnfinished(now) {
		f := byPath[u.Flow]
		if f == nil {
			continue
		}
		label := "Go on: " + f.Title
		if u.Subject != "" {
			label += ", " + u.Subject
		}
		row := ui.MenuRow{Label: label, Path: u.Flow, Guide: guideOf(f)}
		if len(rows) == 0 {
			row.Section = "Unfinished"
		}
		rows = append(rows, row)
		listed = append(listed, menuEntry{flow: f, unfinished: &u})
	}
	for _, s := range menu {
		for i, f := range s.Flows {
			row := ui.MenuRow{Label: f.Title, Path: strings.Join(f.Path, " "), Guide: guideOf(f)}
			if i == 0 {
				row.Section = s.Name
			}
			rows = append(rows, row)
			listed = append(listed, menuEntry{flow: f})
		}
	}
	return rows, listed
}

func child(parent *cobra.Command, name, short string) *cobra.Command {
	for _, c := range parent.Commands() {
		if c.Name() == name {
			return c
		}
	}
	c := &cobra.Command{Use: name, Short: short}
	parent.AddCommand(c)
	return c
}

func command(f *Flow, opts *Options) *cobra.Command {
	use := f.Path[len(f.Path)-1]
	for _, a := range f.Args {
		use += " [" + strings.ToUpper(a) + "]"
	}
	rest := f.restArg()
	maxArgs := cobra.MaximumNArgs(len(f.Args))
	if rest != "" {
		use += "..."
		maxArgs = cobra.ArbitraryArgs
	}
	values := map[string]*string{}
	many := map[string]*[]string{}
	stdin := map[string]*bool{}
	bools := map[string]*bool{}
	cmd := &cobra.Command{
		Use:     use,
		Short:   f.Short,
		Long:    f.Long,
		Example: f.Example,
		Args:    maxArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			given := map[string]string{}
			for name, v := range values {
				if cmd.Flags().Changed(name) {
					given[name] = *v
				}
			}
			for name, v := range many {
				if cmd.Flags().Changed(name) {
					given[name] = strings.Join(*v, "\n")
				}
			}
			for name, v := range bools {
				if cmd.Flags().Changed(name) {
					given[name] = fmt.Sprint(*v)
				}
			}
			for name, v := range stdin {
				if *v {
					given[name+"-stdin"] = "true"
				}
			}
			for i, a := range args {
				name := f.Args[min(i, len(f.Args)-1)]
				if name == rest && i >= len(f.Args)-1 {
					// The last argument takes every word that remains, like the
					// values of a flag that may be given more than once.
					if prev := given[name]; prev != "" {
						a = prev + "\n" + a
					}
					given[name] = a
					continue
				}
				if _, dup := given[name]; dup {
					return fmt.Errorf("%s given both as an argument and as --%s", name, name)
				}
				given[name] = a
			}
			return runFlow(cmd.Context(), f, *opts, given)
		},
	}
	for _, in := range f.Inputs {
		help := flagHelp(in)
		if in.Secret {
			b := false
			stdin[in.Name] = &b
			cmd.Flags().BoolVar(&b, in.Name+"-stdin", false, "read the "+in.Name+" from standard input, instead of being asked")
			continue
		}
		if in.Bool {
			b := false
			bools[in.Name] = &b
			cmd.Flags().BoolVarP(&b, in.Name, in.Short, false, help)
			continue
		}
		if in.Many {
			var s []string
			many[in.Name] = &s
			cmd.Flags().StringArrayVarP(&s, in.Name, in.Short, nil, help+"; may be given more than once")
			continue
		}
		s := ""
		values[in.Name] = &s
		cmd.Flags().StringVarP(&s, in.Name, in.Short, "", help)
	}
	return cmd
}

func runFlow(ctx context.Context, f *Flow, opts Options, flags map[string]string) error {
	x := &Ctx{
		Context: ctx,
		UI:      ui.New(),
		Runner:  Exec{},
		Options: opts,
		Values:  map[string]string{},
		Stdin:   os.Stdin,
		flags:   flags,
		// A fleetmgr command a flow runs is part of that flow's run.
		Resumable: os.Getenv(SubrunEnv) == "",
	}
	x.UI.Bind(ctx)
	err := Run(x, f)
	if errors.Is(err, ErrStopped) || errors.Is(err, ui.ErrCancelled) {
		return nil
	}
	return err
}

// RunWith runs a flow with an explicit runner and UI, for tests.
func RunWith(x *Ctx, f *Flow, flags map[string]string) error {
	x.flags = flags
	return Run(x, f)
}

// flagHelp is what a flag says about its value: its help, else its prompt.
// The flag says what the value is; prompts are questions.
func flagHelp(in Input) string {
	if in.Help != "" {
		return in.Help
	}
	return in.Prompt
}

// restArg is the name of the last positional argument when the flow lets it
// take every word that remains (Flow.Rest), such as the hosts of
// fleetmgr user password [HOST]...; otherwise empty.
func (f *Flow) restArg() string {
	if !f.Rest || len(f.Args) == 0 {
		return ""
	}
	return f.Args[len(f.Args)-1]
}
