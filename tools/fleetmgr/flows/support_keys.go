package flows

import (
	"crypto/sha256"
	"encoding/base64"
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

// Support's keys are added and removed one at a time, and every step that
// relies on a key first proves it: a login as support with that key alone,
// then sudo. "Alone" is checked, not assumed: ssh offers the keys your own
// SSH settings name for the host as well (IdentityFile), whatever
// IdentitiesOnly says, so a login meant to test one key could get in with
// another. Each login that tests a key runs with -v, and the flow reads which
// key the host accepted, by its fingerprint.

// SupportKeyAdd adds a key to those that open a host's support account.
var SupportKeyAdd = &engine.Flow{
	Path:  []string{"support-key", "add"},
	Title: "Add a support key to a host",
	Short: "Let one more key open a host's support account, testing it before you rely on it",
	Long: "support has sudo without a password, so each key it takes is root on the host.\n" +
		"This makes a key, unless the file is there: on a hardware security key\n" +
		"(a touch on every login, and its PIN when you load it into your agent), or a\n" +
		"software key with a passphrase, classic (Ed25519) or post-quantum\n" +
		"(ML-DSA-44 with Ed25519, OpenSSH 10.5 or later at both ends). It first checks\n" +
		"that support lets you in now, then adds the key beside the keys support takes\n" +
		"already, wherever the host takes them from: its configuration\n" +
		"(conf.fleet.support.sshKeys, committed, pushed and published) or its secrets\n" +
		"(fleetmgr secrets user-keys, pushed). It syncs the host with a key that works,\n" +
		"and tests the new key: a login with it alone, then sudo. A hardware key is\n" +
		"tested with its handle file, then you load it into your agent yourself\n" +
		"(ssh-add -K, with -t for a time limit if you want one), and once your agent\n" +
		"holds it, it is tested from there and the handle file is deleted: with the\n" +
		"security key and a touch it would open support without the PIN. fleetmgr\n" +
		"never loads a key into your agent.",
	Example: "  fleetmgr support-key add pi1 --key ~/.ssh/fleet_support_yubikey --kind hardware\n" +
		"  fleetmgr support-key add pi1 --key ~/.ssh/fleet_support_backup --kind software --login-key ~/.ssh/fleet_support_yubikey.pub",
	Args: []string{"host"},
	Inputs: []engine.Input{
		fleetmgr.FlakeInput,
		hostInput,
		fromSecretsOnly(secrets.RepoInput),
		fromSecretsOnly(secrets.RecoveryInput),
		addressInput,
		{Name: "key", Prompt: "Where the new key goes", Help: "A private key file; made unless it, or its .pub, is there"},
		kindInput("kind"),
		fromInput,
		loginKeyInput,
	},
	Needs: []string{"ssh", "ssh-keygen", "ssh-add"},
	Steps: joinSteps(
		[]engine.Step{checkInventoryStep, supportLetsYouIn("login-key", ""), pinCheckStep("kind"), makeKeyStep("key", "kind"), addKeyStep("key")},
		pushInventorySteps("support_added", ", with the new key"),
		[]engine.Step{
			deliverInventoryChange("support_added"),
			syncWith("login-key", "the change"),
			testKeyStep("key"),
			loadKeyStep("key", "kind"),
		}),
}

// SupportKeyRemove takes a key out of those that open a host's support
// account.
var SupportKeyRemove = &engine.Flow{
	Path:  []string{"support-key", "remove"},
	Title: "Remove a support key from a host",
	Short: "Stop a key opening a host's support account, once another key is proven",
	Long: "First a login as support with another key, one you still hold: the host must\n" +
		"accept that key, not the one to remove, and sudo must work. Only then is the\n" +
		"key taken out, wherever the host takes support's keys from: its configuration\n" +
		"(conf.fleet.support.sshKeys, committed, pushed and published) or its secrets\n" +
		"(fleetmgr secrets user-keys, pushed). The host syncs, the other key is tried\n" +
		"again, and the removed key must be refused. The last key is never removed: a\n" +
		"change that would leave support no key is refused.",
	Example: "  fleetmgr support-key remove pi1 --key ~/.ssh/old_key.pub\n" +
		"  fleetmgr support-key remove pi1 --key ~/.ssh/old_key.pub --login-key ~/.ssh/fleet_support_yubikey.pub",
	Args: []string{"host"},
	Inputs: []engine.Input{
		fleetmgr.FlakeInput,
		hostInput,
		fromSecretsOnly(secrets.RepoInput),
		fromSecretsOnly(secrets.RecoveryInput),
		addressInput,
		{Name: "key", Prompt: "The key to take out", Help: "Its .pub, or the private key file beside it"},
		loginKeyInput,
	},
	Needs: []string{"ssh"},
	Steps: joinSteps(
		[]engine.Step{checkInventoryStep, supportLetsYouIn("login-key", "key"), removeKeyStep("key")},
		pushInventorySteps("support_removed", ", without the key"),
		[]engine.Step{
			deliverInventoryChange("support_removed"),
			syncWith("login-key", "the change"),
			supportLetsYouIn("login-key", "key"),
			refusedStep("key"),
		}),
}

var (
	hostInput = engine.Input{Name: "host", Prompt: "Which host?", Help: "A host of the configuration (hosts/<name>)",
		Pattern: `^[A-Za-z0-9][A-Za-z0-9-]*$`, Choices: fleetmgr.Hosts}
	addressInput = engine.Input{Name: "address", Prompt: "Address to reach it at", Help: "A name or IP address for SSH; defaults to the host's name",
		Default: func(x *engine.Ctx) (string, error) { return x.Value("host"), nil }}
	fromInput = engine.Input{Name: "from", Prompt: "Accept the new key only from",
		Help:     "Addresses or networks for sshd's from=, such as 192.0.2.0/24; empty for anywhere",
		Optional: true, Default: func(*engine.Ctx) (string, error) { return "", nil }}
	loginKeyInput = engine.Input{Name: "login-key", Prompt: "A key support takes now, to log in with",
		Help:     "A private key file, or the .pub of a key your agent holds; empty for your usual login, with your agent and SSH settings",
		Optional: true, Default: func(*engine.Ctx) (string, error) { return "", nil }}
)

func kindInput(name string) engine.Input {
	return engine.Input{Name: name, Prompt: "Kind of new key",
		Help: "hardware (a FIDO2 security key: a touch on every login, its PIN when you load it), " +
			"software (Ed25519, with a passphrase) or pq (post-quantum, ML-DSA-44 with Ed25519, with a passphrase); hardware by default",
		Pattern: `^(hardware|software|pq)$`, Default: func(*engine.Ctx) (string, error) { return "hardware", nil }}
}

var checkInventoryStep = engine.Step{
	Title: "Check the inventory",
	Why: "The keys are changed in {{.host}}'s folder, in commits on top of the inventory's main, so the checkout must be clean, level with origin's main, " +
		"and that commit signed by a key you trust, before anything is made.",
	When: func(x *engine.Ctx) (bool, string) {
		if keysFromSecrets(x) {
			return false, "its configuration takes support's keys from its secrets"
		}
		return true, ""
	},
	Required: true,
	Do:       engine.Func(checkHostInInventory),
}

// keygenArgs are ssh-keygen's arguments for a new support key of a kind. A
// hardware key is kept on the security key (resident), so that ssh-add -K
// loads it, and OpenSSH protects such a key so that the security key hands
// it out only after its PIN; it asks for a touch on every use, but never for
// the PIN then (no verify-required): fleetmgr's logins cannot ask for one.
func keygenArgs(kind, file string) []string { return keygenArgsFor("support", kind, file) }

// keygenArgsFor are ssh-keygen's arguments for a new key of a kind, for a
// purpose, support or signing, which names the key on a security key
// (application=ssh:fleet-PURPOSE) and in its comment.
func keygenArgsFor(purpose, kind, file string) []string {
	comment := "fleet " + purpose
	switch kind {
	case "hardware":
		return []string{"-t", "ed25519-sk", "-O", "resident", "-O", "application=ssh:fleet-" + purpose, "-C", comment, "-f", file}
	case "pq":
		return []string{"-t", "mldsa44-ed25519", "-a", "100", "-C", comment, "-f", file}
	}
	return []string{"-t", "ed25519", "-a", "100", "-C", comment, "-f", file}
}

// pinCheckStep refuses a hardware key on a security key without a FIDO2
// PIN. OpenSSH hands a key kept on the security key (resident) to ssh-add -K
// only after the PIN. With no PIN set, whoever holds the security key sets
// one and loads the key. ssh-keygen uses whichever security key is touched,
// so every one plugged in must have a PIN.
func pinCheckStep(kindValue string) engine.Step {
	return engine.Step{
		Title: "Check the security key has a PIN",
		Why: "Only for a hardware key. A key kept on the security key loads into an agent only after its PIN; with no PIN set, whoever holds the security key loads it. " +
			"Making the key uses whichever security key you touch, so each one plugged in must have a PIN.",
		When: func(x *engine.Ctx) (bool, string) {
			if x.Value(kindValue) != "hardware" {
				return false, "not a key on a security key"
			}
			return true, ""
		},
		Do: engine.Documented(checkPINs, engine.Cmd("fido2-token", "-L"), engine.Cmd("fido2-token", "-I", "{{.device}}")),
	}
}

// checkPINs lists the security keys plugged in, with fido2-token, and
// refuses unless there is one, and each has a FIDO2 PIN.
func checkPINs(x *engine.Ctx) error {
	if x.Options.DryRun {
		x.UI.Skip("dry run: would list the security keys plugged in (fido2-token -L), and check each has a FIDO2 PIN (fido2-token -I)")
		return nil
	}
	if _, err := x.LookPath("fido2-token"); err != nil {
		return errors.New("fido2-token is not on PATH, so whether the security key has a PIN cannot be checked: " +
			"install libfido2 (nixpkgs#libfido2), or use fleetmgr as Nix installs it, which has it")
	}
	list, err := engine.Silently(x, nil, "fido2-token", "-L")
	if err != nil {
		return fmt.Errorf("fido2-token -L could not list the security keys: %w", err)
	}
	devs := fleetmgr.FIDODevices(list)
	if len(devs) == 0 {
		return errors.New("no security key is plugged in: plug in the security key")
	}
	several := ""
	if len(devs) > 1 {
		several = " With several security keys plugged in, each must have a PIN, since making the key uses whichever you touch; or plug in only the one to use."
	}
	for _, dev := range devs {
		info, err := engine.Silently(x, nil, "fido2-token", "-I", dev)
		switch fleetmgr.PINState(info) {
		case "set":
			x.UI.OK("the security key at " + dev + " has a PIN")
		case "not set":
			return errors.New("the security key at " + dev + " has no FIDO2 PIN, so a key kept on it would load into an agent with no PIN asked. " +
				"Set one with ykman fido access change-pin, or fido2-token -S " + dev + ", then run this again." + several)
		default:
			why := "it says nothing of a PIN"
			if err != nil {
				why = "fido2-token -I could not read it: " + err.Error()
			}
			return errors.New("whether the security key at " + dev + " has a PIN is not known (" + why + "), so no key is made on it." + several)
		}
	}
	return nil
}

// makeKeyStep makes the key in the value keyValue, of the kind in kindValue,
// unless the file or its .pub is there.
func makeKeyStep(keyValue, kindValue string) engine.Step {
	return makeKeyStepFor("support", keyValue, kindValue,
		"A hardware key keeps its private half on the security key: making it asks for the PIN and a touch, and every login for a touch. "+
			"A software key gets a passphrase.")
}

// makeKeyStepFor is makeKeyStep for a key of a purpose (keygenArgsFor),
// with why saying what it asks for.
func makeKeyStepFor(purpose, keyValue, kindValue, why string) engine.Step {
	return engine.Step{
		Title: "Make the new key",
		Why:   why,
		When: func(x *engine.Ctx) (bool, string) {
			k := x.Value(keyValue)
			if fileExists(k) {
				return false, k + " is there"
			}
			if fileExists(k + ".pub") {
				return false, k + ".pub is there"
			}
			return true, ""
		},
		Do: engine.Func(func(x *engine.Ctx) error {
			k := x.Value(keyValue)
			_, err := fleetmgr.Creates(engine.Cmd("ssh-keygen", keygenArgsFor(purpose, x.Value(kindValue), k)...).Interactive().OK("made "+k),
				"the new key, "+k, k, k+".pub").Run(x)
			return err
		}),
	}
}

// addKeyStep adds the key in the value keyValue beside support's keys,
// with the from= restriction the value from gives.
func addKeyStep(keyValue string) engine.Step {
	return engine.Step{
		Title: "Add the new key beside the others",
		Why:   "The keys support takes now stay, so the host can be reached whichever way the next steps go.",
		Do: engine.Func(func(x *engine.Ctx) error {
			pub, err := os.ReadFile(pubOf(x.Value(keyValue)))
			if err != nil && !x.Options.DryRun {
				return err
			}
			line := strings.TrimSpace(string(pub))
			if line == "" {
				line = "<the new public key>"
			}
			if from := x.Value("from"); from != "" {
				line = `from=\"` + from + `\" ` + line
			}
			x.Values["new_line"] = line
			if keysFromSecrets(x) {
				return setSupportKeys(x, true)
			}
			return changeSupportKeys(x, true)
		}),
	}
}

// removeKeyStep takes every line of the key in the value keyValue out of
// support's keys.
func removeKeyStep(keyValue string) engine.Step {
	return engine.Step{
		Title: "Remove the key",
		Why:   "Until it is gone, whoever holds it is root on {{.host}}.",
		Do: engine.Func(func(x *engine.Ctx) error {
			x.Values["remove_pub"] = pubOf(x.Value(keyValue))
			if keysFromSecrets(x) {
				return setSupportKeys(x, false)
			}
			return changeSupportKeys(x, false)
		}),
	}
}

// syncWith syncs the host, logging in with the key in the value loginValue,
// or the usual way when it is empty.
func syncWith(loginValue, what string) engine.Step {
	const script = "sudo -n systemctl start config-auto-update"
	withKey := keyLogin(loginValue, loginOpts{ask: true}, script)
	usual := []*engine.Command{}
	if loginValue == "login-key" {
		usual = append(usual, fleetmgr.OnHostAs("support", script))
	}
	return engine.Step{
		Title: "Sync {{.host}}",
		Why:   "It picks up " + what + ". The login is one that works now: the new key is only tested after this.",
		Do: engine.Documented(func(x *engine.Ctx) error {
			c := keyLogin(loginValue, loginOpts{ask: true}, script)
			if x.Value(loginValue) == "" {
				c = fleetmgr.OnHostAs("support", script)
			}
			_, err := fleetmgr.StillRunning(c, "the sync", "config-auto-update", "support").Run(x)
			return err
		}, append([]*engine.Command{withKey}, usual...)...),
	}
}

// supportLetsYouIn logs in as support over a connection of its own, with the
// key in the value loginValue, or the usual way when it is empty, and asks
// sudo for root. With a key given, the host must have accepted that key. With
// notValue set, it must not have accepted the key in that value: support must
// let you in with another key than the one being removed, which is also what
// keeps the last key from being removed.
func supportLetsYouIn(loginValue, notValue string) engine.Step {
	title, why := "Check support lets you in now", "Before anything changes: a way in that works, to come back by if a step goes wrong."
	if notValue != "" {
		title, why = "Check another key lets support in", "The key to remove must not be the only way in: support must let you in with a key you keep, and sudo must work."
	}
	withKey, docs := keyLogin(loginValue, loginOpts{ask: true}, "sudo -n id -u"), []*engine.Command{}
	docs = append(docs, withKey)
	if loginValue == "login-key" {
		docs = append(docs, usualLogin("sudo -n id -u"))
	}
	return engine.Step{
		Title: title,
		Why:   why,
		Do: engine.Documented(func(x *engine.Ctx) error {
			var not string
			if notValue != "" {
				var err error
				if not, err = fingerprintFile(pubOf(x.Value(notValue))); err != nil && !x.Options.DryRun {
					return err
				}
			}
			var want string
			var c *engine.Command
			if k := x.Value(loginValue); k != "" {
				var err error
				if want, err = fingerprintFile(pubOf(k)); err != nil && !x.Options.DryRun {
					return err
				}
				if want != "" && want == not {
					return errors.New("the key to log in with, " + k + ", is the key to remove: give another key support takes with --login-key")
				}
				c = keyLogin(loginValue, loginOpts{ask: true}, "sudo -n id -u")
			} else {
				c = usualLogin("sudo -n id -u")
			}
			res, err := c.RunQuiet(x)
			if x.Options.DryRun {
				return nil
			}
			got := lastAccepted(res.Stderr)
			switch {
			case err != nil:
				return fmt.Errorf("support did not let you in (%v): nothing is changed", err)
			case strings.TrimSpace(res.Stdout) != "0":
				return errors.New("support logged in, but sudo did not give root: " + strings.TrimSpace(res.Stdout))
			case want != "" && got != want:
				return fmt.Errorf("the host let support in with another key (%s) than %s: your SSH settings offered it too. Is %s among support's keys?",
					keyOrUnknown(got), x.Value(loginValue), x.Value(loginValue))
			case not != "" && got == not:
				return errors.New("the only key that let support in is the one to remove, " + x.Value(notValue) +
					": removing it could lock you out. Give another key support takes with --login-key, or add one first (fleetmgr support-key add)")
			}
			x.UI.OK("support lets you in with " + keyOrUnknown(got) + ", and sudo gives root")
			return nil
		}, docs...),
	}
}

// testKeyStep tests the key in the value keyValue: a login as support with
// that key alone, over a connection of its own, which the host must accept,
// then sudo. A key on a security key whose handle file is there is tested
// from that file, never from your agent.
func testKeyStep(keyValue string) engine.Step {
	return engine.Step{
		Title: "Test the new key",
		Why:   "With the new key alone: the host must accept it, and sudo must work. Until then no other key is taken out.",
		Do: engine.Documented(func(x *engine.Ctx) error {
			return testKey(x, keyValue, loginOpts{noAgent: isHandleFile(x.Value(keyValue)), ask: true})
		}, keyLogin(keyValue, loginOpts{ask: true}, "sudo -n id -u")),
	}
}

func testKey(x *engine.Ctx, keyValue string, o loginOpts) error {
	k := x.Value(keyValue)
	if o.pub {
		k = pubOf(k)
	}
	want, err := fingerprintFile(pubOf(k))
	if err != nil && !x.Options.DryRun {
		return err
	}
	res, err := keyLogin(keyValue, o, "sudo -n id -u").RunQuiet(x)
	if x.Options.DryRun {
		return nil
	}
	got := lastAccepted(res.Stderr)
	switch {
	case got != want && err == nil:
		return fmt.Errorf("the host let support in with another key (%s), not %s: your SSH settings offered that one too, and the new key was refused. "+
			"Was the change pushed, and did the sync apply it?", keyOrUnknown(got), k)
	case err != nil:
		return fmt.Errorf("%s did not log in (%v): was the change pushed, and did the sync apply it?", k, err)
	case strings.TrimSpace(res.Stdout) != "0":
		return errors.New("logged in, but sudo did not give root: " + strings.TrimSpace(res.Stdout))
	}
	x.UI.OK(k + " logs in (" + want + "), and sudo gives root")
	return nil
}

// loadKeyStep, for a key on a security key whose handle file is there:
// you load the key into your agent yourself, and once your agent holds it,
// it is tested from there and the handle file is deleted.
func loadKeyStep(keyValue, kindValue string) engine.Step {
	return engine.Step{
		Title: "Load the new key into your agent",
		Why: "Logins then take a touch, with the PIN asked once, when you load it. The handle file goes: with the security key and a touch it opens support " +
			"without the PIN. fleetmgr never loads a key into your agent, nor picks how long your agent keeps it.",
		When: func(x *engine.Ctx) (bool, string) {
			k := x.Value(keyValue)
			if !isHandleFile(k) {
				return false, "not a handle file of a key on a security key"
			}
			return true, ""
		},
		Do: engine.Documented(func(x *engine.Ctx) error { return loadKey(x, keyValue) },
			engine.Cmd("ssh-add", "-L"), keyLogin(keyValue, loginOpts{pub: true}, "sudo -n id -u")),
	}
}

func loadKey(x *engine.Ctx, keyValue string) error {
	return loadHandle(x, keyValue, "opens support", func() error { return testKey(x, keyValue, loginOpts{pub: true}) })
}

// loadHandle has you load a key on a security key into your agent, its
// handle file being in the value keyValue. Once your agent holds it, and test
// passes if there is one, the handle file is deleted: with the security key
// and a touch, and no PIN, the file does what the key does, which opens says
// ("opens support").
func loadHandle(x *engine.Ctx, keyValue, opens string, test func() error) error {
	k := x.Value(keyValue)
	if x.Options.DryRun {
		x.UI.Skip("dry run: you would load it (ssh-add -K), and " + k + " would be deleted once your agent holds it")
		return nil
	}
	pub, err := os.ReadFile(k + ".pub")
	if err != nil {
		return err
	}
	if !agentHolds(x, string(pub)) {
		x.Say("Load it into your agent yourself, in another terminal: ssh-add -K. It asks for the security key's PIN. " +
			"Add -t and a time, such as -t 8h, for your agent to forget it after that.")
		if _, err := x.Approve("Is it loaded? (no keeps " + k + " for now)"); err != nil && !errors.Is(err, engine.ErrStopped) {
			return err
		}
	}
	if !agentHolds(x, string(pub)) {
		x.UI.Skip("your agent does not hold the key, so its handle file, " + k + ", stays: with the security key and a touch it " + opens + " without the PIN. " +
			"Load the key (ssh-add -K), then delete " + k + "; ssh-keygen -K fetches it again, with the PIN")
		return nil
	}
	x.UI.OK("your agent holds the key")
	if test != nil {
		if err := test(); err != nil {
			return fmt.Errorf("from your agent: %w; %s stays", err, k)
		}
	}
	if _, err := x.Approve("Delete the handle file " + k + "? (ssh-keygen -K fetches it again, with the PIN)"); err != nil {
		if errors.Is(err, engine.ErrStopped) {
			x.UI.Skip(k + " stays")
			return nil
		}
		return err
	}
	if err := os.Remove(k); err != nil {
		return err
	}
	x.UI.OK("deleted " + k + "; " + k + ".pub stays, and ssh-keygen -K fetches the handle again from the security key, with its PIN")
	return nil
}

// agentHolds says whether your agent holds the key whose public line is pub.
func agentHolds(x *engine.Ctx, pub string) bool {
	out, err := engine.Silently(x, nil, "ssh-add", "-L")
	if err != nil {
		return false
	}
	want := strings.Fields(pub)
	if len(want) < 2 {
		return false
	}
	for _, l := range strings.Split(out, "\n") {
		if f := strings.Fields(l); len(f) >= 2 && f[0] == want[0] && f[1] == want[1] {
			return true
		}
	}
	return false
}

// refusedStep checks the host refuses the key in the value keyValue: ssh
// must have offered it, and the host not accepted it.
func refusedStep(keyValue string) engine.Step {
	login := keyLogin(keyValue, loginOpts{noAgent: true, pub: true}, "true")
	return engine.Step{
		Title: "Check the removed key is refused",
		Why:   "The change is done only when the key no longer opens support.",
		Do: engine.Documented(func(x *engine.Ctx) error {
			k := pubOf(x.Value(keyValue))
			fp, err := fingerprintFile(k)
			if err != nil && !x.Options.DryRun {
				return err
			}
			res, _ := keyLogin(keyValue, loginOpts{noAgent: true, pub: true}, "true").RunQuiet(x)
			switch {
			case x.Options.DryRun:
			case !slices.Contains(sshKeyLines(res.Stderr, "Offering public key: "), fp):
				return errors.New("ssh did not offer " + k + " (" + fp + "), so whether the host refuses it is not known: " + firstLine(res.Stderr))
			case slices.Contains(sshKeyLines(res.Stderr, "Server accepts key: "), fp):
				return errors.New("the host still accepts " + k + ": is it still listed, or was the change not pushed and synced?")
			default:
				x.UI.OK("the host refuses " + k)
			}
			return nil
		}, login),
	}
}

// loginOpts say how keyLogin offers its key. noAgent: the file alone, never
// your agent's copy. ask: the login may ask on the terminal, for a key's
// passphrase, and never for a password or an unknown host key. pub: the .pub,
// whose private half your agent holds, or which the host is to refuse.
type loginOpts struct{ noAgent, ask, pub bool }

// keyLogin is a login as support, over a connection of its own, that offers
// the key in the value keyValue and no other key of your agent: the key's
// file, or its .pub when only that is there (or o.pub says so). It runs with
// -v, so that the flow can see which key the host accepted.
func keyLogin(keyValue string, o loginOpts, script string) *engine.Command {
	id := keyValue + "-file"
	args := []string{"-v", "-o", "ForwardAgent=no", "-o", "ConnectTimeout=10"}
	args = append(args, fleetmgr.FreshOptions...)
	args = append(args, "-o", "IdentitiesOnly=yes", "-o", "PreferredAuthentications=publickey")
	if o.noAgent {
		args = append(args, "-o", "IdentityAgent=none")
	}
	if o.ask {
		args = append(args, "-o", "BatchMode=no", "-o", "StrictHostKeyChecking=yes",
			"-o", "PasswordAuthentication=no", "-o", "KbdInteractiveAuthentication=no")
	} else {
		args = append(args, "-o", "BatchMode=yes")
	}
	args = append(args, "-i", "{{."+id+"}}", "support@{{.address}}", script)
	c := engine.Cmd("ssh", args...).Explain(fleetmgr.SSHTrouble("support")).Prepare(func(x *engine.Ctx) error {
		if o.pub {
			x.Values[id] = pubOf(x.Value(keyValue))
		} else {
			x.Values[id] = identityFile(x.Value(keyValue))
		}
		return nil
	})
	if o.ask {
		c = c.Prompts()
	}
	return c
}

// usualLogin is a login as support the way you log in by hand, with your
// agent and SSH settings, over a connection of its own, with -v.
func usualLogin(script string) *engine.Command {
	args := []string{"-v", "-o", "ForwardAgent=no", "-o", "BatchMode=yes", "-o", "ConnectTimeout=10"}
	args = append(args, fleetmgr.FreshOptions...)
	return engine.Cmd("ssh", append(args, "support@{{.address}}", script)...).Explain(fleetmgr.SSHTrouble("support"))
}

// identityFile is what ssh -i takes for a key: its file, else its .pub.
func identityFile(k string) string {
	if strings.HasSuffix(k, ".pub") || fileExists(k) || !fileExists(k+".pub") {
		return k
	}
	return k + ".pub"
}

// pubOf is the .pub of a key named by its file or its .pub.
func pubOf(k string) string {
	if strings.HasSuffix(k, ".pub") {
		return k
	}
	return k + ".pub"
}

// isHandleFile says whether k is the file of a key on a security key (its
// "handle"), with its .pub beside it.
func isHandleFile(k string) bool {
	if strings.HasSuffix(k, ".pub") || !fileExists(k) {
		return false
	}
	pub, err := os.ReadFile(k + ".pub")
	return err == nil && strings.HasPrefix(strings.TrimSpace(string(pub)), "sk-")
}

var sha256Fingerprint = regexp.MustCompile(`SHA256:[A-Za-z0-9+/]+`)

// sshKeyLines are the fingerprints on ssh -v's lines that carry marker, in
// order: "Offering public key: " for the keys ssh offered, "Server accepts
// key: " for those the host accepted.
func sshKeyLines(stderr, marker string) []string {
	var fps []string
	for _, l := range strings.Split(stderr, "\n") {
		if i := strings.Index(l, marker); i >= 0 {
			if fp := sha256Fingerprint.FindString(l[i:]); fp != "" {
				fps = append(fps, fp)
			}
		}
	}
	return fps
}

// lastAccepted is the key the host accepted last, the one a login that got
// in got in with; "" when ssh -v names none.
func lastAccepted(stderr string) string {
	fps := sshKeyLines(stderr, "Server accepts key: ")
	if len(fps) == 0 {
		return ""
	}
	return fps[len(fps)-1]
}

// fingerprintFile is the SHA256 fingerprint of the public key in file, as
// ssh-keygen -l and ssh -v show it.
func fingerprintFile(file string) (string, error) {
	b, err := os.ReadFile(file)
	if err != nil {
		return "", fmt.Errorf("the key's public half, %s, is needed: %w", file, err)
	}
	return fingerprint(string(b))
}

// fingerprint is the SHA256 fingerprint of a public key line, whatever
// options come before the key.
func fingerprint(line string) (string, error) {
	f := strings.Fields(line)
	for i := 0; i+1 < len(f); i++ {
		if blob, err := base64.StdEncoding.DecodeString(f[i+1]); err == nil && len(blob) > 4 && looksLikeKeyType(f[i]) {
			sum := sha256.Sum256(blob)
			return "SHA256:" + base64.RawStdEncoding.EncodeToString(sum[:]), nil
		}
	}
	return "", errors.New("not an SSH public key: " + firstLine(line))
}

func looksLikeKeyType(s string) bool {
	return strings.HasPrefix(s, "ssh-") || strings.HasPrefix(s, "sk-") || strings.HasPrefix(s, "ecdsa-")
}

// keyOrUnknown names a fingerprint ssh -v gave, or says it gave none.
func keyOrUnknown(fp string) string {
	if fp == "" {
		return "a key ssh did not name"
	}
	return fp
}
