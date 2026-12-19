package flows

// What the flows that write a host's files share: the inputs for settings
// given on the command line and for overriding, the check that the host is
// in the inventory, and making changes given as text, from flags or asked
// for one at a time.

import (
	"errors"
	"fmt"
	"path"
	"strings"

	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/engine"
	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/inventory"
	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/nixedit"
)

// setInput is a setting given on the command line, for host new.
var setInput = engine.Input{Name: "set", Prompt: "Other settings", Many: true, Optional: true, Pattern: `^conf\.[^=]+=.*$`,
	Help: "Another setting of the fleet's options, as option=value, such as conf.desktop.enable=true; given once per setting"}

// overrideInput answers yes, on the command line, to overriding with
// lib.mkForce a setting fleetmgr cannot change where it is.
var overrideInput = engine.Input{Name: "override", Prompt: "Override with lib.mkForce?", Bool: true,
	Help: "Where a setting is also set outside the host's files, or in a way fleetmgr does not change in place, write a lib.mkForce that takes its place; --yes alone does not"}

// checkHostInInventory checks the inventory's checkout, as host new does,
// and that the host is in it: the folder its layout gives, tracked.
func checkHostInInventory(x *engine.Ctx) error {
	if err := checkInventoryCheckout(x); err != nil {
		return err
	}
	l, err := readInventoryLayout(x)
	if err != nil {
		return err
	}
	rel := path.Join(l.hosts, x.Value("host"))
	x.Values["imp_paths"] = rel
	if tracked, _ := engine.Silently(x, nil, "git", "-C", x.Value("flake"), "ls-files", "--", rel); tracked == "" {
		return fmt.Errorf("%s is not in the inventory (%s)", x.Value("host"), rel)
	}
	x.UI.OK(x.Value("host") + "'s folder is " + rel)
	return nil
}

// invLayout is the layout of the inventory the run writes to, as it read
// it: where the hosts are, whether they fetch branches of their own, and the
// fleet's registry. The steps that check an inventory read it, with
// readInventoryLayout, and the steps after them, of any flow, use it.
type invLayout struct {
	inventory.Layout
	hosts         string // Layout.HostsDir
	fleetDelivery string // Layout.DeliveryURL, or "" without one
}

// readInventoryLayout reads the layout of the inventory in {{.flake}} into
// the run's invLayout.
func readInventoryLayout(x *engine.Ctx) (*invLayout, error) {
	res, err := engine.Cmd("nix", inventory.LayoutArgs("{{.flake}}")...).ReadOnly().Quiet().OK("read the inventory's layout").Run(x)
	if err != nil {
		return nil, err
	}
	l := engine.State[invLayout](x)
	if l.Layout, err = inventory.ParseLayout(res.Stdout); err != nil {
		return nil, err
	}
	if l.hosts, err = l.HostsDir(); err != nil {
		return nil, err
	}
	l.fleetDelivery = ""
	if l.DeliveryURL != nil {
		l.fleetDelivery = *l.DeliveryURL
	}
	return l, nil
}

// changeText makes one change given as text: the option's name, as Nix
// writes it, and the value, as the option's type reads it.
func (self *hostNix) changeText(x *engine.Ctx, op editOp, name, value string) error {
	p, err := nixedit.SplitPath(name)
	if err != nil {
		return fmt.Errorf("%s: %w", name, err)
	}
	if len(p) == 0 || p[0] != "conf" {
		return fmt.Errorf("%s is not a conf.* option: fleetmgr sets only the fleet's options", name)
	}
	infos, err := self.query(x, p)
	if err != nil {
		return err
	}
	info := infos[0]
	if !info.Exists {
		return fmt.Errorf("%s has no option %s", self.host, name)
	}
	if len(info.Rest) > 0 {
		return fmt.Errorf("%s is inside %s, of type %s, which fleetmgr host set does not write: change it by hand",
			name, nixedit.PathString(p[:len(p)-len(info.Rest)]), info.Type)
	}
	r := editReq{op: op, path: p}
	switch op {
	case opSet:
		if r.value, err = valueFor(info, value, false); err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
	case opAdd, opRemove:
		if info.Type != "listOf" {
			return fmt.Errorf("%s is not a list, but of type %s: set it instead", name, info.Type)
		}
		if r.value, err = valueFor(info, value, true); err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
	case opUnset:
		if value != "" {
			return errors.New("unset takes no value")
		}
	}
	return self.ChangeKnown(x, r, info)
}

