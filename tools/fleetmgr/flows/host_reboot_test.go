package flows

import (
	"bytes"
	"errors"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/engine"
)

const (
	oldBoot = "11111111-1111-4111-8111-111111111111"
	newBoot = "22222222-2222-4222-8222-222222222222"
	system1 = "/nix/store/0123456789abcdfghijklmnpqrsvwxyz-nixos-system-pi1"
)

// rebootSim is a host the test stands for: what it says before the reboot,
// how many tries of the wait it answers on its old boot and then not at all,
// and what it says after.
type rebootSim struct {
	before, after map[string]string
	upOld, down   int // tries answered on the old boot, then refused
	tries         int
	rebootResult  engine.Result
}

func newRebootSim() *rebootSim {
	return &rebootSim{
		before: map[string]string{"sudo": "ok", "state": "running", "failed": "", "current": system1, "next": system1,
			"boot": oldBoot, "machine": "m-pi1", "revision": "abc1234",
			"unit": "config-auto-update.service inactive\nfleetmgr-delivery-fetch.service inactive"},
		after: map[string]string{"sudo": "ok", "boot": newBoot, "state": "running", "failed": "", "current": system1,
			"revision": "abc1234", "enrolled": "yes", "secrets": "yes", "uptime": "42.5"},
		upOld: 1, down: 2,
		rebootResult: engine.Result{Code: 255, Stderr: "Connection to 192.0.2.10 closed by remote host.\n"},
	}
}

func simLines(m map[string]string) string {
	var b strings.Builder
	for k, v := range m {
		for _, one := range strings.Split(v, "\n") {
			b.WriteString(k + "=" + one + "\n")
		}
	}
	return b.String()
}

func (self *rebootSim) respond(s engine.Spec) (engine.Result, error) {
	if s.Name == "ssh" && len(s.Args) > 0 && s.Args[0] == "-G" {
		return engine.Result{Stdout: "user support\nhostname 192.0.2.10\nport 22\n"}, nil
	}
	if s.Name != "ssh" || len(s.Args) == 0 {
		return engine.Result{}, nil
	}
	switch last := s.Args[len(s.Args)-1]; last {
	case rebootBeforeScript:
		return engine.Result{Stdout: simLines(self.before)}, nil
	case rebootAfterScript:
		return engine.Result{Stdout: simLines(self.after)}, nil
	case "sudo -n systemctl reboot":
		if self.rebootResult.Code != 0 {
			return self.rebootResult, errors.New("exited with code 255")
		}
		return self.rebootResult, nil
	case "cat /proc/sys/kernel/random/boot_id":
		self.tries++
		switch {
		case self.tries <= self.upOld:
			return engine.Result{Stdout: oldBoot + "\n"}, nil
		case self.tries <= self.upOld+self.down:
			return engine.Result{Code: 255, Stderr: "ssh: connect to host 192.0.2.10 port 22: Connection refused\n"}, errors.New("exited with code 255")
		}
		return engine.Result{Stdout: newBoot + "\n"}, nil
	}
	return engine.Result{}, nil
}

// rebootCtx is a run against the simulated host, on a machine named laptop3
// with the address 192.0.2.5, with the wait's pauses made short.
func rebootCtx(t *testing.T, h *rebootSim) (*engine.Ctx, *bytes.Buffer) {
	t.Helper()
	x, _, out := newFakeCtx(h.respond)
	for k, v := range map[string]string{"host": "pi1", "address": "pi1", "user": "support", "wait": "10m"} {
		x.Values[k] = v
	}
	oldMachine := thisMachine
	thisMachine.hostname = func() (string, error) { return "laptop3.example.org", nil }
	thisMachine.addrs = func() ([]net.Addr, error) {
		return []net.Addr{
			&net.IPNet{IP: net.ParseIP("127.0.0.1"), Mask: net.CIDRMask(8, 32)},
			&net.IPNet{IP: net.ParseIP("192.0.2.5"), Mask: net.CIDRMask(24, 32)},
		}, nil
	}
	thisMachine.lookup = func(name string) ([]string, error) {
		if name == "laptop3-lan" {
			return []string{"192.0.2.5"}, nil
		}
		return nil, errors.New("no such host")
	}
	thisMachine.machineID = func() string { return "m-laptop3" }
	thisMachine.bootID = func() string { return "33333333-3333-4333-8333-333333333333" }
	oldPauses := [3]time.Duration{rebootFirstPause, rebootPause, rebootTryTimeout}
	rebootFirstPause, rebootPause, rebootTryTimeout = time.Millisecond, time.Millisecond, time.Second
	t.Cleanup(func() {
		thisMachine = oldMachine
		rebootFirstPause, rebootPause, rebootTryTimeout = oldPauses[0], oldPauses[1], oldPauses[2]
	})
	return x, out
}

