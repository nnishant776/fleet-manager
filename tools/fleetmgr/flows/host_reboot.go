package flows

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/engine"
	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/fleetmgr"
	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/gitrepo"
	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/remote"
)

// HostReboot restarts a host's whole machine and waits for it to come back.
// Losing access is not negotiable: it never reboots the machine fleetmgr runs
// on, it checks the host first, and every login is one of its own, since a
// connection the run shares goes down with the host.
var HostReboot = &engine.Flow{
	Path:  []string{"host", "reboot"},
	Title: "Reboot a host, and wait for it to come back",
	Short: "Restart a host's machine over SSH, wait for it, and check it boots, lets support in and opens its secrets",
	Long: "Logs in to the host as support, each time with a login of its own, never the run's shared one,\n" +
		"which the reboot would cut. It refuses the machine fleetmgr runs on, by its name, its address and\n" +
		"its machine id. It checks the host first: sudo works, no sync is running, and which system it boots\n" +
		"into. After you confirm, it reboots it, and waits, up to --wait, until a login works and the host\n" +
		"reports a new boot. Then it checks the host again: support and sudo, the system's state, that it\n" +
		"booted into the system it was set to, and that its secrets were decrypted at boot, which shows its\n" +
		"key still opens its files. If the host does not come back in time, it says so and does nothing else:\n" +
		"the line it prints waits again, with --after-boot, without rebooting it a second time.",
	Example: "  fleetmgr host reboot pi1\n  fleetmgr host reboot pi1 --wait 20m",
	Args:    []string{"host"},
	Inputs:  append(fleetmgr.HostInputs(), rebootWaitInput, afterBootInput),
	Needs:   []string{"ssh"},
	Steps: []engine.Step{
		cloneSync,
		signersCheck,
		{
			Title:    "Make sure {{.host}} is not this machine",
			Why:      "fleetmgr never reboots the machine it runs on: the run, and your way back in, would go down with it. The name, and the address ssh would connect to, are compared with this machine's.",
			Required: true,
			Do:       engine.Documented(engine.Method((*hostReboot).refuseThisMachine), engine.Cmd("ssh", remote.ConfigArgs("{{.user}}@{{.address}}")...)),
		},
		{
			Title:    "Check {{.host}} first",
			Why:      "A login of its own as {{.user}}: sudo must work, no sync may be running, and the system it boots into is the one it will come back with. Its boot id and revision are kept, to compare after.",
			When:     notRebootingYet,
			Required: true,
			Do:       engine.Documented(engine.Method((*hostReboot).checkBefore), fleetmgr.FreshLogin(rebootBeforeScript)),
		},
		{
			Title:    "Reboot {{.host}}",
			Why:      "It is unreachable until it comes back. The connection dropping as it goes down is expected.",
			When:     notRebootingYet,
			Required: true,
			Do:       engine.Documented(engine.Method((*hostReboot).reboot), fleetmgr.FreshLogin("sudo -n systemctl reboot")),
		},
		{
			Title:    "Wait for {{.host}} to come back",
			Why:      "A login of its own every few seconds, until one works and the host reports a boot other than the one it was rebooted from, for up to {{.wait}}.",
			Required: true,
			Do:       engine.Documented(engine.Method((*hostReboot).waitForBoot), rebootPoll()),
		},
		{
			Title: "Check {{.host}} after the reboot",
			Why: "A login of its own as {{.user}}: sudo works, the boot is a new one, the system runs and booted into the system it was set to, " +
				"and its secrets were decrypted at boot, which shows its key opens its files.",
			Do: engine.Documented(engine.Method((*hostReboot).checkAfter), fleetmgr.FreshLogin(rebootAfterScript)),
		},
	},
}

// hostReboot is what a run of host reboot finds, step by step: each step is
// a method, and what one finds for the steps after it is a field. A run that
// carries on with --after-boot has not checked the host before, and has none
// of what that check finds.
type hostReboot struct {
	checked        bool   // the check before the reboot ran
	bootBefore     string // the boot id it is rebooted from
	revisionBefore string
	failedBefore   string // the units failed before, space-separated
	nextSystem     string // the system it boots into, its boot default
	bootsOther     bool   // nextSystem is not the system it runs
	bootAfter      string // the boot id it came back on
}

