package flows

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/engine"
	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/fleetmgr"
	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/gitrepo"
)

// HostCheck looks at one host without changing anything.
var HostCheck = &engine.Flow{
	Path:  []string{"host", "check"},
	Title: "Check a host",
	Short: "Check a host: configuration, sync, secrets and health, without changing anything",
	Long: "Logs in to the host as support, with nothing forwarded, and reports what it\n" +
		"runs, whether its last sync succeeded, whether a problem is recorded for\n" +
		"everyone to see, what its secrets snapshot holds, and whether any unit failed.\n" +
		"It changes nothing, so it never asks.",
	Example: "  fleetmgr host check pi1\n  fleetmgr host check pi-gw --address 192.0.2.9",
	Args:    []string{"host"},
	Inputs:  fleetmgr.HostInputs(),
	Needs:   []string{"ssh", "nix"},
	Report:  true,
	Steps:   []engine.Step{cloneSync, signersCheck, hostReachStep, hostConfigStep, hostSecretsStep, hostKeysStep, hostDeliveryStep, hostHealthStep},
}

// hostReachStep is the first step of a host check and of a host sync: logging in as the account, with nothing forwarded.
var hostReachStep = engine.Step{
	Title:    "Reach {{.host}}",
	Why:      "As {{.user}}, with no agent forwarded, and only to a host whose key this machine already knows.",
	Required: true,
	Do:       engine.Checks(hostReachProbe),
}

// hostReachProbe logs in and asks who and where: the check a sync of several
// hosts runs by hand for each.
var hostReachProbe = engine.Probe{
	What: "{{.user}} at {{.address}}",
	Cmd:  fleetmgr.OnHost("id -un; hostname"),
	Expect: func(out string) (string, error) {
		lines := strings.Fields(out)
		if len(lines) < 2 {
			return "", errors.New("unexpected answer: " + out)
		}
		return "logged in, hostname " + lines[1], nil
	},
}

