package flows

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"regexp"
	"slices"
	"strings"

	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/engine"
	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/fleetmgr"
	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/secrets"
)

// Install guides through os-install on the installer: it checks the network,
// picks the host and the disks, explains what os-install will ask, runs it,
// and checks what landed on the new disk. os-install does the work.
var Install = &engine.Flow{
	Path:  []string{"install"},
	Title: "Install a host on this machine",
	Short: "Install a host from the configuration onto this machine's disks, from the installer",
	Long: "Run on a machine booted from the NixOS installer. fleetmgr checks the network,\n" +
		"helps pick the host and the disks to erase, says what os-install will ask for,\n" +
		"then runs os-install, which erases the disks, installs, and creates the host's\n" +
		"identity when it fetches secrets. Afterwards it checks the new disk and lists\n" +
		"what follows the first boot. The flags are os-install's. A host that takes its configuration\n" +
		"from a registry, which fleetmgr install prep's line names with --delivery, is installed from its file there:\n" +
		"os-install waits until the file is there and opens, and checks it with the line before it erases anything.\n" +
		"With --delivery-file <path> added to that line, it takes the host's file from the path instead, one\n" +
		"fleetmgr host deliver --protocol file wrote, for example on a USB stick: for an install while the\n" +
		"registry is down. It is checked the same way.",
	Example: "  fleetmgr install\n" +
		"  fleetmgr install -H laptop1 -d /dev/nvme0n1\n" +
		"  fleetmgr install -H nas1 -d main=/dev/nvme0n1 -d data=/dev/sda --enroll-out /media/usb/nas1.enroll",
	Args: []string{"host"},
	Inputs: []engine.Input{
		fleetmgr.FlakeInput,
		{Name: "host", Short: "H", Prompt: "Which host?", Help: "The host to install (hosts/<name>); chosen from a list when not given",
			Pattern: secrets.NamePattern, Optional: true, Choices: fleetmgr.Hosts},
		{Name: "disk", Short: "d", Prompt: "Disks", Help: "[NAME=]DEVICE for a disk of the host's layout, as os-install takes it; chosen from a list when not given",
			Many: true, Optional: true},
		{Name: "identity", Prompt: "Identity to carry over", Help: "An identity document from 'fleetmgr-identity --export' on the old install, instead of a new identity",
			Optional: true},
		{Name: "no-enroll", Prompt: "Skip waiting for the enrollment?", Help: "Do not wait for the host to be enrolled; it retries after boot", Bool: true},
		{Name: "enroll-out", Prompt: "Also copy the enrollment file to", Help: "A path, for example on a mounted USB stick",
			Optional: true},
		{Name: "rev", Prompt: "fleet-manager commit to install with", Help: "A full commit hash from fleetmgr install prep: os-install comes from it, not from main",
			Pattern: `^[0-9a-f]{40}$`, Optional: true},
		{Name: "unpinned", Prompt: "Install commits nobody checked?", Help: "Install a private host's newest commit with the newest os-install, as before fleetmgr install prep; refused otherwise", Bool: true},
		{Name: "delivery", Prompt: "Registry it takes its configuration from", Optional: true, Pattern: deliveryURLPattern,
			Help: "From fleetmgr install prep's line, for a host that takes its configuration from a registry: it is installed from its file there, checked, instead of from the forge"},
		{Name: "delivery-id", Prompt: "Its id at the registry", Optional: true, Pattern: `^[0-9a-f]{32}$`,
			Help: "From the same line: the host's id at its registry"},
		{Name: "signers-sha256", Prompt: "SHA-256 of the signers file", Optional: true, Pattern: `^[0-9a-f]{64}$`,
			Help: "From the same line: the SHA-256 of fleet/allowed_signers in the pinned commit, which the host's file is checked with"},
		{Name: "delivery-file", Prompt: "Take the host's file from", Optional: true,
			Help: "With --delivery: a path to the host's file, written by fleetmgr host deliver --protocol file, taken instead of the registry's and checked the same way"},
	},
	Needs: []string{"nix"},
	Steps: []engine.Step{
		cloneSync,
		signersCheck,
		{
			Title: "Check this is the NixOS installer",
			Why:   "An install erases disks. Anywhere but on a machine booted from the installer, a typo would start one on the machine you are on.",
			Do:    engine.Func(checkInstaller),
		},
		{
			Title: "Check what is installed",
			Why: "An install should run, and install, only commits whose signatures were checked on your machine: fleetmgr install prep there checks them and prints the line that pins them. " +
				"Otherwise it takes what main has now, which anyone who can push could have changed.",
			Do: engine.Func(checkPinned),
		},
		{
			Title: "Check the network",
			Why:   "Everything comes over the network: the configuration and fleet-manager, and the packages from the binary cache. A cable usually works by itself; Wi-Fi needs joining.",
			Do:    engine.Func(checkNetwork),
		},
		{
			Title: "Choose the host",
			Why:   "Each directory under hosts/ is one machine's configuration, and the name it will have.",
			When: func(x *engine.Ctx) (bool, string) {
				if x.Value("host") != "" {
					return false, "given: " + x.Value("host")
				}
				return true, ""
			},
			Do: engine.Func(chooseHost),
		},
		{
			Title: "Look at {{.host}}",
			Why:   "What os-install will do: the disks the layout names, whether they are encrypted, and whether the host needs enrolling. os-install reads the same again.",
			When:  unlessPrivate("os-install reads it once the host's keys are registered"),
			Do:    engine.Func(readHostFacts),
		},
		{
			Title: "Choose the disks",
			Why:   "Each disk the layout names needs a device on this machine. Everything on those devices is erased. The disk the installer runs from is never offered.",
			When:  unlessPrivate("os-install offers them once it can read the configuration"),
			Do:    engine.Func(chooseDisks),
		},
		{
			Title: "Install {{.host}}",
			Why:   "os-install does the rest, and asks for what it needs: the host name typed out before it erases anything, and the disk passphrase twice when the disks are encrypted. It partitions, formats and mounts the disks at /mnt, installs onto them, and creates the host's identity when it fetches secrets. Then, for a host that fetches secrets, it shows the enrollment file's path and SHA-256, and waits while you enroll the host, unless --no-enroll is given.",
			Do:    engine.Func(runOSInstall),
		},
		{
			Title: "Check the new disk",
			Why:   "What is on it before the reboot: the installed system and, for a host that fetches secrets, its identity.",
			Do:    engine.Func(checkInstalled),
		},
		{
			Title: "Reboot",
			Why:   "The machine is ready to start from its own disk.",
			Do:    engine.Func(afterInstall),
		},
	},
}