var rebootWaitInput = engine.Input{
	Name:   "wait",
	Prompt: "How long to wait for it to come back",
	Help:   "A duration from 1m to 2h, such as 10m or 1h; 10m by default",
	Default: func(*engine.Ctx) (string, error) {
		return "10m", nil
	},
	Resolve: func(_ *engine.Ctx, v string) (string, error) {
		if _, err := rebootWait(v); err != nil {
			return "", err
		}
		return v, nil
	},
}

var afterBootInput = engine.Input{
	Name:   "after-boot",
	Prompt: "Boot id it is coming back from",
	Help: "Wait for a reboot started already, from the boot with this id, then check the host, without rebooting it again; " +
		"the line a stopped run prints gives it",
	Pattern:  `^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`,
	Optional: true,
	Default:  func(*engine.Ctx) (string, error) { return "", nil },
}

func rebootWait(v string) (time.Duration, error) {
	d, err := time.ParseDuration(v)
	if err != nil || d < time.Minute || d > 2*time.Hour {
		return 0, fmt.Errorf("--wait takes a duration from 1m to 2h, such as 10m, not %q", v)
	}
	return d, nil
}

// notRebootingYet leaves out the checks and the reboot when the run carries
// on from one started already.
func notRebootingYet(x *engine.Ctx) (bool, string) {
	if b := x.Value("after-boot"); b != "" {
		return false, "it is rebooting already, from boot " + b
	}
	return true, ""
}

// thisMachine is what fleetmgr knows of the machine it runs on; tests replace
// it.
var thisMachine = struct {
	hostname  func() (string, error)
	addrs     func() ([]net.Addr, error)
	lookup    func(string) ([]string, error)
	machineID func() string
	bootID    func() string
}{
	hostname:  os.Hostname,
	addrs:     net.InterfaceAddrs,
	lookup:    net.LookupHost,
	machineID: func() string { return readTrimmed("/etc/machine-id") },
	bootID:    func() string { return readTrimmed("/proc/sys/kernel/random/boot_id") },
}

