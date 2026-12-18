package engine

import (
	"fmt"
	"strings"

	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/ui"
)

// The runbooks: every flow as a Markdown page, written from its definition,
// so that they say what the commands do and cannot drift from them.

// RunbookFile is the page a flow is written to, such as host-check.md.
func RunbookFile(f *Flow) string { return strings.Join(f.Path, "-") + ".md" }

// Runbooks renders a page for every flow and an index, README.md, keyed by
// file name.
func Runbooks(flows []*Flow) map[string]string {
	pages := map[string]string{}
	var index strings.Builder
	index.WriteString(generated)
	index.WriteString("# fleetmgr runbooks\n\n")
	index.WriteString("One page per command: what it is for, its flags, and its steps with the\n" +
		"commands they run. `fleetmgr` shows the same as it goes, and with `--dry-run` it\n" +
		"shows every step and command for a real host and changes nothing. `fleetmgr` with\n" +
		"no arguments offers these as a menu.\n\n")
	index.WriteString("| Command | What it does |\n|---|---|\n")
	for _, f := range flows {
		pages[RunbookFile(f)] = Runbook(f)
		fmt.Fprintf(&index, "| [`fleetmgr %s`](%s) | %s |\n", strings.Join(f.Path, " "), RunbookFile(f), cell(f.Short))
	}
	pages["README.md"] = index.String()
	return pages
}

const generated = "<!-- Written by `fleetmgr docs` from tools/fleetmgr/flows; edit the flows, not this. -->\n\n"

// Runbook renders one flow's page.
func Runbook(f *Flow) string {
	d := Describe(f)
	var b strings.Builder
	b.WriteString(generated)
	fmt.Fprintf(&b, "# fleetmgr %s\n\n", d.Name)
	fmt.Fprintf(&b, "%s.\n\n", prose(d.Short))
	if d.Long != "" {
		b.WriteString(prose(d.Long) + "\n\n")
	}

	b.WriteString("```\nfleetmgr " + d.Usage + " [flags]\n")
	if d.Example != "" {
		b.WriteString("\n")
		for _, line := range strings.Split(d.Example, "\n") {
			b.WriteString(strings.TrimPrefix(line, "  ") + "\n")
		}
	}
	b.WriteString("```\n\n")

	if len(d.Flags) > 0 {
		b.WriteString("## Flags\n\n| Flag | |\n|---|---|\n")
		for _, fl := range d.Flags {
			flag := "`" + fl.Long + "`"
			if fl.Short != "" {
				flag = "`-" + fl.Short + "`, " + flag
			}
			fmt.Fprintf(&b, "| %s | %s |\n", flag, cell(fl.Help))
		}
		b.WriteString("\n")
	}
	b.WriteString("Every command also takes `--dry-run` (show every step and command; look, but\n" +
		"change nothing), `-y`/`--yes` (run changes without asking) and `--verbose`.\n")
	if len(d.Flags) > 0 {
		b.WriteString("A value that is neither given nor has a default is asked for on a terminal.\n")
	}
	b.WriteString("\n")

	b.WriteString("## Steps\n\n")
	if d.Report {
		b.WriteString("Every step runs, whatever an earlier one found; the command fails at the end\n" +
			"if any found a problem.\n\n")
	}
	for i, s := range d.Steps {
		fmt.Fprintf(&b, "%d. **%s.**", i+1, prose(DocText(s.Title)))
		if s.Why != "" {
			b.WriteString(" " + prose(DocText(s.Why)))
		}
		b.WriteString("\n")
		if len(s.Commands) > 0 {
			b.WriteString("\n   ```\n")
			for _, c := range s.Commands {
				b.WriteString("   $ " + c + "\n")
			}
			b.WriteString("   ```\n")
		}
		for _, text := range s.Shows {
			b.WriteString("\n")
			for _, line := range strings.Split(prose(DocText(text)), "\n") {
				b.WriteString("   > " + strings.TrimSpace(line) + "\n")
			}
		}
		b.WriteString("\n")
	}
	if len(d.Needs) > 0 {
		b.WriteString("It needs `" + strings.Join(d.Needs, "`, `") + "` on the PATH; `fleetmgr doctor` says where to get them.\n")
	}
	return b.String()
}

// guideOf is what the menu shows of a flow beside the list, from the same
// text as its runbook: the usage line, the examples, what it is for, the steps
// with their reasons (not their commands: --dry-run shows those), the flags.
// It is plain text, so no prose escaping.
func guideOf(f *Flow) ui.Guide {
	d := Describe(f)
	g := ui.Guide{Usage: "fleetmgr " + d.Usage, Needs: d.Needs}
	if d.Example != "" {
		g.Examples = strings.Split(d.Example, "\n")
	}
	g.About = append(g.About, d.Short+".")
	if d.Long != "" {
		g.About = append(g.About, strings.Split(d.Long, "\n\n")...)
	}
	for _, s := range d.Steps {
		g.Steps = append(g.Steps, ui.GuideItem{Name: DocText(s.Title), Text: DocText(s.Why)})
	}
	for _, fl := range d.Flags {
		flag := fl.Long
		if fl.Short != "" {
			flag = "-" + fl.Short + ", " + flag
		}
		g.Flags = append(g.Flags, ui.GuideItem{Name: flag, Text: DocText(fl.Help)})
	}
	return g
}

// cell keeps text inside one table cell.
func cell(s string) string {
	return strings.ReplaceAll(strings.ReplaceAll(prose(s), "|", `\|`), "\n", " ")
}

// prose escapes what Markdown would take for HTML outside code, such as the
// <name> in hosts/<name>.
func prose(s string) string { return strings.ReplaceAll(s, "<", `\<`) }
