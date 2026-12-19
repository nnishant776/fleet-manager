// Package cli puts flows in front of a person: a command for each on the
// command line (Mount), and the menu that fleetmgr shows when run alone on a
// terminal, with a guide and an options screen for each command. What it
// shows of a flow comes from the flow's description (engine.Describe); the
// run itself is the engine's.
package cli

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/spf13/cobra"

	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/engine"
	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/ui"
)

// Mount adds a command for every flow under root, creating the intermediate
// commands from groups, and makes root itself offer the menu when it runs
// without arguments on a terminal.
func Mount(root *cobra.Command, flows []*engine.Flow, groups engine.Groups, menu []engine.Section) {
	mount(root, flows, groups, menu, runFlow)
}

// runFunc is what a command does with the flow it names and the values its
// line gives: run it, or, in a test, keep them.
type runFunc func(ctx context.Context, f *engine.Flow, opts engine.Options, given map[string]string) error

func mount(root *cobra.Command, flows []*engine.Flow, groups engine.Groups, menu []engine.Section, run runFunc) {
	opts := &engine.Options{}
	root.PersistentFlags().BoolVarP(&opts.Yes, "yes", "y", false, helpYes)
	root.PersistentFlags().BoolVar(&opts.DryRun, "dry-run", false, helpDryRun)
	root.PersistentFlags().BoolVar(&opts.Verbose, "verbose", false, helpVerbose)
	root.PersistentFlags().BoolVar(&opts.Resume, "resume", false, "go on with the answers an earlier, unfinished run of this kept, without asking")
	root.PersistentFlags().BoolVar(&opts.Forget, "forget", false, "drop the answers an earlier, unfinished run of this kept")

	for _, f := range flows {
		parent := root
		for _, name := range f.Path[:len(f.Path)-1] {
			parent = child(parent, name, groups[name].About)
		}
		parent.AddCommand(command(f, opts, run))
	}

	root.RunE = func(cmd *cobra.Command, args []string) error {
		return runMenu(cmd, flows, groups, menu, opts)
	}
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

func command(f *engine.Flow, opts *engine.Options, run runFunc) *cobra.Command {
	use := f.Path[len(f.Path)-1]
	for _, a := range f.Args {
		use += " [" + strings.ToUpper(a) + "]"
	}
	rest := f.RestArg()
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
			return run(cmd.Context(), f, *opts, given)
		},
	}
	for _, in := range f.Inputs {
		// A flag says what its value is; prompts are questions.
		help := cmp.Or(in.Help, in.Prompt)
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

func runFlow(ctx context.Context, f *engine.Flow, opts engine.Options, flags map[string]string) error {
	x := &engine.Ctx{
		Context: ctx,
		UI:      ui.New(app()),
		Runner:  engine.Exec{},
		Options: opts,
		Values:  map[string]string{},
		Stdin:   os.Stdin,
		// A fleetmgr command a flow runs is part of that flow's run.
		Resumable: os.Getenv(engine.SubrunEnv) == "",
	}
	x.UI.Bind(ctx)
	err := engine.RunWith(x, f, flags)
	if errors.Is(err, engine.ErrStopped) || errors.Is(err, ui.ErrCancelled) {
		return nil
	}
	return err
}
