package flows

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/appdirs"
	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/engine"
)

// secretInfo is sops.secrets."wifi/home", declared once a file of the
// folder says it.
func secretInfo(conf, def string) optionInfo {
	return optionInfo{Exists: true, Rest: []string{"wifi/home"}, Type: "attrsOf", Prio: 100,
		Entry: strings.Contains(def, `"wifi/home"`)}
}

// runSecretInInventory stores wifi/home for laptop1, with the inventory
// given (unless flags gives inventory, empty for none), and the secrets.nix
// and default.nix the folder has after.
func runSecretInInventory(t *testing.T, def string, flags map[string]string) (*hostSetEnv, error, *engine.Fake, string) {
	t.Helper()
	var e *hostSetEnv
	e = newHostSetEnv(t, def, func(string, string) optionInfo {
		return secretInfo("", e.read("secrets.nix")+e.read("default.nix"))
	})
	// The recovery recipient fleetmgr setup caches, in the state folder the
	// environment made.
	state, err := appdirs.State()
	if err != nil {
		t.Fatal(err)
	}
	_ = os.MkdirAll(state, 0o755)
	if err := os.WriteFile(filepath.Join(state, "recovery.pub"), []byte("age1recoveryrecipient\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TMPDIR", t.TempDir())
	x, fake, out := newFakeCtx(func(s engine.Spec) (engine.Result, error) {
		inWorktree(s, "hosts/laptop1.yaml", sopsFile("laptop1", nil, "age1hostrecipient", "age1recoveryrecipient"))
		if res, ok := hostFile(s); ok {
			return res, nil
		}
		if s.Name == "nix" && strings.Contains(strings.Join(s.Args, " "), "c.config.conf.fleet.delivery or null") {
			return engine.Result{Stdout: `{"laptop1":null}`}, nil
		}
		return e.respond(s)
	})
	x.Stdin = strings.NewReader("the passphrase")
	flags["repo"], flags["recovery"], flags["host"], flags["name"] = t.TempDir(), "", "laptop1", "wifi/home"
	if _, given := flags["inventory"]; !given {
		flags["inventory"] = e.inv
	}
	if flags["remove"] != "true" {
		flags["value-stdin"] = "true"
	}
	err = engine.RunWith(x, HostSecret, flags)
	return e, err, fake, out.String()
}

func TestHostSecretDeclaresTheSecretInTheInventory(t *testing.T) {
	e, err, fake, out := runSecretInInventory(t, setDefault, map[string]string{})
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if s := e.read("secrets.nix"); !strings.Contains(s, `sops.secrets."wifi/home" = { };`) {
		t.Errorf("secrets.nix:\n%s", s)
	}
	inOrder(t, fake,
		`sops set --value-stdin hosts/laptop1.yaml '["wifi"]["home"]'`,
		"commit -q -m 'feat(hosts): laptop1, declare the secret wifi/home'",
		"push origin HEAD:refs/heads/main",
	)
	if strings.Contains(out, "the passphrase") {
		t.Errorf("the value was shown:\n%s", out)
	}
}

func TestHostSecretLeavesADeclaredSecretAsItIs(t *testing.T) {
	def := "{ ... }:\n{\n  sops.secrets.\"wifi/home\" = { };\n}\n"
	e, err, fake, out := runSecretInInventory(t, def, map[string]string{})
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if fileExists(filepath.Join(e.dir(), "secrets.nix")) || e.read("default.nix") != def {
		t.Error("changed the folder")
	}
	if !strings.Contains(flat(out), `is declared already: config/hosts/laptop1/default.nix:3`) {
		t.Errorf("did not say where it is declared:\n%s", out)
	}
	for _, c := range fake.Commands() {
		if strings.Contains(c, "-C "+e.inv+" commit") || strings.Contains(c, "HEAD:refs/heads/main") {
			t.Errorf("wrote into the inventory: %s", c)
		}
	}
}

func TestHostSecretRemoveTakesOnlyTheDeclarationOut(t *testing.T) {
	def := "{ ... }:\n{\n  conf.role = \"developer\";\n  # The home network.\n  sops.secrets.\"wifi/home\" = { };\n}\n"
	e, err, fake, out := runSecretInInventory(t, def, map[string]string{"remove": "true"})
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if got := e.read("default.nix"); got != "{ ... }:\n{\n  conf.role = \"developer\";\n}\n" {
		t.Errorf("default.nix:\n%s", got)
	}
	for _, c := range fake.Commands() {
		if strings.HasPrefix(c, "sops ") || strings.Contains(c, "worktree add") {
			t.Errorf("touched the secrets: %s", c)
		}
	}
	inOrder(t, fake, "commit -q -m 'feat(hosts): laptop1, no longer declare the secret wifi/home'", "push origin HEAD:refs/heads/main")
}

// Removing a declaration the folder does not have stops before anything is
// written: what the search found (hostSecret) says there is none.
func TestHostSecretRemoveOfAnUndeclaredSecretStops(t *testing.T) {
	e, err, fake, out := runSecretInInventory(t, setDefault, map[string]string{"remove": "true"})
	if err == nil || !strings.Contains(flat(out), "there is nothing to remove") {
		t.Fatalf("err = %v\n%s", err, out)
	}
	if e.read("default.nix") != setDefault {
		t.Error("changed the folder")
	}
	for _, c := range fake.Commands() {
		if strings.HasPrefix(c, "sops ") || strings.Contains(c, "-C "+e.inv+" commit") || strings.Contains(c, "HEAD:refs/heads/main") {
			t.Errorf("wrote something: %s", c)
		}
	}
}

// Without an inventory the host is not looked for: nothing is declared in
// one, and the line to declare it is shown instead.
func TestHostSecretWithoutAnInventoryShowsTheLineToDeclareIt(t *testing.T) {
	t.Setenv("FLEETMGR_FLAKE", "")
	e, err, fake, out := runSecretInInventory(t, setDefault, map[string]string{"inventory": ""})
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	for _, want := range []string{"no inventory to write to", `sops.secrets."wifi/home" = { };`} {
		if !strings.Contains(flat(out), want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(flat(out), "declared in the inventory above") {
		t.Errorf("says it was declared in the inventory:\n%s", out)
	}
	for _, c := range fake.Commands() {
		if strings.Contains(c, "-C "+e.inv+" ") {
			t.Errorf("touched the inventory: %s", c)
		}
	}
	inOrder(t, fake, `sops set --value-stdin hosts/laptop1.yaml '["wifi"]["home"]'`)
}
