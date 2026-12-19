package flows

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/engine"
	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/fleetmgr"
	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/nixedit"
	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/secrets"
)

// HostAdopt takes in a machine the inventory does not have, which runs NixOS
// but no fleet configuration (host_adopt_machine.go, host_adopt_switch.go).
var HostAdopt = &engine.Flow{
	Path:  []string{"host", "adopt"},
	Title: "Adopt a machine into the fleet",
	Short: "Take in a running NixOS machine the inventory does not have",
	Long: "A machine the inventory does not have, which runs NixOS but no fleet configuration, is taken in whole.\n" +
		"fleetmgr records its host key once you have compared the fingerprint with its console, and logs in as an\n" +
		"admin account (--admin) with the key --key names: a key file, through an agent that holds it alone and is forwarded,\n" +
		"or the .pub of a key your agent holds, such as one on a security key, with nothing forwarded. That account's\n" +
		"sudo may take a forwarded key, a rule, or its password, asked for once and held in memory. It reads the\n" +
		"machine: how it boots, its network,\n" +
		"timezone and locale, the release it was installed with, its hardware configuration, its /etc/nixos, and the\n" +
		"people's accounts. Then it writes the host's folder in the inventory: its own configuration copied as it is\n" +
		"(--copy-config), imported by a default.nix that adds what the fleet needs, or a minimal skeleton\n" +
		"(--skeleton); either way, what of the machine's /etc/nixos is its own goes into previous/, with previous.md\n" +
		"saying what the rest was: a checkout of fleet-manager keeps only the host's folder and its local changes, a flake\n" +
		"without the machine's host keeps nothing, and a file that looks like a secret is left out. It checks that the\n" +
		"host evaluates, and if it does not, says why and leaves the folder for you to change, so that a second run\n" +
		"goes on from it.\n" +
		"Then it commits, pushes, and publishes the host's branch.\n" +
		"\n" +
		"Then the machine is brought under the fleet, as fleetmgr host enroll brings a host: its identity, its\n" +
		"branch of the secrets repository, its keys registered. It stops, enrolling nothing, when its\n" +
		"enrollment file names no bundle key. The passwords and login keys of\n" +
		"the accounts its configuration takes from the secrets are stored there as the machine has them, so\n" +
		"that everyone keeps theirs, with support's from --support-keys. After the checks of a switch, and a\n" +
		"list of the services that would stop, it switches for a trial (--trial-minutes): unless support logs\n" +
		"in to the new system, the machine goes back by itself. Then /etc/nixos becomes the fleet's checkout,\n" +
		"and the host syncs.\n" +
		"\n" +
		"Such a machine takes its configuration and secrets from a registry instead of the forge: the one --delivery\n" +
		"<registry url> names, or else the fleet's, deliveryUrl in the inventory's lib.mkFleet. Its folder sets\n" +
		"conf.fleet.delivery, with a new random id, and the registry only when it is not the fleet's; once it is\n" +
		"enrolled, fleetmgr host deliver signs its manifest and pushes its file, before the switch. It needs no deploy\n" +
		"keys: its init makes none, and any it had are removed at the end, once it is proven to take its\n" +
		"deliveries, as with fleetmgr host enroll. With neither registry the run stops before it writes anything.\n" +
		"--forge, the last resort, puts it on the forge instead, with deploy keys made and registered for it.\n" +
		"\n" +
		"A personal machine of the inventory is refused: its owner is adopted with fleetmgr host adopt-owner.",
	Example: "  fleetmgr host adopt laptop3 --address 192.0.2.20 --admin alice --skeleton --flake inventory --repo secrets",
	Args:    []string{"host"},
	Inputs: slices.Concat(
		[]engine.Input{
			fleetmgr.FlakeInput,
			{Name: "host", Prompt: "Which host?", Pattern: secrets.NamePattern,
				Help: "The name the machine takes in the inventory, which does not have it yet"},
			adoptAddressInput,
			supportUserInput,
		},
		machineInputs,
		machineSwitchInputs,
		[]engine.Input{secrets.RepoInput, secrets.RecoveryInput},
	),
	Needs:   []string{"git", "nix", "tar", "ssh", "ssh-agent", "ssh-add", "ssh-keyscan", "sops", "age", "ssh-keygen"},
	Cleanup: fleetmgr.StopAgent,
	Steps:   slices.Concat([]engine.Step{cloneSync, signersCheck}, machineSteps, machineSwitchSteps, deployKeysRemovalSteps, []engine.Step{machineNextStep}),
}

