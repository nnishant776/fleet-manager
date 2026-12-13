package flows

import (
	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/engine"
	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/fleetmgr"
	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/secrets"
)

// HostSet changes one of a host's settings of the fleet's options (conf.*)
// in its folder of the inventory, where the folder defines it, and commits,
// pushes and publishes the change.
var HostSet = &engine.Flow{
	Path:  []string{"host", "set"},
	Title: "Change one of a host's settings (conf.*) in the inventory",
	Short: "Set, unset, or add to or remove from a list, one conf.* option of a host: written where its folder defines it, checked, committed, pushed and published",
	Long: "fleetmgr host set changes one of a host's settings of the fleet's options (conf.*) in its folder of the\n" +
		"inventory. It reads every .nix file of the folder and changes the setting where the folder defines it; one\n" +
		"the folder does not define yet goes into conf.nix. A setting defined elsewhere at the same priority, such as\n" +
		"in a module, is a conflict: it asks whether to override it with lib.mkForce (--override says yes without\n" +
		"asking; --yes alone does not). Only a value of a plain type is written: true or false, a number, a string, one\n" +
		"of a fixed set, or an item of a list of those (--action add or remove).\n" +
		"\n" +
		"Every change is checked before it is committed: Nix reads each file, nixfmt lays it out without changing\n" +
		"its meaning, the evaluated host has the value asked for and from the file changed, the host still\n" +
		"evaluates, and its way in stays: SSH, the support account and its keys, and the addresses it updates from.\n" +
		"Then it shows the change, commits it once you agree, pushes it, and publishes the host's branch.",
	Example: "  fleetmgr host set laptop3 conf.desktop.enable true\n" +
		"  fleetmgr host set laptop3 conf.host.timezone --action unset\n" +
		"  fleetmgr host set laptop3 conf.users.accounts.alice.groups docker --action add\n" +
		"  fleetmgr host set laptop3 conf.networking.backend networkd --override",
	Args: []string{"host", "option", "value"},
	Inputs: []engine.Input{
		fleetmgr.FlakeInput,
		{Name: "host", Prompt: "Which host?", Help: "A host of the inventory", Pattern: secrets.NamePattern, Choices: fleetmgr.Hosts},
		{Name: "action", Prompt: "What to do", OneOf: []string{"set", "unset", "add", "remove"},
			Help:    "set a value; unset, to leave it to the fleet's default; add or remove one item of a list",
			Default: func(*engine.Ctx) (string, error) { return "set", nil }},
		{Name: "option", Prompt: "Which setting?", Pattern: `^conf\.[A-Za-z0-9_."<>*+-]+$`, Choices: hostSetOptions, Other: "Type its name",
			Help: "A conf.* option of the host, as Nix writes its name, such as conf.desktop.enable"},
		{Name: "value", Prompt: "Its value", Optional: true,
			Help: "The value, as the option's type reads it: true or false, a number, a string, one of a fixed set; " +
				"for add and remove, the item; null, for an option that may be null; nothing for unset",
			Skip: func(x *engine.Ctx) bool { return x.Value("action") == "unset" }},
		overrideInput,
	},
	Needs: []string{"git", "nix", "nixfmt"},
	Steps: []engine.Step{
		{
			Title: "Check the inventory",
			Why: "The change is committed on top of the inventory's main, so the checkout must be clean, level with origin's main, and that commit signed by a key you trust. " +
				"Its layout says where {{.host}}'s folder is.",
			Required: true,
			Do:       engine.Func(checkHostInInventory),
		},
		{
			Title: "Change {{.option}} on {{.host}}",
			Why: "It is changed where the folder defines it, or added to conf.nix, then checked by evaluating the host; the change is shown, " +
				"and committed only once you agree. A file nixfmt lays out differently gets a commit of its own first, which changes no meaning.",
			Required: true,
			Do:       engine.Func(changeHostSetting),
		},
		{
			Title: "Push it",
			Why:   "Puts the commit on origin's main. A push that is not a fast-forward is refused: then someone else pushed first.",
			When:  inventoryAhead,
			Do:    engine.Func(pushImport),
		},
		{
			Title: "Publish its branch",
			Why:   "The host fetches its own branch, host/{{.host}}, not main. Only that branch is cut, checked to build from its own files alone, signed and pushed.",
			When: func(x *engine.Ctx) (bool, string) {
				if x.Value("imp_host_branches") != "true" {
					return false, "the inventory does not set hostBranches: its hosts fetch main"
				}
				if ok, why := inventoryAhead(x); !ok && x.Value("set_committed") != "true" {
					return false, why
				}
				return true, ""
			},
			Do: engine.Func(publishImport),
		},
		deliverPushedStep(changedHost),
		{
			Title: "Next",
			Why:   "When the host takes the change.",
			Do: engine.Func(func(x *engine.Ctx) error {
				x.Say("{{.host}} takes the change when it next updates; fleetmgr host sync {{.host}} has it update now.")
				return nil
			}),
		},
	},
}

// changedHost is the host whose branch of the inventory host set pushed,
// for deliverPushedStep, which reads this inventory.
func changedHost(x *engine.Ctx) ([]string, string) {
	if x.Value("set_committed") != "true" {
		return nil, "nothing changed"
	}
	x.Values["inventory"], x.Values["inventory_name"] = x.Value("flake"), x.Value("flake_name")
	return []string{x.Value("host")}, ""
}

// hostSetOptions are the conf.* options fleetmgr writes on the host.
func hostSetOptions(x *engine.Ctx) ([]string, error) {
	h := &hostNix{flake: x.Value("flake"), host: x.Value("host"), attr: "nixosConfigurations"}
	return h.settableOptions(x)
}

func changeHostSetting(x *engine.Ctx) error {
	h, err := openHostNix(x, x.Value("host"), x.Value("imp_paths"))
	if err != nil {
		return err
	}
	defer h.tools.Close()
	op := map[string]editOp{"set": opSet, "unset": opUnset, "add": opAdd, "remove": opRemove}[x.Value("action")]
	if err := h.changeText(x, op, x.Value("option"), x.Value("value")); err != nil {
		return err
	}
	if !h.Changed() {
		return nil
	}
	verb := map[editOp]string{opSet: "set", opUnset: "unset", opAdd: "add to", opRemove: "remove from"}[op]
	subject := "feat(hosts): " + x.Value("host") + ", " + verb + " " + x.Value("option")
	if err := h.Commit(x, subject, "Changed by fleetmgr host set, and checked by evaluating the host."); err != nil {
		return err
	}
	if !x.Options.DryRun {
		x.Values["set_committed"] = "true"
		x.Kept("push import", "the commit “"+subject+"” in {{.flake}}, not pushed yet (git -C {{.flake}} push origin HEAD:refs/heads/main)")
	}
	return nil
}
