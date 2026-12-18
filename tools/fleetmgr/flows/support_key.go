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

// SupportKeyRotate replaces the key that opens the support account: support-key
// add with the new key, logging in with the old one, then support-key remove
// of the old key, logging in with the new one.
var SupportKeyRotate = &engine.Flow{
	Path:  []string{"support-key", "rotate"},
	Title: "Rotate the support key of a host",
	Short: "Replace the key that opens a host's support account, testing each step",
	Long: "support has sudo without a password, so its key is root on every host that\n" +
		"lists it. This makes a new key, ideally on a hardware security key (a touch on\n" +
		"every login, and its PIN when you load it into your agent), adds it to\n" +
		"support's keys next to the old key, syncs the host with the old key, tests the\n" +
		"new one, then takes the old key out the same way, syncs with the new key, and\n" +
		"checks the old key is refused: fleetmgr support-key add, then fleetmgr\n" +
		"support-key remove. Each login that tests a key checks the host accepted that\n" +
		"key, not another your SSH settings offered. The keys are changed wherever the\n" +
		"host takes them from: conf.fleet.support.sshKeys in its folder (each change\n" +
		"checked by evaluating the host first, committed, pushed and published), or,\n" +
		"on a host whose configuration sets conf.fleet.support.keysFromSecrets, its\n" +
		"secrets (fleetmgr secrets user-keys, pushed), which the syncs apply without a\n" +
		"rebuild. A change that would leave support no key is refused. Optionally the\n" +
		"new line accepts logins only from given addresses (from=).",
	Example: "  fleetmgr support-key rotate pi1 --old-key ~/.ssh/admin_key --new-key ~/.ssh/fleet_support --kind hardware\n" +
		"  fleetmgr support-key rotate pi1 --old-key ~/.ssh/admin_key --new-key ~/.ssh/fleet_support --from 192.0.2.0/24",
	Args: []string{"host"},
	Inputs: []engine.Input{
		fleetmgr.FlakeInput,
		hostInput,
		fromSecretsOnly(secrets.RepoInput),
		fromSecretsOnly(secrets.RecoveryInput),
		addressInput,
		{Name: "old-key", Prompt: "The key support takes today", Help: "Its private key file, or the .pub of a key your agent holds"},
		{Name: "new-key", Prompt: "Where the new key goes", Help: "A private key file; made unless it, or its .pub, is there"},
		kindInput("kind"),
		fromInput,
	},
	Needs: []string{"ssh", "ssh-keygen", "ssh-add"},
	Steps: joinSteps(
		[]engine.Step{checkInventoryStep, supportLetsYouIn("old-key", ""), pinCheckStep("kind"), makeKeyStep("new-key", "kind"), addKeyStep("new-key")},
		pushInventorySteps("support_added", ", with the new key"),
		[]engine.Step{
			deliverInventoryChange("support_added"),
			syncWith("old-key", "the change that accepts both keys"),
			testKeyStep("new-key"),
			loadKeyStep("new-key", "kind"),
			retitled(removeKeyStep("old-key"), "Remove the old key", "Until it is gone, whoever holds it is still root on {{.host}}."),
		},
		pushInventorySteps("support_removed", ", without the old key"),
		[]engine.Step{
			deliverInventoryChange("support_removed"),
			syncWith("new-key", "the change without the old key"),
			supportLetsYouIn("new-key", "old-key"),
			refusedStep("old-key"),
		}),
}

// retitled is a step with another title and why.
func retitled(s engine.Step, title, why string) engine.Step {
	s.Title, s.Why = title, why
	return s
}

// changeSupportKeys adds the new key to conf.fleet.support.sshKeys, where
// the host's folder sets that list, or takes every line of the key whose .pub
// is in remove_pub out of it, and commits. It refuses to take out the list's
// last key. The new line is as sshd reads it: new_line escapes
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
		flag, subject = "support_removed", "feat(hosts): "+x.Value("host")+", a support key removed"
		file := x.Value("remove_pub")
		pub, err := os.ReadFile(file)
		if err != nil {
			if x.Options.DryRun {
				x.UI.Skip("dry run: the key's public half, " + file + ", is not there to match")
				return nil
			}
			return errors.New("the key's public half, " + file + ", is needed to find its line: " + err.Error())
		}
		lines, all, err := supportKeyLines(x, h, p, string(pub))
		if err != nil {
			return err
		}
		if len(lines) > 0 && len(lines) == all {
			return errors.New("it is the last key in conf.fleet.support.sshKeys, so taking it out would lock support out of " + x.Value("host") +
				": add another first (fleetmgr support-key add)")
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
	if err := h.Commit(x, subject, "Written by fleetmgr support-key, which tests a key before it relies on it, and removes one only once another is proven."); err != nil {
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
// comment, and how many lines the list has.
func supportKeyLines(x *engine.Ctx, h *hostNix, p []string, pub string) ([]string, int, error) {
	f := strings.Fields(pub)
	if len(f) < 2 {
		return nil, 0, errors.New("the key's public half is not an SSH public key")
	}
	infos, err := h.query(x, p)
	if err != nil {
		return nil, 0, err
	}
	var lines []string
	items := h.listValue(infos[0])
	for _, item := range items {
		l, _ := item.(string)
		if slices.Contains(strings.Fields(l), f[1]) {
			lines = append(lines, l)
		}
	}
	if len(lines) == 0 {
		x.UI.Skip("conf.fleet.support.sshKeys does not list the key")
	}
	return lines, len(items), nil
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
	flag, file := "--remove-authorized-keys", x.Value("remove_pub")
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
		x.Say("In support's file for {{.host}} on its branch of the secrets repository, the key is removed from the login keys.")
		if _, err := os.Stat(file); err != nil && !x.Options.DryRun {
			return errors.New("the key's public half, " + file + ", is needed to remove it: " + err.Error())
		}
	}
	x.UI.Text("Keys listed in conf.fleet.support.sshKeys stay accepted besides these.")
	args := []string{"secrets", "user-keys", "support", "{{.host}}", flag, file, "--repo", "{{.repo}}", "--recovery", "{{.recovery}}"}
	if x.AgreesToAll() {
		args = append(args, "--yes")
	}
	_, err := engine.Cmd("fleetmgr", args...).ReadOnly().Interactive().OK("support's keys are changed in the secrets and pushed").Run(x)
	return err
}
