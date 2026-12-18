package flows

import (
	"fmt"
	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/nixedit"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
)

// machineFacts is what fleetmgr host adopt reads from a machine that runs no
// fleet configuration, checked, as its host's folder in the inventory is
// written from it.
type machineFacts struct {
	Host         string // the name of its folder, and conf.host.name
	Platform     string // nixpkgs.hostPlatform: x86_64-linux or aarch64-linux
	Boot         string // uefi or bios
	Loader       string // systemd-boot, grub or uboot
	GrubDevice   string // for grub on bios: the disk it is installed to
	Backend      string // networkmanager or networkd
	Timezone     string
	Locale       string
	StateVersion string
	// StateVersionFrom says where StateVersion came from, for its comment.
	StateVersionFrom string
	Role             string
	MachineType      string
	Accounts         []machineAccount
	// HardwareConfig is nixos-generate-config's hardware configuration, as
	// the machine printed it.
	HardwareConfig string
	// Previous holds the files of the machine's /etc/nixos that are the
	// host's own, by their path in it, kept in previous/; PreviousNote is
	// previous.md beside it, what the rest was (adopt_previous.go).
	Previous     map[string][]byte
	PreviousNote string

	// What the machine says it was built from.
	Hostname        string // its hostname, the host it was built as
	OrgRevision     string // /etc/org/revision: the commit of the flake it runs
	OrgFleetHost    string // fleet-manager's host of that name at OrgRevision, when there is one
	OrgStateVersion string // that host's system.stateVersion, evaluated
	// Its oldest system generation: its number, NixOS release and date.
	GenFirst        int
	GenFirstRelease string
	GenFirstDate    string
}

// machineAccount is a person's account on the machine.
type machineAccount struct {
	Name, Full string
	Privileged bool
	Groups     []string // supplementary groups, other than the privileged ones
	Password   bool     // has a password hash, which moves to the secrets
	Keys       bool     // has login keys, which move to the secrets
}

// fleetSettings are what the inventory says every host of it sets.
type fleetSettings struct {
	RepoURL     string // conf.fleet.repo.url
	SecretsURL  string // conf.secrets.repo.url
	SignersPath string // conf.fleet.signing.allowedSignersFile, from the host's folder
	// DeliveryURL and DeliveryID are conf.fleet.delivery.{url,id}, for a host
	// that takes its configuration and secrets from a registry; both empty
	// for one that fetches them from the forge (--forge). DeliveryInherited
	// says the registry is the fleet's, lib.mkFleet's deliveryUrl: then only
	// the id is written, and the host takes the url from the fleet.
	DeliveryURL, DeliveryID string
	DeliveryInherited       bool
}

// privilegedGroups are the groups conf.users.accounts gives through
// privileged = true, and refuses in groups.
var privilegedGroups = map[string]bool{
	"wheel": true, "docker": true, "podman": true, "libvirtd": true, "networkmanager": true, "wpa_supplicant": true,
}

// signersFrom is the path from a host's folder, hostsDir/<host>, to the
// inventory's fleet/allowed_signers.
func signersFrom(hostsDir string) string {
	depth := len(strings.Split(path.Clean(hostsDir), "/")) + 1
	return strings.Repeat("../", depth) + "fleet/allowed_signers"
}

// accountsAttrs are the accounts' declarations, under conf; fresh is for a
// host that had no accounts before, so its comments say nothing of what an
// account had.
func accountsAttrs(accounts []machineAccount, fresh bool) nixedit.Attrs {
	var out nixedit.Attrs
	for _, a := range accounts {
		out.Set(accountAttrs(a, fresh), "users", "accounts", a.Name)
	}
	return out
}

func accountAttrs(a machineAccount, fresh bool) nixedit.Attrs {
	var acc nixedit.Attrs
	acc.Set(a.Full, "fullName").Set(a.Privileged, "privileged")
	if len(a.Groups) > 0 {
		acc.Set(a.Groups, "groups")
	}
	switch {
	case a.Password && fresh:
		acc.Note("The hash of the password set for it, from the secrets.", true, "secrets", "password")
	case a.Password:
		acc.Note("The hash it had, from the secrets.", true, "secrets", "password")
	case fresh:
		acc.Note("No password: it stays locked, reached with a key.", false, "secrets", "password")
	default:
		acc.Note("It had no password: it stays locked, reached with a key.", false, "secrets", "password")
	}
	if a.Keys {
		acc.Set(true, "secrets", "authorizedKeys")
	}
	return acc
}