// HostAdoptOwner brings a personal machine's owner under the fleet: it reads
// the owner from the host, stores their password hash and login keys in the
// secrets, declares the owner in the host's folder and takes it out of
// personal mode.
var HostAdoptOwner = &engine.Flow{
	Path:  []string{"host", "adopt-owner"},
	Title: "Adopt a personal machine's owner into the fleet",
	Short: "Take in the owner a personal machine of the inventory made at its first boot",
	Long: "A personal machine (conf.fleet.personal) lets its owner make their own account at the first boot, and\n" +
		"keeps that account out of the configuration. This starts bringing it in. fleetmgr logs in to the host as\n" +
		"support and reads who the owner is (/var/lib/fleet/owner), their full name and home, their password hash\n" +
		"(never shown, and passed on standard input only) and the login keys in their ~/.ssh/authorized_keys.\n" +
		"It stores the hash and the keys in the secrets repository (fleetmgr secrets user-password --hash-stdin and\n" +
		"user-keys), after fleetmgr secrets user-enroll when you give the owner's enrollment file with --from, which\n" +
		"is for an owner who will change their own password and keys later (fleetmgr user init makes the file).\n" +
		"Then it declares the owner's account in the host's folder of the inventory (conf.users.accounts, in its\n" +
		"conf.nix unless the folder declares accounts elsewhere) and sets conf.fleet.personal.enable to false where\n" +
		"the folder sets it, checks the host still evaluates and keeps its way in, shows the change, commits and\n" +
		"pushes it, and prints the commands that finish: publish with a sync, and check the host. The owner keeps\n" +
		"their uid, files and password: NixOS keeps an existing account's ids when it becomes declared.",
	Example: "  fleetmgr host adopt-owner laptop1 --flake inventory --repo secrets\n" +
		"  fleetmgr host adopt-owner laptop1 --from ann.enroll --flake inventory --repo secrets",
	Args: []string{"host"},
	Inputs: []engine.Input{
		fleetmgr.FlakeInput,
		{Name: "host", Prompt: "Which host?", Pattern: secrets.NamePattern, Help: "A personal machine of the inventory, whose owner is adopted"},
		adoptAddressInput,
		supportUserInput,
		secrets.RepoInput, secrets.RecoveryInput,
		{Name: "from", Prompt: "Owner's enrollment file", Optional: true,
			Help: "The owner's enrollment file (fleetmgr user init), when they will manage their own password and keys later; none: they ask you"},
	},
	Needs:   []string{"git", "nix", "tar", "ssh", "ssh-agent", "ssh-add", "ssh-keyscan", "sops", "age", "ssh-keygen"},
	Cleanup: fleetmgr.StopAgent,
	Steps:   slices.Concat([]engine.Step{cloneSync, signersCheck}, ownerAdoptSteps),
}

// adoptAddressInput and supportUserInput are the inputs both adopt flows
// reach the host with.
var (
	adoptAddressInput = engine.Input{Name: "address", Prompt: "Address to reach it at", Help: "A name or IP address for SSH; defaults to the host's name",
		Default: func(x *engine.Ctx) (string, error) { return x.Value("host"), nil }}
	supportUserInput = engine.Input{Name: "user", Prompt: "Support account",
		Help:    "The account fleetmgr logs in to a fleet host as; support by default, which has sudo without a password, so nothing needs forwarding",
		Default: func(*engine.Ctx) (string, error) { return "support", nil }}
)