func checkNetwork(x *engine.Ctx) error {
	for {
		// A private flake cannot be read yet; fleet-manager, whose os-install
		// runs then, stands for the network.
		x.Values["reach"] = x.Value("flake")
		if private(x) {
			x.Values["reach"] = installerFlake(x)
		}
		_, err := fleetmgr.Nix("flake", "metadata", "{{.reach}}").ReadOnly().Quiet().OK("{{.reach}} is reachable").Run(x)
		if err == nil {
			return nil
		}
		x.UI.Text("To connect:")
		x.UI.Text("  a cable: plug it in; the address comes by DHCP within seconds")
		if _, err := x.LookPath("nmtui"); err == nil {
			x.UI.Text("  Wi-Fi: nmtui, then Activate a connection")
		} else {
			x.UI.Text(`  Wi-Fi: sudo systemctl start wpa_supplicant, then in wpa_cli:`)
			x.UI.Text(`    add_network, set_network 0 ssid "NAME", set_network 0 psk "PASSPHRASE", enable_network 0`)
		}
		const noNetwork = "no network: connect, then run fleetmgr install again"
		if x.Options.DryRun {
			return errors.New(noNetwork)
		}
		ok, err := x.Agree(engine.Question{Prompt: "Connected? Try again", Default: "yes", Otherwise: noNetwork, SkipWithYes: true})
		if err != nil {
			return err
		}
		if !ok {
			return engine.ErrStopped
		}
	}
}

func chooseHost(x *engine.Ctx) error {
	if private(x) {
		return errors.New("no host given: give -H HOST; a private configuration cannot be read before the host is enrolled")
	}
	hosts, err := fleetmgr.Hosts(x)
	if err != nil {
		return err
	}
	host, err := x.Ask(engine.Question{Prompt: "Which host?", Help: "hosts/<name> in " + x.Value("flake"), Choices: hosts,
		Otherwise: "no host given: give -H HOST, one of " + strings.Join(hosts, ", ")})
	if err != nil {
		return err
	}
	x.Values["host"] = host
	x.UI.OK(host)
	return nil
}

// hostFacts is what the steps need from the host's configuration, in one
// evaluation; os-install reads the same. One line, as it is shown.
const hostFacts = `c: { disks = builtins.mapAttrs (_: d: d.device) c.disko.devices.disk; ` +
	`encrypted = c.boot.initrd.luks.devices != { }; secrets = c.conf.secrets.repo.url != null; ` +
	`statePath = c.conf.secrets.statePath; repo = c.conf.fleet.repo.url != null; tpm2 = c.conf.hardware.boot.tpm2Unlock; }`