// fleetAttrs are the settings every host of the inventory has, under conf.
func fleetAttrs(s fleetSettings) nixedit.Attrs {
	var fleet nixedit.Attrs
	fleet.Set(s.RepoURL, "repo", "url").
		Set(nixedit.Path(s.SignersPath), "signing", "allowedSignersFile").
		Set(true, "support", "keysFromSecrets")
	switch {
	case s.DeliveryURL != "" && s.DeliveryInherited:
		var d nixedit.Attrs
		d.Set(s.DeliveryID, "id")
		fleet.Note("It takes its configuration and secrets from the fleet's registry,\n"+
			"deliveryUrl in the inventory's lib.mkFleet, as one file encrypted to it,\n"+
			"instead of from the forge, and needs no deploy keys: this is its id there.", d, "delivery")
	case s.DeliveryURL != "":
		var d nixedit.Attrs
		d.Set(s.DeliveryURL, "url").Set(s.DeliveryID, "id")
		fleet.Note("It takes its configuration and secrets from this registry, as one file\n"+
			"encrypted to it, instead of from the forge, and needs no deploy keys.", d, "delivery")
	}
	var out nixedit.Attrs
	out.Note("A fleet host: it updates itself from signed commits of this repository,\n"+
		"and takes its secrets, support's keys among them, from the secrets\n"+
		"repository.", fleet, "fleet").
		Set(s.SecretsURL, "secrets", "repo", "url")
	return out
}

func header(f machineFacts, how string) string {
	return f.Host + ", adopted into the fleet by fleetmgr host adopt, from the\n" +
		"machine as it ran then. " + how
}

// confModule is conf.nix: the host's conf.* settings, under one conf.
func confModule(head string, conf nixedit.Attrs) []byte {
	var body nixedit.Attrs
	body.Set(conf, "conf")
	return []byte(nixedit.Module(head, body))
}

// skeletonFiles are conf.nix, a default.nix of the host's own, and
// hardware.nix for GRUB, for a machine adopted beside its
// hardware-configuration.nix.
func skeletonFiles(f machineFacts, s fleetSettings) map[string][]byte {
	var host nixedit.Attrs
	stateNote := "The release it was installed with, which some services' data depends on"
	if f.StateVersionFrom != "" {
		stateNote += ":\n" + f.StateVersionFrom
	}
	host.Set(f.Host, "name").Set(f.Platform, "platform").
		Note(stateNote+".", f.StateVersion, "stateVersion").
		Set(f.Timezone, "timezone").Set(f.Locale, "locale")
	var conf nixedit.Attrs
	conf.Set(host, "host").Set(f.Role, "role").Set(f.MachineType, "machineType").
		Note("Its disks stay as they were installed: hardware-configuration.nix names them.", false, "hardware", "disk", "enable")
	var boot nixedit.Attrs
	boot.Set(f.Boot, "mode").Set(f.Loader, "loader")
	conf.Set(boot, "hardware", "boot").Set(f.Backend, "networking", "backend")
	conf = append(conf, accountsAttrs(f.Accounts, false)...)
	conf = append(conf, fleetAttrs(s)...)
	kept := "Its own /etc/nixos is kept in previous/, for\nreference only: nothing imports it."
	if f.PreviousNote != "" {
		kept = "What its /etc/nixos held is in previous.md and\nprevious/, for reference only: nothing imports them."
	}
	files := map[string][]byte{
		"conf.nix":    confModule(f.Host+"'s settings of the fleet's options (conf.*), from the machine\nas fleetmgr host adopt found it.", conf),
		"default.nix": []byte(nixedit.Module(header(f, kept)+"\nIts settings of the fleet's options are in conf.nix; this file is yours.", nil)),
	}
	var hw nixedit.Attrs
	switch {
	case f.Loader == "grub" && f.Boot == "bios":
		hw.Set(f.GrubDevice, "boot", "loader", "grub", "device")
	case f.Loader == "grub" && f.Boot == "uefi":
		var g nixedit.Attrs
		g.Set(true, "efiSupport").Set("nodev", "device")
		hw.Set(g, "boot", "loader", "grub")
	}
	if len(hw) > 0 {
		files["hardware.nix"] = []byte(nixedit.Module(f.Host+"'s boot loader, as the machine had it.", hw))
	}
	return files
}

// copiedFiles are conf.nix and a default.nix that imports the machine's own
// configuration, unchanged in previous/, and puts aside what a host with
// secrets refuses.
func copiedFiles(f machineFacts, s fleetSettings) map[string][]byte {
	var host nixedit.Attrs
	host.Set(f.Host, "name").Set(f.Platform, "platform").Set(f.Timezone, "timezone").Set(f.Locale, "locale")
	var conf nixedit.Attrs
	conf.Note("The same as its own configuration's, which the fleet sets as well.", host, "host").
		Set(f.Role, "role").Set(f.MachineType, "machineType").
		Note("Its disks and its boot loader stay as its own configuration has them.", false, "hardware", "disk", "enable").
		Set(nil, "hardware", "boot", "loader").
		Set(f.Backend, "networking", "backend")
	conf = append(conf, accountsAttrs(f.Accounts, false)...)
	conf = append(conf, fleetAttrs(s)...)

	names := []string{"root"}
	for _, a := range f.Accounts {
		names = append(names, a.Name)
	}
	var users nixedit.Attrs
	for _, n := range names {
		var u nixedit.Attrs
		u.Set(nixedit.Override{Value: []any{}}, "openssh", "authorizedKeys", "keys").
			Set(nixedit.Override{Value: []any{}}, "openssh", "authorizedKeys", "keyFiles")
		if n != "root" && passwordMoves(f, n) {
			for _, o := range []string{"hashedPassword", "initialPassword", "initialHashedPassword", "password"} {
				u.Set(nixedit.Override{Value: nil}, o)
			}
		}
		users.Set(u, n)
	}
	var body nixedit.Attrs
	body.Set([]any{nixedit.Path("./previous/configuration.nix")}, "imports").
		Note("A host with secrets takes login keys and passwords from them only; the\n"+
			"old configuration's are put aside.", users, "users", "users")
	return map[string][]byte{
		"conf.nix": confModule(f.Host+"'s settings of the fleet's options (conf.*).", conf),
		"default.nix": []byte(nixedit.Module(header(f, "Its own configuration is in previous/, as\n"+
			"it was; this file adds only what the fleet needs, and conf.nix its\nsettings of the fleet's options."), body)),
	}
}

