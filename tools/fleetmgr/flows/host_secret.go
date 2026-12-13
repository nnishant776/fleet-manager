package flows

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/engine"
	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/fleetmgr"
	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/nixedit"
	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/secrets"
)

// HostSecret adds or changes one secret in a host's file, and declares it
// in the host's folder of the inventory; --remove takes the declaration out.
var HostSecret = &engine.Flow{
	Path:  []string{"host", "secret"},
	Title: "Add or change a host secret, and declare it",
	Short: "Add or change a host secret: encrypt, commit, push, and declare it in the host's configuration",
	Long: "Encrypts one value into hosts/<host>.yaml on the host's branch of the secrets\n" +
		"repository, host/<host>, to the recipients the file has already, then commits\n" +
		"and pushes the branch. The value is typed hidden,\n" +
		"read from standard input, or, with --from-host, read off the host where it\n" +
		"is kept today, so it never appears on screen. Then it declares the secret in\n" +
		"the host's folder of the inventory, sops.secrets.\"<name>\" = { }, where the\n" +
		"folder declares its secrets or else in secrets.nix, checks the host still\n" +
		"evaluates, commits it once you agree, pushes it and publishes the host's\n" +
		"branch; a secret declared already is left as it is. Without an inventory to\n" +
		"write to (--inventory) it shows the line instead. With --sync it syncs the\n" +
		"host and checks the secret arrived.\n" +
		"\n" +
		"With --remove it takes the declaration out of the host's folder instead, and\n" +
		"touches no secret: the encrypted value stays in hosts/<host>.yaml.",
	Example: "  fleetmgr host secret pi1 wifi/home\n" +
		"  fleetmgr host secret pi1 hotspot/wls1a2b3c4d5e6f --from-host /var/lib/hotspot/wls1a2b3c4d5e6f\n" +
		"  printf %s \"$psk\" | fleetmgr host secret pi-gw wifi/home --value-stdin --yes\n" +
		"  fleetmgr host secret pi1 wifi/old --remove --inventory inventory",
	Args: []string{"host", "name"},
	Inputs: []engine.Input{
		secrets.RepoInput,
		secrets.RecoveryInput,
		knownHost(),
		{
			Name:   "name",
			Prompt: "Name of the secret",
			Help: "Its key in hosts/<host>.yaml, and its file under /run/secrets: letters, digits, - and _, " +
				"with / to group secrets, as hotspot/wls1a2b3c4d5e6f",
			Pattern: secrets.KeyPattern,
		},
		{
			Name:   "remove",
			Prompt: "Remove its declaration instead?",
			Help:   "Take sops.secrets.\"<name>\" out of the host's folder of the inventory; the encrypted value stays in hosts/<host>.yaml",
			Bool:   true,
		},
		{
			Name:     "from-host",
			Prompt:   "Read the value off the host?",
			Help:     "A file on the host that holds the value today; empty to type it",
			Optional: true,
			Default:  func(*engine.Ctx) (string, error) { return "", nil },
			Skip:     removing,
		},
		{
			Name:   "value",
			Prompt: "Value of {{.name}} for {{.host}}",
			Help:   "Hidden as you type; trailing newlines are dropped",
			Secret: true,
			Skip:   func(x *engine.Ctx) bool { return x.Value("from-host") != "" || removing(x) },
		},
		{
			Name:    "address",
			Prompt:  "Address to reach it at",
			Help:    "A name or IP address for SSH; defaults to the host's name",
			Default: func(x *engine.Ctx) (string, error) { return x.Value("host"), nil },
		},
		{
			Name:    "user",
			Prompt:  "Account to log in as",
			Help:    "The account to log in as; support by default, which has sudo without a password",
			Default: func(*engine.Ctx) (string, error) { return "support", nil },
		},
		{
			Name:    "sync",
			Prompt:  "Sync the host afterwards and check the secret arrived?",
			Help:    "Sync the host after pushing and check the secret arrived (its configuration must use it already)",
			Bool:    true,
			Default: func(*engine.Ctx) (string, error) { return "false", nil },
		},
		inventoryInput,
		overrideInput,
	},
	Needs: []string{"git", "sops", "age"},
	Steps: []engine.Step{
		secrets.Open(true),
		secrets.ExistingBranch("host '{{.host}}' is not enrolled; enroll it first (fleetmgr host enroll, or fleetmgr secrets host-enroll)", true),
		{
			Title: "Find {{.host}} in the inventory",
			Why: "Where the secret is to be declared. If it is not declared yet, or is to be removed, the checkout must be clean, level with origin's main, " +
				"and that commit signed by a key you trust, before anything is written.",
			When: func(x *engine.Ctx) (bool, string) {
				if path, _ := deliveryInventory(x); path == "" {
					return false, "no inventory is known (--inventory): the line to declare it is shown at the end"
				}
				return true, ""
			},
			Do: engine.Func(findSecretHost),
		},
		{
			Hide:  removing,
			Title: "Read the current value off {{.host}}",
			Why:   "As {{.user}}, with nothing forwarded; the value is kept in memory and never shown.",
			When: func(x *engine.Ctx) (bool, string) {
				if x.Value("from-host") == "" {
					return false, "the value was typed or given on stdin"
				}
				return true, ""
			},
			Do: fleetmgr.OnHost("sudo -n cat {{.from-host}}").ReadOnly().CaptureSecret("value").OK("read {{.from-host}}"),
		},
		unlessRemoving(secrets.Unlock()),
		unlessRemoving(secrets.OpenWork()),
		unlessRemoving(engine.Step{
			Title: "Encrypt it into hosts/{{.host}}.yaml",
			Why:   "The file keeps its recipients, {{.host}} and your recovery key. An existing value of the same name is replaced; a name that would replace a group of secrets, or go under a value, is refused.",
			Do: engine.Func(func(x *engine.Ctx) error {
				if x.Value("value") == "" && !x.Options.DryRun {
					return errors.New("the value is empty")
				}
				if err := checkPlace(x); err != nil {
					return err
				}
				x.Values["value_json"] = secrets.JSON(x.Value("value"))
				x.Values["key_path"] = secrets.KeyPath(x.Value("name"))
				_, err := secrets.SetAt("hosts/{{.host}}.yaml", "{{.key_path}}", "value_json", "the value").Run(x)
				return err
			}),
		}),
		unlessRemoving(secrets.Commit("{{.host}}: {{.name}}", "hosts/{{.host}}.yaml")),
		unlessRemoving(secrets.CloseWork()),
		unlessRemoving(engine.Step{
			Title: "Push host/{{.host}}",
			Why:   "{{.host}} fetches its branch on its next sync, which checks the commit is signed by an allowed key.",
			Do:    secrets.PushBranch(),
		}),
		{
			Title: "Declare it in {{.host}}'s configuration",
			Why: "A host only decrypts secrets its configuration declares: sops.secrets.\"{{.name}}\" = { }, where the folder declares its secrets, or in secrets.nix. " +
				"The host is evaluated to check it, the change is shown, and committed only once you agree. With --remove, the declaration is taken out instead.",
			When: func(x *engine.Ctx) (bool, string) {
				switch {
				case x.Value("secret_host_found") != "true":
					return false, "no inventory to write to"
				case x.Value("secret_declared") == "true" && !removing(x):
					return false, "it is declared already: " + x.Value("secret_declared_where")
				}
				return true, ""
			},
			Do: engine.Func(declareSecret),
		},
		{
			Title: "Push the inventory",
			Why:   "Puts the commit on origin's main. A push that is not a fast-forward is refused: then someone else pushed first.",
			When: func(x *engine.Ctx) (bool, string) {
				if x.Value("secret_committed") != "true" && !(x.Options.DryRun && x.Value("secret_host_found") == "true") {
					return false, "nothing changed in it"
				}
				return true, ""
			},
			Do: engine.Func(pushImport),
		},
		{
			Title: "Publish {{.host}}'s branch of the inventory",
			Why:   "The host fetches its own branch, host/{{.host}}, not main. Only that branch is cut, checked to build from its own files alone, signed and pushed.",
			When: func(x *engine.Ctx) (bool, string) {
				switch {
				case x.Value("secret_committed") != "true" && !(x.Options.DryRun && x.Value("secret_host_found") == "true"):
					return false, "nothing changed in it"
				case x.Value("imp_host_branches") != "true":
					return false, "the inventory does not set hostBranches: its hosts fetch main"
				}
				return true, ""
			},
			Do: engine.Func(publishImport),
		},
		deliverPushedStep(pushedHost),
		{
			Title: "Use it in {{.host}}'s configuration",
			Why:   "A host only decrypts secrets its configuration declares. Unless it already does, add this to a file of hosts/{{.host}}/, commit and push:",
			When: func(x *engine.Ctx) (bool, string) {
				if x.Value("secret_host_found") == "true" {
					return false, "declared in the inventory above"
				}
				return true, ""
			},
			Do: engine.Show(`sops.secrets."{{.name}}" = { };   # decrypted to /run/secrets/{{.name}} (root, 0400)` + "\n" +
				`# and point the option that needs it at config.sops.secrets."{{.name}}".path;` + "\n" +
				`# restartUnits = [ "<unit>.service" ] restarts a service when the value changes.`),
		},
		{
			Title: "Sync {{.host}}",
			Why:   "It fetches the new secrets commit and its configuration, and activation decrypts the secret.",
			When:  wantSync,
			Do:    fleetmgr.StillRunning(fleetmgr.OnHost("sudo -n systemctl start config-auto-update"), "the sync", "config-auto-update", "{{.user}}"),
		},
		{
			Hide:  removing,
			Title: "Check the secret arrived",
			Why:   "sops writes it to /run/secrets when the configuration declares it.",
			When:  wantSync,
			Do: engine.Checks(engine.Probe{
				What: "/run/secrets/{{.name}} on {{.host}}",
				Cmd:  fleetmgr.OnHost(`sudo -n stat -L -c '%U %a' /run/secrets/{{.name}} 2>/dev/null || echo missing`),
				Expect: func(out string) (string, error) {
					out = strings.TrimSpace(out)
					if out == "missing" {
						return "", errors.New("not there: does the configuration declare sops.secrets.\"<name>\" yet, and was it pushed?")
					}
					return fmt.Sprintf("there, owner and mode %s", out), nil
				},
			}),
		},
	},
}

