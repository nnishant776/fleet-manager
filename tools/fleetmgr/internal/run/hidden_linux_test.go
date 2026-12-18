package run

import (
	"context"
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
