package flows

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/engine"
)

const testStore = "/nix/store/0123456789abcdfghijklmnpqrsvwxyz-source"

// hostNixFor is laptop3's folder holding files, in a checkout of its own,
// with nix eval answering info for every option asked about.
func hostNixFor(t *testing.T, files map[string]string, info optionInfo, override bool) (*hostNix, *engine.Ctx) {
	t.Helper()
	needTools(t, "nix-instantiate", "nixfmt")
	flake := t.TempDir()
	dir := filepath.Join(flake, "hosts", "laptop3")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for name, src := range files {
		p := filepath.Join(dir, filepath.FromSlash(name))
		_ = os.MkdirAll(filepath.Dir(p), 0o755)
		if err := os.WriteFile(p, []byte(src), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for i, f := range info.Files {
		if !strings.HasPrefix(f, "/") {
			info.Files[i] = testStore + "/" + f
		}
	}
	x, _, _ := newFakeCtx(func(s engine.Spec) (engine.Result, error) {
		args := strings.Join(s.Args, " ")
		switch {
		case s.Name == "nix" && strings.Contains(args, "darwinConfigurations"):
			return engine.Result{Stdout: "[]"}, nil
		case s.Name == "nix" && strings.Contains(args, "flake metadata"):
			return engine.Result{Stdout: `{"path":"` + testStore + `"}`}, nil
		case s.Name == "nix" && strings.Contains(args, ".options"):
			out, _ := json.Marshal([]optionInfo{info})
			return engine.Result{Stdout: string(out)}, nil
		case s.Name == "git":
			return engine.Result{}, nil
		}
		return engine.Result{}, errors.New("unexpected " + s.Name + " " + args)
	})
	x.Values["flake"] = flake
	if override {
		x.Values["override"] = "true"
	}
	h, err := openHostNix(x, "laptop3", "hosts/laptop3")
	if err != nil {
		t.Fatal(err)
	}
	return h, x
}

func strInfo(prio int, value string, files ...string) optionInfo {
	v, _ := json.Marshal(value)
	return optionInfo{Exists: true, Type: "str", Prio: prio, Files: files, Defined: true, HasValue: true, Value: v}
}

func listInfo(prio int, items []string, files ...string) optionInfo {
	v, _ := json.Marshal(items)
	return optionInfo{Exists: true, Type: "listOf", Elem: "str", Prio: prio, Files: files, Defined: true, HasValue: true, Value: v}
}

func rendered(t *testing.T, h *hostNix, name string) string {
	t.Helper()
	return string(h.Rendered()[name])
}

const plainDefault = "{ ... }:\n{\n  # The release it was installed with.\n  conf.host.timezone = \"Asia/Kolkata\";\n  conf.role = \"developer\";\n}\n"

func TestHostNixSetsAValueWhereItIs(t *testing.T) {
	h, x := hostNixFor(t, map[string]string{"default.nix": plainDefault},
		strInfo(100, "Asia/Kolkata", "hosts/laptop3/default.nix"), false)
	if err := h.Change(x, editReq{op: opSet, path: []string{"conf", "host", "timezone"}, value: "Europe/Berlin"}); err != nil {
		t.Fatal(err)
	}
	want := "{ ... }:\n{\n  # The release it was installed with.\n  conf.host.timezone = \"Europe/Berlin\";\n  conf.role = \"developer\";\n}\n"
	if got := rendered(t, h, "default.nix"); got != want {
		t.Errorf("default.nix:\n%s\nwant\n%s", got, want)
	}
	if len(h.changedFiles()) != 1 {
		t.Errorf("changed %v", h.changedFiles())
	}
}

func TestHostNixAddsANewSettingToConfNix(t *testing.T) {
	h, x := hostNixFor(t, map[string]string{"default.nix": plainDefault},
		strInfo(1500, "en_IN", "/nix/store/zzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzz-source/modules/conf/options/host.nix"), false)
	if err := h.Change(x, editReq{op: opSet, path: []string{"conf", "host", "locale"}, value: "en_US.UTF-8"}); err != nil {
		t.Fatal(err)
	}
	want := "# laptop3's settings of the fleet's options (conf.*).\n{ ... }:\n{\n  conf.host.locale = \"en_US.UTF-8\";\n}\n"
	if got := rendered(t, h, "conf.nix"); got != want {
		t.Errorf("conf.nix:\n%s\nwant\n%s", got, want)
	}
	if got := rendered(t, h, "default.nix"); got != plainDefault {
		t.Errorf("default.nix changed:\n%s", got)
	}
}

func TestHostNixAddsIntoAnExistingConfNix(t *testing.T) {
	conf := "{ ... }:\n{\n  conf = {\n    host = {\n      name = \"laptop3\";\n    };\n  };\n}\n"
	h, x := hostNixFor(t, map[string]string{"default.nix": "{ ... }:\n{\n}\n", "conf.nix": conf},
		strInfo(1500, "en_IN"), false)
	if err := h.Change(x, editReq{op: opSet, path: []string{"conf", "host", "locale"}, value: "en_US.UTF-8"}); err != nil {
		t.Fatal(err)
	}
	want := "{ ... }:\n{\n  conf = {\n    host = {\n      name = \"laptop3\";\n      locale = \"en_US.UTF-8\";\n    };\n  };\n}\n"
	if got := rendered(t, h, "conf.nix"); got != want {
		t.Errorf("conf.nix:\n%s\nwant\n%s", got, want)
	}
}

func TestHostNixConflictAsksForAnOverride(t *testing.T) {
	src := "{ ... }:\nlet zone = \"Asia/Kolkata\"; in\n{\n  conf.host.timezone = zone;\n}\n"
	info := strInfo(100, "Asia/Kolkata", "hosts/laptop3/default.nix")
	// Without --override, and no terminal to ask on: refused, naming the line.
	h, x := hostNixFor(t, map[string]string{"default.nix": src}, info, false)
	err := h.Change(x, editReq{op: opSet, path: []string{"conf", "host", "timezone"}, value: "UTC"})
	if !errors.Is(err, errConflict) || !strings.Contains(err.Error(), "hosts/laptop3/default.nix:4") {
		t.Fatalf("got %v, want a conflict naming default.nix:4", err)
	}
	if h.Changed() {
		t.Error("changed files on a refusal")
	}
	// With --override: a lib.mkForce in conf.nix, and default.nix as it was.
	h, x = hostNixFor(t, map[string]string{"default.nix": src}, info, true)
	if err := h.Change(x, editReq{op: opSet, path: []string{"conf", "host", "timezone"}, value: "UTC"}); err != nil {
		t.Fatal(err)
	}
	want := "# laptop3's settings of the fleet's options (conf.*).\n{ lib, ... }:\n{\n  conf.host.timezone = lib.mkForce \"UTC\";\n}\n"
	if got := rendered(t, h, "conf.nix"); got != want {
		t.Errorf("conf.nix:\n%s\nwant\n%s", got, want)
	}
	if got := rendered(t, h, "default.nix"); got != src {
		t.Errorf("default.nix changed")
	}
}

func TestHostNixOverrideBesideAComputedValueInConfNix(t *testing.T) {
	conf := "{ ... }:\nlet zone = \"Asia/Kolkata\"; in\n{\n  conf.host.timezone = zone;\n}\n"
	h, x := hostNixFor(t, map[string]string{"conf.nix": conf, "default.nix": "{ ... }:\n{\n}\n"},
		strInfo(100, "Asia/Kolkata", "hosts/laptop3/conf.nix"), true)
	if err := h.Change(x, editReq{op: opSet, path: []string{"conf", "host", "timezone"}, value: "UTC"}); err != nil {
		t.Fatal(err)
	}
	// conf.nix defines it already; a second binding there would clash.
	if _, ok := h.Rendered()["custom.nix"]; !ok {
		t.Fatalf("no custom.nix: %v", h.changedFiles())
	}
}

func TestHostNixSharedFileIsAConflict(t *testing.T) {
	h, x := hostNixFor(t, map[string]string{"default.nix": plainDefault},
		strInfo(100, "en_IN", "hosts/common.nix"), false)
	err := h.Change(x, editReq{op: opSet, path: []string{"conf", "host", "locale"}, value: "en_US.UTF-8"})
	if !errors.Is(err, errConflict) || !strings.Contains(err.Error(), "hosts/common.nix (outside hosts/laptop3)") {
		t.Fatalf("got %v", err)
	}
}

func TestHostNixForcedElsewhereStops(t *testing.T) {
	h, x := hostNixFor(t, map[string]string{"default.nix": plainDefault},
		strInfo(50, "en_IN", "hosts/common.nix"), true)
	err := h.Change(x, editReq{op: opSet, path: []string{"conf", "host", "locale"}, value: "en_US.UTF-8"})
	if err == nil || errors.Is(err, errConflict) || !strings.Contains(err.Error(), "forced already") {
		t.Fatalf("got %v, want a refusal even with --override", err)
	}
}

func TestHostNixKeepsAnEarlierOverride(t *testing.T) {
	// An earlier override wins; the line it beats does not matter.
	conf := "{ lib, ... }:\n{\n  conf.host.timezone = lib.mkForce \"UTC\";\n}\n"
	h, x := hostNixFor(t, map[string]string{"default.nix": plainDefault, "conf.nix": conf},
		strInfo(50, "UTC", "hosts/laptop3/conf.nix"), false)
	if err := h.Change(x, editReq{op: opSet, path: []string{"conf", "host", "timezone"}, value: "Europe/Berlin"}); err != nil {
		t.Fatal(err)
	}
	want := "{ lib, ... }:\n{\n  conf.host.timezone = lib.mkForce \"Europe/Berlin\";\n}\n"
	if got := rendered(t, h, "conf.nix"); got != want {
		t.Errorf("conf.nix:\n%s\nwant\n%s", got, want)
	}
}

func TestHostNixSameValueIsNothing(t *testing.T) {
	h, x := hostNixFor(t, map[string]string{"default.nix": plainDefault},
		strInfo(100, "Asia/Kolkata", "hosts/laptop3/default.nix"), false)
	if err := h.Change(x, editReq{op: opSet, path: []string{"conf", "host", "timezone"}, value: "Asia/Kolkata"}); err != nil {
		t.Fatal(err)
	}
	if h.Changed() {
		t.Errorf("changed %v", h.changedFiles())
	}
}

func TestHostNixUnsetRemovesTheLine(t *testing.T) {
	h, x := hostNixFor(t, map[string]string{"default.nix": plainDefault},
		strInfo(100, "Asia/Kolkata", "hosts/laptop3/default.nix"), false)
	if err := h.Change(x, editReq{op: opUnset, path: []string{"conf", "host", "timezone"}}); err != nil {
		t.Fatal(err)
	}
	want := "{ ... }:\n{\n  conf.role = \"developer\";\n}\n"
	if got := rendered(t, h, "default.nix"); got != want {
		t.Errorf("default.nix:\n%s\nwant\n%s", got, want)
	}
}

func TestHostNixListItems(t *testing.T) {
	keys := "{ ... }:\n{\n  conf.fleet.support.sshKeys = [\n    \"ssh-ed25519 AAAA old\"\n  ];\n}\n"
	p := []string{"conf", "fleet", "support", "sshKeys"}
	h, x := hostNixFor(t, map[string]string{"default.nix": keys},
		listInfo(100, []string{"ssh-ed25519 AAAA old"}, "hosts/laptop3/default.nix"), false)
	if err := h.Change(x, editReq{op: opAdd, path: p, value: "ssh-ed25519 BBBB new"}); err != nil {
		t.Fatal(err)
	}
	want := "{ ... }:\n{\n  conf.fleet.support.sshKeys = [\n    \"ssh-ed25519 AAAA old\"\n    \"ssh-ed25519 BBBB new\"\n  ];\n}\n"
	if got := rendered(t, h, "default.nix"); got != want {
		t.Errorf("after add:\n%s\nwant\n%s", got, want)
	}
	h, x = hostNixFor(t, map[string]string{"default.nix": keys},
		listInfo(100, []string{"ssh-ed25519 AAAA old"}, "hosts/laptop3/default.nix"), false)
	if err := h.Change(x, editReq{op: opRemove, path: p, value: "ssh-ed25519 AAAA old"}); err != nil {
		t.Fatal(err)
	}
	want = "{ ... }:\n{\n  conf.fleet.support.sshKeys = [ ];\n}\n"
	if got := rendered(t, h, "default.nix"); got != want {
		t.Errorf("after remove:\n%s\nwant\n%s", got, want)
	}
	// An item from a module: removing it fixes the whole list, so it asks.
	h, x = hostNixFor(t, map[string]string{"default.nix": plainDefault},
		listInfo(100, []string{"ssh-ed25519 AAAA shared"}, "hosts/common.nix"), false)
	if err := h.Change(x, editReq{op: opRemove, path: p, value: "ssh-ed25519 AAAA shared"}); !errors.Is(err, errConflict) {
		t.Errorf("remove a shared item: %v, want a conflict", err)
	}
	// A list only a default sets: a definition of its own keeps its items.
	h, x = hostNixFor(t, map[string]string{"default.nix": plainDefault},
		listInfo(1000, []string{"ssh-ed25519 AAAA dflt"}), false)
	if err := h.Change(x, editReq{op: opAdd, path: p, value: "ssh-ed25519 BBBB new"}); err != nil {
		t.Fatal(err)
	}
	if got := rendered(t, h, "conf.nix"); !strings.Contains(got, "AAAA dflt") || !strings.Contains(got, "BBBB new") {
		t.Errorf("conf.nix:\n%s", got)
	}
}

func TestHostNixDeclaresASecret(t *testing.T) {
	info := optionInfo{Exists: true, Type: "attrsOf", Rest: []string{"wifi/home"}, Prio: 1500}
	p := []string{"sops", "secrets", "wifi/home"}
	h, x := hostNixFor(t, map[string]string{"default.nix": plainDefault}, info, false)
	if err := h.Change(x, editReq{op: opDeclare, path: p}); err != nil {
		t.Fatal(err)
	}
	want := "# The secrets laptop3 decrypts, each from its file in the secrets repository.\n{ ... }:\n{\n  sops.secrets.\"wifi/home\" = { };\n}\n"
	if got := rendered(t, h, "secrets.nix"); got != want {
		t.Errorf("secrets.nix:\n%s\nwant\n%s", got, want)
	}
	// Declared already, with settings of its own: nothing to do.
	h, x = hostNixFor(t, map[string]string{"default.nix": "{ ... }:\n{\n  sops.secrets.\"wifi/home\".mode = \"0440\";\n}\n"}, info, false)
	if err := h.Change(x, editReq{op: opDeclare, path: p}); err != nil || h.Changed() {
		t.Errorf("declared already: %v, changed %v", err, h.changedFiles())
	}
	// No longer declared: the binding goes.
	h, x = hostNixFor(t, map[string]string{"default.nix": "{ ... }:\n{\n  sops.secrets = {\n    \"wifi/home\" = { };\n    \"b\" = { };\n  };\n}\n"}, info, false)
	if err := h.Change(x, editReq{op: opUndeclare, path: p}); err != nil {
		t.Fatal(err)
	}
	want = "{ ... }:\n{\n  sops.secrets = {\n    \"b\" = { };\n  };\n}\n"
	if got := rendered(t, h, "default.nix"); got != want {
		t.Errorf("default.nix:\n%s\nwant\n%s", got, want)
	}
}

func TestHostNixFollowsImportsInsideTheFolder(t *testing.T) {
	prev := "{ ... }:\n{\n  conf.host.timezone = \"Asia/Kolkata\";\n}\n"
	h, x := hostNixFor(t, map[string]string{
		"default.nix":                "{ ... }:\n{\n  imports = [ ./previous/configuration.nix ];\n}\n",
		"previous/configuration.nix": prev,
	}, strInfo(100, "Asia/Kolkata", "hosts/laptop3/previous/configuration.nix"), false)
	if err := h.Change(x, editReq{op: opSet, path: []string{"conf", "host", "timezone"}, value: "UTC"}); err != nil {
		t.Fatal(err)
	}
	if got := rendered(t, h, "previous/configuration.nix"); !strings.Contains(got, `"UTC"`) {
		t.Errorf("previous/configuration.nix:\n%s", got)
	}
}

func TestHostNixLaysOutAnUnformattedFileFirst(t *testing.T) {
	src := "{ ... }: { conf.host.timezone = \"Asia/Kolkata\"; conf.role = \"developer\"; }\n"
	h, x := hostNixFor(t, map[string]string{"default.nix": src},
		strInfo(100, "Asia/Kolkata", "hosts/laptop3/default.nix"), false)
	if err := h.Change(x, editReq{op: opSet, path: []string{"conf", "host", "timezone"}, value: "UTC"}); err != nil {
		t.Fatal(err)
	}
	laid, ok := h.fmtd["hosts/laptop3/default.nix"]
	if !ok || strings.Contains(string(laid), "UTC") || !strings.Contains(string(laid), "Asia/Kolkata") {
		t.Errorf("layout commit: %q", laid)
	}
}

func TestHostNixRefusesUncommittedChanges(t *testing.T) {
	needTools(t, "nix-instantiate", "nixfmt")
	flake := t.TempDir()
	_ = os.MkdirAll(filepath.Join(flake, "hosts", "laptop3"), 0o755)
	_ = os.WriteFile(filepath.Join(flake, "hosts", "laptop3", "default.nix"), []byte(plainDefault), 0o644)
	x, _, _ := newFakeCtx(func(s engine.Spec) (engine.Result, error) {
		if s.Name == "git" && strings.Contains(strings.Join(s.Args, " "), "status") {
			return engine.Result{Stdout: " M hosts/laptop3/default.nix"}, nil
		}
		return engine.Result{Stdout: "[]"}, nil
	})
	x.Values["flake"] = flake
	if _, err := openHostNix(x, "laptop3", "hosts/laptop3"); err == nil || !strings.Contains(err.Error(), "not committed") {
		t.Errorf("got %v", err)
	}
}

func TestValueFor(t *testing.T) {
	enum := optionInfo{Type: "enum", Values: []any{"stable", "unstable"}}
	for _, c := range []struct {
		info optionInfo
		text string
		want any
		bad  bool
	}{
		{optionInfo{Type: "bool"}, "true", true, false},
		{optionInfo{Type: "bool"}, "maybe", nil, true},
		{enum, "unstable", "unstable", false},
		{enum, "beta", nil, true},
		{optionInfo{Type: "unsignedInt16"}, "22", int64(22), false},
		{optionInfo{Type: "int"}, "2x", nil, true},
		{optionInfo{Type: "strMatching"}, "26.11", "26.11", false},
		{optionInfo{Type: "nullOr", Elem: "str"}, "null", nil, false},
		{optionInfo{Type: "attrsOf"}, "x", nil, true},
	} {
		got, err := valueFor(c.info, c.text, false)
		if (err != nil) != c.bad || (!c.bad && got != c.want) {
			t.Errorf("%s %q: %v %v", c.info.Type, c.text, got, err)
		}
	}
	if got, err := valueFor(optionInfo{Type: "listOf", Elem: "str"}, "a", true); err != nil || got != "a" {
		t.Errorf("list item: %v %v", got, err)
	}
}

func TestNixFailedSaysWhatNixSaid(t *testing.T) {
	res := engine.Result{Stderr: "warning: Git tree is dirty\n" +
		"error:\n       … while evaluating the attribute 'drvPath'\n" +
		"error:\n       Failed assertions:\n       - something is missing\n"}
	err := nixFailed("laptop3 does not evaluate", res, errors.New("exited with code 1"))
	want := "laptop3 does not evaluate: exited with code 1\nerror:\n       Failed assertions:\n       - something is missing"
	if err.Error() != want {
		t.Errorf("got %q, want %q", err, want)
	}
	if err := nixFailed("reading it", engine.Result{}, errors.New("exited with code 1")); err.Error() != "reading it: exited with code 1" {
		t.Errorf("without stderr: %q", err)
	}
}
