package flows

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/delivery"
	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/engine"
)

const prepStore = "oci://registry.example.org/fleet"

// prepDelivery answers like prepRepo, for a host nas that takes its
// configuration from prepStore, with a manifest on origin naming config,
// good until notAfter, and a bootstrap that knows registries unless old; the
// pinned commit's signers file is signers.
func prepDelivery(config, signers string, notAfter time.Time, old, noTag bool) func(engine.Spec) (engine.Result, error) {
	base := prepRepo("git@github.com:example-org/inventory.git", "")
	signed := notAfter.Add(-14 * 24 * time.Hour)
	tag := "object " + config + "\ntype commit\ntag delivery/nas\ntagger me <me@test> " + fmt.Sprint(signed.Unix()) + " +0000\n\n" +
		"format: 1\nhost: nas\nid: " + dlID + "\nstore: " + prepStore + "\nconfig: " + config + "\nsecrets: " + strings.Repeat("5", 40) +
		"\nnot-after: " + delivery.FormatTime(notAfter) + "\n-----BEGIN SSH SIGNATURE-----\nU1NI\n-----END SSH SIGNATURE-----\n"
	return func(s engine.Spec) (engine.Result, error) {
		args := strings.Join(s.Args, " ")
		switch {
		case s.Name == "nix" && strings.Contains(args, "conf.fleet.delivery"):
			return engine.Result{Stdout: `{"nas":{"url":"` + prepStore + `","id":"` + dlID + `","windowDays":14,"secretsUrl":null},"other":null}`}, nil
		case s.Name == "git" && strings.Contains(args, ":bootstrap") && !old:
			return engine.Result{Stdout: "#!/bin/sh\n# pinned-installs: 1 (marker)\n# delivery-installs: 1 (marker)\n"}, nil
		case s.Name == "git" && strings.HasSuffix(args, pinnedINV+":fleet/allowed_signers"):
			return engine.Result{Stdout: signers}, nil
		case s.Name == "git" && strings.Contains(args, "+refs/tags/delivery/nas:refs/fleet/delivery/nas") && noTag:
			return engine.Result{Code: 128}, fmt.Errorf("exited with code 128")
		case s.Name == "git" && strings.Contains(args, "cat-file tag refs/fleet/delivery/nas"):
			return engine.Result{Stdout: tag}, nil
		}
		return base(s)
	}
}

// For a host with a registry, the line also names the registry, the id, and the
// SHA-256 of your copy of the keys, once the pinned commit's file is that
// copy and the manifest on origin names the pinned commit, in its window.
func TestPrepPrintsTheStoreForADeliveryHost(t *testing.T) {
	checkout := prepCheckout(t, pinnedFM)
	mine := signersLine("me@test", keyMine)
	sum := sha256.Sum256([]byte(mine))
	err, fake, out := runPrep(t, checkout, prepDelivery(pinnedINV, mine, time.Now().Add(7*24*time.Hour), false, false))
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	want := "REV=" + pinnedFM + " FLAKE='git+ssh://git@github.com/example-org/inventory.git?ref=main&rev=" + pinnedINV + "' sh /tmp/bootstrap nas" +
		" --delivery " + prepStore + " --delivery-id " + dlID + " --signers-sha256 " + hex.EncodeToString(sum[:]) + "\n"
	if !strings.Contains(out, want) {
		t.Errorf("the line is not %q:\n%s", want, out)
	}
	if len(ranMatching(fake, "verify-tag refs/fleet/delivery/nas")) == 0 {
		t.Error("the manifest's signature was not checked")
	}
}