// hostConfigStep reports the running revision, the checkout, the last sync and the problems recorded for everyone.
var hostConfigStep = engine.Step{
	Title: "Configuration and sync",
	Why:   "The running system should be the revision its checkout holds, and the last sync should have succeeded.",
	Do: engine.Checks(
		engine.Probe{
			What: "running revision",
			Cmd:  fleetmgr.OnHost(`r=$(cat /etc/org/revision); h=$(git -C /etc/nixos rev-parse HEAD 2>/dev/null || echo none); s=$(systemctl show -p ActiveState --value config-auto-update.service 2>/dev/null); echo "$r $h $s"`),
			Expect: func(out string) (string, error) {
				f := strings.Fields(out)
				if len(f) < 2 || len(f) > 3 {
					return "", errors.New("unexpected answer: " + out)
				}
				switch {
				case f[0] == "unknown":
					return "", errors.New("the system records no revision (installed from uncommitted changes?)")
				case f[1] == "none":
					return gitrepo.Short(f[0]) + ", with no checkout in /etc/nixos", nil
				case f[0] != f[1] && len(f) == 3 && syncRunning(f[2]):
					// The sync moves the checkout first, then builds and switches.
					return fmt.Sprintf("%s; the sync running now is taking it to its checkout, %s", gitrepo.Short(f[0]), gitrepo.Short(f[1])), nil
				case f[0] != f[1]:
					return "", fmt.Errorf("runs %s but its checkout is at %s", gitrepo.Short(f[0]), gitrepo.Short(f[1]))
				}
				return gitrepo.Short(f[0]) + ", the same as its checkout", nil
			},
		},
		engine.Probe{
			What: "checkout",
			Cmd:  fleetmgr.OnHost(`test -d /etc/nixos/.git || { echo none; exit 0; }; git -C /etc/nixos status --porcelain | wc -l`),
			Expect: func(out string) (string, error) {
				switch out = strings.TrimSpace(out); out {
				case "none":
					return "none (not a fleet host)", nil
				case "0":
					return "no local changes", nil
				}
				return "", fmt.Errorf("%s local changes, which the next sync discards", out)
			},
		},
		engine.Probe{
			What: "last sync",
			// systemctl show prints properties in its own order, not the order
			// asked for, so the state of a sync under way has a line of its own.
			// On a delivery host, also its freshness record: what the last
			// delivery it took said.
			// What triggers the sync, too: its timer, or nothing on a host
			// that syncs by hand (conf.fleet.autoUpdate.dates = null), whose
			// last sync may be as old as its owner lets it be.
			Cmd: fleetmgr.OnHost(`systemctl show -p LoadState,Result,ExecMainExitTimestamp --value config-auto-update.service; m=$(systemctl show -p ExecMainExitTimestampMonotonic --value config-auto-update.service); echo "age $m $(cut -d' ' -f1 /proc/uptime)"; ` +
				`echo "now $(systemctl show -p ActiveState --value config-auto-update.service) $(systemctl show -p ExecMainStartTimestamp --value config-auto-update.service)"; ` +
				`echo "trigger $(systemctl show -p TriggeredBy --value config-auto-update.service)"; ` +
				`if systemctl cat fleetmgr-delivery-fetch.service >/dev/null 2>&1; then echo delivery; sudo -n cat /var/lib/fleet-sync/delivery/last 2>/dev/null | sed 's/^/delivery /'; fi`),
			Expect: func(out string) (string, error) {
				sync, delivery, isDelivery := splitDelivery(out)
				withDelivery := func(detail string) (string, error) {
					if !isDelivery {
						return detail, nil
					}
					taken, err := describeDelivery(delivery, time.Now())
					if err != nil {
						return "", err
					}
					return detail + "; " + taken, nil
				}
				f := strings.Split(strings.TrimSpace(sync), "\n")
				if len(f) < 3 || f[0] == "not-found" {
					return "no sync on this host", nil
				}
				var age, now string
				byHand := false
				for _, line := range f[3:] {
					if strings.HasPrefix(line, "age ") {
						age = line
					}
					if rest, ok := strings.CutPrefix(line, "now "); ok {
						now = rest
					}
					// "trigger" alone: nothing starts the sync but a person.
					// A host that does not say is judged as one with a timer.
					if strings.TrimSpace(line) == "trigger" {
						byHand = true
					}
				}
				// While a sync runs, systemd has already reset its result and
				// its exit time: they say nothing yet.
				if state, started, _ := strings.Cut(now, " "); syncRunning(state) {
					if started = strings.TrimSpace(started); started == "" || started == "n/a" {
						return "running now", nil
					}
					return "running now, started " + started, nil
				}
				ended := strings.TrimSpace(f[2])
				if ended == "" || ended == "n/a" {
					if f[1] != "success" {
						return "", fmt.Errorf("%s, at a time not recorded", f[1])
					}
					return withDelivery("not run since the host started")
				}
				if f[1] != "success" {
					return "", fmt.Errorf("%s, at %s", f[1], ended)
				}
				if byHand {
					return withDelivery("succeeded, at " + ended + ", started by hand")
				}
				if days, ok := syncAgeDays(age); ok && days > maxSyncAgeDays {
					return "", fmt.Errorf("the last sync ran %d days ago: is its timer stopped?", days)
				}
				return withDelivery("succeeded, at " + ended)
			},
		},
		engine.Probe{
			What: "sync timer",
			// No timer but a sync: a host that syncs by hand
			// (conf.fleet.autoUpdate.dates = null).
			Cmd: fleetmgr.OnHost(`systemctl cat config-auto-update.timer >/dev/null 2>&1 || { if systemctl cat config-auto-update.service >/dev/null 2>&1; then echo by-hand; else echo none; fi; exit 0; }; systemctl is-active config-auto-update.timer || true; systemctl is-enabled config-auto-update.timer 2>/dev/null || true`),
			Expect: func(out string) (string, error) {
				f := strings.Fields(out)
				if len(f) > 0 && f[0] == "none" {
					return "none (no sync on this host)", nil
				}
				if len(f) > 0 && f[0] == "by-hand" {
					return "none: the host syncs by hand (autoUpdate.dates = null)", nil
				}
				active, enabled := "unknown", "unknown"
				if len(f) > 0 {
					active = f[0]
				}
				if len(f) > 1 {
					enabled = f[1]
				}
				if active != "active" || !strings.HasPrefix(enabled, "enabled") {
					return "", fmt.Errorf("%s and %s: no sync will run until it is active and enabled", active, enabled)
				}
				return "active", nil
			},
		},
		engine.Probe{
			What: "problems recorded for everyone",
			Cmd:  fleetmgr.OnHost(`cat /var/lib/fleet-sync/status 2>/dev/null || true`),
			Expect: func(out string) (string, error) {
				if strings.TrimSpace(out) == "" {
					return "none", nil
				}
				fields := map[string]string{}
				for _, line := range strings.Split(out, "\n") {
					if k, v, ok := strings.Cut(line, "="); ok {
						fields[k] = v
					}
				}
				// A host that fetches from a registry says which manifest
				// format it reads there, problem or not.
				if fields["kind"] == "" && fields["delivery_format"] != "" {
					return "none; it reads delivery format " + fields["delivery_format"], nil
				}
				problem := fmt.Sprintf("%s since %s: %s", fields["kind"], fields["since"], fields["message"])
				if hint := deliveryHints[fields["kind"]]; hint != "" {
					problem += " " + hint
				}
				if format := fields["delivery_format"]; format != "" {
					problem += " (the host reads delivery format " + format + ")"
				}
				return "", errors.New(problem)
			},
		},
	),
}

