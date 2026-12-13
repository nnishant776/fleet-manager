package flows

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/engine"
	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/ui"
)

// keptRuns gives the test a state folder of its own with two kept runs, as
// unfinished runs of host sync and secrets user-keys leave them, and returns
// the folder they are in.
func keptRuns(t *testing.T) string {
	t.Helper()
	state := t.TempDir()
	t.Setenv("XDG_STATE_HOME", state)
	dir := filepath.Join(state, "fleet", "runs")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	for name, u := range map[string]engine.Unfinished{
		"host-sync-pi1": {Flow: "host sync", Subject: "pi1", When: time.Now().Add(-time.Hour), Outcome: "failed",
			Step: 3, Of: 5, Title: "Switch the host", Answers: map[string]string{"host": "pi1", "flake": "inventory"}},
		"secrets-user-keys-alice": {Flow: "secrets user-keys", Subject: "alice", When: time.Now().Add(-2 * time.Hour),
			Outcome: "interrupted", Step: 1, Of: 2, Title: "Write the keys", Answers: map[string]string{"user": "alice"}},
	} {
		b, err := json.Marshal(u)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, name+".json"), b, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func runUnfinished(t *testing.T, f *engine.Flow, opts engine.Options, flags map[string]string) (error, string) {
	t.Helper()
	var out bytes.Buffer
	x := &engine.Ctx{
		Context:  context.Background(),
		UI:       ui.NewWith(&out, nil),
		Runner:   &engine.Fake{},
		Options:  opts,
		Values:   map[string]string{},
		Stdin:    strings.NewReader(""),
		LookPath: func(t string) (string, error) { return "/fake/bin/" + t, nil },
		// As from the command line, where a run that stops keeps its answers.
		Resumable: true,
	}
	err := engine.RunWith(x, f, flags)
	return err, out.String()
}

func kept(t *testing.T, dir string) []string {
	t.Helper()
	paths, _ := filepath.Glob(filepath.Join(dir, "*.json"))
	var names []string
	for _, p := range paths {
		names = append(names, strings.TrimSuffix(filepath.Base(p), ".json"))
	}
	return names
}

func TestUnfinishedListsTheKeptRuns(t *testing.T) {
	keptRuns(t)
	err, out := runUnfinished(t, Unfinished, engine.Options{}, nil)
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	for _, want := range []string{
		"host-sync-pi1\n",
		"  " + HostSync.Title + ", pi1: failed at step 3 of 5, Switch the host, on ",
		"  go on with  fleetmgr host sync pi1 --flake inventory\n",
		"secrets-user-keys-alice\n",
		"  " + SecretsUserKeys.Title + ", alice: interrupted at step 1 of 2, Write the keys, on ",
		"fleetmgr unfinished forget NAME forgets one, --all every one. Each is forgotten by itself 14 days after its run.",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	// Newest first.
	if strings.Index(out, "host-sync-pi1") > strings.Index(out, "secrets-user-keys-alice") {
		t.Errorf("order:\n%s", out)
	}
}

func TestUnfinishedWithNothingKept(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	err, out := runUnfinished(t, Unfinished, engine.Options{}, nil)
	if err != nil || !strings.Contains(out, "No unfinished runs are kept.") {
		t.Errorf("%v\n%s", err, out)
	}
	// Nothing to name, so nothing is asked, even without a terminal.
	err, out = runUnfinished(t, UnfinishedForget, engine.Options{}, nil)
	if err != nil || !strings.Contains(out, "✓ no unfinished runs are kept: nothing to forget") {
		t.Errorf("forget: %v\n%s", err, out)
	}
}

func TestUnfinishedForgetsOneRun(t *testing.T) {
	dir := keptRuns(t)
	err, out := runUnfinished(t, UnfinishedForget, engine.Options{Yes: true}, map[string]string{"run": "host-sync-pi1"})
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if got := kept(t, dir); len(got) != 1 || got[0] != "secrets-user-keys-alice" {
		t.Errorf("kept %v", got)
	}
	for _, want := range []string{"go on with  fleetmgr host sync pi1 --flake inventory", "✓ forgot host-sync-pi1"} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
}

func TestUnfinishedForgetsEveryRun(t *testing.T) {
	dir := keptRuns(t)
	err, out := runUnfinished(t, UnfinishedForget, engine.Options{Yes: true}, map[string]string{"all": "true"})
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if got := kept(t, dir); len(got) != 0 {
		t.Errorf("kept %v", got)
	}
	if !strings.Contains(out, "✓ forgot host-sync-pi1") || !strings.Contains(out, "✓ forgot secrets-user-keys-alice") {
		t.Errorf("output:\n%s", out)
	}
}

func TestUnfinishedForgetRefusesAnUnknownName(t *testing.T) {
	dir := keptRuns(t)
	err, out := runUnfinished(t, UnfinishedForget, engine.Options{Yes: true}, map[string]string{"run": "host-sync-nas"})
	if err == nil || !strings.Contains(out, "no unfinished run is named host-sync-nas: fleetmgr unfinished lists them") {
		t.Errorf("%v\n%s", err, out)
	}
	if got := kept(t, dir); len(got) != 2 {
		t.Errorf("kept %v", got)
	}
}

// It asks before it forgets: without a terminal or --yes it does nothing, a
// dry run does nothing either, and a run of it that stops keeps no
// unfinished run of its own.
func TestUnfinishedForgetAsksFirst(t *testing.T) {
	dir := keptRuns(t)
	flags := map[string]string{"run": "host-sync-pi1"}
	err, out := runUnfinished(t, UnfinishedForget, engine.Options{}, flags)
	if err == nil || !strings.Contains(out, "this step changes things: run on a terminal to be asked, or give --yes") {
		t.Errorf("%v\n%s", err, out)
	}
	if strings.Contains(out, "To go on") {
		t.Errorf("printed the line to go on:\n%s", out)
	}
	if got := kept(t, dir); len(got) != 2 {
		t.Errorf("kept %v", got)
	}
	if err, out := runUnfinished(t, UnfinishedForget, engine.Options{DryRun: true}, flags); err != nil || len(kept(t, dir)) != 2 {
		t.Errorf("dry run: %v, kept %v\n%s", err, kept(t, dir), out)
	}
}
