package flows

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/agekey"
	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/engine"
	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/enrollment"
	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/fleetmgr"
	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/secrets"
)

// HostNew sets up a host the inventory does not have, before it is installed,
// and enrolls it while the installer waits. Part 1 writes the host's folder
// from what it is told, commits, pushes and publishes it, and prints the line
// for the installer; part 2 takes the enrollment file the installer shows and
// sets the host up in the secrets repository. Every step looks first and
// skips what is done, so a second run goes on from where the first stopped.
var HostNew = &engine.Flow{
	Path:  []string{"host", "new"},
	Title: "Set up a new host in the inventory, and enroll it as it is installed",
	Short: "Write a new host's folder, publish it, print the install line, and set up its secrets from the enrollment file the installer makes",
	Long: "fleetmgr host new sets up a machine that is to be installed from a private inventory, in one guided run.\n" +
		"\n" +
		"Part 1, before the machine is installed: it asks what the host is (its platform, role and machine type,\n" +
		"how it boots, its disk and whether to encrypt it, its network, timezone and locale, and its accounts), each\n" +
		"answer also a flag. It writes the host's folder in the inventory: conf.nix, with those answers as the fleet's\n" +
		"options (conf.*) and the disk layout on, which the installer lays out, and an empty default.nix for the host's\n" +
		"own settings. Then it offers to set any other conf.* option (--set option=value, once per setting), each\n" +
		"checked by evaluating the host. It checks the host evaluates, commits, pushes and publishes its branch, then\n" +
		"checks the commits the install takes and prints the line to run on the machine booted from the NixOS\n" +
		"installer, as fleetmgr install prep does.\n" +
		"\n" +
		"Part 2, when the installer shows the SHA-256 of the host's enrollment file: on a terminal it waits for you to copy\n" +
		"the file to the path it names, and asks for the SHA-256, which the file must match; a later run takes both with\n" +
		"--from and --enroll-sha256. It enrolls the host in the secrets repository,\n" +
		"stores support's keys (--support-keys), each account's password (asked twice and hashed here; --no-password\n" +
		"for an account that logs in by key only) and login keys (--keys name=file), pushes the host's branch, and\n" +
		"for a host that fetches from the forge, registers its deploy key on the secrets repository and its configuration\n" +
		"key on the inventory, both read-only. Then you press Enter on the installer, which installs.\n" +
		"\n" +
		"The host takes its configuration and secrets from a registry instead of the forge: the one --delivery <registry url>\n" +
		"names, or else the fleet's, deliveryUrl in the inventory's lib.mkFleet. conf.nix also sets conf.fleet.delivery, with\n" +
		"a new random id, and the registry only when it is not the fleet's; the install line also names the registry, the id\n" +
		"and the SHA-256 of the signers file you trust, and part 2 ends by running fleetmgr host deliver for the host, so that\n" +
		"its file is at the registry. Such a host has no deploy keys: the installer makes none, and none is registered. With\n" +
		"neither registry the run stops before it writes anything. --forge, the last resort, puts the host on the forge\n" +
		"instead: the installer makes its deploy keys, and part 2 registers them.",
	Example: "  fleetmgr host new desk1 --flake inventory --repo secrets\n" +
		"  fleetmgr host new desk1 --flake inventory --repo secrets --platform x86_64-linux --role developer \\\n" +
		"      --machine-type desktop --boot uefi --disk /dev/nvme0n1 --network networkmanager \\\n" +
		"      --account 'alice:Alice Liddell:admin' --support-keys ~/support.pub --from ~/desk1.enroll \\\n" +
		"      --enroll-sha256 'sha256: 1a2b 3c4d 5e6f 7081 92a3 b4c5 d6e7 f801'",
	Args: []string{"host"},
	Inputs: []engine.Input{
		fleetmgr.FlakeInput,
		{Name: "host", Prompt: "Name of the new host", Pattern: secrets.NamePattern,
			Help: "Its name in the inventory and its hostname: lowercase letters, digits and -"},
		{Name: "platform", Prompt: "Its platform", OneOf: []string{"x86_64-linux", "aarch64-linux"},
			Help: "The platform, conf.host.platform: x86_64-linux or aarch64-linux"},
		{Name: "role", Prompt: "Its role", OneOf: adoptRoles,
			Help: "The role, conf.role: " + strings.Join(adoptRoles, ", ")},
		{Name: "machine-type", Prompt: "Its machine type", OneOf: adoptMachineTypes,
			Help: "The machine type, conf.machineType: " + strings.Join(adoptMachineTypes, ", ")},
		{Name: "boot", Prompt: "How it boots", OneOf: []string{"uefi", "bios"},
			Help: "How it boots: uefi, with systemd-boot, or bios, with GRUB on its disk"},
		{Name: "disk", Prompt: "Its disk", Pattern: `^/dev/[A-Za-z0-9/_.:-]+$`,
			Help: "The disk the installer lays out, such as /dev/nvme0n1; os-install -d can name another at install time, except on a BIOS host, whose GRUB installs to this one"},
		{Name: "encrypt", Prompt: "Encrypt its disk?", Bool: true,
			Help:    "Whether LUKS2 encrypts its disk, with a passphrase asked at install time (default true; --encrypt=false for a VM)",
			Default: func(*engine.Ctx) (string, error) { return "true", nil }},
		{Name: "network", Prompt: "Its network backend", OneOf: []string{"networkmanager", "networkd"},
			Help: "The network backend: networkmanager or networkd"},
		{Name: "timezone", Prompt: "Its timezone", Pattern: adoptTimezone.String(),
			Help: "Such as Europe/Berlin; by default the one the inventory's hosts share", Default: sharedHostValue("conf.host.timezone")},
		{Name: "locale", Prompt: "Its locale", Pattern: adoptLocale.String(),
			Help: "Such as en_US.UTF-8; by default the one the inventory's hosts share", Default: sharedHostValue("conf.host.locale")},
		{Name: "account", Prompt: "Its accounts", Many: true, Pattern: newAccountPattern.String(),
			Help: "An account, as name:Full Name, or name:Full Name:admin for an administrator; given once per account"},
		{Name: "state-version", Prompt: "Its conf.host.stateVersion", Optional: true, Pattern: `^[0-9]{2}\.[0-9]{2}$`,
			Help: "The NixOS release it is installed with; by default the release the inventory's hosts build with"},
		{Name: "secrets-address", Prompt: "The secrets repository's address", Optional: true,
			Help: "The secrets repository's address, conf.secrets.repo.url, for the host; by default the one the inventory's hosts share"},
		deliveryRegistryInput, deliveryIDInput, forgeInput,
		setInput, overrideInput,
		secrets.RepoInput, secrets.RecoveryInput,
		{Name: "from", Prompt: "Its enrollment file", Optional: true,
			Help: "The enrollment file the installer makes, copied here; without it, a run on a terminal waits for it"},
		{Name: "enroll-sha256", Prompt: secrets.EnrollSumInput.Prompt, Optional: true,
			Help: secrets.EnrollSumInput.Help + "; asked for on a terminal when not given; needed with --yes, and without a terminal"},
		{Name: "user", Prompt: "Support account", Help: "The account the maintainer logs in to the host as; support by default",
			Default: func(*engine.Ctx) (string, error) { return "support", nil }},
		{Name: "support-keys", Prompt: "File with support's login keys", Optional: true,
			Help: "The SSH public keys, one per line, that log in to the support account; needed unless host/<host> of the secrets repository holds them already"},
		{Name: "no-password", Prompt: "Accounts without a password", Many: true, Optional: true, Pattern: secrets.NamePattern,
			Help: "An account that logs in by key only, and gets no password; given once per account"},
		{Name: "keys", Prompt: "Accounts' login keys", Many: true, Optional: true, Pattern: `^[a-z][a-z0-9-]*=.+$`,
			Help: "An account's login keys, as name=file: the SSH public keys, one per line; given once per account"},
		{Name: "register-with", Prompt: "Command that registers the deploy keys", Optional: true,
			Help: "Run with each public key on stdin, instead of the forge's API or the web page; for scripts"},
	},
	Needs: []string{"git", "nix", "sops", "age", "ssh-keygen", "mkpasswd"},
	Steps: slices.Concat([]engine.Step{cloneSync, signersCheck}, newHostPart1, installPrepSteps(true), newHostPart2),
}

