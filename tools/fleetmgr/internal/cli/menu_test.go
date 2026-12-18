package cli

import (
	"context"
	"errors"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/engine"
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
	fl := func(path ...string) *engine.Flow {
		return &engine.Flow{Path: path, Title: "Title of " + strings.Join(path, " "), Short: "Does it"}
	}
	check, sync := fl("host", "check"), fl("host", "sync")
	prep, install := fl("install", "prep"), fl("install")
	doctor := fl("doctor")
	initf, set := fl("user", "init"), fl("user", "secret", "set")
	docs := fl("docs")
	menu := []engine.Section{
		{Name: "Hosts", Flows: []*engine.Flow{check, sync}},
		{Name: "This machine", Flows: []*engine.Flow{prep, install, doctor}},
		{Name: "Yours", Flows: []*engine.Flow{initf, set}},
	}
	all := []*engine.Flow{check, sync, prep, install, doctor, initf, set, docs}
	tree, entries := menuTree(all, engine.Groups{"host": {About: "Work on one host"}, "user": {About: "Your own"}, "secret": {About: "Your secrets"}}, menu, nil)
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
	byPath := map[string]*engine.Flow{}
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

// checkFlow is a command for a host whose second step fails.
func checkFlow() *engine.Flow {
	return &engine.Flow{Path: []string{"host", "check"}, Title: "Check", Args: []string{"host"},
		Inputs: []engine.Input{{Name: "host"}, {Name: "address"}},
		Steps: []engine.Step{
			{Title: "one", Do: engine.Cmd("ok").ReadOnly()},
			{Title: "two", Do: engine.Cmd("fails").ReadOnly()},
		}}
}

// leaveUnfinished runs f with flags until it fails, as a person's run
// would, so that it keeps its answers.
func leaveUnfinished(t *testing.T, f *engine.Flow, flags map[string]string) {
	t.Helper()
	x := &engine.Ctx{
		Context: context.Background(),
		UI:      ui.NewWith(io.Discard, nil),
		Runner: &engine.Fake{Respond: func(s engine.Spec) (engine.Result, error) {
			if s.Name == "fails" {
				return engine.Result{Code: 1}, errors.New("exited with code 1")
			}
			return engine.Result{}, nil
		}},
		Values:    map[string]string{},
		Stdin:     strings.NewReader(""),
		Resumable: true,
	}
	if err := engine.RunWith(x, f, flags); err == nil {
		t.Fatal("the run did not fail")
	}
}

func TestMenuTreePutsUnfinishedRunsFirst(t *testing.T) {
	f := checkFlow()
	other := &engine.Flow{Path: []string{"host", "list"}, Title: "List"}
	when := time.Date(2026, 1, 2, 3, 4, 0, 0, time.Local)
	unfinished := []engine.Unfinished{
		{Flow: "host check", Subject: "nas", When: when, Outcome: "failed", Step: 2, Of: 3, Title: "two"},
		{Flow: "gone flow", Subject: "x", When: when},
	}

	tree, entries := menuTree([]*engine.Flow{f, other}, engine.Groups{"host": {About: "Hosts"}},
		[]engine.Section{{Name: "Hosts", Flows: []*engine.Flow{f, other}}}, unfinished)
	if len(tree) != 2 {
		t.Fatalf("root %+v", tree)
	}
	first := tree[0]
	if first.Section != "Unfinished" || first.Label != "Go on: Check, nas" || !first.Shortcut || first.Path != "host check" {
		t.Errorf("first row %+v", first)
	}
	if e := entries[first]; e.flow != f || e.unfinished == nil || e.unfinished.Subject != "nas" {
		t.Errorf("first entry %+v", e)
	}
	if want := "An earlier run failed at step 2 of 3, two, on 2026-01-02 03:04. x forgets the answers it kept."; first.Guide.About[0] != want {
		t.Errorf("guide %q", first.Guide.About)
	}
	host := tree[1]
	if host.Section != "Hosts" || host.Name != "host" || len(host.Children) != 2 {
		t.Fatalf("second row %+v", host)
	}
	if e := entries[host.Children[0]]; e.flow != f || e.unfinished != nil {
		t.Errorf("host check's entry %+v", e)
	}
}

// An unfinished run's row can be forgotten from the menu: Do drops the kept
// answers and says what it did.
func TestMenuTreeRowsForgetTheirRun(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	f := checkFlow()
	leaveUnfinished(t, f, map[string]string{"host": "nas", "address": "192.0.2.10"})
	tree, entries := menuTree([]*engine.Flow{f}, engine.Groups{"host": {About: "Hosts"}},
		[]engine.Section{{Name: "Hosts", Flows: []*engine.Flow{f}}}, engine.ListUnfinished(time.Now()))
	first := tree[0]
	if first.Forget == nil || first.Forget.Ask == "" {
		t.Fatalf("no Forget on %+v", first)
	}
	if entries[tree[1].Children[0]].unfinished != nil || tree[1].Children[0].Forget != nil {
		t.Error("host check's own row can be forgotten")
	}
	said, err := first.Forget.Do()
	if err != nil || said != "Forgot the answers kept for Check, nas." {
		t.Fatalf("Do: %q, %v", said, err)
	}
	if len(engine.ListUnfinished(time.Now())) != 0 {
		t.Error("still kept")
	}
	// Gone already, it is forgotten all the same.
	if _, err := first.Forget.Do(); err != nil {
		t.Errorf("again: %v", err)
	}
}