type facts struct {
	Disks     map[string]*string `json:"disks"`
	Encrypted bool               `json:"encrypted"`
	Secrets   bool               `json:"secrets"`
	StatePath string             `json:"statePath"`
	Repo      bool               `json:"repo"`
	TPM2      bool               `json:"tpm2"`
}

func readHostFacts(x *engine.Ctx) error {
	res, err := fleetmgr.Nix("eval", "--json", "{{.flake}}#nixosConfigurations.{{.host}}.config", "--apply", hostFacts).
		ReadOnly().Quiet().OK("read its configuration").Run(x)
	if err != nil {
		return err
	}
	var f facts
	if err := json.Unmarshal([]byte(res.Stdout), &f); err != nil {
		return fmt.Errorf("reading the host's facts: %w", err)
	}
	if len(f.Disks) == 0 {
		return fmt.Errorf("%s declares no disk layout: set conf.hardware.disk.enable, or add hosts/%s/disko-config.nix", x.Value("host"), x.Value("host"))
	}
	var names []string
	for name, dev := range f.Disks {
		names = append(names, name)
		layout := "no device in its layout"
		if dev != nil {
			layout = *dev + " in its layout"
		}
		x.UI.Text("disk " + name + ": " + layout)
	}
	slices.Sort(names)
	x.Values["disk_names"] = strings.Join(names, "\n")
	if f.Encrypted {
		x.UI.Text("encrypted: os-install asks for one passphrase, for every encrypted disk")
	}
	if f.Secrets {
		x.UI.Text("secrets: it gets an identity, and is enrolled during the install")
		x.Values["state_path"] = f.StatePath
	}
	if f.Repo {
		x.UI.Text("on first boot it clones its configuration into /etc/nixos and syncs from it")
		x.Values["repo"] = "true"
	}
	if f.TPM2 {
		x.Values["tpm2"] = "true"
	}
	return nil
}

// bootMedium is the disk the installer runs from, or "".
func bootMedium(x *engine.Ctx) string {
	src, err := engine.Silently(x, nil, "findmnt", "-no", "SOURCE", "/iso")
	if err != nil || src == "" {
		return ""
	}
	parent, err := engine.Silently(x, nil, "lsblk", "-no", "PKNAME", src)
	if err != nil || parent == "" {
		return ""
	}
	return "/dev/" + strings.Fields(parent)[0]
}

func chooseDisks(x *engine.Ctx) error {
	names := strings.Split(x.Value("disk_names"), "\n")
	chosen := map[string]string{}
	for _, d := range strings.Split(x.Value("disk"), "\n") {
		switch name, dev, named := strings.Cut(d, "="); {
		case d == "":
		case named && !slices.Contains(names, name):
			return fmt.Errorf("%s has no disk %q; its disks are %s", x.Value("host"), name, strings.Join(names, ", "))
		case named:
			chosen[name] = dev
		case len(names) != 1:
			return fmt.Errorf("%s has disks %s: name the one %s is for, as -d NAME=%s", x.Value("host"), strings.Join(names, ", "), d, d)
		default:
			chosen[names[0]] = d
		}
	}
	boot := bootMedium(x)
	for _, name := range names {
		if chosen[name] != "" {
			continue
		}
		q := engine.Question{Prompt: "Device for disk '" + name + "' of " + x.Value("host"), Help: "Everything on it is erased."}
		if !x.CanAsk(q) {
			if x.Options.DryRun {
				chosen[name] = "<device for " + name + ">"
				continue
			}
			return fmt.Errorf("no device for disk %q: give -d %s=DEVICE", name, name)
		}
		list, err := engine.Silently(x, nil, "lsblk", "--nodeps", "--noheadings", "--exclude", "7,11", "--output", "PATH,SIZE,TRAN,MODEL")
		if err != nil {
			return fmt.Errorf("listing the disks: %w", err)
		}
		var options []string
		for _, line := range strings.Split(list, "\n") {
			f := strings.Fields(line)
			if len(f) == 0 || f[0] == boot || slices.Contains(mapValues(chosen), f[0]) {
				continue
			}
			options = append(options, strings.Join(f, "  "))
		}
		if len(options) == 0 {
			return fmt.Errorf("no disk left for %q", name)
		}
		q.Choices = options
		choice, err := x.Ask(q)
		if err != nil {
			return err
		}
		chosen[name] = strings.Fields(choice)[0]
	}
	var args []string
	for _, name := range names {
		x.UI.OK(name + " → " + chosen[name] + ", to be erased")
		args = append(args, name+"="+chosen[name])
	}
	x.Values["disks"] = strings.Join(args, "\n")
	return nil
}