func removing(x *engine.Ctx) bool { return x.Value("remove") == "true" }

// unlessRemoving leaves a step out of a run that only removes the
// declaration.
func unlessRemoving(s engine.Step) engine.Step {
	s.Hide = removing
	return s
}

// findSecretHost finds the host's folder in the inventory and whether it
// declares the secret already. A declaration to write or take out needs the
// checkout clean and level, which is checked now, before anything is
// written.
func findSecretHost(x *engine.Ctx) error {
	path, arg := deliveryInventory(x)
	x.Values["flake"] = path
	if arg != path {
		x.Values["flake_name"] = arg
	}
	hosts, branches, err := inventoryLayout(x)
	if err != nil {
		return err
	}
	rel := hosts + "/" + x.Value("host")
	x.Values["imp_paths"], x.Values["imp_hosts_dir"], x.Values["imp_host_branches"] = rel, hosts, fmt.Sprint(branches)
	if tracked, _ := engine.Silently(x, nil, "git", "-C", path, "ls-files", "--", rel); tracked == "" {
		return fmt.Errorf("%s is not in the inventory at %s (%s): give the inventory it is in with --inventory", x.Value("host"), path, rel)
	}
	x.Values["secret_host_found"] = "true"
	h, err := openHostNix(x, x.Value("host"), rel)
	if err != nil {
		return err
	}
	defer h.tools.Close()
	p := secretPath(x)
	spots, err := h.find(p)
	if err != nil {
		return err
	}
	infos, err := h.query(x, p)
	if err != nil {
		return err
	}
	switch {
	case len(spots) > 0:
		x.Values["secret_declared"], x.Values["secret_declared_where"] = "true", spots[0].String()
	case infos[0].Entry:
		x.Values["secret_declared"], x.Values["secret_declared_where"] = "true", "outside "+rel+": "+strings.Join(h.outside(infos[0]), ", ")
	}
	if x.Value("secret_declared") == "true" && !removing(x) {
		x.UI.OK(nixedit.PathString(p) + " is declared already: " + x.Value("secret_declared_where"))
		return nil
	}
	if x.Value("secret_declared") != "true" && removing(x) {
		return fmt.Errorf("%s does not declare %s: there is nothing to remove", x.Value("host"), nixedit.PathString(p))
	}
	return checkInventoryCheckout(x)
}

