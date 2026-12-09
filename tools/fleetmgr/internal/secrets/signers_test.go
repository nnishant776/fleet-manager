package secrets

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// TestSignersOutsideCheckout runs the probe in a secrets repository whose
// gpg.ssh.allowedSignersFile points at files in and out of checkouts. A home
// whose .git points at a bare dotfiles repository is no checkout: git finds
// the repository from every folder below it, yet says none is in a work tree.
func TestSignersOutsideCheckout(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	home := filepath.Join(root, "home")
	t.Setenv("HOME", home)
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_CEILING_DIRECTORIES", root)

	git := func(args ...string) {
		t.Helper()
		if out, err := exec.Command("git", args...).CombinedOutput(); err != nil {
			t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
		}
	}
	write := func(path, text string) string {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
		return path
	}

	// The home: its .git points at a bare repository beside it.
	git("init", "-q", "--bare", filepath.Join(home, ".dotfiles"))
	write(filepath.Join(home, ".git"), "gitdir: .dotfiles\n")
	inHome := write(filepath.Join(home, ".local", "state", "fleet", "allowed_signers"), "")
	write(filepath.Join(home, ".ssh", "allowed_signers"), "")
	// A checkout, and a folder outside every repository.
	checkout := filepath.Join(root, "inventory")
	git("init", "-q", checkout)
	inCheckout := write(filepath.Join(checkout, "fleet", "allowed_signers"), "")
	outside := write(filepath.Join(root, "keys", "allowed_signers"), "")
	// The secrets repository the probe runs in.
	repo := filepath.Join(root, "secrets")
	git("init", "-q", repo)
	inRepo := write(filepath.Join(repo, "fleet", "allowed_signers"), "")

	for _, c := range []struct{ signers, want string }{
		{inHome, ""},
		{"~/.ssh/allowed_signers", ""},
		{outside, ""},
		{inCheckout, "inside " + inCheckout},
		{"fleet/allowed_signers", "inside " + inRepo},
	} {
		git("-C", repo, "config", "gpg.ssh.allowedSignersFile", c.signers)
		cmd := exec.Command("sh", "-c", signersOutsideCheckout)
		cmd.Dir = repo
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("%s: %v\n%s", c.signers, err, out)
		}
		if got := strings.TrimSpace(string(out)); got != c.want {
			t.Errorf("%s: got %q, want %q", c.signers, got, c.want)
		}
	}
}