// newAccountPattern is an account as --account gives it.
var newAccountPattern = regexp.MustCompile(`^[a-z][a-z0-9-]*:[^:]+(:admin)?$`)

// newHostSubject is the subject of the commit that adds a host this command
// wrote, by which a second run knows its own.
func newHostSubject(host string) string {
	return "feat(hosts): " + host + ", set up by fleetmgr host new"
}

var newHostPart1 = []engine.Step{
	{
		Title: "Check the inventory",
		Why: "The host is committed on top of the inventory's main, so the checkout must be clean, level with origin's main, and that commit signed by a key you trust. " +
			"Its layout says where hosts go. A host it has already is refused, unless an earlier run of this command added it.",
		Required: true,
		Do:       engine.Func(checkNewHostTarget),
	},
	{
		Title: "Write {{.host}}'s folder into the inventory",
		Why: "conf.nix, from your answers, with the disk layout on: the installer lays the disk out from it; and an empty default.nix, for the host's own settings. " +
			"Both are laid out with nixfmt and read back, shown first, and written only once you agree.",
		When: newHostWrites,
		Do:   engine.Func(writeNewHostFolder),
	},
	{
		Title: "Set anything else on {{.host}}",
		Why: "Any other setting of the fleet's options (conf.*), from --set or picked from a list: each is written where it belongs, conf.nix for a new one, " +
			"and the host is evaluated to check it has the value asked for and keeps its way in. Without a terminal, only --set.",
		When: newHostExtras,
		Do:   engine.Func(setNewHostExtras),
	},
	{
		Title: "Check it evaluates in the inventory",
		Why:   "The host is evaluated as the hosts will see it, and every host still evaluates. An evaluation that fails says why, and leaves the folder for you to change.",
		When:  unless("adopt_in_inventory", "it is in the inventory already"),
		Do:    engine.Func(checkAdopted),
	},
	{
		Title: "Commit it",
		Why:   "One commit that adds the host's folder. The repository's own git settings sign it.",
		When:  unless("adopt_in_inventory", "it is in the inventory already"),
		Do:    engine.Func(commitNewHost),
	},
	{
		Title: "Push it",
		Why:   "Puts the commit on origin's main, once it checks that a key you trust signed it, as hosts check. A push that is not a fast-forward is refused: then someone else pushed first.",
		When:  adoptAhead,
		Do:    engine.Func(pushImport),
	},
	{
		Title: "Publish its branch",
		Why:   "The host fetches its own branch, host/{{.host}}, not main. Only that branch is cut, checked to build from its own files alone, signed and pushed.",
		When: func(x *engine.Ctx) (bool, string) {
			if x.Value("imp_host_branches") != "true" {
				return false, fetchesMain
			}
			return true, ""
		},
		Do: engine.Func(publishImport),
	},
}

