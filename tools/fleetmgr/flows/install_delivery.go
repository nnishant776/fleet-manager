package flows

// install prep for a host that takes its configuration from a registry
// (conf.fleet.delivery.url): the installer takes the host's file from the
// registry, not the configuration from the forge, and has nothing of its own to
// check it with. So the line carries, besides the pinned commits, the registry,
// the host's id there, and the SHA-256 of fleet/allowed_signers as your
// trusted copy has it: the installer requires the file in the pinned commit
// to hash to that, verifies the manifest and the commits with it, and
// requires the manifest to name the pinned commit. Before printing, prep
// checks that the manifest on origin does, inside its window. A host without
// a registry gets the line it always had.

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"

	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/delivery"
	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/engine"
	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/fleetmgr"
	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/gitrepo"
)

// installDeliveryStep is install prep's look at the host's registry; in host
// new, newHost, the host is not enrolled yet, so its manifest is not there
// to check: host new signs it at the end.
func installDeliveryStep(newHost bool) engine.Step {
	return engine.Step{
		Title: "Check whether {{.host}} takes its configuration from a registry",
		Why: "A host whose conf.fleet.delivery.url is set is installed from its file at the registry, not from the forge. " +
			"The line then also names the registry, the host's id there, and the SHA-256 of fleet/allowed_signers as your copy has it, which the installer checks the file against; " +
			"the file in the commit it pins must be that one, and its manifest, delivery/{{.host}}, must name that commit and be inside its window.",
		Do: engine.Func(func(x *engine.Ctx) error { return checkInstallDelivery(x, newHost) }),
	}
}

func checkInstallDelivery(x *engine.Ctx, newHost bool) error {
	host, flake := x.Value("host"), x.Value("flake")
	url, id, window := x.Value("delivery_url"), x.Value("delivery_id"), defaultWindowDays
	if x.Value("delivery_known") != "true" {
		out, err := engine.Silently(x, nil, "nix", deliveryEvalArgs(flake)...)
		var settings map[string]deliverySettings
		if err == nil {
			settings, err = parseDeliverySettings(out)
		}
		if err != nil {
			x.UI.Note("Could not read whether " + host + " takes its configuration from a registry, so the line installs it from the forge (" + err.Error() + ").")
			return nil
		}
		s, ok := settings[host]
		if !ok {
			x.UI.Skip(host + " fetches from the forge: the line is as it always was")
			return nil
		}
		if err := s.check(); err != nil {
			return fmt.Errorf("%s: %w", host, err)
		}
		url, id, window = s.URL, s.ID, s.WindowDays
		x.Values["delivery_url"], x.Values["delivery_id"] = url, id
	} else if url == "" {
		x.UI.Skip(host + " fetches from the forge: the line is as it always was")
		return nil
	}
	x.UI.OK(host + " takes its configuration from " + url + ", as id " + id)
	if x.Value("bootstrap_delivery") != "true" && !x.Options.DryRun {
		return fmt.Errorf("fleet-manager's %s predates installs through a registry: its installer would take %s from the forge, "+
			"unchecked against its registry; lock the configuration at a newer fleet-manager", x.Value("fm"), host)
	}

	// The signers file: your copy, and the one in the commit the line pins,
	// byte for byte.
	trusted, err := os.ReadFile(x.Value("signers"))
	if err != nil && !x.Options.DryRun {
		return err
	}
	sum := sha256.Sum256(trusted)
	x.Values["signers_sha256"] = hex.EncodeToString(sum[:])
	inv := x.Value("inv")
	res, err := fleetmgr.GitIn(x, flake, "show", inv+":fleet/allowed_signers")
	if err != nil && !x.Options.DryRun {
		return fmt.Errorf("%s has no fleet/allowed_signers, which the installer checks %s's file with", inv, host)
	}
	if res.Stdout != string(trusted) && !x.Options.DryRun {
		return fmt.Errorf("fleet/allowed_signers in %s, the commit the line pins, is not your copy of the keys (%s): "+
			"if the keys changed on purpose, take the change with fleetmgr trust signers --flake %s, then run this again", inv, x.Value("signers"), flake)
	}
	x.UI.OK("fleet/allowed_signers in " + gitrepo.Short(inv) + " is your copy, SHA-256 " + x.Value("signers_sha256"))

	if newHost {
		x.UI.Note(host + "'s manifest, delivery/" + host + ", is signed and its file uploaded at the end, once it is enrolled: the installer waits for them.")
		return nil
	}
	ref := "refs/fleet/delivery/" + host
	again := ": run fleetmgr host deliver " + host + " --flake " + flake + ", then this again"
	if _, err := fleetmgr.GitRead(flake, "-c", "fetch.fsckObjects=true", "fetch", "-q", "--no-tags", "origin", "+refs/tags/delivery/"+host+":"+ref).
		OK("fetched its manifest, delivery/" + host).Run(x); err != nil {
		if x.Options.DryRun {
			return nil
		}
		return errors.New("origin has no delivery/" + host + ", the manifest the installer checks" + again)
	}
	r := &deliveryRun{x: x, flake: flake, signers: x.Value("signers")}
	h := &deliveryHost{name: host}
	if err := r.checkTag(h, ref); err != nil {
		return fmt.Errorf("delivery/%s: %w", host, err)
	}
	m := h.tag.Manifest
	switch {
	case m.ID != id || m.Store != url:
		return fmt.Errorf("delivery/%s names the registry %s and id %s, not %s's own%s", host, m.Store, m.ID, host, again)
	case m.Config != inv:
		return fmt.Errorf("delivery/%s names %s, not %s, the commit this line pins%s", host, gitrepo.Short(m.Config), gitrepo.Short(inv), again)
	case !deliveryNow().Before(m.NotAfter):
		return fmt.Errorf("delivery/%s ran out at %s%s", host, delivery.FormatTime(m.NotAfter), again)
	case h.tag.TooLong(delivery.Window(window)):
		return fmt.Errorf("delivery/%s is good for longer than twice the fleet's window, which hosts refuse%s", host, again)
	}
	x.UI.OK("delivery/" + host + " names " + gitrepo.Short(inv) + ", good until " + delivery.FormatTime(m.NotAfter))
	return nil
}

// deliveryLine is what the install line adds for a host with a registry, or
// nothing.
func deliveryLine(x *engine.Ctx) string {
	if x.Value("delivery_url") == "" || x.Value("signers_sha256") == "" {
		return ""
	}
	return " --delivery " + engine.Quote(x.Value("delivery_url")) + " --delivery-id " + x.Value("delivery_id") +
		" --signers-sha256 " + x.Value("signers_sha256")
}