func TestRebootRefusesThisMachine(t *testing.T) {
	for _, c := range []struct{ name, host, address, sshHost string }{
		{"by its name", "laptop3", "192.0.2.10", ""},
		{"by its full name", "pi1", "laptop3.example.org", ""},
		{"by localhost", "pi1", "localhost", ""},
		{"ssh connects to a loopback address", "pi1", "pi1", "127.0.0.1"},
		{"ssh connects to this machine's address", "pi1", "pi1", "192.0.2.5"},
		{"ssh connects to a name of this machine", "pi1", "pi1", "laptop3-lan"},
	} {
		h := newRebootSim()
		x, _ := rebootCtx(t, h)
		x.Values["host"], x.Values["address"] = c.host, c.address
		if c.sshHost != "" {
			sshHost := c.sshHost
			x.Runner = &engine.Fake{Respond: func(s engine.Spec) (engine.Result, error) {
				if s.Name == "ssh" && s.Args[0] == "-G" {
					return engine.Result{Stdout: "hostname " + sshHost + "\n"}, nil
				}
				return h.respond(s)
			}}
		}
		if err := engine.State[hostReboot](x).refuseThisMachine(x); err == nil || !strings.Contains(err.Error(), "is this machine") {
			t.Errorf("%s: err = %v", c.name, err)
		}
	}
	x, _ := rebootCtx(t, newRebootSim())
	if err := engine.State[hostReboot](x).refuseThisMachine(x); err != nil {
		t.Errorf("another host refused: %v", err)
	}
}

func TestRebootRefusesAHostWithThisMachinesID(t *testing.T) {
	h := newRebootSim()
	h.before["machine"] = "m-laptop3"
	x, _ := rebootCtx(t, h)
	if err := engine.State[hostReboot](x).checkBefore(x); err == nil || !strings.Contains(err.Error(), "this machine's id") {
		t.Errorf("err = %v", err)
	}
}

func TestRebootRefusesWhileASyncRuns(t *testing.T) {
	h := newRebootSim()
	h.before["unit"] = "config-auto-update.service activating\nfleetmgr-delivery-fetch.service inactive"
	x, _ := rebootCtx(t, h)
	err := engine.State[hostReboot](x).checkBefore(x)
	if err == nil || !strings.Contains(err.Error(), "config-auto-update.service is running") || !strings.Contains(err.Error(), "Wait for it to end") {
		t.Errorf("err = %v", err)
	}
}

func TestRebootRefusesWithoutSudo(t *testing.T) {
	h := newRebootSim()
	h.before["sudo"] = "no"
	x, _ := rebootCtx(t, h)
	if err := engine.State[hostReboot](x).checkBefore(x); err == nil || !strings.Contains(err.Error(), "sudo -n does not work") {
		t.Errorf("err = %v", err)
	}
}

func TestRebootNotesAnotherBootDefault(t *testing.T) {
	h := newRebootSim()
	h.before["next"] = system1 + "-next"
	x, _ := rebootCtx(t, h)
	if err := engine.State[hostReboot](x).checkBefore(x); err != nil {
		t.Fatal(err)
	}
	if s := engine.State[hostReboot](x); !s.bootsOther || s.nextSystem != system1+"-next" || s.bootBefore != oldBoot {
		t.Errorf("state: %+v", *s)
	}
}

func TestRebootTakesTheDroppedConnection(t *testing.T) {
	h := newRebootSim()
	x, _ := rebootCtx(t, h)
	engine.State[hostReboot](x).bootBefore = oldBoot
	if err := engine.State[hostReboot](x).reboot(x); err != nil {
		t.Fatalf("a dropped connection failed the reboot: %v", err)
	}
	if x.Value("after-boot") != oldBoot {
		t.Errorf("after-boot = %q: a stopped run would reboot again", x.Value("after-boot"))
	}

	// A login that never got in is a failure, and keeps nothing.
	h = newRebootSim()
	h.rebootResult = engine.Result{Code: 255, Stderr: "ssh: connect to host 192.0.2.10 port 22: Connection refused\n"}
	x, _ = rebootCtx(t, h)
	engine.State[hostReboot](x).bootBefore = oldBoot
	if err := engine.State[hostReboot](x).reboot(x); err == nil {
		t.Error("a refused connection passed for a reboot")
	}
	if x.Value("after-boot") != "" {
		t.Errorf("after-boot kept for a reboot that did not happen")
	}
}