// ownerAdoptSteps are the steps of the owner case.
var ownerAdoptSteps = []engine.Step{
	{
		Title: "Read how {{.host}} is configured",
		Why:   "Only a personal machine has an owner to adopt. Whether the owner is an administrator is read from its configuration, and carried over. Nothing is written.",
		Do:    engine.Func(readAdoptConfig),
	},
	{
		Title: "Check the inventory",
		Why: "The owner is declared in a commit on top of the inventory's main, so the checkout must be clean, level with origin's main, and that commit signed by a key you trust. " +
			"Nothing is stored before this holds.",
		Required: true,
		Do:       engine.Func(checkHostInInventory),
	},
	hostReachStep,
	{
		Title: "Read the owner from {{.host}}",
		Why: "As support, with sudo: who made the account (/var/lib/fleet/owner), what getent says of it, the password hash from the shadow file and the login keys in the owner's home. " +
			"The hash is kept in memory only, never shown, and passed on standard input.",
		Do: engine.Func(readOwner),
	},
	secrets.Open(true),
	skipInDryRun(secrets.Unlock()),
	{
		Title: "Enroll the owner in the secrets repository",
		Why: "With their enrollment file the owner gets a branch of their own, user/<owner>, and keeps their password and keys there with fleetmgr user. " +
			"This is fleetmgr secrets user-enroll, run for the owner and this host.",
		When: func(x *engine.Ctx) (bool, string) {
			if x.Value("from") == "" {
				return false, "no enrollment file was given: the password and keys stay on the host's branch, and the owner asks you to change them"
			}
			return true, ""
		},
		Do: engine.Func(enrollOwner),
	},
	{
		Title: "Store the owner's password hash",
		Why:   "As it is on the host: the owner keeps the password they have. This is fleetmgr secrets user-password --hash-stdin.",
		Do:    engine.Func(storeOwnerHash),
	},
	{
		Title: "Store the owner's login keys",
		Why:   "The keys of their ~/.ssh/authorized_keys, which the configuration will read from the secrets instead. This is fleetmgr secrets user-keys --authorized-keys.",
		When: func(x *engine.Ctx) (bool, string) {
			if x.Value("owner_keys") == "" {
				return false, "the owner has no login keys"
			}
			return true, ""
		},
		Do: engine.Func(storeOwnerKeys),
	},
	{
		Title: "Push the secrets",
		Why:   "{{.host}} fetches them from the forge on its next sync, and accepts the commits only if a key it trusts signed them. What the commands above left unpushed goes now.",
		Do:    engine.Func(pushOwnerSecrets),
	},
	{
		Title: "Declare the owner in the inventory, and end personal mode",
		Why: "The owner's account goes into the host's folder, with its password and keys from the secrets, and conf.fleet.personal.enable becomes false where the folder sets it. " +
			"The host is evaluated to check both, and that it keeps its way in; the change is shown, and committed only once you agree.",
		Do: engine.Func(declareOwner),
	},
	pushInventorySteps("owner_committed", "")[0],
	{
		Title: "Next",
		Why:   "The commands that finish: publish with a sync, and check the host.",
		Do:    engine.Func(showAdoptNext),
	},
}

// skipInDryRun leaves a step out of a dry run.
func skipInDryRun(s engine.Step) engine.Step {
	own := s.When
	s.When = func(x *engine.Ctx) (bool, string) {
		if x.Options.DryRun {
			return false, "dry run: nothing is unlocked"
		}
		if own != nil {
			return own(x)
		}
		return true, ""
	}
	return s
}

var (
	// ownerName is what the setup lets an account be called; the secrets
	// repository takes a narrower set (secrets.NamePattern).
	ownerNamePattern = regexp.MustCompile(`^[a-z_][a-z0-9_-]{0,30}$`)
	homePattern      = regexp.MustCompile(`^/[A-Za-z0-9_./-]+$`)
	shadowPattern    = regexp.MustCompile(shadowHash)
	namePattern      = regexp.MustCompile(secrets.NamePattern)
)