func secretPath(x *engine.Ctx) []string { return []string{"sops", "secrets", x.Value("name")} }

// declareSecret writes sops.secrets."<name>" = { }, or takes it out with
// --remove, and commits.
func declareSecret(x *engine.Ctx) error {
	h, err := openHostNix(x, x.Value("host"), x.Value("imp_paths"))
	if err != nil {
		return err
	}
	defer h.tools.Close()
	op, subject := opDeclare, "feat(hosts): "+x.Value("host")+", declare the secret "+x.Value("name")
	body := "Its value is in hosts/" + x.Value("host") + ".yaml of the secrets repository, put there by fleetmgr host secret."
	if removing(x) {
		op, subject = opUndeclare, "feat(hosts): "+x.Value("host")+", no longer declare the secret "+x.Value("name")
		body = "Taken out by fleetmgr host secret --remove. Its encrypted value stays in hosts/" + x.Value("host") + ".yaml of the secrets repository."
	}
	if err := h.Change(x, editReq{op: op, path: secretPath(x)}); err != nil {
		return err
	}
	if !h.Changed() {
		return nil
	}
	if err := h.Commit(x, subject, body); err != nil {
		return err
	}
	if !x.Options.DryRun {
		x.Values["secret_committed"] = "true"
		x.Kept("push import", "the commit “"+subject+"” in {{.flake}}, not pushed yet (git -C {{.flake}} push origin HEAD:refs/heads/main)")
	}
	return nil
}

func wantSync(x *engine.Ctx) (bool, string) {
	if x.Value("sync") != "true" {
		return false, "not asked to (--sync)"
	}
	return true, ""
}

// checkPlace refuses a name that would replace a group of the host's
// secrets or go under one of its values. sops leaves the keys in clear, so
// the file's shape reads as it is, decrypting nothing.
func checkPlace(x *engine.Ctx) error {
	file, err := os.ReadFile(filepath.Join(x.Value("work"), "hosts", x.Value("host")+".yaml"))
	if err != nil {
		return err
	}
	doc, err := secrets.Shape(string(file))
	if err != nil {
		return fmt.Errorf("reading hosts/%s.yaml: %w", x.Value("host"), err)
	}
	return secrets.CheckPlace(doc, x.Value("name"))
}
