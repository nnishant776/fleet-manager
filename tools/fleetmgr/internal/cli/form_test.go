package cli

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/engine"
	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/ui"
)

func formFlow(calls map[string]int) *engine.Flow {
	return &engine.Flow{
		Path: []string{"host", "check"}, Title: "Check a host", Args: []string{"host"},
		Inputs: []engine.Input{
			{Name: "flake", Prompt: "Configuration", Other: "Another",
				Default: func(*engine.Ctx) (string, error) { return "/etc/nixos", nil },
				Choices: func(x *engine.Ctx) ([]string, error) { calls["choices"]++; return []string{"inventory"}, nil },
				Ask:     func(x *engine.Ctx) bool { return x.Options.Menu }},
			{Name: "host", Prompt: "Which host?", Pattern: `^[a-z0-9-]+$`, Short: "H"},
			{Name: "address", Prompt: "Address of {{.host}}", Default: func(x *engine.Ctx) (string, error) {
				calls["address"]++
				return x.Value("host"), nil
			}},
			{Name: "kind", Prompt: "Kind", Pattern: `^(hardware|software)$`, Default: func(*engine.Ctx) (string, error) { return "hardware", nil }},
			{Name: "role", Prompt: "Role", OneOf: []string{"server", "desktop"}, Optional: true},
			{Name: "pin", Prompt: "PIN", Secret: true},
			{Name: "pin-file", Prompt: "PIN file", Optional: true, Skip: func(x *engine.Ctx) bool { return x.Value("kind") != "software" }},
			{Name: "disk", Prompt: "Disks", Many: true, Optional: true},
			{Name: "sync", Prompt: "Sync?", Bool: true},
			{Name: "repo", Prompt: "Repository", Default: func(*engine.Ctx) (string, error) { return "", errors.New("no checkout here") }},
		},
		Steps: []engine.Step{{Title: "Reach {{.host}}"}},
	}
}

func TestFormFieldsFollowTheInputs(t *testing.T) {
	ff := newFlowForm(context.Background(), formFlow(map[string]int{}), engine.Options{}, nil, &engine.Fake{})
	type row struct {
		name     string
		kind     ui.FieldKind
		options  []string
		required bool
		always   bool
	}
	var got []row
	for _, fd := range ff.Fields() {
		got = append(got, row{fd.Name, fd.Kind, fd.Options, fd.Required, fd.Always})
	}
	want := []row{
		{"flake", ui.ChooseField, nil, true, true},
		{"host", ui.TextField, nil, true, false},
		{"address", ui.TextField, nil, true, false},
		{"kind", ui.RadioField, []string{"hardware", "software"}, true, false},
		{"role", ui.RadioField, []string{"", "server", "desktop"}, false, false},
		{"pin-file", ui.TextField, nil, false, false},
		{"disk", ui.ManyField, nil, false, false},
		{"sync", ui.SwitchField, nil, false, false},
		{"repo", ui.TextField, nil, true, false},
		{"dry-run", ui.SwitchField, nil, false, false},
		{"yes", ui.SwitchField, nil, false, false},
		{"verbose", ui.SwitchField, nil, false, false},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got  %v\nwant %v", got, want)
	}
	if fd := ff.Fields()[1]; fd.Flag != "-H, --host" || fd.Prompt != "Which host?" {
		t.Errorf("host: %+v", fd)
	}
	if fd := ff.Fields()[9]; fd.Section != "Every command" || fd.Help != helpDryRun {
		t.Errorf("dry-run: %+v", fd)
	}
}

