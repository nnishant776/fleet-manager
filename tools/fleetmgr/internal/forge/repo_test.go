package forge

import "testing"

func TestSplitReadsAnAddressHoweverItIsWritten(t *testing.T) {
	for _, a := range []string{
		"git@github.com:Example-Org/inventory.git",
		"ssh://git@github.com/Example-Org/inventory",
		"ssh://git@github.com:22/Example-Org/inventory.git",
		"https://github.com/Example-Org/inventory.git/",
		"git+ssh://git@GitHub.com/Example-Org/inventory?rev=1111111111111111111111111111111111111111",
		"git+https://github.com/Example-Org/inventory",
	} {
		host, path, err := Split(a)
		if err != nil || host != "github.com" || path != "Example-Org/inventory" {
			t.Errorf("Split(%q) = %q, %q, %v", a, host, path, err)
		}
	}
	if host, path, err := Split("file:///srv/forge/inventory.git"); err != nil || host != "file" || path != "srv/forge/inventory" {
		t.Errorf("a file: repository: %q, %q, %v", host, path, err)
	}
	for _, bad := range []string{"", "inventory", "https://github.com/../etc", "/tmp/repo"} {
		if host, path, err := Split(bad); err == nil {
			t.Errorf("Split(%q) = %q, %q, want an error", bad, host, path)
		}
	}
}

func TestParseRepo(t *testing.T) {
	r, err := ParseRepo("ssh://git@git.example.org:2222/fleet/inventory.git")
	if err != nil || r != (Repo{Host: "git.example.org", Owner: "fleet", Name: "inventory"}) || r.Slug() != "fleet/inventory" || r.OnGitHub() {
		t.Errorf("%+v, %v", r, err)
	}
	if r, err := ParseRepo("git@github.com:example-org/inventory.git"); err != nil || !r.OnGitHub() {
		t.Errorf("%+v, %v", r, err)
	}
	for _, bad := range []string{"git@notgithub.com:o", "https://github.com/o/r/tree", "file:///srv/o/r", "inventory"} {
		if r, err := ParseRepo(bad); err == nil {
			t.Errorf("ParseRepo(%q) = %+v, want an error", bad, r)
		}
	}
	if r, err := ParseRepo("https://notgithub.com/o/r"); err != nil || r.OnGitHub() {
		t.Errorf("another host is not GitHub: %+v, %v", r, err)
	}
}

func TestSame(t *testing.T) {
	a, _ := ParseRepo("git@github.com:Example-Org/Inventory.git")
	b, _ := ParseRepo("https://github.com/example-org/inventory")
	c, _ := ParseRepo("https://git.example.org/Example-Org/Inventory")
	d, _ := ParseRepo("https://git.example.org/example-org/inventory")
	if !a.Same(b) || a.Same(c) || c.Same(d) || !c.Same(c) {
		t.Errorf("Same: a~b %v, a~c %v, c~d %v", a.Same(b), a.Same(c), c.Same(d))
	}
}