var newHostPart2 = []engine.Step{
	{
		Title: "Take {{.host}}'s enrollment file",
		Why: "The installer makes the host's identity first, and shows where its enrollment file is and the file's SHA-256: the file holds the public halves only, its age recipient, its bundle recipient and its two deploy keys. " +
			"It is checked against that SHA-256, and to be {{.host}}'s, before anything is done with it.",
		Required: true,
		Do:       engine.Func(takeNewHostEnrollment),
	},
	secrets.Open(true),
	skipInDryRun(secrets.Unlock()),
	{
		Title: "Enroll {{.host}} in the secrets repository",
		Why:   "fleetmgr secrets host-enroll creates its branch, host/{{.host}}, with its empty file encrypted to it and to your recovery recipient, each step shown.",
		When:  enrolledWithThisIdentity,
		Do:    engine.Func(runHostEnroll),
	},
	{
		Title: "Store support's keys",
		Why:   "The support account logs in with them once the host runs, which is how you reach it.",
		When:  newSupportKeysNeeded,
		Do:    engine.Func(storeSupportKeys),
	},
	{
		Title: "Store the accounts' passwords",
		Why:   "Each account's password is asked for twice, hashed here, and only the hash is stored, encrypted to the host. An account given --no-password gets none.",
		Do:    engine.Func(storeNewHostPasswords),
	},
	{
		Title: "Store the accounts' login keys",
		Why:   "The keys --keys gives, one file per account, stored as each account's authorized keys.",
		When: func(x *engine.Ctx) (bool, string) {
			if x.Value("keys") == "" {
				return false, "--keys gives none"
			}
			return true, ""
		},
		Do: engine.Func(storeNewHostKeys),
	},
	{
		Title: "Push host/{{.host}}",
		Why:   "The installer fetches the host's secrets from it, and the host accepts the commits only if a key it trusts signed them.",
		When:  aheadOfUpstream,
		Do:    secrets.PushBranch(),
	},
	registerDeployKeyStep,
	registerConfigKeyStep,
	deliverEnrolledStep,
	{
		Title: "Next",
		Why:   "What is left to do on the installer, and after the first boot.",
		Do:    engine.Func(showNewHostNext),
	},
}