func mapValues(m map[string]string) []string {
	var v []string
	for _, s := range m {
		v = append(v, s)
	}
	return v
}

func runOSInstall(x *engine.Ctx) error {
	args := []string{"run", "{{.flake}}#os-install", "--", "-H", "{{.host}}"}
	disks := x.Value("disks")
	if private(x) {
		// fleet-manager's os-install, since the host's own flake cannot be
		// read yet; it clones that with the host's key, and offers the disks
		// not given here.
		args = []string{"run", installerFlake(x) + "#os-install", "--", "--flake", "{{.flake}}", "-H", "{{.host}}"}
		disks = x.Value("disk")
		// A private configuration needs the host's identity, in the usual place.
		x.Values["state_path"] = "/var/lib/fleet"
	}
	for _, d := range strings.Split(disks, "\n") {
		if d != "" {
			args = append(args, "-d", d)
		}
	}
	if x.AgreesToAll() {
		args = append(args, "--yes")
	}
	if v := x.Value("identity"); v != "" {
		args = append(args, "--identity", v)
	}
	if x.Value("no-enroll") == "true" {
		args = append(args, "--no-enroll")
	}
	if v := x.Value("enroll-out"); v != "" {
		args = append(args, "--enroll-out", v)
	}
	if v := x.Value("delivery"); v != "" {
		args = append(args, "--delivery", v, "--delivery-id", x.Value("delivery-id"), "--signers-sha256", x.Value("signers-sha256"))
	}
	if v := x.Value("delivery-file"); v != "" {
		args = append(args, "--delivery-file", v)
	}
	if x.Value("state_path") != "" && x.Value("identity") == "" && x.Value("no-enroll") != "true" {
		if file := x.Value("delivery-file"); file != "" {
			x.UI.Text("When it shows the enrollment file's sha256, copy the file (--enroll-out to a USB stick, or over SSH) and, on the maintainer's machine:")
			x.Say("  fleetmgr host new {{.host}} --from <the file> --enroll-sha256 <the hash shown>, with the flags it was set up with, or fleetmgr secrets host-enroll and push host/{{.host}}; then")
			x.Say("  fleetmgr host deliver {{.host}} --protocol file --out <a directory>, which writes <id>.age there")
			x.UI.Text("  put that file at " + file + ", then press Enter here: it takes the host's file from there")
		} else if x.Value("delivery") != "" {
			x.UI.Text("When it shows the enrollment file's sha256, copy the file (--enroll-out to a USB stick, or over SSH) and, on the maintainer's machine:")
			x.Say("  fleetmgr host new {{.host}} --from <the file> --enroll-sha256 <the hash shown>, with the flags it was set up with; or")
			x.Say("  fleetmgr secrets host-enroll {{.host}} --from <the file> --enroll-sha256 <the hash shown>, push host/{{.host}}, and fleetmgr host deliver {{.host}}")
			x.UI.Text("  then press Enter here: it takes the host's file from its registry once it is there")
		} else {
			x.UI.Text("When it shows the enrollment file's sha256, copy the file (--enroll-out to a USB stick, or over SSH) and, on the maintainer's machine:")
			x.Say("  fleetmgr secrets host-enroll {{.host}} --from <the file> --enroll-sha256 <the hash shown>")
			x.UI.Text("  add the deploy key it prints to the secrets repository, read-only")
			if private(x) {
				x.UI.Text("  and the configuration key to the configuration repository, read-only")
			}
			x.Say("  fleetmgr secrets user-password <account> {{.host}}, for each account")
			x.UI.Text("  push the secrets repository; then press Enter here")
		}
	}
	// Partly written disks cannot be put back; the note says how to start over.
	_, err := fleetmgr.Nix(args...).Interactive().OK("{{.host}} is installed").Before(func(x *engine.Ctx) error {
		x.Kept("install", "the disks as os-install left them, perhaps partly written; to start over: "+
			"sudo umount -R /mnt; sudo swapoff -a; then fleetmgr install again")
		return nil
	}).After(func(x *engine.Ctx) error {
		x.Kept("install", "")
		return nil
	}).Run(x)
	return err
}

