package flows

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/engine"
	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/fleetmgr"
	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/secrets"
)

// asSupport runs a script on the host as support with one given key only,
// forwarding nothing, over a connection of its own: each login tests the key.
func asSupport(keyValue, script string) *engine.Command {
	args := []string{"-o", "ForwardAgent=no", "-o", "BatchMode=yes", "-o", "ConnectTimeout=10"}
	args = append(args, fleetmgr.FreshOptions...)
	args = append(args, "-o", "IdentitiesOnly=yes", "-o", "IdentityAgent=none",
		"-i", "{{."+keyValue+"}}", "support@{{.address}}", script)
	return engine.Cmd("ssh", args...).Explain(fleetmgr.SSHTrouble("support"))
}

// SupportKeyRotate replaces the key that opens the support account.
var SupportKeyRotate = &engine.Flow{
	Path:  []string{"support-key", "rotate"},
	Title: "Rotate the support key of a host",
	Short: "Replace the key that opens a host's support account, testing each step",
	Long: "support has sudo without a password, so its key is root on every host that\n" +
		"lists it. This makes a new key, ideally on a hardware security key (a touch,\n" +
		"and the PIN, on every login), adds it to conf.fleet.support.sshKeys next to the\n" +
		"old key, wherever the host's folder sets that list, commits, pushes and\n" +
		"publishes it, syncs the host with the old key, tests the new one, then takes\n" +
		"the old key out of the list the same way, syncs with the new key, and checks\n" +
		"the old key is refused. Each change is checked by evaluating the host first,\n" +
		"and one that would leave support no key is refused. Optionally the new line\n" +
		"accepts logins only from given addresses (from=). On a host whose\n" +
		"configuration sets\n" +
		"conf.fleet.support.keysFromSecrets, the keys are changed in the host's secrets\n" +
		"(fleetmgr secrets user-keys, pushed) instead of its configuration, and the syncs\n" +
		"apply them without a rebuild.",
	Example: "  fleetmgr support-key rotate pi1 --old-key ~/.ssh/admin_key --new-key ~/.ssh/fleet_support --kind hardware\n" +
		"  fleetmgr support-key rotate pi1 --old-key ~/.ssh/admin_key --new-key ~/.ssh/fleet_support --from 192.168.0.0/24",
	Args: []string{"host"},
	Inputs: []engine.Input{
		fleetmgr.FlakeInput,
		{Name: "host", Prompt: "Which host?", Help: "A host of the configuration (hosts/<name>)", Pattern: `^[A-Za-z0-9][A-Za-z0-9-]*$`, Choices: fleetmgr.Hosts},
		fromSecretsOnly(secrets.RepoInput),
		fromSecretsOnly(secrets.RecoveryInput),
		{Name: "address", Prompt: "Address to reach it at", Help: "A name or IP address for SSH; defaults to the host's name",
			Default: func(x *engine.Ctx) (string, error) { return x.Value("host"), nil }},
		{Name: "old-key", Prompt: "The key support takes today", Help: "Its private key file"},
		{Name: "new-key", Prompt: "Where the new key goes", Help: "A private key file; made unless it exists"},
		{Name: "kind", Prompt: "Kind of new key", Help: "hardware (a FIDO2 security key: touch and PIN) or software (a passphrase); hardware by default",
			Pattern: `^(hardware|software)$`, Default: func(*engine.Ctx) (string, error) { return "hardware", nil }},
		{Name: "from", Prompt: "Accept the new key only from", Help: "Addresses or networks for sshd's from=, such as 192.168.0.0/24; empty for anywhere",
			Optional: true, Default: func(*engine.Ctx) (string, error) { return "", nil }},
	},
	Needs: []string{"ssh", "ssh-keygen"},
	Steps: joinSteps([]engine.Step{
		{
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
		},
		{
			Title: "Make the new key",
			Why:   "A hardware key keeps the private half on the device: every login needs a touch, and its PIN. A software key gets a passphrase.",
			When: func(x *engine.Ctx) (bool, string) {
				if fileExists(x.Value("new-key")) {
					return false, x.Value("new-key") + " exists"
				}
				return true, ""
			},
			Do: engine.Func(func(x *engine.Ctx) error {
				args := []string{"-t", "ed25519", "-a", "100", "-C", "fleet support", "-f", "{{.new-key}}"}
				if x.Value("kind") == "hardware" {
					args = []string{"-t", "ed25519-sk", "-O", "resident", "-O", "verify-required",
						"-O", "application=ssh:fleet-support", "-C", "fleet support", "-f", "{{.new-key}}"}
				}
				_, err := fleetmgr.Creates(engine.Cmd("ssh-keygen", args...).Interactive().OK("made {{.new-key}}"),
					"the new key, {{.new-key}}", "{{.new-key}}", "{{.new-key}}.pub").Run(x)
				return err
			}),
		},
		{
			Title: "Add the new key next to the old one",
			Why:   "Both are accepted for now, so the host can be reached whichever way the next steps go.",
			Do: engine.Func(func(x *engine.Ctx) error {
				pub, err := os.ReadFile(x.Value("new-key") + ".pub")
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
		},
	},
		pushInventorySteps("support_added", ", with the new key"),
		[]engine.Step{deliverInventoryChange("support_added"),
			{
				Title: "Sync {{.host}} with the old key",
				Why:   "It picks up the configuration that accepts both keys.",
				Do:    fleetmgr.StillRunning(asSupport("old-key", "sudo -n systemctl start config-auto-update"), "the sync", "config-auto-update", "support"),
			},
			{
				Title: "Test the new key",
				Why:   "With the new key only and nothing else offered: it must log in, and sudo must work.",
				Do: engine.Checks(engine.Probe{
					What: "support on {{.host}} with the new key",
					Cmd:  asSupport("new-key", "sudo -n id -u"),
					Expect: func(out string) (string, error) {
						if strings.TrimSpace(out) != "0" {
							return "", errors.New("sudo did not give root: " + out)
						}
						return "logged in, and sudo gives root", nil
					},
				}),
			},
			{
				Title: "Remove the old key",
				Why:   "Until it is gone, whoever holds it is still root on {{.host}}.",
				Do: engine.Func(func(x *engine.Ctx) error {
					if keysFromSecrets(x) {
						return setSupportKeys(x, false)
					}
					return changeSupportKeys(x, false)
				}),
			},
		},
		pushInventorySteps("support_removed", ", without the old key"),
		[]engine.Step{deliverInventoryChange("support_removed"),
			{
				Title: "Sync {{.host}} with the new key",
				Why:   "It picks up the configuration without the old key.",
				Do:    fleetmgr.StillRunning(asSupport("new-key", "sudo -n systemctl start config-auto-update"), "the sync", "config-auto-update", "support"),
			},
			{
				Title: "Check the old key is refused",
				Why:   "The rotation is done only when the old key no longer opens support.",
				Do: engine.Func(func(x *engine.Ctx) error {
					_, err := asSupport("old-key", "true").ReadOnly().Quiet().RunQuiet(x)
					switch {
					case x.Options.DryRun:
					case err == nil:
						return errors.New("the old key still logs in: is it still listed, or was the change not pushed and synced?")
					default:
						x.UI.OK("the old key is refused")
					}
					return nil
				}),
			},
		}),
}

// changeSupportKeys adds the new key to conf.fleet.support.sshKeys, where
// the host's folder sets that list, or takes every line of the old key out
// of it, and commits. The new line is as sshd reads it: new_line escapes
// its quotes for Nix, which the writer does itself.
func changeSupportKeys(x *engine.Ctx, adding bool) error {
	h, err := openHostNix(x, x.Value("host"), x.Value("imp_paths"))
	if err != nil {
		return err
	}
	defer h.tools.Close()
	p := []string{"conf", "fleet", "support", "sshKeys"}
	flag, subject := "support_added", "feat(hosts): "+x.Value("host")+", a new support key"
	if adding {
		line := strings.ReplaceAll(x.Value("new_line"), `\"`, `"`)
		if err := h.Change(x, editReq{op: opAdd, path: p, value: line}); err != nil {
			return err
		}
	} else {
		flag, subject = "support_removed", "feat(hosts): "+x.Value("host")+", the old support key removed"
		pub, err := os.ReadFile(x.Value("old-key") + ".pub")
		if err != nil {
			if x.Options.DryRun {
				x.UI.Skip("dry run: the old key's public half, " + x.Value("old-key") + ".pub, is not there to match")
				return nil
			}
			return errors.New("the old key's public half, " + x.Value("old-key") + ".pub, is needed to find its line: " + err.Error())
		}
		lines, err := supportKeyLines(x, h, p, string(pub))
		if err != nil {
			return err
		}
		for _, l := range lines {
			if err := h.Change(x, editReq{op: opRemove, path: p, value: l}); err != nil {
				return err
			}
		}
	}
	if !h.Changed() {
		return nil
	}
	if err := h.Commit(x, subject, "Written by fleetmgr support-key rotate, which tests the new key before it removes the old one."); err != nil {
		return err
	}
	if !x.Options.DryRun {
		x.Values[flag] = "true"
		x.Kept("push import", "the commit “"+subject+"” in {{.flake}}, not pushed yet (git -C {{.flake}} push origin HEAD:refs/heads/main)")
	}
	return nil
}

// supportKeyLines are the lines of conf.fleet.support.sshKeys, as the host
// evaluates it, that hold the key pub holds, whatever their options or
// comment.
func supportKeyLines(x *engine.Ctx, h *hostNix, p []string, pub string) ([]string, error) {
	f := strings.Fields(pub)
	if len(f) < 2 {
		return nil, errors.New("the old key's public half is not an SSH public key")
	}
	infos, err := h.query(x, p)
	if err != nil {
		return nil, err
	}
	var lines []string
	for _, item := range h.listValue(infos[0]) {
		l, _ := item.(string)
		if slices.Contains(strings.Fields(l), f[1]) {
			lines = append(lines, l)
		}
	}
	if len(lines) == 0 {
		x.UI.Skip("conf.fleet.support.sshKeys does not list the old key")
	}
	return lines, nil
}

// fromSecretsOnly leaves an input out unless the host's configuration takes
// support's keys from its secrets, the only case that needs it.
func fromSecretsOnly(in engine.Input) engine.Input {
	in.Skip = func(x *engine.Ctx) bool { return !keysFromSecrets(x) }
	return in
}

// keysFromSecrets is whether the host's configuration sets
// conf.fleet.support.keysFromSecrets, read from the flake once.
func keysFromSecrets(x *engine.Ctx) bool {
	if v, ok := x.Values["keys_from_secrets"]; ok {
		return v == "true"
	}
	if x.Value("flake") == "" || x.Value("host") == "" {
		return false
	}
	out, err := engine.Silently(x, nil, "nix", "eval", "--json",
		x.Value("flake")+"#nixosConfigurations."+x.Value("host")+".config.conf.fleet.support.keysFromSecrets")
	x.Values["keys_from_secrets"] = map[bool]string{true: "true", false: "false"}[err == nil && out == "true"]
	return x.Values["keys_from_secrets"] == "true"
}

// setSupportKeys changes support's login keys in its file on the host's
// branch of the secrets repository, with fleetmgr secrets user-keys, which merges
// into the keys stored and pushes: adding the new key, or removing the old
// one. Other keys in the file, and their options, stay.
func setSupportKeys(x *engine.Ctx, adding bool) error {
	flag, file := "--remove-authorized-keys", x.Value("old-key")+".pub"
	if adding {
		// The new line, with its from= restriction, as sshd reads it; only Nix
		// needs the quotes escaped.
		line := strings.ReplaceAll(x.Value("new_line"), `\"`, `"`)
		x.Say("In support's file for {{.host}} on its branch of the secrets repository, the new key is added to the login keys:")
		x.UI.Text("  " + line)
		if x.Options.DryRun {
			x.UI.Skip("dry run: not written")
			return nil
		}
		dir, err := os.MkdirTemp("", "fleetmgr-support-keys-")
		if err != nil {
			return err
		}
		defer os.RemoveAll(dir)
		flag, file = "--add-authorized-keys", filepath.Join(dir, "new.pub")
		if err := os.WriteFile(file, []byte(line+"\n"), 0o600); err != nil {
			return err
		}
	} else {
		x.Say("In support's file for {{.host}} on its branch of the secrets repository, the old key is removed from the login keys.")
		if _, err := os.Stat(file); err != nil && !x.Options.DryRun {
			return errors.New("the old key's public half, " + file + ", is needed to remove it: " + err.Error())
		}
	}
	x.UI.Text("Keys listed in conf.fleet.support.sshKeys stay accepted besides these.")
	args := []string{"secrets", "user-keys", "support", "{{.host}}", flag, file, "--repo", "{{.repo}}", "--recovery", "{{.recovery}}"}
	if x.Options.Yes {
		args = append(args, "--yes")
	}
	_, err := engine.Cmd("fleetmgr", args...).ReadOnly().Interactive().OK("support's keys are changed in the secrets and pushed").Run(x)
	return err
}