func TestFormWorksOutTheValues(t *testing.T) {
	ff := newFlowForm(context.Background(), formFlow(map[string]int{}), engine.Options{}, nil, &engine.Fake{})
	byName := func(given map[string]string) map[string]ui.FieldState {
		out := map[string]ui.FieldState{}
		for i, st := range ff.Work(given) {
			out[ff.Fields()[i].Name] = st
		}
		return out
	}
	st := byName(map[string]string{})
	for name, want := range map[string]ui.FieldState{
		"flake":    {Default: "/etc/nixos", Prompt: "Configuration"},
		"host":     {Err: "host must not be empty", Prompt: "Which host?"},
		"address":  {Err: "address must not be empty", Prompt: "Address of HOST"},
		"kind":     {Default: "hardware", Prompt: "Kind"},
		"pin-file": {Hidden: true},
		"sync":     {Default: "false", Prompt: "Sync?"},
		"repo":     {Err: "its default could not be worked out: no checkout here", Prompt: "Repository"},
		"dry-run":  {Default: "false", Prompt: "Only look, change nothing?", Help: helpDryRun},
	} {
		if st[name] != want {
			t.Errorf("%s: got %+v, want %+v", name, st[name], want)
		}
	}
	st = byName(map[string]string{"host": "pi1", "kind": "software", "repo": "secrets", "role": "laptop"})
	if st["address"] != (ui.FieldState{Default: "pi1", Prompt: "Address of pi1"}) {
		t.Errorf("address follows the host: %+v", st["address"])
	}
	if st["pin-file"].Hidden || st["host"].Err != "" || st["repo"].Err != "" {
		t.Errorf("given values: %+v", st)
	}
	if st["role"].Err != `role: "laptop" is not one of server, desktop` {
		t.Errorf("role: %+v", st["role"])
	}
	if st := byName(map[string]string{"host": "Pi 1"}); st["host"].Err == "" {
		t.Error("a host off the pattern will do")
	}
}

// A default or a list worked out once is not worked out again until a value
// before it changes: not for a value after it, not for the same values.
func TestFormRemembersWhatItWorkedOut(t *testing.T) {
	calls := map[string]int{}
	ff := newFlowForm(context.Background(), formFlow(calls), engine.Options{}, nil, &engine.Fake{})
	ff.Work(map[string]string{"host": "pi1"})
	ff.Work(map[string]string{"host": "pi1"})
	ff.Work(map[string]string{"host": "pi1", "sync": "true", "disk": "a\nb"})
	if calls["address"] != 1 {
		t.Errorf("address worked out %d times for one host", calls["address"])
	}
	ff.Work(map[string]string{"host": "pi2"})
	if calls["address"] != 2 {
		t.Errorf("address worked out %d times for two hosts", calls["address"])
	}
	for range 2 {
		if got, err := ff.Choices("flake", map[string]string{"host": "pi1"}); err != nil || !reflect.DeepEqual(got, []string{"/etc/nixos", "inventory"}) {
			t.Errorf("choices %q, %v", got, err)
		}
	}
	if calls["choices"] != 1 {
		t.Errorf("choices worked out %d times", calls["choices"])
	}

	// What it added to the values comes back with it: a case worked out once
	// by the first input's Skip, which the next ones read.
	cases := 0
	kase := func(x *engine.Ctx) string {
		if c := x.Value("case"); c != "" {
			return c
		}
		cases++
		x.Values["case"] = "machine"
		return "machine"
	}
	f := &engine.Flow{Path: []string{"t"}, Inputs: []engine.Input{
		{Name: "host"},
		{Name: "admin", Skip: func(x *engine.Ctx) bool { return kase(x) != "machine" }},
		{Name: "key", Skip: func(x *engine.Ctx) bool { return kase(x) != "machine" }},
		{Name: "later", Optional: true},
	}}
	ff = newFlowForm(context.Background(), f, engine.Options{}, nil, &engine.Fake{})
	ff.Work(map[string]string{"host": "a"})
	ff.Work(map[string]string{"host": "a", "later": "x"})
	if cases != 1 {
		t.Errorf("the case was worked out %d times", cases)
	}
}

// A default that panics marks its field; it does not take the screen down.
func TestFormSurvivesAPanic(t *testing.T) {
	f := &engine.Flow{Path: []string{"t"}, Inputs: []engine.Input{
		{Name: "x", Default: func(*engine.Ctx) (string, error) { panic("boom") }},
	}}
	st := newFlowForm(context.Background(), f, engine.Options{}, nil, &engine.Fake{}).Work(nil)
	if !strings.Contains(st[0].Err, "boom") {
		t.Errorf("got %+v", st[0])
	}
}