// setGiven makes the changes --set gives, as option=value each.
func setGiven(x *engine.Ctx, h *hostNix) error {
	for _, l := range lines(x.Value("set")) {
		name, value, ok := strings.Cut(l, "=")
		if !ok {
			return fmt.Errorf("--set %s: give it as option=value", l)
		}
		if err := h.changeText(x, opSet, strings.TrimSpace(name), value); err != nil {
			return err
		}
	}
	return nil
}

// askSettings asks, on a terminal, for settings to make, one at a time:
// the option from the list of those fleetmgr writes, then its value. A
// change that cannot be made says why, and the next is asked for.
func askSettings(x *engine.Ctx, h *hostNix, question string) error {
	var options []string
	for {
		more, err := x.UI.Confirm(question, false)
		if err != nil || !more {
			return err
		}
		question = "Set another?"
		if options == nil {
			if options, err = h.settableOptions(x); err != nil {
				return err
			}
		}
		name, err := x.UI.Choose("Which setting?", "A conf.* option of "+h.host+"; / filters the list", options)
		if err != nil {
			return err
		}
		p, _ := nixedit.SplitPath(name)
		infos, err := h.query(x, p)
		if err != nil {
			return err
		}
		info := infos[0]
		help := oneLine(info.Description)
		if info.HasValue {
			help = "Now " + oneLine(string(info.Value)) + ". " + help
		}
		op, item := opSet, false
		if info.Type == "listOf" {
			act, err := x.UI.Choose(name+" is a list", help, []string{"add an item", "remove an item"})
			if err != nil {
				return err
			}
			op, item = map[string]editOp{"add an item": opAdd, "remove an item": opRemove}[act], true
		}
		var text string
		switch kind, choices := valueKind(info, item); kind {
		case "bool", "choice":
			if info.Type == "nullOr" && !item {
				choices = append(choices, "null")
			}
			text, err = x.UI.Choose(name, help, choices)
		default:
			text, err = x.UI.Input(name, help, "", func(v string) error {
				_, err := valueFor(info, v, item)
				return err
			})
		}
		if err != nil {
			return err
		}
		if err := h.changeText(x, op, name, text); err != nil {
			x.UI.Fail(err.Error())
		}
	}
}

// pushInventorySteps push the inventory's main and publish the host's
// branch, once a step before committed a change there and set committed to
// "true"; what says which change, for the titles.
func pushInventorySteps(committed, what string) []engine.Step {
	changed := func(x *engine.Ctx) (bool, string) {
		switch {
		case x.Value(committed) == "true":
			return true, ""
		case x.Options.DryRun:
			return false, "dry run: nothing is committed"
		}
		return false, "nothing changed in the inventory"
	}
	return []engine.Step{
		{
			Title: "Push the inventory" + what,
			Why:   "Puts the commit on origin's main, once it checks that a key you trust signed it, as hosts check. A push that is not a fast-forward is refused: then someone else pushed first.",
			When:  changed,
			Do:    engine.Func(pushImport),
		},
		{
			Title: "Publish {{.host}}'s branch of the inventory" + what,
			Why:   "The host fetches its own branch, host/{{.host}}, not main. Only that branch is cut, checked to build from its own files alone, signed and pushed.",
			When: func(x *engine.Ctx) (bool, string) {
				if ok, why := changed(x); !ok {
					return ok, why
				}
				if !engine.State[invLayout](x).HostBranches {
					return false, fetchesMain
				}
				return true, ""
			},
			Do: engine.Func(publishImport),
		},
	}
}

// deliverInventoryChange delivers the host, after pushInventorySteps, when
// it fetches from a registry, so that its manifest names the branch just
// published.
func deliverInventoryChange(committed string) engine.Step {
	return deliverPushedStep(func(x *engine.Ctx) ([]string, string) {
		if x.Value(committed) != "true" {
			return nil, "nothing changed in the inventory"
		}
		if x.Value("inventory") == "" {
			x.Values["inventory"], x.Values["inventory_name"] = x.Value("flake"), x.Value("flake_name")
		}
		return []string{x.Value("host")}, ""
	})
}
