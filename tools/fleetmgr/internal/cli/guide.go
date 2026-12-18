package cli

import (
	"strings"

	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/engine"
	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/ui"
)

// guideOf is what the menu shows of a flow beside the list, from the same
// description as its runbook: the usage line, the examples, what it is for,
// the steps with their reasons (not their commands: --dry-run shows those),
// the flags. It is plain text, so no prose escaping.
func guideOf(f *engine.Flow) ui.Guide {
	d := engine.Describe(f)
	g := ui.Guide{Usage: "fleetmgr " + d.Usage, Needs: d.Needs}
	if d.Example != "" {
		g.Examples = strings.Split(d.Example, "\n")
	}
	g.About = append(g.About, d.Short+".")
	if d.Long != "" {
		g.About = append(g.About, strings.Split(d.Long, "\n\n")...)
	}
	for _, s := range d.Steps {
		g.Steps = append(g.Steps, ui.GuideItem{Name: engine.DocText(s.Title), Text: engine.DocText(s.Why)})
	}
	g.StepsNote = "--dry-run shows every command a step runs."
	for _, fl := range d.Flags {
		flag := fl.Long
		if fl.Short != "" {
			flag = "-" + fl.Short + ", " + flag
		}
		g.Flags = append(g.Flags, ui.GuideItem{Name: flag, Text: engine.DocText(fl.Help)})
	}
	return g
}