func TestRebootWaitsForANewBoot(t *testing.T) {
	h := newRebootSim()
	h.upOld, h.down = 2, 3
	x, _ := rebootCtx(t, h)
	x.Values["after-boot"] = oldBoot
	if err := engine.State[hostReboot](x).waitForBoot(x); err != nil {
		t.Fatal(err)
	}
	if after := engine.State[hostReboot](x).bootAfter; h.tries != 6 || after != newBoot {
		t.Errorf("tries %d, boot after %q: want the old boot twice, three refusals, then the new boot", h.tries, after)
	}
}

func TestRebootWaitTimesOut(t *testing.T) {
	h := newRebootSim()
	h.upOld, h.down = 0, 1<<30
	x, _ := rebootCtx(t, h)
	x.Values["after-boot"], x.Values["wait"] = oldBoot, "1m"
	start := time.Now()
	clock := start
	old := rebootNow
	rebootNow = func() time.Time { clock = clock.Add(20 * time.Second); return clock }
	t.Cleanup(func() { rebootNow = old })
	err := engine.State[hostReboot](x).waitForBoot(x)
	if err == nil {
		t.Fatal("the wait never ended")
	}
	for _, want := range []string{"did not come back within 1m0s", "fleetmgr host check pi1", "--after-boot " + oldBoot, "go to the machine"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the message lacks %q: %v", want, err)
		}
	}
}

func TestRebootCheckAfter(t *testing.T) {
	for _, c := range []struct {
		name   string
		change func(h *rebootSim)
		want   string // "" passes
	}{
		{"all well", func(*rebootSim) {}, ""},
		{"no secrets decrypted", func(h *rebootSim) { delete(h.after, "secrets") }, "/run/secrets is empty"},
		{"a host without fleet secrets", func(h *rebootSim) { delete(h.after, "secrets"); delete(h.after, "enrolled") }, ""},
		{"the same boot", func(h *rebootSim) { h.after["boot"] = oldBoot }, "did not reboot"},
		{"a unit newly failed", func(h *rebootSim) { h.after["state"], h.after["failed"] = "degraded", "hostapd-wlan0.service" }, "had not failed before"},
		{"a unit failed before too", func(h *rebootSim) {
			h.after["state"], h.after["failed"] = "degraded", "hostapd-wlan0.service"
			h.before["failed"] = "hostapd-wlan0.service"
		}, ""},
		{"booted another system", func(h *rebootSim) { h.after["current"] = system1 + "-older" }, "fallen back"},
		{"no sudo", func(h *rebootSim) { h.after["sudo"] = "no" }, "sudo -n does not work"},
	} {
		h := newRebootSim()
		c.change(h)
		x, out := rebootCtx(t, h)
		if err := engine.State[hostReboot](x).checkBefore(x); err != nil {
			t.Fatalf("%s: before: %v", c.name, err)
		}
		x.Values["after-boot"] = oldBoot
		err := engine.State[hostReboot](x).checkAfter(x)
		switch {
		case c.want == "" && err != nil:
			t.Errorf("%s: %v\n%s", c.name, err, out)
		case c.want != "" && err == nil:
			t.Errorf("%s: passed\n%s", c.name, out)
		case c.want != "" && !strings.Contains(out.String(), c.want):
			t.Errorf("%s: does not say %q:\n%s", c.name, c.want, out)
		}
	}
}

func TestRebootResumeWaitsWithoutRebooting(t *testing.T) {
	x, _ := rebootCtx(t, newRebootSim())
	if ok, _ := notRebootingYet(x); !ok {
		t.Error("a new run skips the checks and the reboot")
	}
	x.Values["after-boot"] = oldBoot
	if ok, why := notRebootingYet(x); ok || !strings.Contains(why, oldBoot) {
		t.Errorf("a run going on from a reboot would reboot again (%q)", why)
	}
}