// sharedHostValue is the value of a host option every host of the inventory
// shares, or none.
func sharedHostValue(option string) func(*engine.Ctx) (string, error) {
	return func(x *engine.Ctx) (string, error) {
		res, err := engine.Cmd("nix", "eval", "--json", "{{.flake}}#nixosConfigurations",
			"--apply", "cs: builtins.mapAttrs (_: c: c.config."+option+") cs").ReadOnly().Quiet().Run(x)
		if err != nil {
			return "", nil
		}
		var values map[string]string
		if json.Unmarshal([]byte(res.Stdout), &values) != nil {
			return "", nil
		}
		common := ""
		for _, v := range values {
			switch {
			case common == "":
				common = v
			case common != v:
				return "", nil
			}
		}
		return common, nil
	}
}

// newHostWrites says whether the folder is still to be written.
func newHostWrites(x *engine.Ctx) (bool, string) {
	switch {
	case x.Value("adopt_in_inventory") == "true":
		return false, "it is in the inventory already"
	case x.Value("adopt_written") == "true":
		return false, "an earlier run wrote it, and it is checked again as it is"
	}
	return true, ""
}

// checkNewHostTarget checks the inventory as host adopt does, and refuses a
// host it has that this command did not add.
func checkNewHostTarget(x *engine.Ctx) error {
	if err := checkAdoptTarget(x); err != nil {
		return err
	}
	if x.Value("adopt_in_inventory") != "true" {
		return newHostDelivery(x)
	}
	added, _ := engine.Silently(x, nil, "git", "-C", x.Value("flake"), "log", "--diff-filter=A", "--format=%s", "--",
		path.Join(x.Value("imp_paths"), "default.nix"))
	lines := strings.Split(strings.TrimSpace(added), "\n")
	if lines[len(lines)-1] != newHostSubject(x.Value("host")) {
		return fmt.Errorf("%s is in the inventory already, and fleetmgr host new did not add it: pick another name, or bring a running machine in with fleetmgr host enroll or host adopt", x.Value("host"))
	}
	x.UI.OK("an earlier run added it: part 1 is done, and it goes on from there")
	return newHostDelivery(x)
}

