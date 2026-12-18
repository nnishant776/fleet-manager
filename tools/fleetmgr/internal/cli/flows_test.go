package cli_test

import (
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/nnishant776/fleet-manager/tools/fleetmgr/flows"
	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/cli"
	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/engine"
	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/ui"
)

// The menu reaches every command, each where its path says, and every group
// on the way says what it is for.
func TestMenuReachesEveryFlow(t *testing.T) {
	tree, runs := cli.MenuTree(flows.All(), flows.Groups, flows.Menu)
	found := map[*engine.Flow]int{}
	var walk func(nodes []*ui.MenuNode, above []string)
	walk = func(nodes []*ui.MenuNode, above []string) {
		for i, n := range nodes {
			path := append(slices.Clone(above), n.Name)
			if i == 0 && len(above) > 0 && n.Path == strings.Join(above, " ") {
				path = above // a group's own command, such as install's
			}
			if n.Path != strings.Join(path, " ") {
				t.Errorf("%q is under %q", n.Path, strings.Join(above, " "))
			}
			if len(n.Children) == 0 {
				f := runs[n]
				if f == nil {
					t.Errorf("%q runs no command", n.Path)
					continue
				}
				if !slices.Equal(f.Path, path) {
					t.Errorf("%q runs fleetmgr %s", n.Path, strings.Join(f.Path, " "))
				}
				if n.Label == "" {
					t.Errorf("%q has no title", n.Path)
				}
				found[f]++
				continue
			}
			ownCommand := n.Children[0].Path == n.Path
			if d := flows.Groups[n.Name]; (d.Title == "" || d.About == "") && !ownCommand {
				t.Errorf("the group %q has no title or description in flows.Groups", n.Path)
			}
			if n.Label == "" || len(n.Guide.About) == 0 || len(n.Guide.Commands) != len(n.Children) {
				t.Errorf("the group %q has no description or guide: %+v", n.Path, n.Guide)
			}
			walk(n.Children, path)
		}
	}
	walk(tree, nil)
	for _, f := range flows.All() {
		if found[f] != 1 {
			t.Errorf("fleetmgr %s is in the menu %d times, want once", strings.Join(f.Path, " "), found[f])
		}
	}
}

// samples are values to try for an option, the first its pattern takes:
// one that needs quoting, then one of each shape the patterns ask for. A new
// option whose pattern takes none of them fails the round trip below: add a
// value it takes.
var samples = []string{
	"pi1", "laptop3", "alice", "/dev/sda", "24.11", "5", "alice=/tmp/a.pub",
	"0123456789abcdef0123456789abcdef",
	"0123456789abcdef0123456789abcdef01234567",
	"0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
	"oci://registry.example.org/fleet", "Europe/Berlin", "en_US.UTF-8", "192.0.2.10",
	"age1qyqszqgpqyqszqgpqyqszqgpqyqszqgpqyqszqgpqyqszqgpqyqs3290gq",
	"conf.desktop.enable", "conf.desktop.enable=true",
}

// named are the samples tried first for options of these names, after the
// tricky value, so that the lines read like real ones.
var named = map[string]string{"user": "alice", "host": "pi1", "login": "admin", "address": "192.0.2.10",
	"after-boot": "11111111-1111-4111-8111-111111111111"}