// newHostDisk is how fleetmgr host new lays out a new host's disk: the
// primary disk, and whether it is encrypted.
type newHostDisk struct {
	Device  string
	Encrypt bool
}

// newHostFiles are the conf.nix and default.nix of a host that fleetmgr host
// new sets up before it is installed: no hardware-configuration.nix beside
// them, since the installer lays the disk out from conf.hardware.disk and
// NixOS's default initrd modules cover common hardware.
func newHostFiles(f machineFacts, d newHostDisk, s fleetSettings) map[string][]byte {
	var host nixedit.Attrs
	host.Set(f.Host, "name").Set(f.Platform, "platform").
		Note("The release it is installed with, which some services' data depends on;\n"+
			"it stays when the fleet moves to a newer one.", f.StateVersion, "stateVersion").
		Set(f.Timezone, "timezone").Set(f.Locale, "locale")
	diskNote := "The installer lays the disk out from this: os-install -d can name\nanother disk at install time"
	if f.Boot == "bios" {
		diskNote += ", except that GRUB installs to this one"
	}
	var disk nixedit.Attrs
	disk.Set(true, "enable").Set(d.Device, "device").Set(d.Encrypt, "encrypt")
	var boot nixedit.Attrs
	boot.Set(f.Boot, "mode").Set(f.Loader, "loader")
	var conf nixedit.Attrs
	conf.Set(host, "host").Set(f.Role, "role").Set(f.MachineType, "machineType").
		Note(diskNote+".", disk, "hardware", "disk").
		Set(boot, "hardware", "boot").
		Set(f.Backend, "networking", "backend")
	conf = append(conf, accountsAttrs(f.Accounts, true)...)
	conf = append(conf, fleetAttrs(s)...)
	return map[string][]byte{
		"conf.nix": confModule(f.Host+", set up by fleetmgr host new before it was installed.", conf),
		"default.nix": []byte(nixedit.Module(f.Host+"'s own settings. fleetmgr put the ones it asked about in conf.nix;\n"+
			"both files are yours to change.", nil)),
	}
}

func passwordMoves(f machineFacts, name string) bool {
	for _, a := range f.Accounts {
		if a.Name == name {
			return a.Password
		}
	}
	return false
}

// adoptFiles is the host's folder, by path in it: conf.nix and default.nix,
// and either hardware-configuration.nix beside them, with hardware.nix for
// GRUB (the skeleton), or nothing more, with the machine's own /etc/nixos in
// previous/ either way. fleetmgr's own files are as the renderer writes
// them; the writer lays out every .nix file with nixfmt (hostNix).
func adoptFiles(f machineFacts, s fleetSettings, copy bool) (map[string][]byte, error) {
	files := map[string][]byte{}
	for p, data := range f.Previous {
		clean := path.Clean(p)
		if path.IsAbs(clean) || clean == ".." || strings.HasPrefix(clean, "../") || clean == "." {
			return nil, fmt.Errorf("/etc/nixos holds %q, which is not a path inside it", p)
		}
		files["previous/"+clean] = data
	}
	if f.PreviousNote != "" {
		files["previous.md"] = []byte(f.PreviousNote)
	}
	own := skeletonFiles
	if copy {
		if _, ok := f.Previous["configuration.nix"]; !ok {
			return nil, fmt.Errorf("%s's /etc/nixos has no configuration.nix to import", f.Host)
		}
		own = copiedFiles
	} else {
		files["hardware-configuration.nix"] = []byte(f.HardwareConfig)
	}
	for name, data := range own(f, s) {
		files[name] = data
	}
	return files, nil
}

// sortedPaths are a folder's paths in order, for showing.
func sortedPaths(files map[string][]byte) []string {
	var paths []string
	for p := range files {
		paths = append(paths, p)
	}
	sort.Strings(paths)
	return paths
}

// writeHostFolder writes the files under root, making the folders they need.
func writeHostFolder(root string, files map[string][]byte) error {
	for _, p := range sortedPaths(files) {
		dest := filepath.Join(root, filepath.FromSlash(p))
		if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(dest, files[p], 0o644); err != nil {
			return err
		}
	}
	return nil
}