func readTrimmed(path string) string {
	b, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

// How the wait goes: a first pause while the host goes down, then a try every
// rebootPause, each given rebootTryTimeout at most. Tests make them short.
var (
	rebootFirstPause = 15 * time.Second
	rebootPause      = 5 * time.Second
	rebootTryTimeout = 30 * time.Second
	// rebootNow is the clock the wait's deadline is read from.
	rebootNow = time.Now
)

func errThisMachine(host, why string) error {
	return fmt.Errorf("%s is this machine (%s): fleetmgr never reboots the machine it runs on, since the run, and your way back in, "+
		"would go down with it. Reboot it from its own desktop or console", host, why)
}

func (self *hostReboot) refuseThisMachine(x *engine.Ctx) error {
	host, addr := x.Value("host"), x.Value("address")
	names := map[string]bool{"localhost": true}
	if hn, err := thisMachine.hostname(); err == nil && hn != "" {
		names[strings.ToLower(hn)] = true
		short, _, _ := strings.Cut(hn, ".")
		names[strings.ToLower(short)] = true
	}
	if names[strings.ToLower(host)] {
		return errThisMachine(host, "its name")
	}
	if names[strings.ToLower(addr)] {
		return errThisMachine(host, "the address "+addr+" names it")
	}
	// The address ssh connects to, after your SSH settings (HostName).
	target := addr
	if out, err := engine.Silently(x, nil, "ssh", remote.ConfigArgs(x.Value("user")+"@"+addr)...); err == nil {
		if name := remote.HostName(out); name != "" {
			target = name
		}
	}
	if names[strings.ToLower(target)] {
		return errThisMachine(host, "ssh connects to "+target)
	}
	ips := []string{target}
	if net.ParseIP(target) == nil {
		found, err := thisMachine.lookup(target)
		if err != nil || len(found) == 0 {
			x.UI.Note("could not resolve " + target + " here; the login below still compares the host's machine id with this machine's")
			x.UI.OK(host + " is not this machine by its name")
			return nil
		}
		ips = found
	}
	local := map[string]bool{}
	if addrs, err := thisMachine.addrs(); err == nil {
		for _, a := range addrs {
			if n, ok := a.(*net.IPNet); ok {
				local[n.IP.String()] = true
			}
		}
	}
	for _, s := range ips {
		ip := net.ParseIP(s)
		if ip == nil {
			continue
		}
		if ip.IsLoopback() || ip.IsUnspecified() || local[ip.String()] {
			return errThisMachine(host, target+" is "+ip.String()+", an address of this machine")
		}
	}
	x.UI.OK(host + " is not this machine: ssh connects to " + target)
	return nil
}

// rebootBeforeScript reports, one key=value per line, what the checks before
// the reboot need.
const rebootBeforeScript = `echo "sudo=$(sudo -n true 2>/dev/null && echo ok || echo no)"; ` +
	`echo "state=$(systemctl is-system-running 2>/dev/null)"; ` +
	`echo "failed=$(systemctl --failed --no-legend --plain 2>/dev/null | cut -d' ' -f1 | tr '\n' ' ')"; ` +
	`for u in config-auto-update.service fleetmgr-delivery-fetch.service; do echo "unit=$u $(systemctl show -p ActiveState --value $u 2>/dev/null)"; done; ` +
	`echo "current=$(readlink -f /run/current-system)"; ` +
	`echo "next=$(readlink -f /nix/var/nix/profiles/system)"; ` +
	`echo "boot=$(cat /proc/sys/kernel/random/boot_id)"; ` +
	`echo "machine=$(cat /etc/machine-id 2>/dev/null)"; ` +
	`echo "revision=$(cat /etc/org/revision 2>/dev/null)"`

// rebootAfterScript reports what the checks after the reboot need.
const rebootAfterScript = `echo "sudo=$(sudo -n true 2>/dev/null && echo ok || echo no)"; ` +
	`echo "boot=$(cat /proc/sys/kernel/random/boot_id)"; ` +
	`echo "state=$(systemctl is-system-running 2>/dev/null)"; ` +
	`echo "failed=$(systemctl --failed --no-legend --plain 2>/dev/null | cut -d' ' -f1 | tr '\n' ' ')"; ` +
	`echo "current=$(readlink -f /run/current-system)"; ` +
	`echo "revision=$(cat /etc/org/revision 2>/dev/null)"; ` +
	`sudo -n test -e /var/lib/fleet/age.key && echo enrolled=yes; ` +
	`[ -n "$(sudo -n find /run/secrets -mindepth 1 -print -quit 2>/dev/null)" ] && echo secrets=yes; ` +
	`echo "uptime=$(cut -d' ' -f1 /proc/uptime)"`

func (self *hostReboot) checkBefore(x *engine.Ctx) error {
	host := x.Value("host")
	res, err := fleetmgr.FreshLogin(rebootBeforeScript).ReadOnly().Quiet().OK("{{.user}} logged in to {{.host}}").Run(x)
	if err != nil {
		return err
	}
	f := remote.Facts(res.Stdout)
	if id := f["machine"]; id != "" && id == thisMachine.machineID() {
		return errThisMachine(host, "it has this machine's id")
	}
	if b := f["boot"]; b != "" && b == thisMachine.bootID() {
		return errThisMachine(host, "it is on this machine's boot")
	}
	if f["sudo"] != "ok" {
		return fmt.Errorf("sudo -n does not work for %s on %s, and the reboot needs it", x.Value("user"), host)
	}
	x.UI.OK(x.Value("user") + " has sudo")
	for _, line := range strings.Split(f["unit"], "\n") {
		unit, state, _ := strings.Cut(line, " ")
		switch strings.TrimSpace(state) {
		case "active", "activating", "reloading", "deactivating":
			return fmt.Errorf("%s is running on %s (%s): a reboot now would cut it off. Wait for it to end, "+
				"which fleetmgr host check %s shows, then run this again", unit, host, state, host)
		}
	}
	x.UI.OK("no sync is running")
	if f["state"] == "running" {
		x.UI.OK("the system is running")
	} else {
		x.UI.Note("the system is " + stateOrUnknown(f["state"]) + failedNote(f["failed"]) + "; the check after the reboot compares")
	}
	self.checked = true
	self.bootBefore, self.revisionBefore = f["boot"], f["revision"]
	self.failedBefore, self.nextSystem = f["failed"], f["next"]
	if f["boot"] == "" {
		return errors.New(host + " did not say which boot it is on, so its coming back could not be told apart")
	}
	if f["next"] != "" && f["next"] != f["current"] {
		self.bootsOther = true
		x.UI.Note(host + " boots into a system other than the one it runs: " + f["next"] +
			" (the boot default), not " + f["current"] + ". The reboot starts the boot default.")
	} else {
		x.UI.OK("it boots into the system it runs")
	}
	return nil
}

func stateOrUnknown(s string) string {
	if s == "" {
		return "in a state it did not say"
	}
	return s
}

func failedNote(failed string) string {
	if strings.TrimSpace(failed) == "" {
		return ""
	}
	return ", with failed units: " + strings.Join(strings.Fields(failed), ", ")
}

func (self *hostReboot) reboot(x *engine.Ctx) error {
	host := x.Value("host")
	other := ""
	if self.bootsOther {
		other = " It comes back with its boot default, " + self.nextSystem + ", not the system it runs now."
	}
	x.UI.Note(host + " reboots now: it is unreachable until it comes back, and fleetmgr waits up to " + x.Value("wait") + " for that." + other)
	res, err := fleetmgr.FreshLogin("sudo -n systemctl reboot").OK("{{.host}} is rebooting").Run(x)
	if errors.Is(err, engine.ErrStopped) {
		return err
	}
	if err != nil {
		// ssh exits with 255 when the host closes the connection as it goes
		// down; a failure to connect or log in names its reason, and is one.
		if res.Code != 255 || fleetmgr.SSHTrouble("{{.user}}")(res) != "" {
			return err
		}
		x.UI.OK("the connection dropped as " + host + " went down, as a reboot does")
	}
	if x.Options.DryRun {
		return nil
	}
	boot := self.bootBefore
	x.KeepAnswer("after-boot", boot)
	x.Running("reboot", host+" is rebooting: fleetmgr host reboot "+host+" --after-boot "+boot+
		" waits for it again without rebooting it, and fleetmgr host check "+host+" looks at it once it answers")
	return nil
}

// rebootPoll is one try of the wait: a short login of its own that prints
// the boot id.
func rebootPoll() *engine.Command {
	return engine.Cmd("ssh", rebootPollArgs("{{.user}}@{{.address}}")...)
}

func rebootPollArgs(login string) []string {
	l := remote.Login{To: login, Timeout: 5, Options: []string{"ServerAliveInterval=5", "ServerAliveCountMax=2"}}
	return l.Args("cat /proc/sys/kernel/random/boot_id")
}

func (self *hostReboot) waitForBoot(x *engine.Ctx) error {
	host, old := x.Value("host"), x.Value("after-boot")
	if x.Options.DryRun && old == "" {
		x.UI.Skip("dry run: nothing was rebooted, so there is nothing to wait for")
		return nil
	}
	if old == "" {
		return errors.New("no boot id to wait for " + host + " to leave")
	}
	wait, err := rebootWait(x.Value("wait"))
	if err != nil {
		return err
	}
	if keys, err := engine.Silently(x, nil, "ssh-add", "-L"); err == nil && fleetmgr.HeldOnSecurityKeys(keys) > 0 {
		x.UI.Note("A key on a security key asks for a touch each time a login gets through: touch it when it blinks.")
	}
	args := rebootPollArgs(x.Value("user") + "@" + x.Value("address"))
	deadline := rebootNow().Add(wait)
	stop := x.UI.Spinner("waiting for " + host + " to come back")
	defer stop()
	pause, sawDown := rebootFirstPause, false
	for {
		select {
		case <-x.Context.Done():
			return x.Context.Err()
		case <-time.After(pause):
		}
		pause = rebootPause
		ctx, cancel := context.WithTimeout(x.Context, rebootTryTimeout)
		res, err := x.Runner.Run(ctx, engine.Spec{Name: "ssh", Args: args})
		cancel()
		if x.Context.Err() != nil {
			return x.Context.Err()
		}
		boot := strings.TrimSpace(res.Stdout)
		switch {
		case err == nil && boot != "" && boot != old:
			stop()
			x.UI.OK(host + " is back, on a new boot")
			self.bootAfter = boot
			return nil
		case err != nil:
			sawDown = true
		}
		if rebootNow().After(deadline) {
			stop()
			seen := ""
			if !sawDown {
				seen = ", and was not seen going down"
			}
			return fmt.Errorf("%s did not come back within %s%s. It may still be booting: run fleetmgr host check %s later, "+
				"or this again with --after-boot %s to wait more, without rebooting it. If it never answers, go to the machine: "+
				"its console shows what stopped it. fleetmgr does nothing else meanwhile", host, wait, seen, host, old)
		}
	}
}

func (self *hostReboot) checkAfter(x *engine.Ctx) error {
	if x.Options.DryRun && x.Value("after-boot") == "" {
		x.UI.Skip("dry run: nothing was rebooted, so there is nothing to check after")
		return nil
	}
	host := x.Value("host")
	res, err := fleetmgr.FreshLogin(rebootAfterScript).ReadOnly().Quiet().OK("{{.user}} logged in to {{.host}}'s new boot").Run(x)
	if err != nil {
		return err
	}
	f := remote.Facts(res.Stdout)
	var problems []string
	fail := func(msg string) {
		problems = append(problems, msg)
		x.UI.Fail(msg)
	}
	if f["sudo"] == "ok" {
		x.UI.OK(x.Value("user") + " has sudo")
	} else {
		fail("sudo -n does not work for " + x.Value("user") + " any more")
	}
	if b := f["boot"]; b != "" && b != x.Value("after-boot") {
		x.UI.OK("it is on a new boot")
	} else {
		fail("its boot id has not changed: " + host + " did not reboot")
	}
	newlyFailed := newOnes(f["failed"], self.failedBefore)
	knewBefore := self.checked
	switch {
	case f["state"] == "running":
		x.UI.OK("the system is running")
	case f["state"] == "degraded" && knewBefore && len(newlyFailed) > 0:
		fail("the system is degraded, with units that had not failed before the reboot: " + strings.Join(newlyFailed, ", "))
	default:
		x.UI.Note("the system is " + stateOrUnknown(f["state"]) + failedNote(f["failed"]))
	}
	next, current := self.nextSystem, f["current"]
	switch {
	case next != "" && current != next:
		fail("it booted into " + current + ", not its boot default " + next + ": the boot loader may have fallen back to an older system")
	case f["revision"] != "" && f["revision"] == self.revisionBefore:
		x.UI.OK("it runs revision " + gitrepo.Short(f["revision"]) + ", as before")
	case next != "":
		x.UI.OK("it runs revision " + gitrepo.Short(f["revision"]) + ", from its boot default")
	default:
		x.UI.OK("it runs revision " + gitrepo.Short(f["revision"]))
	}
	switch {
	case f["enrolled"] == "yes" && f["secrets"] == "yes":
		x.UI.OK("its secrets were decrypted at boot: its key opens its files")
	case f["enrolled"] == "yes":
		fail("/run/secrets is empty: " + host + "'s key did not open its secrets at boot. fleetmgr host check " + host + " shows more")
	default:
		x.UI.Note(host + " holds no fleet secrets, so there were none to decrypt")
	}
	if up, err := strconv.ParseFloat(f["uptime"], 64); err == nil {
		x.UI.OK("up for " + (time.Duration(up) * time.Second).String() + ", by its own count")
	}
	if len(problems) > 0 {
		return fmt.Errorf("%d of the checks after the reboot failed", len(problems))
	}
	x.Running("reboot", "")
	return nil
}

// newOnes are the units in now that are not in before, both space-separated.
func newOnes(now, before string) []string {
	had := map[string]bool{}
	for _, u := range strings.Fields(before) {
		had[u] = true
	}
	var fresh []string
	for _, u := range strings.Fields(now) {
		if !had[u] {
			fresh = append(fresh, u)
		}
	}
	return fresh
}
