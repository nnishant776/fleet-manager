// Package inventory reads what an inventory says of itself: the layout
// lib.mkFleet gives it, and the inputs its flake.lock pins.
package inventory

import (
	"encoding/json"
	"fmt"
	"net/url"
	"path"
	"strings"
)

// Layout is lib.mkFleet's fleetLayout output.
type Layout struct {
	HostBranches bool     `json:"hostBranches"`
	Hosts        string   `json:"hosts"`
	Users        *string  `json:"users"`
	Shared       []string `json:"shared"`
	// DeliveryURL is the fleet's registry, lib.mkFleet's deliveryUrl: a host
	// with conf.fleet.delivery.id and no url of its own takes it.
	DeliveryURL *string `json:"deliveryUrl"`
	// Forge is the forge the fleet declares, lib.mkFleet's forge; nil in a
	// layout that has none.
	Forge *Forge `json:"forge"`
}

// The kinds of forge lib.mkFleet takes.
const (
	KindGitHub = "github"
	KindGitea  = "gitea" // a Gitea or a Forgejo
)

// Forge is lib.mkFleet's forge: its kind, its https:// address, and the SSH
// host keys the hosts pin, as a known_hosts file has them (nil pins none).
type Forge struct {
	Kind        string  `json:"kind"`
	URL         string  `json:"url"`
	SSHHostKeys *string `json:"sshHostKeys"`
}

// Host is the forge's host name in lower case, as forge.Split gives a
// repository's, or "" when its address has none.
func (self Forge) Host() string {
	u, err := url.Parse(self.URL)
	if err != nil {
		return ""
	}
	return strings.ToLower(u.Hostname())
}

// LayoutArgs are the arguments to nix that print the layout of the flake as
// JSON, for ParseLayout.
func LayoutArgs(flake string) []string { return []string{"eval", "--json", flake + "#fleetLayout"} }

// ParseLayout reads the layout LayoutArgs print. With an error, the layout
// holds what was read before it, for a dry run that goes on without one.
func ParseLayout(out string) (Layout, error) {
	var l Layout
	if err := json.Unmarshal([]byte(out), &l); err != nil {
		return l, fmt.Errorf("fleetLayout: %w", err)
	}
	return l, nil
}

// HostsDir is the folder of the hosts, cleaned (see CleanDir).
func (self Layout) HostsDir() (string, error) { return CleanDir("hosts", self.Hosts) }

// CleanDir is the folder p of the layout, which name names, cleaned; a
// folder that is not inside the inventory is refused.
func CleanDir(name, p string) (string, error) {
	c := path.Clean(p)
	if p == "" || c == "." || path.IsAbs(c) || c == ".." || strings.HasPrefix(c, "../") {
		return "", fmt.Errorf("the inventory's layout gives %s as %q, which is not a folder inside it", name, p)
	}
	return c, nil
}

// Locked is a flake input as flake.lock pins it.
type Locked struct {
	Type string `json:"type"`
	URL  string `json:"url"`
	Rev  string `json:"rev"`
}

// LockedInput is the input name as the text of a flake.lock pins it; found is
// false when the lock has no such input.
func LockedInput(lock []byte, name string) (in Locked, found bool, err error) {
	var l struct {
		Nodes map[string]struct {
			Locked Locked `json:"locked"`
		} `json:"nodes"`
	}
	if err := json.Unmarshal(lock, &l); err != nil {
		return Locked{}, false, err
	}
	n, ok := l.Nodes[name]
	return n.Locked, ok, nil
}