func TestFormLineAndStart(t *testing.T) {
	ff := newFlowForm(context.Background(), formFlow(map[string]int{}), engine.Options{DryRun: true, Verbose: true}, map[string]string{"host": "pi1"}, &engine.Fake{})
	if got := ff.Start(); !reflect.DeepEqual(got, map[string]string{"host": "pi1", "dry-run": "true", "verbose": "true"}) {
		t.Errorf("start %v", got)
	}
	line := ff.Line(map[string]string{"host": "pi1", "address": "192.0.2.10", "sync": "true", "kind": "software",
		"disk": "main=/dev/sda\nthe data", "dry-run": "true", "flake": "inventory"})
	want := "fleetmgr host check pi1 --flake inventory --address 192.0.2.10 --kind software --disk main=/dev/sda --disk 'the data' --sync --dry-run"
	if line != want {
		t.Errorf("got  %s\nwant %s", line, want)
	}
	if got := ff.Line(map[string]string{"sync": "false"}); got != "fleetmgr host check --sync=false" {
		t.Errorf("got %s", got)
	}
}

func TestFixedSet(t *testing.T) {
	for _, tc := range []struct {
		in   engine.Input
		want []string
	}{
		{engine.Input{OneOf: []string{"a", "b"}}, []string{"a", "b"}},
		{engine.Input{Pattern: `^(hardware|software)$`}, []string{"hardware", "software"}},
		{engine.Input{Pattern: `^(x86_64-linux|aarch64-linux)$`}, []string{"x86_64-linux", "aarch64-linux"}},
		{engine.Input{Pattern: `^(a|b.*)$`}, nil},
		{engine.Input{Pattern: `^[a-z]+$`}, nil},
		{engine.Input{Pattern: `^(only)$`}, nil},
		{engine.Input{}, nil},
	} {
		if got := fixedSet(tc.in); !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%+v: got %q", tc.in, got)
		}
	}
}

// The plan is the steps a run would show, filled in with the values, those
// it hides left out, and the secrets it will ask for.
func TestFormPlan(t *testing.T) {
	hides := 0
	f := &engine.Flow{Path: []string{"t"}, Inputs: []engine.Input{
		{Name: "host"},
		{Name: "password", Prompt: "Password for {{.host}}", Secret: true},
		{Name: "admin-password", Prompt: "Sudo password", Secret: true, Optional: true},
		{Name: "pin", Prompt: "PIN", Secret: true, Skip: func(x *engine.Ctx) bool { return x.Value("host") != "pi9" }},
		{Name: "sync", Bool: true},
	}, Steps: []engine.Step{
		{Title: "Reach {{.host}}"},
		{Title: "Sync it", Hide: func(x *engine.Ctx) bool { hides++; return x.Value("sync") != "true" }},
		{Title: "Write {{.host}}'s folder in {{.where}}"},
		{Title: "Only in a dry run", Hide: func(x *engine.Ctx) bool { return !x.Options.DryRun }},
	}}
	ff := newFlowForm(context.Background(), f, engine.Options{}, nil, &engine.Fake{})
	p := ff.Plan(map[string]string{"host": "pi1"})
	want := ui.Plan{Steps: []string{"Reach pi1", "Write pi1's folder in WHERE"}, Asks: []string{"Password for pi1"},
		Note: "Each step shows its command, and asks before it changes anything."}
	if !reflect.DeepEqual(p, want) {
		t.Errorf("got  %+v\nwant %+v", p, want)
	}
	p = ff.Plan(map[string]string{"host": "pi9", "sync": "true", "dry-run": "true"})
	want = ui.Plan{Steps: []string{"Reach pi9", "Sync it", "Write pi9's folder in WHERE", "Only in a dry run"},
		Asks: []string{"Password for pi9", "PIN"}, Note: "Each step shows its command, and asks before it changes anything."}
	if !reflect.DeepEqual(p, want) {
		t.Errorf("got  %+v\nwant %+v", p, want)
	}
	ff.Plan(map[string]string{"host": "pi1"})
	if hides != 2 {
		t.Errorf("hide asked %d times for two sets of values", hides)
	}
}
