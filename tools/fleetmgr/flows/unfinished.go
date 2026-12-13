package flows

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/engine"
)

// A run that stops before its end keeps its answers, so that running the
// command again offers them (see the engine's resume.go). These commands
// list what is kept and forget it, without running anything else.

// flowsByPath is every flow by its command, such as "host sync", for the
// lines that go on; filled in once the flows are all made.
var flowsByPath = map[string]*engine.Flow{}

func init() {
	for _, f := range All() {
		flowsByPath[strings.Join(f.Path, " ")] = f
	}
}

const keptWhere = "~/.local/state/fleet/runs"

// Unfinished lists the unfinished runs whose answers are kept.
var Unfinished = &engine.Flow{
	Path:  []string{"unfinished"},
	Title: "See the runs that did not finish",
	Short: "List the unfinished runs whose answers are kept, and the line that goes on with each",
	Long: "A run that fails, is interrupted or is stopped before its end keeps the answers it\n" +
		"was given, in " + keptWhere + ", so that running the same command for the same\n" +
		"subject again offers them. This lists them, newest first: each one's name, where it\n" +
		"stopped, and the line that goes on from it. fleetmgr unfinished forget drops them;\n" +
		"they are forgotten by themselves " + days(engine.RunMaxAge) + " after the run.",
	Example:      "  fleetmgr unfinished",
	KeepsNothing: true,
	Steps: []engine.Step{{
		Title: "List them",
		Why:   "What is kept in " + keptWhere + ": only answers, never what a run did.",
		Do:    engine.Func(listUnfinished),
	}},
}

// UnfinishedForget drops what unfinished runs kept.
var UnfinishedForget = &engine.Flow{
	Path:  []string{"unfinished", "forget"},
	Title: "Forget a run that did not finish",
	Short: "Drop the answers an unfinished run kept, or every one's, without running anything",
	Long: "Drops the answers an unfinished run kept, so that running its command again starts\n" +
		"afresh and the menu no longer offers to go on with it. Nothing else changes: what the\n" +
		"run did stays as it is, and the steps find it out again when the command runs.\n" +
		"fleetmgr unfinished lists the runs by name; --all forgets them all. In the menu, x on\n" +
		"an unfinished run's row does the same for that run.",
	Example: "  fleetmgr unfinished forget host-sync-pi1\n" +
		"  fleetmgr unfinished forget --all",
	Args:         []string{"run"},
	KeepsNothing: true,
	Inputs: []engine.Input{
		{Name: "all", Prompt: "Forget every unfinished run?", Bool: true,
			Help: "Every unfinished run's answers, rather than one's"},
		{Name: "run", Prompt: "Which run?", Choices: keptRunNames,
			Help: "The name fleetmgr unfinished lists for it, such as host-sync-pi1",
			// With --all, or with nothing kept, there is no run to name.
			Skip: func(x *engine.Ctx) bool {
				return x.Value("all") == "true" || len(engine.ListUnfinished(time.Now())) == 0
			}},
	},
	Steps: []engine.Step{{
		Title: "Forget the answers kept",
		Why:   "They are kept in " + keptWhere + ", one file a run; only that file goes.",
		Do:    engine.Func(forgetUnfinished),
	}},
}

func days(d time.Duration) string {
	return fmt.Sprintf("%d days", int(d.Hours()/24))
}

func keptRunNames(*engine.Ctx) ([]string, error) {
	var names []string
	for _, u := range engine.ListUnfinished(time.Now()) {
		names = append(names, u.Name)
	}
	return names, nil
}

// unfinishedLines describe a kept run: its name, where it stopped, and the
// line that goes on from it.
func unfinishedLines(u engine.Unfinished) []string {
	what := u.Flow
	line := "fleetmgr " + u.Flow
	if f := flowsByPath[u.Flow]; f != nil {
		what = f.Title
		line = engine.GoOnLine(f, u.Answers, engine.Options{})
	}
	if u.Subject != "" {
		what += ", " + u.Subject
	}
	stopped := fmt.Sprintf("%s on %s", u.Outcome, u.When.Local().Format("2006-01-02 15:04"))
	if u.Of > 0 {
		stopped = fmt.Sprintf("%s at step %d of %d, %s, on %s", u.Outcome, u.Step, u.Of, u.Title, u.When.Local().Format("2006-01-02 15:04"))
	}
	return []string{u.Name, "  " + what + ": " + stopped, "  go on with  " + line}
}

func listUnfinished(x *engine.Ctx) error {
	kept := engine.ListUnfinished(time.Now())
	if len(kept) == 0 {
		x.UI.Text("No unfinished runs are kept.")
		return nil
	}
	var lines []string
	for _, u := range kept {
		lines = append(lines, unfinishedLines(u)...)
		lines = append(lines, "")
	}
	lines = append(lines, "fleetmgr unfinished forget NAME forgets one, --all every one. Each is forgotten by itself "+
		days(engine.RunMaxAge)+" after its run.")
	x.UI.Text(strings.Join(lines, "\n"))
	return nil
}

func forgetUnfinished(x *engine.Ctx) error {
	kept := engine.ListUnfinished(time.Now())
	var forget []engine.Unfinished
	if x.Value("all") == "true" {
		forget = kept
	} else if name := x.Value("run"); name != "" {
		i := slices.IndexFunc(kept, func(u engine.Unfinished) bool { return u.Name == name })
		if i < 0 {
			return fmt.Errorf("no unfinished run is named %s: fleetmgr unfinished lists them", name)
		}
		forget = kept[i : i+1]
	}
	if len(forget) == 0 {
		x.UI.OK("no unfinished runs are kept: nothing to forget")
		return nil
	}
	var lines []string
	for _, u := range forget {
		lines = append(lines, unfinishedLines(u)...)
	}
	x.UI.Text(strings.Join(lines, "\n"))
	question := "Forget the answers this run kept?"
	if len(forget) > 1 {
		question = fmt.Sprintf("Forget the answers these %d runs kept?", len(forget))
	}
	if ok, err := x.Approve(question); err != nil || !ok {
		return err
	}
	for _, u := range forget {
		if err := u.Forget(); err != nil {
			return err
		}
		x.UI.OK("forgot " + u.Name)
	}
	return nil
}