// deliveryHints says what to do about each problem only a delivery host
// records (modules/linux/fleet/delivery-step.nix).
var deliveryHints = map[string]string{
	"stale":            "Renew the host's manifest: fleetmgr host deliver --renew.",
	"time":             "The host's clock is not synchronized, or is wrong: see timedatectl on the host.",
	"delivery-behind":  "The registry serves an older file than the host took; deliver the host again.",
	"delivery-missing": "The registry has no file for the host's id: deliver the host; at ghcr.io the inventory's workflow pushes it a few minutes after.",
	"delivery-refused": "Its newest file at the registry failed the host's checks: see journalctl -u config-auto-update -u fleetmgr-delivery-fetch on the host, and deliver it again.",
}

// splitDelivery takes the lines "delivery" and "delivery <field>=<value>" a
// delivery host adds to the last sync's answer out of it.
func splitDelivery(out string) (rest string, record map[string]string, isDelivery bool) {
	var kept []string
	record = map[string]string{}
	for _, line := range strings.Split(out, "\n") {
		switch {
		case line == "delivery":
			isDelivery = true
		case strings.HasPrefix(line, "delivery "):
			if k, v, ok := strings.Cut(strings.TrimPrefix(line, "delivery "), "="); ok {
				record[k] = v
			}
		default:
			kept = append(kept, line)
		}
	}
	return strings.Join(kept, "\n"), record, isDelivery
}

// describeDelivery says what a delivery host's freshness record holds, and
// fails once the delivery it took is past its window.
func describeDelivery(record map[string]string, now time.Time) (string, error) {
	notAfter, err := time.Parse(time.RFC3339, record["not_after"])
	if err != nil {
		return "takes deliveries from the registry, and has taken none yet", nil
	}
	what := "delivery format " + orUnknownField(record["format"])
	if seq := record["seq"]; seq != "" {
		what += ", version " + seq
	}
	what += ", signed " + orUnknownField(record["tagger_date"])
	// A delivery from the inbox, which fleetmgr host deliver --protocol ssh fills.
	if record["source"] == "local" {
		what += ", delivered over SSH"
	}
	if !now.Before(notAfter) {
		return "", fmt.Errorf("the last delivery it took (%s) was good until %s: renew the host's manifest with fleetmgr host deliver --renew", what, record["not_after"])
	}
	return what + ", good until " + record["not_after"], nil
}

