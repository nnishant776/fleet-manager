package trust

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestRepoIDIsTheSameHoweverTheAddressIsWritten(t *testing.T) {
	for _, a := range []string{
		"git@github.com:Example-Org/inventory.git",
		"ssh://git@github.com/Example-Org/inventory",
		"ssh://git@github.com:22/Example-Org/inventory.git",
		"https://github.com/Example-Org/inventory.git/",
		"git+ssh://git@GitHub.com/Example-Org/inventory?rev=1111111111111111111111111111111111111111",
		"git+https://github.com/Example-Org/inventory",
	} {
		id, err := RepoID(a)
		if err != nil || id != "github.com/Example-Org/inventory" {
			t.Errorf("RepoID(%q) = %q, %v", a, id, err)
		}
	}
	if id, err := RepoID("file:///srv/forge/inventory.git"); err != nil || id != "file/srv/forge/inventory" {
		t.Errorf("a file: repository: %q, %v", id, err)
	}
	for _, bad := range []string{"", "inventory", "https://github.com/../etc", "/tmp/repo"} {
		if id, err := RepoID(bad); err == nil {
			t.Errorf("RepoID(%q) = %q, want an error", bad, id)
		}
	}
}

func TestSignersCopyLivesInTheStateFolder(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", "/state")
	p, err := SignersCopy("git@github.com:o/r.git")
	if err != nil || p != "/state/fleet/repos/github.com/o/r/allowed_signers" {
		t.Errorf("SignersCopy = %q, %v", p, err)
	}
	t.Setenv("XDG_STATE_HOME", "")
	t.Setenv("HOME", "/home/me")
	if p, _ := SignersCopy("git@github.com:o/r.git"); p != "/home/me/.local/state/fleet/repos/github.com/o/r/allowed_signers" {
		t.Errorf("without XDG_STATE_HOME: %q", p)
	}
}

// A key made for this test, with the fingerprint ssh-keygen -l
// prints for it.
const testKey = "AAAAC3NzaC1lZDI1NTE5AAAAIB4cTxXwY1G40AfKlCx6sZEOmkWK4TNdbOHgtpKe+Qc7"

func TestParseSignersReadsKeysAndFingerprints(t *testing.T) {
	data := []byte("# trusted\n\nme@test namespaces=\"git\" ssh-ed25519 " + testKey + "\n" +
		"other cert-authority,namespaces=\"git file\" ssh-ed25519 " + testKey + " comment\n")
	keys, err := ParseSigners(data)
	if err != nil || len(keys) != 2 {
		t.Fatalf("%v %+v", err, keys)
	}
	if keys[0].Label != "me@test" || keys[0].Type != "ssh-ed25519" || keys[0].Blob != testKey {
		t.Errorf("%+v", keys[0])
	}
	if keys[0].Fingerprint != "SHA256:8MIxN7gegMpbo32xsB9SnhR8FmxFSqyhNhTrsj8D5I4" {
		t.Errorf("fingerprint %s", keys[0].Fingerprint)
	}
	if keys[1].Label != "other" {
		t.Errorf("a quoted option with a space split the line: %+v", keys[1])
	}
	if _, err := ParseSigners([]byte("me@test namespaces=\"git\"\n")); err == nil {
		t.Error("a line without a key was accepted")
	}
}

func TestDiffSignersComparesKeysNotLabels(t *testing.T) {
	a := []SignerKey{{Label: "me", Type: "ssh-ed25519", Blob: "A"}, {Label: "old", Type: "ssh-ed25519", Blob: "B"}}
	b := []SignerKey{{Label: "renamed", Type: "ssh-ed25519", Blob: "A"}, {Label: "new", Type: "ssh-ed25519", Blob: "C"}}
	added, removed := DiffSigners(a, b)
	if len(added) != 1 || added[0].Blob != "C" || len(removed) != 1 || removed[0].Blob != "B" {
		t.Errorf("added %+v removed %+v", added, removed)
	}
}

func TestSignersSaysWhenThereIsNoCopy(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("XDG_STATE_HOME", dir)
	if _, _, err := Signers("git@github.com:o/r.git"); err != ErrNoSignersCopy {
		t.Fatalf("err = %v", err)
	}
	path, _ := SignersCopy("git@github.com:o/r.git")
	if err := WriteSignersCopy(path, []byte("me ssh-ed25519 "+testKey+"\n")); err != nil {
		t.Fatal(err)
	}
	if st, _ := os.Stat(filepath.Dir(path)); st.Mode().Perm() != 0o700 {
		t.Errorf("folder mode %v", st.Mode().Perm())
	}
	if _, keys, err := Signers("https://github.com/o/r"); err != nil || len(keys) != 1 {
		t.Errorf("%v %+v", err, keys)
	}
}