// newHostDelivery settles the registry and the id the host gets
// (deliveryChosen), or none with --forge, from the folder an earlier run
// wrote if there is one; and refuses a run that does not ask for what that
// folder says. Without a registry to give, the run stops here, before it
// writes anything.
func newHostDelivery(x *engine.Ctx) error {
	if x.Value("adopt_in_inventory") == "true" || x.Value("adopt_written") == "true" {
		return settleWrittenDelivery(x, filepath.Join(x.Value("flake"), filepath.FromSlash(x.Value("imp_paths"))))
	}
	if _, _, err := deliveryChosen(x); err != nil {
		return err
	}
	x.Values["delivery_known"] = "true"
	return nil
}

// newHostAccounts are the accounts --account gives, with what --no-password
// and --keys say of each.
func newHostAccounts(x *engine.Ctx) ([]machineAccount, error) {
	noPassword := lines(x.Value("no-password"))
	keyed := map[string]bool{}
	for _, k := range lines(x.Value("keys")) {
		name, _, _ := strings.Cut(k, "=")
		keyed[name] = true
	}
	var accounts []machineAccount
	seen := map[string]bool{}
	for _, a := range lines(x.Value("account")) {
		parts := strings.Split(a, ":")
		name, full := parts[0], strings.TrimSpace(parts[1])
		if seen[name] {
			return nil, fmt.Errorf("the account %s is given twice", name)
		}
		if name == x.Value("user") {
			return nil, fmt.Errorf("%s is the support account, which the fleet sets up itself", name)
		}
		seen[name] = true
		accounts = append(accounts, machineAccount{
			Name: name, Full: full, Privileged: len(parts) == 3,
			Password: !slices.Contains(noPassword, name), Keys: keyed[name],
		})
	}
	if len(accounts) == 0 {
		return nil, errors.New("no account: give one with --account name:Full Name[:admin]")
	}
	for _, n := range noPassword {
		if !seen[n] {
			return nil, fmt.Errorf("--no-password names %s, which --account does not give", n)
		}
	}
	for n := range keyed {
		if !seen[n] {
			return nil, fmt.Errorf("--keys names %s, which --account does not give", n)
		}
	}
	return accounts, nil
}

// lines are the values of an input given more than once.
func lines(v string) []string {
	if v == "" {
		return nil
	}
	return strings.Split(v, "\n")
}

// newHostRelease is the release the host is installed with: --state-version,
// else the one the inventory's hosts build with, else fleet-manager's default.
func newHostRelease(x *engine.Ctx) (string, error) {
	if v := x.Value("state-version"); v != "" {
		return v, nil
	}
	res, err := engine.Cmd("nix", "eval", "--raw", "{{.flake}}#nixosConfigurations",
		"--apply", `cs: let names = builtins.attrNames cs; in if names == [ ] then "" else (cs.${builtins.head names}).config.system.nixos.release`).
		ReadOnly().Quiet().Run(x)
	if v := releaseOf(res.Stdout); err == nil && v != "" {
		return v, nil
	}
	if v := inventoryStateVersion(x); v != "" {
		return v, nil
	}
	return "", errors.New("could not tell which NixOS release the inventory installs: give it with --state-version")
}

