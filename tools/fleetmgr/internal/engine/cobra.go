package engine

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/spf13/cobra"

	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/ui"
)

// Group describes an intermediate command, such as "host". Title names it
// in the menu as a task, short enough for a row; About says what its
// commands are for, in the menu's guide and in --help.
type Group struct{ Title, About string }

// Groups describes the intermediate commands by name.
type Groups map[string]Group

// Mount adds a command for every flow under root, creating the intermediate
// commands from groups, and makes root itself offer the menu when it runs
// without arguments on a terminal.
func Mount(root *cobra.Command, flows []*Flow, groups Groups, menu []Section) {
	mount(root, flows, groups, menu, runFlow)
}

// runFunc is what a command does with the flow it names and the values its
// line gives: run it, or, in a test, keep them.
type runFunc func(ctx context.Context, f *Flow, opts Options, given map[string]string) error

func mount(root *cobra.Command, flows []*Flow, groups Groups, menu []Section, run runFunc) {
	opts := &Options{}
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

func command(f *Flow, opts *Options, run runFunc) *cobra.Command {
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
		help := in.FlagHelp()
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

// FlagHelp is what a flag says about its value: its help, else its prompt.
// The flag says what the value is; prompts are questions.
func (in Input) FlagHelp() string {
	if in.Help != "" {
		return in.Help
	}
	return in.Prompt
}

// RestArg is the name of the last positional argument when the flow lets it
// take every word that remains (Flow.Rest), such as the hosts of
// fleetmgr user password [HOST]...; otherwise empty.
func (f *Flow) RestArg() string {
	if !f.Rest || len(f.Args) == 0 {
		return ""
	}
	return f.Args[len(f.Args)-1]
}