func readAdoptConfig(x *engine.Ctx) error {
	res, err := engine.Cmd("nix", "eval", "--json", "{{.flake}}#nixosConfigurations.{{.host}}.config.conf.fleet.personal").
		ReadOnly().Quiet().Run(x)
	if err != nil {
		return fmt.Errorf("reading %s's configuration: %w: %s", x.Value("host"), err, strings.TrimSpace(res.Stderr))
	}
	var p struct {
		Enable          bool `json:"enable"`
		OwnerPrivileged bool `json:"ownerPrivileged"`
	}
	if err := json.Unmarshal([]byte(res.Stdout), &p); err != nil {
		return fmt.Errorf("conf.fleet.personal: %w", err)
	}
	if !p.Enable {
		return fmt.Errorf("%s is not a personal machine: there is no owner to adopt (fleetmgr host adopt takes in a machine the inventory does not have)", x.Value("host"))
	}
	x.Values["adopt_privileged"] = fmt.Sprint(p.OwnerPrivileged)
	if p.OwnerPrivileged {
		x.UI.OK(x.Value("host") + " is a personal machine whose owner is an administrator")
	} else {
		x.UI.OK(x.Value("host") + " is a personal machine whose owner is an ordinary user")
	}
	return nil
}

// readOwner reads the owner from the host and keeps what it finds as the
// values owner, owner_full, owner_home, owner_keys and, in memory and never
// shown, owner_hash. The uid is shown for information and kept nowhere.
func readOwner(x *engine.Ctx) error {
	res, err := fleetmgr.OnHost("sudo -n cat /var/lib/fleet/owner").RunQuiet(x)
	if err != nil {
		if res.Code == 255 {
			return err
		}
		return fmt.Errorf("nobody has set %s up yet: /var/lib/fleet/owner is not there, or support cannot read it (%v)", x.Value("host"), err)
	}
	owner := strings.TrimSpace(res.Stdout)
	if owner == "" {
		return fmt.Errorf("nobody has set %s up yet: /var/lib/fleet/owner is empty", x.Value("host"))
	}
	if !ownerNamePattern.MatchString(owner) {
		return fmt.Errorf("/var/lib/fleet/owner holds %q, which is not a user name", owner)
	}
	if !namePattern.MatchString(owner) {
		return fmt.Errorf("%s cannot be a user in the secrets repository, whose names are lowercase letters, digits and '-', and start with a letter or digit", owner)
	}
	x.Values["owner"] = owner

	res, err = fleetmgr.OnHost("getent passwd " + owner).RunQuiet(x)
	if err != nil {
		return fmt.Errorf("%s has no account %s: getent passwd finds nothing", x.Value("host"), owner)
	}
	f := strings.Split(strings.TrimSpace(res.Stdout), ":")
	if len(f) < 7 || f[0] != owner {
		return fmt.Errorf("unexpected answer of getent passwd %s: %q", owner, strings.TrimSpace(res.Stdout))
	}
	uid := f[2]
	if _, err := strconv.Atoi(uid); err != nil {
		return fmt.Errorf("the uid %q of %s is not a number", uid, owner)
	}
	home := f[5]
	if !homePattern.MatchString(home) {
		return fmt.Errorf("the home %q of %s is not a plain path", home, owner)
	}
	full, _, _ := strings.Cut(f[4], ",")
	x.Values["owner_full"], x.Values["owner_home"] = full, home

	// The hash stays in memory: it is captured as a secret, which is never
	// shown, and taken out of the line it comes in.
	if _, err := fleetmgr.OnHost("sudo -n getent shadow " + owner).CaptureSecret("owner_shadow").ReadOnly().Quiet().Run(x); err != nil {
		return fmt.Errorf("reading %s's password hash on the host as support (sudo getent shadow): %w", owner, err)
	}
	line := x.Value("owner_shadow")
	delete(x.Values, "owner_shadow")
	sf := strings.Split(line, ":")
	if len(sf) < 2 || sf[0] != owner {
		return fmt.Errorf("unexpected answer of getent shadow for %s", owner)
	}
	hash := sf[1]
	if hash == "" || strings.HasPrefix(hash, "!") || strings.HasPrefix(hash, "*") {
		return fmt.Errorf("%s has no password; have them set one with passwd first", owner)
	}
	if !shadowPattern.MatchString(hash) {
		return fmt.Errorf("%s's password hash is not one that can be stored (it is not of the form $id$…)", owner)
	}
	x.Values["owner_hash"] = hash

	script := fmt.Sprintf("if sudo -n test -f '%[1]s/.ssh/authorized_keys'; then sudo -n cat '%[1]s/.ssh/authorized_keys'; fi", home)
	res, err = fleetmgr.OnHost(script).RunQuiet(x)
	if err != nil {
		return fmt.Errorf("reading %s/.ssh/authorized_keys: %w", home, err)
	}
	keys, _ := keyLines(res.Stdout)
	x.Values["owner_keys"] = strings.Join(keys, "\n")

	x.UI.OK(fmt.Sprintf("owner %s, uid %s (it stays as it is)", owner, uid))
	x.UI.OK(fmt.Sprintf("full name %q, home %s", full, home))
	x.UI.OK("a password hash (not shown)")
	x.UI.OK(fmt.Sprintf("%d login key(s) in %s/.ssh/authorized_keys", len(keys), home))
	return nil
}