// fill gives options values, as a person would on the options screen. The
// tricky value goes first; keep takes each option or not; on chooses the
// switches and the radio buttons.
func fill(t *testing.T, f *engine.Flow, form ui.Form, tricky string, keep func(i int) bool, on func(i int) bool) map[string]string {
	t.Helper()
	inputs := map[string]engine.Input{}
	for _, in := range f.Inputs {
		inputs[in.Name] = in
	}
	answers := map[string]string{}
	for i, fd := range form.Fields() {
		if !keep(i) {
			continue
		}
		switch fd.Kind {
		case ui.SwitchField:
			answers[fd.Name] = map[bool]string{true: "true", false: "false"}[on(i)]
			if _, ok := inputs[fd.Name]; !ok && !on(i) {
				delete(answers, fd.Name) // a switch every command takes is off unless given
			}
			continue
		case ui.RadioField:
			opts := slices.DeleteFunc(slices.Clone(fd.Options), func(s string) bool { return s == "" })
			answers[fd.Name] = opts[0]
			if on(i) {
				answers[fd.Name] = opts[len(opts)-1]
			}
			continue
		}
		var took []string
		for _, v := range append(append([]string{tricky, named[fd.Name]}, inputs[fd.Name].OneOf...), samples...) {
			if v != "" && form.Check(fd.Name, v) == nil {
				took = append(took, v)
			}
		}
		if len(took) == 0 {
			t.Errorf("fleetmgr %s --%s: none of the sample values will do; add one its pattern takes", strings.Join(f.Path, " "), fd.Name)
			continue
		}
		answers[fd.Name] = took[0]
		if fd.Kind == ui.ManyField && len(took) > 1 {
			answers[fd.Name] += "\n" + took[1]
		}
	}
	return answers
}

// shellWords splits a command line as a shell would, for the quoting
// fleetmgr writes: plain words, and words in single quotes, where a quote
// inside closes them, comes as \', and opens them again.
func shellWords(t *testing.T, line string) []string {
	t.Helper()
	var words []string
	var word strings.Builder
	started, quoted, escaped := false, false, false
	for _, r := range line {
		switch {
		case escaped:
			word.WriteRune(r)
			escaped = false
		case quoted && r == '\'':
			quoted = false
		case quoted:
			word.WriteRune(r)
		case r == '\'':
			quoted, started = true, true
		case r == '\\':
			escaped, started = true, true
		case r == ' ':
			if started {
				words = append(words, word.String())
				word.Reset()
				started = false
			}
		default:
			word.WriteRune(r)
			started = true
		}
	}
	if quoted || escaped {
		t.Fatalf("unfinished quoting in %s", line)
	}
	if started {
		words = append(words, word.String())
	}
	return words
}

// The command line the options screen shows is the command it runs: typed,
// it gives the same flow the same values, for every flow, with arguments
// given in order or left out, values that need quoting or look like flags,
// switches on and off, and options given more than once.
func TestFormLineRoundTripsThroughTheCommandLine(t *testing.T) {
	always := func(int) bool { return true }
	rounds := []struct {
		name   string
		tricky string
		keep   func(int) bool
		on     func(int) bool
	}{
		{"every option, quoted", "it's a b", always, always},
		{"every option, like a flag", "-v x", always, func(i int) bool { return i%2 == 1 }},
		{"every other option", "plain", func(i int) bool { return i%2 == 0 }, func(i int) bool { return i%4 == 0 }},
		{"the other half", "a\\b", func(i int) bool { return i%2 == 1 }, func(int) bool { return false }},
	}
	for _, f := range flows.All() {
		cmd := strings.Join(f.Path, " ")
		for _, r := range rounds {
			form := cli.NewForm(f, &engine.Fake{})
			answers := fill(t, f, form, r.tricky, r.keep, r.on)
			line := form.Line(answers)
			words := shellWords(t, line)
			if len(words) < 1+len(f.Path) || words[0] != "fleetmgr" || !slices.Equal(words[1:1+len(f.Path)], f.Path) {
				t.Errorf("%s (%s): the line is %s", cmd, r.name, line)
				continue
			}
			got, given, opts, err := cli.Parse(flows.All(), flows.Groups, words[1:])
			if err != nil {
				t.Errorf("%s (%s): %s: %v", cmd, r.name, line, err)
				continue
			}
			if got != f {
				t.Errorf("%s (%s): %s runs another flow", cmd, r.name, line)
				continue
			}
			want := maps.Clone(answers)
			wantOpts := engine.Options{}
			for name, flag := range map[string]*bool{"dry-run": &wantOpts.DryRun, "yes": &wantOpts.Yes, "verbose": &wantOpts.Verbose} {
				*flag = want[name] == "true"
				delete(want, name)
			}
			if !maps.Equal(given, want) {
				t.Errorf("%s (%s): %s\ngives %q\nwant  %q", cmd, r.name, line, given, want)
			}
			if opts != wantOpts {
				t.Errorf("%s (%s): %s gives the switches %+v, want %+v", cmd, r.name, line, opts, wantOpts)
			}
		}
	}
}