// hostSecretsStep reports the secrets snapshot, the users' own secrets and what was decrypted.
var hostSecretsStep = engine.Step{
	Title: "Secrets",
	Why:   "The snapshot names the secrets commit the host last accepted; /run/secrets holds what activation decrypted.",
	Do: engine.Checks(
		engine.Probe{
			What: "secrets snapshot",
			Cmd:  fleetmgr.OnHost(`sudo -n test -d /var/lib/fleet || { echo none; exit 0; }; if sudo -n readlink /var/lib/fleet/secrets; then sudo -n cat /var/lib/fleet/secrets/manifest 2>/dev/null || true; else echo missing; fi`),
			Expect: func(out string) (string, error) {
				lines := strings.Split(strings.TrimSpace(out), "\n")
				switch name := strings.TrimSpace(lines[0]); {
				case name == "none":
					return "none (this host takes no secrets)", nil
				case name == "missing":
					return "", errors.New("an identity but no snapshot yet: not enrolled, its deploy key not registered, or no delivery taken yet")
				}
				// The snapshot is named by the hash of its manifest, which
				// says which commits it was made from; one from before the
				// manifest is named by its commit.
				commit := strings.TrimPrefix(strings.TrimSpace(lines[0]), "snapshots/")
				var users []string
				for _, l := range lines[1:] {
					f := strings.Fields(l)
					switch {
					case len(f) == 2 && f[0] == "host":
						commit = f[1]
					case len(f) == 3 && f[0] == "user" && f[2] == "host-branch":
						users = append(users, f[1]+" (host branch)")
					case len(f) == 3 && f[0] == "user":
						users = append(users, f[1]+" (own branch, "+gitrepo.Short(f[2])+")")
					case len(f) == 4 && f[0] == "user" && f[2] == "kept":
						users = append(users, f[1]+" (kept the file from "+gitrepo.Short(f[3])+")")
					}
				}
				detail := "commit " + gitrepo.Short(commit)
				if len(users) > 0 {
					detail += "; users: " + strings.Join(users, ", ")
				}
				return detail, nil
			},
		},
		engine.Probe{
			What: "users' own secrets",
			Cmd:  fleetmgr.OnHost(`cat /var/lib/fleet-sync/user-problems 2>/dev/null || true`),
			Expect: func(out string) (string, error) {
				var lines []string
				for _, l := range strings.Split(out, "\n") {
					if user, reason, ok := strings.Cut(strings.TrimSpace(l), " "); ok {
						lines = append(lines, "\n        "+user+": "+reason)
					}
				}
				if len(lines) == 0 {
					return "all up to date", nil
				}
				return "", fmt.Errorf("%d could not be updated and keep the file they had:%s", len(lines), strings.Join(lines, ""))
			},
		},
		engine.Probe{
			What: "decrypted secrets",
			Cmd:  fleetmgr.OnHost(`sudo -n find -H /run/secrets /run/secrets-for-users -mindepth 1 ! -type d -printf '%P\n' 2>/dev/null | sort -u`),
			Expect: func(out string) (string, error) {
				names := strings.Fields(out)
				if len(names) == 0 {
					return "none", nil
				}
				return strings.Join(names, ", "), nil
			},
		},
	),
}

// hostHealthStep reports whether any unit failed.
var hostHealthStep = engine.Step{
	Title: "Health",
	Why:   "A failed unit is worth knowing about before changing anything else.",
	Do: engine.Checks(engine.Probe{
		What: "system state",
		Cmd:  fleetmgr.OnHost(`systemctl is-system-running || true; systemctl --failed --no-legend --plain | cut -d' ' -f1`),
		Expect: func(out string) (string, error) {
			f := strings.Fields(out)
			if len(f) == 0 {
				return "", errors.New("no answer")
			}
			if f[0] == "running" {
				return "running, no failed units", nil
			}
			return "", fmt.Errorf("%s; failed: %s", f[0], strings.Join(f[1:], ", "))
		},
	}),
}

// syncRunning says whether the sync unit's ActiveState is that of a sync
// under way: a oneshot unit is activating while it runs, and deactivating
// while it is stopped.
func syncRunning(state string) bool {
	return state == "activating" || state == "deactivating"
}

// maxSyncAgeDays is how long a host may go without a sync before it is worth
// asking whether its timer is stopped; the timer runs daily by default. A
// host that syncs by hand has no timer to ask about, and is not judged by it.
const maxSyncAgeDays = 3

// syncAgeDays reads the line "age <microseconds since boot of the last exit>
// <uptime in seconds>" and says how many whole days ago the last sync ran. ok
// is false when the unit has not run since boot or the line is not understood.
func syncAgeDays(line string) (int, bool) {
	f := strings.Fields(line)
	if len(f) != 3 || f[0] != "age" {
		return 0, false
	}
	exit, err1 := strconv.ParseFloat(f[1], 64)
	up, err2 := strconv.ParseFloat(f[2], 64)
	if err1 != nil || err2 != nil || exit <= 0 {
		return 0, false
	}
	return int((up - exit/1e6) / 86400), true
}

func orUnknownField(s string) string {
	if s == "" {
		return "unknown"
	}
	return s
}