func TestPrepRefusesADeliveryLineTheInstallerWouldRefuse(t *testing.T) {
	mine := signersLine("me@test", keyMine)
	soon := time.Now().Add(7 * 24 * time.Hour)
	for name, c := range map[string]struct {
		respond func(engine.Spec) (engine.Result, error)
		want    string
	}{
		"an old installer":      {prepDelivery(pinnedINV, mine, soon, true, false), "predates installs through a registry"},
		"other keys":            {prepDelivery(pinnedINV, mine+"other ssh-ed25519 AAAA\n", soon, false, false), "is not your copy of the keys"},
		"a manifest behind":     {prepDelivery(strings.Repeat("9", 40), mine, soon, false, false), "not " + pinnedINV[:12] + ", the commit this line pins"},
		"a manifest run out":    {prepDelivery(pinnedINV, mine, time.Now().Add(-time.Hour), false, false), "ran out at"},
		"no manifest on origin": {prepDelivery(pinnedINV, mine, soon, false, true), "origin has no delivery/nas"},
	} {
		err, _, out := runPrep(t, prepCheckout(t, pinnedFM), c.respond)
		if err == nil || !strings.Contains(flat(out), c.want) {
			t.Errorf("%s: went ahead, or without saying %q: %v\n%s", name, c.want, err, out)
		}
		if strings.Contains(out, "sh /tmp/bootstrap") {
			t.Errorf("%s: printed the line anyway", name)
		}
		if name != "an old installer" && !strings.Contains(out, "fleetmgr host deliver nas") && !strings.Contains(out, "fleetmgr trust signers") {
			t.Errorf("%s: does not say what to run", name)
		}
	}
}

// A host the settings do not give a registry, or a fleet whose settings cannot
// be read, gets the line it always had.
func TestPrepPrintsTheSameLineForAHostWithoutAStore(t *testing.T) {
	for name, settings := range map[string]string{"no registry": `{"nas":null}`, "unreadable": ""} {
		err, _, out := runPrep(t, prepCheckout(t, pinnedFM), func(s engine.Spec) (engine.Result, error) {
			if s.Name == "nix" && strings.Contains(strings.Join(s.Args, " "), "conf.fleet.delivery") {
				return engine.Result{Stdout: settings}, nil
			}
			return prepRepo("git@github.com:example-org/inventory.git", "")(s)
		})
		if err != nil {
			t.Fatalf("%s: %v\n%s", name, err, out)
		}
		if !strings.Contains(out, "sh /tmp/bootstrap nas\n") || strings.Contains(out, "--delivery") {
			t.Errorf("%s: the line is not as it was:\n%s", name, out)
		}
	}
}

// The line of a host with a registry reaches os-install whole: fleet-manager's
// os-install, from the pinned commit, is given the registry, the id and the
// signers' SHA-256, and nothing of the host is read before it runs.
func TestInstallPassesTheStoreOnToOSInstall(t *testing.T) {
	for _, registry := range []string{prepStore, "oci://ghcr.io/example-org/fleet-delivery"} {
		x, fake, out := newFakeCtx(installer(t, true))
		flake := "git+ssh://git@github.com/example-org/inventory?ref=host/nas&rev=" + pinnedINV
		sum := strings.Repeat("a", 64)
		err := engine.RunWith(x, Install, map[string]string{"flake": flake, "rev": pinnedFM, "host": "nas", "disk": "main=/dev/vda",
			"delivery": registry, "delivery-id": dlID, "signers-sha256": sum})
		if err != nil {
			t.Fatalf("%s: %v\n%s", registry, err, out)
		}
		cmds := strings.Join(fake.Commands(), "\n")
		want := "run 'git+https://github.com/nnishant776/fleet-manager?rev=" + pinnedFM + "#os-install' --" +
			" --flake '" + flake + "' -H nas -d main=/dev/vda --yes --delivery " + registry + " --delivery-id " + dlID + " --signers-sha256 " + sum
		if !strings.Contains(cmds, want) {
			t.Errorf("os-install was not run as\n  %s\nbut:\n%s", want, cmds)
		}
		if strings.Contains(cmds, "nixosConfigurations") {
			t.Errorf("read the host before it was installed:\n%s", cmds)
		}
		if !strings.Contains(out.String(), "fleetmgr host deliver nas") {
			t.Errorf("does not say to deliver it:\n%s", out)
		}
	}
	x, _, out := newFakeCtx(installer(t, true))
	if err := engine.RunWith(x, Install, map[string]string{"flake": "git+ssh://git@github.com/example-org/inventory?ref=host/nas&rev=" + pinnedINV,
		"rev": pinnedFM, "host": "nas", "disk": "main=/dev/vda", "delivery": "oci://ghcr.io/example-org/x/../y", "delivery-id": dlID,
		"signers-sha256": strings.Repeat("a", 64)}); err == nil {
		t.Errorf("took a registry's address with a dot-dot:\n%s", out)
	}
}