// secretsBody is the steps of a secrets command without the ones adopt has
// done itself: bringing a named clone up to date, the signers comparison,
// opening the repository and unlocking the identity.
func secretsBody(f *engine.Flow) []engine.Step {
	skip := map[string]bool{
		cloneSync.Title: true, signersCheck.Title: true,
		secrets.Open(true).Title: true, secrets.Unlock().Title: true,
	}
	var steps []engine.Step
	for _, s := range f.Steps {
		if !skip[s.Title] {
			steps = append(steps, s)
		}
	}
	return steps
}

// runSecrets runs a secrets command's steps for the owner on this host. The
// identity is unlocked already, so the command is told it has none to unlock.
func runSecrets(x *engine.Ctx, f *engine.Flow, flags map[string]string) error {
	flags["repo"], flags["recovery"] = x.Value("repo"), ""
	flags["user"], flags["host"] = x.Value("owner"), x.Value("host")
	return x.RunSteps(f.Inputs, flags, secretsBody(f))
}

func keptSecrets(x *engine.Ctx) {
	x.Kept("adopt secrets", "{{.owner}}'s password hash and keys are stored in the secrets repository {{.repo}} and stay there; run this again to go on")
}

func enrollOwner(x *engine.Ctx) error {
	if x.Options.DryRun {
		x.UI.Skip("dry run: would run the steps of fleetmgr secrets user-enroll " + x.Value("owner") + " --from " + x.Value("from") + " --host " + x.Value("host"))
		return nil
	}
	if err := runSecrets(x, SecretsUserEnroll, map[string]string{"from": x.Value("from")}); err != nil {
		return err
	}
	keptSecrets(x)
	return nil
}

func storeOwnerHash(x *engine.Ctx) error {
	if x.Options.DryRun {
		x.UI.Skip("dry run: would run the steps of fleetmgr secrets user-password " + x.Value("owner") + " " + x.Value("host") + " --hash-stdin")
		return nil
	}
	if err := runSecrets(x, SecretsUserPassword, map[string]string{"hash": x.Value("owner_hash")}); err != nil {
		return err
	}
	keptSecrets(x)
	return nil
}

