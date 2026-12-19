package flows

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/engine"
)

// hostSetEnv is an inventory with laptop1, whose evaluation the info
// function answers from its files as they are.
type hostSetEnv struct {
	*importEnv
	info func(conf, def string) optionInfo
}

func newHostSetEnv(t *testing.T, def string, info func(conf, def string) optionInfo) *hostSetEnv {
	t.Helper()
	needTools(t, "nix-instantiate", "nixfmt")
	e := &hostSetEnv{importEnv: newImportEnv(t), info: info}
	if err := os.MkdirAll(e.dir(), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(e.dir(), "default.nix"), []byte(def), 0o644); err != nil {
		t.Fatal(err)
	}
	return e
}

func (self *hostSetEnv) dir() string { return filepath.Join(self.inv, "config", "hosts", "laptop1") }

func (self *hostSetEnv) read(name string) string {
	b, _ := os.ReadFile(filepath.Join(self.dir(), name))
	return string(b)
}

func (self *hostSetEnv) respond(s engine.Spec) (engine.Result, error) {
	args := strings.Join(s.Args, " ")
	ok := func(out string) (engine.Result, error) { return engine.Result{Stdout: out}, nil }
	switch s.Name {
	case "nix":
		switch {
		case strings.Contains(args, ".options --apply"):
			info := self.info(self.read("conf.nix"), self.read("default.nix"))
			for i, f := range info.Files {
				if !strings.HasPrefix(f, "/") {
					info.Files[i] = testStore + "/" + f
				}
			}
			js, _ := json.Marshal([]optionInfo{info})
			return ok(string(js))
		case strings.Contains(args, "flake metadata"):
			return ok(`{"path":"` + testStore + `"}`)
		case strings.Contains(args, "fromSecrets = "):
			return ok(`{"ssh":true,"support":true,"keys":0,"fromSecrets":true,"repo":"x","secretsRepo":"y","delivery":null}`)
		case strings.Contains(args, "eval --raw") && strings.HasSuffix(args, "toplevel.drvPath"):
			return ok("/nix/store/laptop1.drv")
		case strings.Contains(args, "darwinConfigurations --apply builtins.attrNames"):
			return ok("[]")
		case strings.Contains(args, "attrNames c.config.conf.users.accounts") && !strings.Contains(args, "darwinConfigurations"):
			return ok(`{"alpha":[],"laptop1":[]}`)
		case strings.Contains(args, "c.config.conf.fleet.delivery or null"):
			return ok(`{"alpha":null,"laptop1":null}`)
		case strings.Contains(args, "toplevel.drvPath) cs"):
			return ok(`{"alpha":"/nix/store/a.drv","laptop1":"/nix/store/l.drv"}`)
		}
	case "git":
		switch {
		case strings.Contains(args, "-C "+self.inv+" rev-list --count refs/remotes/origin/main..HEAD"):
			if self.committed {
				return ok("1")
			}
			return ok("0")
		case strings.Contains(args, "-C "+self.inv+" ls-files -- config/hosts/laptop1"):
			return ok("config/hosts/laptop1/default.nix\n")
		case strings.HasPrefix(args, "diff --no-index"):
			return ok("")
		}
	}
	return self.importEnv.respond(s)
}

func (self *hostSetEnv) run(flags map[string]string) (error, *engine.Fake, string) {
	self.t.Helper()
	x, fake, out := newFakeCtx(self.respond)
	flags["flake"], flags["host"] = self.inv, "laptop1"
	err := engine.RunWith(x, HostSet, flags)
	return err, fake, out.String()
}

const setDefault = "{ ... }:\n{\n  # Its role.\n  conf.role = \"developer\";\n}\n"

// boolAt is a bool option that conf.nix sets once it says it, else
// nothing does (it has its default).
func boolAt(conf, _ string) optionInfo {
	if strings.Contains(conf, "conf.desktop.enable = true;") {
		return optionInfo{Exists: true, Type: "bool", Prio: 100, Files: []string{"config/hosts/laptop1/conf.nix"},
			Defined: true, HasValue: true, Value: json.RawMessage("true")}
	}
	return optionInfo{Exists: true, Type: "bool", Prio: 1500, HasValue: true, Value: json.RawMessage("false")}
}

func TestHostSetPutsANewSettingInConfNixAndPublishes(t *testing.T) {
	e := newHostSetEnv(t, setDefault, boolAt)
	err, fake, out := e.run(map[string]string{"option": "conf.desktop.enable", "value": "true"})
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if conf := e.read("conf.nix"); !strings.Contains(conf, "conf.desktop.enable = true;") || !strings.Contains(conf, "# laptop1's settings of the fleet's options (conf.*).") {
		t.Errorf("conf.nix:\n%s", conf)
	}
	if def := e.read("default.nix"); def != setDefault {
		t.Errorf("default.nix changed:\n%s", def)
	}
	inOrder(t, fake,
		"add -- config/hosts/laptop1/conf.nix",
		"#nixosConfigurations.laptop1.config.system.build.toplevel.drvPath",
		"commit -q -m 'feat(hosts): laptop1, set conf.desktop.enable'",
		"push origin HEAD:refs/heads/main",
	)
	if !strings.Contains(flat(out), "laptop1 takes the change when it next updates") {
		t.Errorf("no next step:\n%s", out)
	}
}