func writeNewHostFolder(x *engine.Ctx) error {
	address, err := inventoryAddressOf(x)
	if err != nil {
		return err
	}
	secretsURL, err := adoptSecretsAddress(x)
	if err != nil {
		return err
	}
	x.Values["imp_address"] = address
	accounts, err := newHostAccounts(x)
	if err != nil {
		return err
	}
	release, err := newHostRelease(x)
	if err != nil {
		return err
	}
	loader := "systemd-boot"
	if x.Value("boot") == "bios" {
		loader = "grub"
	}
	f := machineFacts{
		Host: x.Value("host"), Platform: x.Value("platform"), Boot: x.Value("boot"), Loader: loader,
		Backend: x.Value("network"), Timezone: x.Value("timezone"), Locale: x.Value("locale"),
		StateVersion: release, Role: x.Value("role"), MachineType: x.Value("machine-type"), Accounts: accounts,
	}
	s := fleetSettings{RepoURL: address, SecretsURL: secretsURL, SignersPath: signersFrom(x.Value("imp_hosts_dir")),
		DeliveryURL: x.Value("delivery_url"), DeliveryID: x.Value("delivery_id"), DeliveryInherited: x.Value("delivery_inherited") == "true"}
	rel := x.Value("imp_paths")
	files := newHostFiles(f, newHostDisk{Device: x.Value("disk"), Encrypt: x.Value("encrypt") == "true"}, s)
	if err := layOutHostFiles(rel, files); err != nil {
		return err
	}
	names := slices.Sorted(maps.Keys(files))
	for _, name := range names {
		x.UI.Text(name + ", as fleetmgr writes it:\n\n" + string(files[name]))
	}
	if ok, err := x.Approve("Write " + strings.Join(names, " and ") + " into " + x.Value("flake") + "/" + rel + "?"); !ok || err != nil {
		return err
	}
	if err := writeHostFolder(filepath.Join(x.Value("flake"), filepath.FromSlash(rel)), files); err != nil {
		return err
	}
	x.Kept("new folder", rel+" in {{.flake}}, not committed: look at it, change it if it does not evaluate, and run this again to go on from it")
	x.UI.OK("wrote " + rel + "/" + strings.Join(names, ", "))
	return nil
}

// askMore is the question that opens the other settings, which a run with
// --yes does not ask.
var askMore = engine.Question{SkipWithYes: true}

// newHostExtras says whether other settings are to be asked for or set.
func newHostExtras(x *engine.Ctx) (bool, string) {
	switch {
	case x.Value("adopt_in_inventory") == "true":
		return false, "it is in the inventory already"
	case x.Options.DryRun:
		return false, "dry run: the folder is not written, so nothing can be set in it"
	case x.Value("set") == "" && !x.CanAsk(askMore):
		return false, "--set gives none"
	}
	return true, ""
}

// setNewHostExtras sets what --set gives, then, on a terminal, whatever else
// is picked, in the folder the step before wrote; the writer checks each
// and the host's way in.
func setNewHostExtras(x *engine.Ctx) error {
	rel := x.Value("imp_paths")
	if _, err := engine.Silently(x, nil, "git", "-C", x.Value("flake"), "add", "--", rel); err != nil {
		return fmt.Errorf("git add %s: %w", rel, err)
	}
	// The folder of a host being made, written but not committed yet, and staged
	// for the flake to see it: there is no way in to keep yet, and the files are
	// fleetmgr's own.
	h, err := readHostNix(x, x.Value("host"), rel, true)
	if err != nil {
		return err
	}
	defer h.tools.Close()
	if err := setGiven(x, h); err != nil {
		return err
	}
	if x.CanAsk(askMore) {
		if err := askSettings(x, h, "Set any other conf.* setting on "+x.Value("host")+"?"); err != nil {
			return err
		}
	}
	if !h.Changed() {
		x.UI.Skip("nothing else to set")
		return nil
	}
	x.UI.Text(strings.Join(h.notes, "\n"))
	if err := h.Write(x); err != nil {
		return err
	}
	x.Values["new_extras"] = strings.Join(h.notes, "\n")
	x.UI.OK("set " + fmt.Sprint(len(h.reqs)) + " more, and " + x.Value("host") + " evaluates with them")
	return nil
}

