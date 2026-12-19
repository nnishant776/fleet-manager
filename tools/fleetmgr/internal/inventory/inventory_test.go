package inventory

import (
	"slices"
	"strings"
	"testing"
)

func TestLayoutArgs(t *testing.T) {
	if got := LayoutArgs("/srv/inventory"); !slices.Equal(got, []string{"eval", "--json", "/srv/inventory#fleetLayout"}) {
		t.Errorf("%q", got)
	}
}

func TestParseLayout(t *testing.T) {
	l, err := ParseLayout(`{"hostBranches":true,"hosts":"./hosts/","users":"users","shared":["lib"],"deliveryUrl":"oci://registry.example/fleet"}`)
	if err != nil {
		t.Fatal(err)
	}
	if !l.HostBranches || l.Hosts != "./hosts/" || l.Users == nil || *l.Users != "users" || !slices.Equal(l.Shared, []string{"lib"}) ||
		l.DeliveryURL == nil || *l.DeliveryURL != "oci://registry.example/fleet" {
		t.Errorf("%+v", l)
	}
	if dir, err := l.HostsDir(); err != nil || dir != "hosts" {
		t.Errorf("HostsDir = %q, %v", dir, err)
	}
	if l, err := ParseLayout(`{"hosts":"hosts"}`); err != nil || l.Users != nil || l.DeliveryURL != nil || l.HostBranches {
		t.Errorf("a layout without users: %+v, %v", l, err)
	}
	if _, err := ParseLayout(""); err == nil || !strings.HasPrefix(err.Error(), "fleetLayout: ") {
		t.Errorf("nothing printed: %v", err)
	}
	if l, err := ParseLayout(`{"hosts":"hosts","hostBranches":"yes"}`); err == nil || l.Hosts != "hosts" {
		t.Errorf("a layout with a wrong field: %+v, %v", l, err)
	}
}

func TestCleanDir(t *testing.T) {
	for p, want := range map[string]string{"hosts": "hosts", "./hosts/": "hosts", "a/../hosts": "hosts", "fleet/hosts": "fleet/hosts"} {
		if got, err := CleanDir("hosts", p); err != nil || got != want {
			t.Errorf("CleanDir(%q) = %q, %v", p, got, err)
		}
	}
	for _, p := range []string{"", ".", "/hosts", "..", "../hosts", "a/../../hosts"} {
		if got, err := CleanDir("hosts", p); err == nil {
			t.Errorf("CleanDir(%q) = %q, want it refused", p, got)
		}
	}
	if _, err := CleanDir("users", "/u"); err == nil || err.Error() != `the inventory's layout gives users as "/u", which is not a folder inside it` {
		t.Errorf("%v", err)
	}
}

func TestLockedInput(t *testing.T) {
	lock := []byte(`{"nodes":{"fleet-manager":{"locked":{"type":"git","url":"https://example.org/fleet-manager","rev":"` +
		strings.Repeat("a", 40) + `"}},"root":{"inputs":{"fleet-manager":"fleet-manager"}}},"root":"root","version":7}`)
	in, found, err := LockedInput(lock, "fleet-manager")
	if err != nil || !found || in != (Locked{Type: "git", URL: "https://example.org/fleet-manager", Rev: strings.Repeat("a", 40)}) {
		t.Errorf("%+v, %v, %v", in, found, err)
	}
	if _, found, err := LockedInput(lock, "nixpkgs"); err != nil || found {
		t.Errorf("an input the lock does not have: %v, %v", found, err)
	}
	if _, _, err := LockedInput([]byte("{"), "fleet-manager"); err == nil {
		t.Error("a lock that is not JSON was read")
	}
}

func TestParseLayoutForge(t *testing.T) {
	l, err := ParseLayout(`{"hostBranches":true,"hosts":"config/hosts","users":null,"shared":[],` +
		`"forge":{"kind":"gitea","url":"https://Forge.example.org:3000/sub","sshHostKeys":"forge.example.org ssh-ed25519 AAAA\n"}}`)
	if err != nil {
		t.Fatal(err)
	}
	if l.Forge == nil || l.Forge.Kind != KindGitea || l.Forge.URL != "https://Forge.example.org:3000/sub" ||
		l.Forge.SSHHostKeys == nil || *l.Forge.SSHHostKeys != "forge.example.org ssh-ed25519 AAAA\n" {
		t.Fatalf("forge = %+v", l.Forge)
	}
	if h := l.Forge.Host(); h != "forge.example.org" {
		t.Fatalf("host = %q", h)
	}
	l, err = ParseLayout(`{"hostBranches":false,"hosts":"hosts","users":null,"shared":[]}`)
	if err != nil || l.Forge != nil {
		t.Fatalf("a layout with no forge: %+v, %v", l.Forge, err)
	}
	if h := (Forge{URL: "::"}).Host(); h != "" {
		t.Fatalf("host of a bad address = %q", h)
	}
}
