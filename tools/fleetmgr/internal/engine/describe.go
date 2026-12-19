package engine

import (
	"regexp"
	"strings"

	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/run"
)

// Doc is what a flow is, as data, for whatever shows it: a runbook page,
// the menu's guide, a help screen. Text keeps its placeholders, such as
// {{.host}}; each of them writes those its own way (DocText, FillIn).
type Doc struct {
	Name    string // the command's path, as in host check
	Usage   string // the path and the arguments, as in host check [HOST]
	Short   string
	Long    string
	Example string
	Flags   []FlagDoc
	Report  bool // every step runs, and the run fails at the end if one found a problem
	Steps   []StepDoc
	Needs   []string // the tools it needs on the PATH
}

// FlagDoc is one flag of a flow's command.
type FlagDoc struct {
	Long  string // --disk; --key-stdin for a secret, which is read from standard input
	Short string // d for -d; empty when there is none
	Help  string
}

// StepDoc is one step of a flow.
type StepDoc struct {
	Title    string
	Why      string
	Commands []string // as a person would type them, with the values as names
	Shows    []string // the fixed text the step shows
}

// Describe is what f is, from its definition.
func Describe(f *Flow) Doc {
	name := strings.Join(f.Path, " ")
	d := Doc{Name: name, Usage: name, Short: f.Short, Long: f.Long, Example: f.Example, Report: f.Report, Needs: f.Needs}
	for _, a := range f.Args {
		d.Usage += " [" + strings.ToUpper(a) + "]"
	}
	if f.RestArg() != "" {
		d.Usage += "..."
	}
	for _, in := range f.Inputs {
		fd := FlagDoc{Long: "--" + in.Name, Short: in.Short, Help: in.FlagHelp()}
		if in.Secret {
			fd.Long, fd.Short = "--"+in.Name+"-stdin", ""
			fd.Help = "read the " + in.Name + " from standard input, instead of being asked. " + fd.Help
		}
		if in.Many {
			fd.Help += "; may be given more than once"
		}
		d.Flags = append(d.Flags, fd)
	}
	for _, s := range f.Steps {
		sd := StepDoc{Title: s.Title, Why: s.Why, Commands: commands(s.Do)}
		for _, text := range shows(s.Do) {
			sd.Shows = append(sd.Shows, string(text))
		}
		d.Steps = append(d.Steps, sd)
	}
	return d
}

// placeholder is a {{.name}} or {{index . "name"}} in a flow's text.
var placeholder = regexp.MustCompile(`\{\{\s*(?:index \. "([^"]+)"|\.([A-Za-z0-9_-]+))\s*\}\}`)

// FillIn writes the values a flow's text names in place of its
// placeholders, and those it has no value for, such as one a step finds, as
// names in capitals: {{.host}} is pi1, or HOST.
func FillIn(values map[string]string, s string) string {
	return placeholder.ReplaceAllStringFunc(s, func(m string) string {
		p := placeholder.FindStringSubmatch(m)
		if v := values[p[1]+p[2]]; v != "" {
			return v
		}
		return strings.ToUpper(p[1] + p[2])
	})
}

// DocText writes a flow's placeholders as the names they stand for, in
// capitals, as in a usage line: {{.host}} becomes HOST.
func DocText(s string) string { return FillIn(nil, s) }

// commands is what an action runs, as a person would type it, for the
// actions that are plain commands, and the steps written in Go that name
// theirs (Documented); another step written in Go shows its commands only
// when it runs.
func commands(a Action) []string {
	switch a := a.(type) {
	case *Command:
		return []string{a.doc()}
	case seq:
		var all []string
		for _, s := range a {
			all = append(all, commands(s)...)
		}
		return all
	case checks:
		var all []string
		for _, p := range a {
			all = append(all, p.Cmd.doc())
		}
		return all
	case documented:
		var all []string
		for _, c := range a.cmds {
			all = append(all, c.doc())
		}
		return all
	}
	return nil
}

// doc is the command as a runbook shows it: as a dry run would, with the
// values as names.
func (self *Command) doc() string {
	s := Spec{Name: DocText(self.name), Dir: DocText(self.dir), StdinNote: self.noteFor(nil), LiveOnly: self.liveOnly}
	for _, a := range self.args {
		s.Args = append(s.Args, DocText(a))
	}
	for _, kv := range self.env {
		s.Env = append(s.Env, DocText(kv))
	}
	return run.Display(s, true)
}

// shows is the fixed text an action shows, on its own or within a sequence.
func shows(a Action) []show {
	switch a := a.(type) {
	case show:
		return []show{a}
	case seq:
		var all []show
		for _, s := range a {
			all = append(all, shows(s)...)
		}
		return all
	}
	return nil
}

// FlagHelp is what a flag says about its value: its help, else its prompt.
// The flag says what the value is; prompts are questions.
func (self Input) FlagHelp() string {
	if self.Help != "" {
		return self.Help
	}
	return self.Prompt
}

// RestArg is the name of the last positional argument when the flow lets it
// take every word that remains (Flow.Rest), such as the hosts of
// fleetmgr user password [HOST]...; otherwise empty.
func (self *Flow) RestArg() string {
	if !self.Rest || len(self.Args) == 0 {
		return ""
	}
	return self.Args[len(self.Args)-1]
}