func commitNewHost(x *engine.Ctx) error {
	x.Values["imp_subject"] = newHostSubject(x.Value("host"))
	x.Values["imp_body"] = "Written by fleetmgr host new from the answers it was given, before the host is installed. It fetches " + x.Value("imp_address") + "."
	if extras := x.Value("new_extras"); extras != "" {
		x.Values["imp_body"] += "\n\nSet as well:\n" + extras
	}
	if _, err := engine.Cmd("git", "-C", "{{.flake}}", "commit", "-q", "-m", "{{.imp_subject}}", "-m", "{{.imp_body}}", "--", "{{.imp_paths}}").
		OK("committed: {{.imp_subject}}").Run(x); err != nil {
		return err
	}
	if x.Options.DryRun {
		return nil
	}
	x.Kept("new folder", "")
	x.Kept("push import", notPushed("{{.imp_subject}}"))
	return nil
}

// takeNewHostEnrollment reads the enrollment file, from --from or from the
// path it waits for the file at, and checks it is this host's.
func takeNewHostEnrollment(x *engine.Ctx) error {
	from := x.Value("from")
	if from == "" {
		from = filepath.Join(x.Value("repo"), x.Value("host")+".enroll")
		if !fileExists(from) {
			there := engine.Question{Prompt: "Is the file at " + from + "?", SkipWithYes: true}
			if !x.CanAsk(there) {
				return fmt.Errorf("the installer shows the SHA-256 of %s's enrollment file once it has made the host's identity: copy the file here and run this again with --from <file> --enroll-sha256 <the hash shown>", x.Value("host"))
			}
			x.Say("Once the installer shows the SHA-256 of {{.host}}'s enrollment file, copy the file to " + from +
				" (it holds public keys only; the secrets checkout's .gitignore keeps *.enroll out), and keep the hash at hand: it is asked for next.")
			if err := engine.WaitFor(x, there.Prompt); err != nil {
				return err
			}
			if !fileExists(from) {
				return fmt.Errorf("there is no file at %s: copy it there, or give --from <file>, and run this again", from)
			}
		}
	}
	doc, err := os.ReadFile(from)
	if err != nil {
		return err
	}
	if err := takeEnrollSum(x, string(doc)); err != nil {
		return err
	}
	e, err := enrollment.Parse(string(doc))
	if err != nil {
		return err
	}
	if err := e.CheckVersion(); err != nil {
		return err
	}
	switch {
	case e.Host != x.Value("host"):
		return fmt.Errorf("%s is the enrollment file of '%s', not of %s", from, e.Host, x.Value("host"))
	case !strings.HasPrefix(e.AgeRecipient, "age1"):
		return errors.New("malformed age_recipient in the enrollment file")
	case e.DeployKey != "" && !strings.HasPrefix(e.DeployKey, "ssh-ed25519 "):
		return errors.New("secrets_deploy_pubkey in the enrollment file is not an ssh-ed25519 key")
	case e.DeployKey == "" && !takesDeliveries(x):
		return errors.New("the enrollment file lists no deploy key, which a host that fetches from the forge fetches its secrets with: " +
			"the installer made none, as for a host that takes deliveries; run this again without --forge, or install it again from the line this run printed")
	}
	if err := e.CheckBundleRecipient(); err != nil {
		return err
	}
	address := x.Value("imp_address")
	if address == "" {
		if address, err = inventoryAddressOf(x); err != nil {
			return err
		}
	}
	x.Values["from"], x.Values["recipient"], x.Values["deploy_key"], x.Values["config_key"] = from, e.AgeRecipient, e.DeployKey, e.ConfigKey
	x.Values["bundle_recipient"] = e.BundleRecipient
	x.Values["config_url"] = address
	if sshURL(address) && e.ConfigKey == "" && !takesDeliveries(x) {
		return errors.New("the enrollment file lists no configuration key, which a host of a private inventory fetches it with: the installer's fleetmgr-secrets-sync predates them")
	}
	x.UI.OK("the enrollment file of " + e.Host + ", recipient " + agekey.Short(e.AgeRecipient))
	return nil
}