// A setting a module sets at the same priority is a conflict: without
// --override nothing is written; with it, a lib.mkForce is.
func TestHostSetAsksBeforeOverriding(t *testing.T) {
	inModule := func(conf, _ string) optionInfo {
		if strings.Contains(conf, "lib.mkForce") {
			return optionInfo{Exists: true, Type: "enum", Values: []any{"networkmanager", "networkd"}, Prio: 50,
				Files: []string{"config/hosts/laptop1/conf.nix"}, Defined: true, HasValue: true, Value: json.RawMessage(`"networkd"`)}
		}
		return optionInfo{Exists: true, Type: "enum", Values: []any{"networkmanager", "networkd"}, Prio: 100,
			Files: []string{"/nix/store/0000000000000000000000000000000a-source/modules/roles/server.nix"}, Defined: true, HasValue: true,
			Value: json.RawMessage(`"networkmanager"`)}
	}
	e := newHostSetEnv(t, setDefault, inModule)
	err, fake, out := e.run(map[string]string{"option": "conf.networking.backend", "value": "networkd"})
	if err == nil || !strings.Contains(out, "--override") {
		t.Fatalf("went ahead without --override: %v\n%s", err, out)
	}
	for _, c := range wrote(fake) {
		t.Errorf("wrote: %s", c)
	}
	if fileExists(filepath.Join(e.dir(), "conf.nix")) || fileExists(filepath.Join(e.dir(), "custom.nix")) {
		t.Error("left a file behind")
	}

	e = newHostSetEnv(t, setDefault, inModule)
	err, _, out = e.run(map[string]string{"option": "conf.networking.backend", "value": "networkd", "override": "true"})
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if custom := e.read("conf.nix"); !strings.Contains(custom, `conf.networking.backend = lib.mkForce "networkd";`) || !strings.HasPrefix(strings.SplitN(custom, "\n", 3)[1], "{ lib, ... }:") {
		t.Errorf("conf.nix:\n%s", custom)
	}
}

func TestHostSetRefusesWhatItDoesNotWrite(t *testing.T) {
	for name, c := range map[string]struct {
		flags map[string]string
		info  optionInfo
		want  string
	}{
		"no such option": {map[string]string{"option": "conf.nothing", "value": "x"}, optionInfo{}, "has no option conf.nothing"},
		"a wrong value":  {map[string]string{"option": "conf.desktop.enable", "value": "maybe"}, optionInfo{Exists: true, Type: "bool", Prio: 1500}, `"maybe" is not true or false`},
		"not a list":     {map[string]string{"option": "conf.desktop.enable", "value": "x", "action": "add"}, optionInfo{Exists: true, Type: "bool", Prio: 1500}, "is not a list"},
		"an attrset": {map[string]string{"option": "conf.users.accounts.alice", "value": "x"},
			optionInfo{Exists: true, Type: "attrsOf", Rest: []string{"alice"}, Prio: 100}, "which fleetmgr host set does not write"},
		"another type": {map[string]string{"option": "conf.x", "value": "1.5"}, optionInfo{Exists: true, Type: "float", Prio: 1500}, "does not write an option of type float"},
	} {
		info := c.info
		e := newHostSetEnv(t, setDefault, func(string, string) optionInfo { return info })
		err, fake, out := e.run(c.flags)
		if err == nil || !strings.Contains(out, c.want) {
			t.Errorf("%s: %v, want %q\n%s", name, err, c.want, out)
		}
		for _, w := range wrote(fake) {
			t.Errorf("%s: wrote: %s", name, w)
		}
	}
}

// What is already so is not committed, and nothing is pushed.
func TestHostSetWithNothingToChangeCommitsNothing(t *testing.T) {
	e := newHostSetEnv(t, setDefault, func(string, string) optionInfo {
		return optionInfo{Exists: true, Type: "str", Prio: 100, Files: []string{"config/hosts/laptop1/default.nix"}, Defined: true, HasValue: true, Value: json.RawMessage(`"developer"`)}
	})
	err, fake, out := e.run(map[string]string{"option": "conf.role", "value": "developer"})
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	for _, w := range wrote(fake) {
		t.Errorf("wrote: %s", w)
	}
	if !strings.Contains(out, `conf.role is "developer" already`) {
		t.Errorf("did not say so:\n%s", out)
	}
}
