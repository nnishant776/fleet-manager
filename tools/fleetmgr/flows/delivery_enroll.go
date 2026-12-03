package flows

// Delivery through a store, for a host being set up or enrolled: given
// --delivery <store url>, fleetmgr host new and host adopt write
// conf.fleet.delivery.{url,id} into the definition they write, and host
// enroll, whose host the inventory has already, adds it in a file of its own
// beside the definition, delivery.nix. Each publishes the host's branch as
// it does without, enrolls the host's secrets, registers its deploy keys as
// always, and then runs fleetmgr deliver for it, so that its file is at the
// store before the host looks there. Without --delivery none of this runs:
// the steps are not even listed.

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/engine"
)

// deliveryURLPattern is a store's base address as --delivery takes it: https,
// a hostname, perhaps a port and a path, nothing a Nix string would have to
// escape.
const deliveryURLPattern = `^https://[a-z0-9]([a-z0-9.-]*[a-z0-9])?(:[0-9]{1,5})?(/[A-Za-z0-9._~/-]*)?$`

// deliveryStoreInput and deliveryIDInput are --delivery and --delivery-id, for
// host new, host enroll and host adopt.
var (
	deliveryStoreInput = engine.Input{Name: "delivery", Prompt: "Store it takes its configuration from", Optional: true, Pattern: deliveryURLPattern,
		Help: "The https:// address of a store (fleetmgr-store): the host takes its configuration and secrets from it, as one file " +
			"encrypted to it, instead of from the forge (conf.fleet.delivery.url). Without it, the host fetches from the forge as before; " +
			"its deploy keys are made and registered either way"}
	deliveryIDInput = engine.Input{Name: "delivery-id", Prompt: "Its id at the store", Optional: true, Pattern: `^[0-9a-f]{32}$`,
		Help: "With --delivery: the host's id at the store, 32 hexadecimal digits; by default a new random one"}
)