func checkInstalled(x *engine.Ctx) error {
	if x.Options.DryRun {
		x.UI.Skip("dry run: nothing was installed")
		return nil
	}
	if _, err := engine.Cmd("readlink", "/mnt/nix/var/nix/profiles/system").RunQuiet(x); err != nil {
		return errors.New("no system on /mnt")
	}
	x.UI.OK("the system is on /mnt")
	if p := x.Value("state_path"); p != "" {
		// The state directory is root's alone.
		if _, err := engine.Cmd("sudo", "-n", "test", "-f", "/mnt"+p+"/age.key").RunQuiet(x); err != nil {
			return errors.New("no identity under /mnt" + p)
		}
		x.UI.OK("its identity is under /mnt" + p)
	}
	return nil
}

func afterInstall(x *engine.Ctx) error {
	x.UI.Text("Remove the installer medium, then: sudo reboot")
	if x.Value("repo") == "true" {
		x.UI.Text("With a network, it clones its configuration into /etc/nixos and syncs from it.")
	}
	if x.Value("tpm2") == "true" {
		x.UI.Text("To unlock with the TPM as well, run the systemd-cryptenroll line os-install printed.")
	}
	if x.Value("state_path") != "" {
		x.Say("If it was not enrolled during the install, from the maintainer's machine: fleetmgr host enroll {{.host}}")
	}
	x.Say("Then, from the maintainer's machine: fleetmgr host check {{.host}}")
	return nil
}

// private says whether the flake is a private repository, git+ssh://…, which
// the host reads with its own configuration key, or the host takes its
// configuration from a registry (--delivery): fleet-manager's os-install then
// makes the identity first and waits for its keys to be registered, or for
// its file at the registry.
func private(x *engine.Ctx) bool {
	return strings.HasPrefix(x.Value("flake"), "git+ssh://") || x.Value("delivery") != ""
}

// unlessPrivate skips a step that has to read the host's configuration,
// which a private one cannot be before the host is enrolled.
// installerFlake is the fleet-manager a private host's os-install comes from: the
// commit --rev names, fetched with git so the files are that commit's, or
// main as it is now for an unpinned install.
func installerFlake(x *engine.Ctx) string {
	if rev := x.Value("rev"); rev != "" {
		return "git+" + fleetmgr.UpstreamURL + "?rev=" + rev
	}
	return fleetmgr.Upstream
}

// pinnedFlake is whether the flake names its commit: ?rev= on a git URL, or
// github:owner/repo/<commit>.
var pinnedFlake = regexp.MustCompile(`[?&]rev=[0-9a-f]{40}(&|$)|^github:[^/]+/[^/]+/[0-9a-f]{40}$`)

// checkPinned refuses a private install of commits nobody checked, unless
// --unpinned asks for it, and warns about a public one. It guards against
// forgetting fleetmgr install prep; the protection is the pinned line itself,
// since whoever can change main can also change this check.
func checkPinned(x *engine.Ctx) error {
	pinned := pinnedFlake.MatchString(x.Value("flake"))
	if private(x) {
		pinned = pinned && x.Value("rev") != ""
	}
	switch {
	case pinned:
		x.UI.OK("the commits to install are pinned")
	case x.Value("unpinned") == "true":
		x.UI.Note("Installing what main has now, unchecked, as --unpinned asks.")
	case private(x):
		return errors.New("a private host is installed only from commits checked on your machine: run fleetmgr install prep " +
			x.Value("host") + " there and paste the line it prints, or give --unpinned")
	default:
		x.UI.Note("Not pinned: this installs what main has now, which nobody checked. fleetmgr install prep on your machine prints a line that pins checked commits.")
	}
	return nil
}

func unlessPrivate(reason string) func(*engine.Ctx) (bool, string) {
	return func(x *engine.Ctx) (bool, string) {
		if private(x) {
			return false, reason
		}
		return true, ""
	}
}

// onInstaller says whether this machine runs the NixOS installer: NixOS, with
// the installer's image mounted at /iso, as bootstrap checks it. Tests
// replace it.
var onInstaller = func() bool {
	if _, err := os.Stat("/etc/NIXOS"); err != nil {
		return false
	}
	mounts, err := os.ReadFile("/proc/mounts")
	return err == nil && strings.Contains(string(mounts), " /iso ")
}

func checkInstaller(x *engine.Ctx) error {
	switch {
	case onInstaller():
		x.UI.OK("booted from the NixOS installer")
	case x.Options.DryRun:
		x.UI.Skip("dry run: this is not the installer, so a real run would stop here")
	default:
		return errors.New("this machine is not booted from the NixOS installer, and an install erases disks: " +
			"run fleetmgr install there; on your own machine, fleetmgr install prep prints what to run")
	}
	return nil
}