// Every option of every flow is on its options screen, in the flow's order,
// as the row its declaration calls for, and only secrets are left out: the
// run asks for those.
func TestFormHasEveryOption(t *testing.T) {
	for _, f := range flows.All() {
		cmd := strings.Join(f.Path, " ")
		fields := cli.NewForm(f, &engine.Fake{}).Fields()
		byName := map[string]ui.Field{}
		var names []string
		for _, fd := range fields {
			byName[fd.Name] = fd
			names = append(names, fd.Name)
		}
		var want []string
		for _, in := range f.Inputs {
			if in.Secret {
				continue
			}
			want = append(want, in.Name)
			fd := byName[in.Name]
			kind := ui.TextField
			switch {
			case in.Bool:
				kind = ui.SwitchField
			case in.Many:
				kind = ui.ManyField
			case len(cli.FixedSet(in)) > 0:
				kind = ui.RadioField
			case in.Choices != nil:
				kind = ui.ChooseField
			}
			if fd.Kind != kind {
				t.Errorf("fleetmgr %s --%s is a row of kind %v, want %v", cmd, in.Name, fd.Kind, kind)
			}
			if fd.Required != (!in.Optional && !in.Bool) {
				t.Errorf("fleetmgr %s --%s: required is %v", cmd, in.Name, fd.Required)
			}
			if !strings.Contains(fd.Flag, "--"+in.Name) {
				t.Errorf("fleetmgr %s --%s shows the flag %q", cmd, in.Name, fd.Flag)
			}
		}
		want = append(want, "dry-run", "yes", "verbose")
		if !slices.Equal(names, want) {
			t.Errorf("fleetmgr %s has the rows %v, want %v", cmd, names, want)
		}
	}
}

// host rekey and secrets user-remove: their defaults are worked out from the
// host and user given, and a login other than support's goes into the line.
func TestFormOfHostRekeyAndUserRemove(t *testing.T) {
	given := map[string]string{"user": "alice", "host": "pi1"}
	state := func(form ui.Form, given map[string]string) map[string]ui.FieldState {
		out := map[string]ui.FieldState{}
		states := form.Work(given)
		for i, fd := range form.Fields() {
			out[fd.Name] = states[i]
		}
		return out
	}

	rekey := cli.NewForm(flows.HostRekey, &engine.Fake{})
	s := state(rekey, map[string]string{"host": "pi1"})
	if s["address"].Default != "pi1" || s["user"].Default != "support" {
		t.Errorf("host rekey works out address %q and user %q", s["address"].Default, s["user"].Default)
	}
	for name, st := range s {
		if st.Hidden || st.Err != "" && name != "flake" {
			t.Errorf("host rekey --%s: %+v", name, st)
		}
	}
	if got, want := rekey.Line(map[string]string{"host": "pi1", "flake": "/tmp/inv", "address": "192.0.2.10"}),
		"fleetmgr host rekey pi1 --flake /tmp/inv --address 192.0.2.10"; got != want {
		t.Errorf("host rekey's line is %s, want %s", got, want)
	}

	remove := cli.NewForm(flows.SecretsUserRemove, &engine.Fake{})
	s = state(remove, given)
	if s["address"].Default != "pi1" || s["login"].Default != "support" {
		t.Errorf("secrets user-remove works out address %q and login %q", s["address"].Default, s["login"].Default)
	}
	if got, want := remove.Line(map[string]string{"user": "alice", "host": "pi1", "flake": "/tmp/inv", "login": "admin", "yes": "true"}),
		"fleetmgr secrets user-remove alice pi1 --flake /tmp/inv --login admin --yes"; got != want {
		t.Errorf("secrets user-remove's line is %s, want %s", got, want)
	}
}