// newDeliveryID is a host's id at its store: 32 random hexadecimal digits.
func newDeliveryID() (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

// deliveryChosen settles the store and the id this run gives the host, as
// delivery_url and delivery_id: --delivery, and --delivery-id or a new
// random id, made once. Both are empty without --delivery.
func deliveryChosen(x *engine.Ctx) (url, id string, err error) {
	if url = x.Value("delivery"); url == "" {
		return "", "", nil
	}
	if id = x.Value("delivery_id"); id == "" {
		if id = x.Value("delivery-id"); id == "" {
			if id, err = newDeliveryID(); err != nil {
				return "", "", err
			}
		}
	}
	x.Values["delivery_url"], x.Values["delivery_id"] = url, id
	return url, id, nil
}

// withDelivery leaves a step out of the run unless --delivery is given.
func withDelivery(s engine.Step) engine.Step {
	s.Hide = func(x *engine.Ctx) bool { return x.Value("delivery") == "" }
	return s
}

// writtenDeliveryPattern finds conf.fleet.delivery as fleetBlock writes it.
var writtenDeliveryPattern = regexp.MustCompile(`(?m)^\s*delivery = \{\n\s*url = "([^"\\$]*)";\n\s*id = "([0-9a-f]{32})";\n`)

// writtenDelivery reads the store and the id from a default.nix fleetmgr
// wrote, if it gave the host one.
func writtenDelivery(doc string) (url, id string, ok bool) {
	m := writtenDeliveryPattern.FindStringSubmatch(doc)
	if m == nil {
		return "", "", false
	}
	return m[1], m[2], true
}

// settleWrittenDelivery checks, for a host whose default.nix an earlier run
// wrote, that --delivery says what the file says, and takes the id from it.
func settleWrittenDelivery(x *engine.Ctx, file string) error {
	given := x.Value("delivery")
	doc, err := os.ReadFile(file)
	if err != nil && (given != "" || !os.IsNotExist(err)) {
		return err
	}
	url, id, has := writtenDelivery(string(doc))
	switch {
	case !has && given == "":
	case !has:
		return fmt.Errorf("%s gives the host no store, and --delivery %s asks for one: run this without --delivery, or add conf.fleet.delivery to the file by hand", file, given)
	case given == "":
		return fmt.Errorf("%s gives the host the store %s: run this again with --delivery %s, as before", file, url, url)
	case given != url:
		return fmt.Errorf("%s gives the host the store %s, not %s", file, url, given)
	case x.Value("delivery-id") != "" && x.Value("delivery-id") != id:
		return fmt.Errorf("%s gives the host the id %s at its store, not %s", file, id, x.Value("delivery-id"))
	default:
		x.Values["delivery_url"], x.Values["delivery_id"] = url, id
		x.UI.OK("it takes its configuration from " + url + ", as id " + id)
	}
	// install prep, in the same run, need not ask nix again.
	x.Values["delivery_known"] = "true"
	return nil
}

// deliveryModule is the file host enroll adds to a host's folder: every .nix
// file there is a module of the host (lib/mkHost.nix).
func deliveryModule(host, url, id string) string {
	return "# " + host + " takes its configuration and secrets from this store, as one file\n" +
		"# encrypted to it, instead of from the forge; written by fleetmgr host enroll.\n" +
		"# Its deploy keys stay registered: without this file it fetches from the\n" +
		"# forge again.\n" +
		"{ ... }:\n" +
		"{\n" +
		"  conf.fleet.delivery = {\n" +
		"    url = " + nixString(url) + ";\n" +
		"    id = " + nixString(id) + ";\n" +
		"  };\n" +
		"}\n"
}

// enrollDeliverySteps give a host the inventory has a store, for host
// enroll: delivery.nix beside its definition, committed, pushed and
// published, before its commit to switch to is chosen.
var enrollDeliverySteps = []engine.Step{
	withDelivery(engine.Step{
		Title: "Write {{.host}}'s store into the inventory",
		Why: "{{.host}} is to take its configuration and secrets from {{.delivery}}. delivery.nix, beside its definition, sets conf.fleet.delivery.url and its id there; " +
			"it is shown first, and committed once it evaluates. A host that has that store already keeps it. " +
			"The inventory must be clean, level with origin's main, and that commit signed by a key you trust.",
		Required: true,
		Do:       engine.Func(writeEnrollDelivery),
	}),
	withDelivery(engine.Step{
		Title: "Push it",
		Why:   "Puts the commit on origin's main. A push that is not a fast-forward is refused: then someone else pushed first.",
		When: func(x *engine.Ctx) (bool, string) {
			if x.Value("delivery_written") != "true" {
				return false, "nothing was written"
			}
			return adoptAhead(x)
		},
		Do: engine.Func(pushImport),
	}),
	withDelivery(engine.Step{
		Title: "Publish its branch",
		Why:   "{{.host}} fetches its own branch, host/{{.host}}, not main: it takes the change from there, and its first file at the store is cut from it.",
		When: func(x *engine.Ctx) (bool, string) {
			switch {
			case x.Value("delivery_written") != "true":
				return false, "nothing was written"
			case x.Value("imp_host_branches") != "true":
				return false, "the inventory does not set hostBranches: its hosts fetch main"
			}
			return true, ""
		},
		Do: engine.Func(publishImport),
	}),
}

func writeEnrollDelivery(x *engine.Ctx) error {
	if err := checkInventoryCheckout(x); err != nil {
		return err
	}
	res, err := engine.Cmd("nix", "eval", "--json", "{{.flake}}#fleetLayout").ReadOnly().Quiet().OK("read the inventory's layout").Run(x)
	if err != nil {
		return err
	}
	var l layout
	if err := json.Unmarshal([]byte(res.Stdout), &l); err != nil && !x.Options.DryRun {
		return fmt.Errorf("fleetLayout: %w", err)
	}
	hosts, err := cleanLayoutDir("hosts", l.Hosts)
	if err != nil && !x.Options.DryRun {
		return err
	}
	host, flake := x.Value("host"), x.Value("flake")
	rel := hosts + "/" + host
	x.Values["imp_paths"], x.Values["imp_host_branches"] = rel, fmt.Sprint(l.HostBranches)
	if tracked, _ := engine.Silently(x, nil, "git", "-C", flake, "ls-files", "--", rel+"/default.nix"); tracked == "" && !x.Options.DryRun {
		return fmt.Errorf("%s has no %s/default.nix: host enroll gives a store to a host the inventory has", flake, rel)
	}
	settings, err := readDeliverySettings(x, flake)
	if err != nil && !x.Options.DryRun {
		return err
	}
	if s, ok := settings[host]; ok {
		if s.URL != x.Value("delivery") {
			return fmt.Errorf("%s takes its configuration from %s already, not %s: change conf.fleet.delivery in %s by hand", host, s.URL, x.Value("delivery"), rel)
		}
		if given := x.Value("delivery-id"); given != "" && given != s.ID {
			return fmt.Errorf("%s has the id %s at %s already, not %s", host, s.ID, s.URL, given)
		}
		x.Values["delivery_url"], x.Values["delivery_id"] = s.URL, s.ID
		x.UI.OK(host + " takes its configuration from " + s.URL + " already, as id " + s.ID)
		return nil
	}
	url, id, err := deliveryChosen(x)
	if err != nil {
		return err
	}
	file := filepath.Join(flake, filepath.FromSlash(rel), "delivery.nix")
	if fileExists(file) {
		return fmt.Errorf("%s exists and gives %s no store: look at it, and remove it or set conf.fleet.delivery there", file, host)
	}
	doc := deliveryModule(host, url, id)
	x.UI.Text("delivery.nix, as fleetmgr writes it:\n\n" + doc)
	if ok, err := x.Approve("Write " + flake + "/" + rel + "/delivery.nix?"); !ok || err != nil {
		return err
	}
	if x.Options.DryRun {
		x.UI.Skip("dry run: not written")
		return nil
	}
	if err := os.WriteFile(file, []byte(doc), 0o644); err != nil {
		return err
	}
	x.Kept("delivery file", rel+"/delivery.nix in {{.flake}}, not committed: look at it, and run this again to go on from it, or remove it")
	// A git flake sees only what is tracked.
	if _, err := engine.Cmd("git", "-C", "{{.flake}}", "add", "--", rel+"/delivery.nix").Quiet().OK("added it").Run(x); err != nil {
		return err
	}
	after, err := readDeliverySettings(x, flake)
	if s := after[host]; err != nil || s.URL != url || s.ID != id {
		_, _ = engine.Cmd("git", "-C", "{{.flake}}", "reset", "-q", "--", rel+"/delivery.nix").Quiet().ReadOnly().Run(x)
		if err == nil {
			err = errors.New("its configuration does not take the store from it")
		}
		return fmt.Errorf("%s with delivery.nix: %w; the file stays as it is, for you to look at", host, err)
	}
	x.UI.OK(host + " takes its configuration from " + url + ", as id " + id)
	x.Values["imp_subject"] = "feat(hosts): " + host + " takes its configuration from its store"
	x.Values["imp_body"] = "Written by fleetmgr host enroll --delivery: " + host + " fetches its configuration and secrets from " + url +
		" as one file encrypted to it, instead of from the forge. Its deploy keys stay registered."
	if _, err := engine.Cmd("git", "-C", "{{.flake}}", "commit", "-q", "-m", "{{.imp_subject}}", "-m", "{{.imp_body}}", "--", rel+"/delivery.nix").
		OK("committed: {{.imp_subject}}").Run(x); err != nil {
		return err
	}
	x.Kept("delivery file", "")
	x.Kept("push import", "the commit “{{.imp_subject}}” in {{.flake}}, not pushed yet (git -C {{.flake}} push origin HEAD:refs/heads/main)")
	x.Values["delivery_written"] = "true"
	return nil
}

// deliverEnrolledStep runs fleetmgr deliver for the host, once its secrets
// are enrolled and pushed: its manifest, signed, and its first file at the
// store, which the installer or the host's first sync takes.
var deliverEnrolledStep = withDelivery(engine.Step{
	Title: "Deliver {{.host}} through its store",
	Why: "fleetmgr deliver signs {{.host}}'s manifest, the tag delivery/{{.host}}, which names its branch of the inventory and its branch of the secrets, " +
		"and uploads its file, encrypted to it alone, to {{.delivery}}: from now on that is where it takes them from. " +
		"Its deploy keys stay registered, unused by its sync.",
	Do: engine.Func(deliverEnrolled),
})

func deliverEnrolled(x *engine.Ctx) error {
	inv := x.Value("flake_given")
	if inv == "" {
		inv = x.Value("flake")
	}
	args := []string{"deliver", x.Value("host"), "--flake", inv, "--repo", x.Value("repo")}
	if x.Options.Yes {
		args = append(args, "--yes")
	}
	if x.Options.DryRun {
		x.UI.Command("fleetmgr " + strings.Join(args, " "))
		x.UI.Skip("dry run: not run")
		return nil
	}
	_, err := engine.Cmd("fleetmgr", args...).ReadOnly().Interactive().OK("delivered").Run(x)
	return err
}