// A post-quantum key (ML-DSA-44 with Ed25519), as ssh-keygen -t
// mldsa44-ed25519 makes it, is a key like any other, with the fingerprint
// ssh-keygen -l prints.
func TestParseSignersReadsPostQuantumKeys(t *testing.T) {
	if _, err := exec.LookPath("ssh-keygen"); err != nil {
		t.Skip("no ssh-keygen")
	}
	key := filepath.Join(t.TempDir(), "pq")
	if out, err := exec.Command("ssh-keygen", "-q", "-t", "mldsa44-ed25519", "-N", "", "-C", "pq@test", "-f", key).CombinedOutput(); err != nil {
		t.Skipf("this ssh-keygen makes no post-quantum keys: %v\n%s", err, out)
	}
	pub, _ := os.ReadFile(key + ".pub")
	f := strings.Fields(string(pub))
	keys, err := ParseSigners([]byte("pq@test namespaces=\"git\" " + f[0] + " " + f[1] + "\n"))
	if err != nil || len(keys) != 1 {
		t.Fatalf("%v %+v", err, keys)
	}
	out, _ := exec.Command("ssh-keygen", "-lf", key+".pub").Output()
	if keys[0].Type != "ssh-mldsa44-ed25519" || keys[0].Fingerprint != strings.Fields(string(out))[1] {
		t.Errorf("%+v, ssh-keygen -l says %s", keys[0], out)
	}
}

func TestSignersFilesGainAndLoseKeys(t *testing.T) {
	data := []byte("# trusted\nme@test namespaces=\"git\" ssh-ed25519 " + testKey + "\n")
	line, err := SignerLine("new@test", `from="192.0.2.1" ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIAaJ2zd1Tv4i10L7o8kJBLT2upzNnBOJc13FgTh09Azx comment`)
	if err != nil || line != `new@test namespaces="git" ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIAaJ2zd1Tv4i10L7o8kJBLT2upzNnBOJc13FgTh09Azx` {
		t.Fatalf("%q %v", line, err)
	}
	for _, bad := range []string{"two words", `q"uote`, ""} {
		if _, err := SignerLine(bad, "ssh-ed25519 "+testKey); err == nil {
			t.Errorf("label %q was taken", bad)
		}
	}
	if _, err := SignerLine("me", "not a key"); err == nil {
		t.Error("a line without a key was taken")
	}
	more := WithSigner([]byte(strings.TrimSuffix(string(data), "\n")), line)
	keys, err := ParseSigners(more)
	if err != nil || len(keys) != 2 || !HasKey(keys, "ssh-ed25519", "AAAAC3NzaC1lZDI1NTE5AAAAIAaJ2zd1Tv4i10L7o8kJBLT2upzNnBOJc13FgTh09Azx") {
		t.Fatalf("%v %q", err, more)
	}
	less, n := WithoutSigner(more, "ssh-ed25519", testKey)
	if n != 1 || string(less) != "# trusted\n"+line+"\n" {
		t.Errorf("%d %q", n, less)
	}
	if _, n := WithoutSigner(less, "ssh-ed25519", testKey); n != 0 {
		t.Errorf("removed %d lines of a key it does not hold", n)
	}
}

const testOrigin = "git@github.com:example-org/inventory.git"

func record(t *testing.T, branch string) string {
	t.Helper()
	r, err := ReadTrusted(testOrigin, branch)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestTrustedPathNestsABranchWithASlash(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", "/state")
	for branch, want := range map[string]string{
		"main":         "/state/fleet/repos/github.com/example-org/inventory/trusted/main",
		"host/laptop1": "/state/fleet/repos/github.com/example-org/inventory/trusted/host/laptop1",
		"user/bob":     "/state/fleet/repos/github.com/example-org/inventory/trusted/user/bob",
	} {
		if p, err := TrustedPath("ssh://git@github.com/example-org/inventory", branch); err != nil || p != want {
			t.Errorf("TrustedPath(%q) = %q, %v", branch, p, err)
		}
	}
	for _, bad := range []string{"", "../x", "host//a", "host/.."} {
		if p, err := TrustedPath(testOrigin, bad); err == nil {
			t.Errorf("TrustedPath(%q) = %q, want an error", bad, p)
		}
	}
}

func TestWriteTrustedIsPrivate(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	c := strings.Repeat("a", 40)
	if err := WriteTrusted(testOrigin, "host/laptop1", c); err != nil {
		t.Fatal(err)
	}
	p, _ := TrustedPath(testOrigin, "host/laptop1")
	st, err := os.Stat(p)
	if err != nil || st.Mode().Perm() != 0o600 {
		t.Errorf("file: %v %v", st, err)
	}
	if st, _ := os.Stat(filepath.Dir(p)); st.Mode().Perm() != 0o700 {
		t.Errorf("folder: %v", st.Mode())
	}
	if data, _ := os.ReadFile(p); string(data) != c+"\n" {
		t.Errorf("content %q", data)
	}
	if r := record(t, "host/laptop1"); r != c {
		t.Errorf("read back %q", r)
	}
	if err := WriteTrusted(testOrigin, "main", "abc"); err == nil {
		t.Error("a short hash was written")
	}
	if err := RemoveTrusted(testOrigin, "host/laptop1"); err != nil || record(t, "host/laptop1") != "" {
		t.Errorf("remove: %v", err)
	}
	if err := RemoveTrusted(testOrigin, "host/laptop1"); err != nil {
		t.Errorf("removing what is not there: %v", err)
	}
}
