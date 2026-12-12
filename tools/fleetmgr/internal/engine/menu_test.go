package engine

import (
	"strings"
	"testing"

	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/ui"
)

// outline writes a tree a row a line, indented by its depth: the section in
// brackets, a group's name with › and its description.
func outline(nodes []*ui.MenuNode, depth int) string {
	var b strings.Builder
	for _, n := range nodes {
		b.WriteString(strings.Repeat("  ", depth))
		if n.Section != "" {
			b.WriteString("[" + n.Section + "] ")
		}
		b.WriteString(n.Name)
		if len(n.Children) > 0 {
			b.WriteString(" › " + n.Label)
		}
		b.WriteString("\n")
		b.WriteString(outline(n.Children, depth+1))
	}
	return b.String()
}

// The tree follows the command line: groups from the paths, in the menu's
// order, a command that is a group too first in its group, and the flows off
// the menu last.
func TestMenuTreeFollowsThePaths(t *testing.T) {
	fl := func(path ...string) *Flow {
		return &Flow{Path: path, Title: "Title of " + strings.Join(path, " "), Short: "Does it"}
	}
	check, sync := fl("host", "check"), fl("host", "sync")
	prep, install := fl("install", "prep"), fl("install")
	doctor := fl("doctor")
	initf, set := fl("user", "init"), fl("user", "secret", "set")
	docs := fl("docs")
	menu := []Section{
		{Name: "Hosts", Flows: []*Flow{check, sync}},
		{Name: "This machine", Flows: []*Flow{prep, install, doctor}},
		{Name: "Yours", Flows: []*Flow{initf, set}},
	}
	all := []*Flow{check, sync, prep, install, doctor, initf, set, docs}
	tree, entries := menuTree(all, Groups{"host": {About: "Work on one host"}, "user": {About: "Your own"}, "secret": {About: "Your secrets"}}, menu, nil)
	want := `[Hosts] host › Work on one host
  check
  sync
[This machine] install › Title of install
  install
  prep
doctor
[Yours] user › Your own
  init
  secret › Your secrets
    set
[More] docs
`
	if got := outline(tree, 0); got != want {
		t.Errorf("got\n%s\nwant\n%s", got, want)
	}
	byPath := map[string]*Flow{}
	var walk func([]*ui.MenuNode)
	walk = func(nodes []*ui.MenuNode) {
		for _, n := range nodes {
			if len(n.Children) > 0 {
				walk(n.Children)
				continue
			}
			byPath[n.Path] = entries[n].flow
		}
	}
	walk(tree)
	for _, f := range all {
		if byPath[strings.Join(f.Path, " ")] != f {
			t.Errorf("%v is not where its path says", f.Path)
		}
	}
	host := tree[0]
	if host.Guide.Usage != "fleetmgr host COMMAND" || host.Guide.About[0] != "Work on one host." ||
		len(host.Guide.Commands) != 2 || host.Guide.Commands[1] != (ui.GuideItem{Name: "Title of host sync", Text: "fleetmgr host sync"}) {
		t.Errorf("host's guide %+v", host.Guide)
	}
	if u := tree[1].Guide.Usage; u != "fleetmgr install [COMMAND]" {
		t.Errorf("install's usage %q", u)
	}
	if g := host.Children[0].Guide; g.Usage != "fleetmgr host check" {
		t.Errorf("a command's guide is its flow's: %+v", g)
	}
}