func storeOwnerKeys(x *engine.Ctx) error {
	if x.Options.DryRun {
		x.UI.Skip("dry run: would run the steps of fleetmgr secrets user-keys " + x.Value("owner") + " " + x.Value("host") + " --authorized-keys <their keys>")
		return nil
	}
	dir, err := os.MkdirTemp("", "fleetmgr-adopt-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	file := filepath.Join(dir, "authorized_keys")
	if err := os.WriteFile(file, []byte(x.Value("owner_keys")+"\n"), 0o600); err != nil {
		return err
	}
	if err := runSecrets(x, SecretsUserKeys, map[string]string{"authorized-keys": file}); err != nil {
		return err
	}
	keptSecrets(x)
	return nil
}

// pushOwnerSecrets pushes the branch the commands above worked on, unless
// they pushed it.
func pushOwnerSecrets(x *engine.Ctx) error {
	if x.Options.DryRun {
		x.UI.Skip("dry run: the branch holding the owner's files would be pushed")
		return nil
	}
	branch := secrets.WorkBranch(x)
	n, err := engine.Silently(x, nil, "git", "-C", x.Value("repo"), "rev-list", "--count", "refs/remotes/origin/"+branch+"..refs/heads/"+branch)
	if err == nil && n == "0" {
		x.UI.OK(branch + " is pushed already")
		return nil
	}
	_, err = secrets.PushWork().OK("pushed " + branch).Run(x)
	return err
}

// nixString is s as a Nix string literal.
func nixString(s string) string {
	var b strings.Builder
	b.WriteByte('"')
	for i := 0; i < len(s); i++ {
		switch c := s[i]; {
		case c == '"' || c == '\\':
			b.WriteByte('\\')
			b.WriteByte(c)
		case c == '\n':
			b.WriteString(`\n`)
		case c == '\r':
			b.WriteString(`\r`)
		case c == '\t':
			b.WriteString(`\t`)
		case c == '$' && i+1 < len(s) && s[i+1] == '{':
			b.WriteString(`\$`)
		default:
			b.WriteByte(c)
		}
	}
	b.WriteByte('"')
	return b.String()
}

// ownerAccount is the owner's declaration, under conf.users.accounts.
func ownerAccount(full string, privileged, keys bool) nixedit.Attrs {
	var acc nixedit.Attrs
	acc.Set(full, "fullName").Set(privileged, "privileged").
		Note("The hash the owner had, from the secrets.", true, "secrets", "password")
	if keys {
		acc.Set(true, "secrets", "authorizedKeys")
	}
	return acc
}

// declareOwner declares the owner's account in the host's folder and takes
// the host out of personal mode, in one commit.
func declareOwner(x *engine.Ctx) error {
	host, owner := x.Value("host"), x.Value("owner")
	h, err := openHostNix(x, host, x.Value("imp_paths"))
	if err != nil {
		return err
	}
	defer h.tools.Close()
	acc := ownerAccount(x.Value("owner_full"), x.Value("adopt_privileged") == "true", x.Value("owner_keys") != "")
	if err := h.Change(x, editReq{op: opSet, path: []string{"conf", "users", "accounts", owner}, value: acc}); err != nil {
		return err
	}
	if err := h.Change(x, editReq{op: opSet, path: []string{"conf", "fleet", "personal", "enable"}, value: false}); err != nil {
		return err
	}
	subject := "feat(hosts): " + host + ", " + owner + " adopted, personal mode off"
	if err := h.Commit(x, subject, "Written by fleetmgr host adopt-owner, once "+owner+"'s password hash and keys were in the secrets. "+
		owner+" keeps their uid, files and password."); err != nil {
		return err
	}
	if h.Changed() && !x.Options.DryRun {
		x.Values["owner_committed"] = "true"
		x.Kept("push import", notPushed(subject))
	}
	return nil
}

func showAdoptNext(x *engine.Ctx) error {
	x.Kept("adopt secrets", "")
	host, owner, flake := x.Value("host"), x.Value("owner"), x.Value("flake_given")
	if flake == "" {
		flake = x.Value("flake")
	}
	keys := x.Value("owner_keys") != ""
	enrolled := x.Value("from") != ""
	stored := owner + "'s password hash"
	switch {
	case keys && enrolled:
		stored += ", keys and enrollment are"
	case keys:
		stored += " and keys are"
	case enrolled:
		stored += " and enrollment are"
	default:
		stored += " is"
	}
	var b strings.Builder
	b.WriteString(stored + " in the secrets, and the inventory declares " + owner + " with personal mode off. Publish it with a sync, and check the host:\n" +
		"  fleetmgr inventory publish " + host + " --flake " + flake + " --sync\n" +
		"  fleetmgr host check " + host + " --flake " + flake + "\n\n" +
		owner + " keeps their uid, files and password. From then on ")
	if enrolled {
		b.WriteString("they change their password and keys with fleetmgr user password / fleetmgr user keys")
	} else {
		b.WriteString("their password and keys change through you, fleetmgr secrets user-password / user-keys")
	}
	b.WriteString("; passwd on the machine no longer sticks, and ~/.ssh/authorized_keys no longer admits them.")
	x.UI.Text(b.String())
	return nil
}
