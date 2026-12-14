package engine

import (
	"context"
	"strings"
	"testing"
)

// A hidden file reaches the command as a sealed file in memory that it can
// read as often as it opens it, as sops does once per key, and can't change;
// its content is not in the command's environment.
func TestHiddenFilesAreReadableAgainSealedAndNotInTheEnvironment(t *testing.T) {
	script := `cat "$K"; cat "$K"
if tr '\0' '\n' < /proc/self/environ | grep -q s3cret; then echo LEAKED; fi
if (echo x > "$K") 2>/dev/null; then echo WRITABLE; fi
cat "$K"`
	res, err := Exec{}.Run(context.Background(), Spec{Name: "sh", Args: []string{"-c", script}, HiddenFiles: []string{"K=s3cret\n"}})
	if err != nil {
		t.Fatalf("%v: %s", err, res.Stderr)
	}
	if res.Stdout != "s3cret\ns3cret\ns3cret\n" {
		t.Errorf("the command saw %q", res.Stdout)
	}
}

// Only the command a hidden file is for gets it, and the shown command does
// not carry it.
func TestHiddenFilesGoOnlyToTheirCommand(t *testing.T) {
	x, fake, out := newCtx(Options{Yes: true, Verbose: true}, func(s Spec) (Result, error) {
		if s.Name == "age" {
			return Result{Stdout: "AGE-SECRET-KEY-1SECRET\n"}, nil
		}
		return Result{Stdout: "ok"}, nil
	})
	f := &Flow{Title: "t", Steps: []Step{
		{Title: "unlock", Do: Cmd("age", "-d", "recovery.age").ReadOnly().Prompts().CaptureHidden(func(v string) HiddenEnv {
			return HiddenEnv{Entry: "SOPS_AGE_KEY_FILE=" + v, To: []string{"sops"}, File: true}
		})},
		{Title: "use", Do: Cmd("sops", "updatekeys", "f.yaml")},
		{Title: "commit", Do: Cmd("git", "commit", "-m", "x")},
	}}
	if err := RunWith(x, f, nil); err != nil {
		t.Fatal(err)
	}
	if got := fake.Ran[1]; len(got.HiddenFiles) != 1 || got.HiddenFiles[0] != "SOPS_AGE_KEY_FILE=AGE-SECRET-KEY-1SECRET" || len(got.Hidden) != 0 {
		t.Fatalf("sops got files %q, env %q", got.HiddenFiles, got.Hidden)
	}
	if git := fake.Ran[2]; len(git.HiddenFiles) != 0 || len(git.Hidden) != 0 {
		t.Errorf("git got %q %q", git.HiddenFiles, git.Hidden)
	}
	if strings.Contains(out.String(), "SECRET") {
		t.Fatalf("the identity was shown:\n%s", out)
	}
}
