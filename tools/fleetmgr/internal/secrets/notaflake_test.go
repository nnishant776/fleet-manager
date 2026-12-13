package secrets

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// TestOpenRefusesAFlake runs the probe's script in scratch checkouts shaped
// like an inventory, fleet-manager, another flake, a secrets repository
// (main, then a host's branch) and an empty one, and checks only the
// last three are accepted.
func TestOpenRefusesAFlake(t *testing.T) {
	root := t.TempDir()
	make := func(name string, files ...string) string {
		t.Helper()
		dir := filepath.Join(root, name)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		for _, f := range files {
			p := filepath.Join(dir, f)
			if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(p, []byte("x\n"), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		return dir
	}
	for _, c := range []struct {
		name  string
		dir   string
		error string // "" when accepted
	}{
		{"inventory", make("inventory", "flake.nix", "flake.lock", "config/hosts/pi1/default.nix", "fleet/allowed_signers"), "an inventory (it has config/)"},
		{"fleet-manager", make("fleet-manager", "flake.nix", "modules/linux/fleet/sync.nix", "tools/fleetmgr/main.go", "hosts/laptop3/default.nix"), "fleet-manager (it has modules/ and tools/)"},
		{"another flake", make("other", "flake.nix", "default.nix"), "a Nix flake"},
		{"secrets main", make("secrets-main", "README.md", ".gitignore", ".githooks/pre-commit"), ""},
		{"secrets host branch", make("secrets-host", "hosts/pi1.yaml", "users/support/pi1.yaml", "enroll"), ""},
		{"an empty repository", make("empty"), ""},
	} {
		cmd := exec.Command("sh", "-c", flakeMarks)
		cmd.Dir = c.dir
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("%s: the script failed: %v\n%s", c.name, err, out)
		}
		_, err = notAFlake(string(out))
		switch {
		case c.error == "" && err != nil:
			t.Errorf("%s: refused: %v", c.name, err)
		case c.error != "" && err == nil:
			t.Errorf("%s: accepted", c.name)
		case c.error != "" && !strings.Contains(err.Error(), c.error):
			t.Errorf("%s: %v, want it to say %q", c.name, err, c.error)
		case c.error != "" && (!strings.Contains(err.Error(), "--repo NAME") || !strings.Contains(err.Error(), "FLEETMGR_SECRETS_REPO=NAME")):
			t.Errorf("%s: does not say how to point at the secrets: %v", c.name, err)
		}
	}
}