// newSupportKeysNeeded says whether support's keys are still to be stored.
func newSupportKeysNeeded(x *engine.Ctx) (bool, string) {
	if x.Value("support-keys") != "" {
		return true, ""
	}
	if storedFor(x, x.Value("user"), "authorized_keys") {
		return false, "host/" + x.Value("host") + " holds them already, and --support-keys gives none"
	}
	return true, ""
}

// storedFor says whether the host's branch holds the value at key of the
// user's file on the host: users/<user>/<host>.yaml.
func storedFor(x *engine.Ctx, user, key string) bool {
	ref := secrets.BranchRef(x, x.Value("host"))
	if ref == "" {
		return false
	}
	doc, err := engine.Silently(x, nil, "git", "-C", x.Value("repo"), "show", ref+":"+path.Join("users", user, x.Value("host")+".yaml"))
	if err != nil {
		return false
	}
	has, _ := secrets.HasKey(doc, key)
	return has
}

// storeNewHostPasswords stores each account's password, asked for here,
// unless it has one stored already or is given --no-password.
func storeNewHostPasswords(x *engine.Ctx) error {
	accounts, err := newHostAccounts(x)
	if err != nil {
		return err
	}
	for _, a := range accounts {
		switch {
		case !a.Password:
			x.UI.Skip(a.Name + " gets no password: --no-password")
			continue
		case storedFor(x, a.Name, "password"):
			x.UI.OK(a.Name + " has a password stored already")
			continue
		case x.Options.DryRun:
			x.UI.Skip("dry run: would ask for " + a.Name + "'s password twice and store its hash")
			continue
		}
		if err := runSecretsFor(x, SecretsUserPassword, a.Name, map[string]string{}); err != nil {
			return err
		}
	}
	return nil
}

// storeNewHostKeys stores the login keys --keys gives.
func storeNewHostKeys(x *engine.Ctx) error {
	for _, k := range lines(x.Value("keys")) {
		name, file, _ := strings.Cut(k, "=")
		keys, err := keyLinesOf(file)
		if err != nil {
			return err
		}
		if x.Options.DryRun {
			x.UI.Skip(fmt.Sprintf("dry run: would store the %d key(s) in %s for %s", len(keys), file, name))
			continue
		}
		if err := storeKeysFor(x, name, strings.Join(keys, "\n")); err != nil {
			return err
		}
	}
	return nil
}

func showNewHostNext(x *engine.Ctx) error {
	if x.Value("delivery_url") != "" {
		x.Say("{{.host}} is enrolled, its keys are registered, and its file is at its registry. Press Enter on the installer: it takes the file from " +
			"the registry, checks it against the line, installs from it, and puts its records in place. After its first boot, check it with:\n  fleetmgr host check {{.host}} --flake " + x.Value("flake"))
		return nil
	}
	x.Say("{{.host}} is enrolled and its keys are registered. Press Enter on the installer: it clones the inventory with the host's own key, " +
		"fetches its secrets, and installs. After its first boot, check it with:\n  fleetmgr host check {{.host}} --flake " + x.Value("flake"))
	return nil
}

// takeEnrollSum checks the file against the hash the installer showed, asked
// for on a terminal when not given, and keeps it for host-enroll.
func takeEnrollSum(x *engine.Ctx, doc string) error {
	given := x.Value("enroll-sha256")
	if given == "" {
		var err error
		given, err = x.Ask(engine.Question{
			Prompt:      secrets.EnrollSumInput.Prompt,
			Help:        secrets.EnrollSumInput.Help,
			Check:       func(v string) error { return secrets.CheckEnrollmentSum(doc, v) },
			Otherwise:   "enroll-sha256 is needed: give --enroll-sha256 with the hash the installer shows for the enrollment file",
			SkipWithYes: true,
		})
		if err != nil {
			return err
		}
	}
	if err := secrets.CheckEnrollmentSum(doc, given); err != nil {
		return err
	}
	x.Values["enroll-sha256"] = given
	x.UI.OK("the sha256 matches the installer's")
	return nil
}
