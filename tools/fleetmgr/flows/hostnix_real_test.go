package flows

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/engine"
	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/ui"
)

// The writer against a real checkout of fleet-manager, evaluated by nix:
// FLEETMGR_REAL_FLAKE names a clone it may change and commit in (never a
// worktree of a repository you use: worktrees share .git/config). Without
// it the test is skipped; each case evaluates the host a few times.
func realHostNix(t *testing.T, host string) (*hostNix, *engine.Ctx, *bytes.Buffer) {
	t.Helper()
	flake := os.Getenv("FLEETMGR_REAL_FLAKE")
	if flake == "" {
		t.Skip("FLEETMGR_REAL_FLAKE is not set")
	}
	needTools(t, "nix", "nix-instantiate", "nixfmt", "git")
	var out bytes.Buffer
	x := &engine.Ctx{
		Context: context.Background(), UI: ui.NewWith(&out, nil), Runner: engine.Exec{},
		Options: engine.Options{Yes: true}, Values: map[string]string{"flake": flake}, Stdin: strings.NewReader(""),
		LookPath: exec.LookPath,
	}
	h, err := openHostNix(x, host, "hosts/"+host)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(h.tools.Close)
	return h, x, &out
}

// realClean fails unless the clone has no changes: a failed write puts
// everything back.
func realClean(t *testing.T) {
	t.Helper()
	out, err := exec.Command("git", "-C", os.Getenv("FLEETMGR_REAL_FLAKE"), "status", "--porcelain").Output()
	if err != nil || len(out) != 0 {
		t.Fatalf("the clone is not clean: %v\n%s", err, out)
	}
}

func realCommit(t *testing.T, msg string) {
	t.Helper()
	cmd := exec.Command("git", "-C", os.Getenv("FLEETMGR_REAL_FLAKE"), "-c", "commit.gpgSign=false", "-c", "user.name=t", "-c", "user.email=t@example.org",
		"commit", "-qam", msg)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
}

func TestRealWriterSetsInPlaceAndInConfNix(t *testing.T) {
	h, x, out := realHostNix(t, "virtual")
	for _, r := range []editReq{
		{op: opSet, path: []string{"conf", "host", "timezone"}, value: "Europe/Berlin"}, // defined nowhere: conf.nix
		{op: opSet, path: []string{"conf", "machineType"}, value: "desktop"},            // in default.nix: in place
		{op: opAdd, path: []string{"conf", "containers", "registries"}, value: "registry.example.org"},
	} {
		if err := h.Change(x, r); err != nil {
			t.Fatalf("%s: %v\n%s", r.describe(), err, out)
		}
	}
	if err := h.Write(x); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	conf := string(h.cur["hosts/virtual/conf.nix"])
	def := string(h.cur["hosts/virtual/default.nix"])
	if !strings.Contains(conf, `conf.host.timezone = "Europe/Berlin";`) || !strings.Contains(def, `machineType = "desktop";`) {
		t.Errorf("conf.nix:\n%s\ndefault.nix:\n%s", conf, def)
	}
	t.Logf("%s", strings.Join(h.notes, "\n"))
	realCommit(t, "virtual: set")

	// Unset and remove what was set; conf.nix keeps its header.
	h, x, out = realHostNix(t, "virtual")
	for _, r := range []editReq{
		{op: opUnset, path: []string{"conf", "host", "timezone"}},
		{op: opRemove, path: []string{"conf", "containers", "registries"}, value: "registry.example.org"},
	} {
		if err := h.Change(x, r); err != nil {
			t.Fatalf("%s: %v\n%s", r.describe(), err, out)
		}
	}
	if err := h.Write(x); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if conf := string(h.cur["hosts/virtual/conf.nix"]); strings.Contains(conf, "timezone") {
		t.Errorf("conf.nix:\n%s", conf)
	}
	realCommit(t, "virtual: unset")
}

// A setting a shared file the host imports sets is a conflict; agreed to,
// it becomes a lib.mkForce that wins.
func TestRealWriterOverridesASharedFile(t *testing.T) {
	flake := os.Getenv("FLEETMGR_REAL_FLAKE")
	if flake == "" {
		t.Skip("FLEETMGR_REAL_FLAKE is not set")
	}
	shared := filepath.Join(flake, "hosts", "shared-tz.nix")
	if err := os.WriteFile(shared, []byte("{ ... }:\n{\n  conf.host.locale = \"en_GB.UTF-8\";\n}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	def := filepath.Join(flake, "hosts", "virtual", "default.nix")
	src, _ := os.ReadFile(def)
	with := strings.Replace(string(src), "  nixpkgs.hostPlatform = \"x86_64-linux\";\n", "  imports = [ ../shared-tz.nix ];\n  nixpkgs.hostPlatform = \"x86_64-linux\";\n", 1)
	if err := os.WriteFile(def, []byte(with), 0o644); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("git", "-C", flake, "add", "-A").CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	realCommit(t, "virtual: a shared file")

	h, x, out := realHostNix(t, "virtual")
	r := editReq{op: opSet, path: []string{"conf", "host", "locale"}, value: "de_DE.UTF-8"}
	if err := h.Change(x, r); !errors.Is(err, errConflict) {
		t.Fatalf("no conflict: %v\n%s", err, out)
	}
	x.Values["override"] = "true"
	if err := h.Change(x, r); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if err := h.Write(x); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if conf := string(h.cur["hosts/virtual/conf.nix"]); !strings.Contains(conf, `conf.host.locale = lib.mkForce "de_DE.UTF-8";`) {
		t.Errorf("conf.nix:\n%s", conf)
	}
	realCommit(t, "virtual: override")
}

// A change that leaves the host failing to evaluate puts every file back.
func TestRealWriterPutsBackWhatDoesNotEvaluate(t *testing.T) {
	h, x, out := realHostNix(t, "scratch-secrets")
	// A secret, on a host whose configuration has no secrets file to take
	// it from.
	if err := h.Change(x, editReq{op: opDeclare, path: []string{"sops", "secrets", "wifi/home"}}); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	err := h.Write(x)
	t.Logf("write: %v", err)
	if err == nil {
		if s := string(h.cur["hosts/scratch-secrets/secrets.nix"]); !strings.Contains(s, `sops.secrets."wifi/home" = { };`) {
			t.Errorf("secrets.nix:\n%s", s)
		}
		realCommit(t, "scratch-secrets: a secret")
		return
	}
	if fileExists(filepath.Join(os.Getenv("FLEETMGR_REAL_FLAKE"), "hosts", "scratch-secrets", "secrets.nix")) {
		t.Error("secrets.nix was left behind")
	}
	realClean(t)
}
