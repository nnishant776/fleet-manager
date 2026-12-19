package flows

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/engine"
	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/fleetmgr"
	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/report"
	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/ui"
)

// hidraw makes a fake /sys/class/hidraw: a keyboard, and as many FIDO
// devices as asked.
func hidraw(t *testing.T, fido int) {
	t.Helper()
	root := t.TempDir()
	devices := map[string][]byte{"hidraw0": {0x05, 0x01, 0x09, 0x06, 0xa1, 0x01}}
	for i := 0; i < fido; i++ {
		devices["hidraw"+string(rune('3'+i))] = []byte{0x06, 0xd0, 0xf1, 0x09, 0x01, 0xa1, 0x01}
	}
	for name, desc := range devices {
		dir := filepath.Join(root, name, "device")
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "report_descriptor"), desc, 0o444); err != nil {
			t.Fatal(err)
		}
	}
	old := fleetmgr.HidrawRoot
	fleetmgr.HidrawRoot = root
	t.Cleanup(func() { fleetmgr.HidrawRoot = old })
}

const tokenInfo = "proto: 0x02\nversion strings: U2F_V2, FIDO_2_0, FIDO_2_1\n" +
	"options: rk, up, noplat, noalwaysUv, credMgmt, authnrCfg, %s, largeBlobs, pinUvAuthToken\n"

type doctorWorld struct {
	sk       bool   // ssh can use keys on a security key
	pin      string // clientPin or noclientPin
	fido2    bool   // fido2-token on PATH
	agent    string // ssh-add -L
	noSocket bool
}

func runDoctorKeys(t *testing.T, w doctorWorld) string {
	t.Helper()
	if w.noSocket {
		t.Setenv("SSH_AUTH_SOCK", "")
	} else {
		t.Setenv("SSH_AUTH_SOCK", "/run/agent.sock")
	}
	var out bytes.Buffer
	x := &engine.Ctx{Context: context.Background(), UI: ui.NewWith(&out, nil), Values: map[string]string{},
		Runner: &engine.Fake{Respond: func(s engine.Spec) (engine.Result, error) {
			switch {
			case s.String() == "ssh -Q key":
				types := "ssh-ed25519\necdsa-sha2-nistp256\n"
				if w.sk {
					types += "sk-ssh-ed25519@openssh.com\nsk-ecdsa-sha2-nistp256@openssh.com\n"
				}
				return engine.Result{Stdout: types}, nil
			case s.Name == "fido2-token":
				return engine.Result{Stdout: strings.Replace(tokenInfo, "%s", w.pin, 1)}, nil
			case s.String() == "ssh-add -L":
				if w.agent == "" {
					return engine.Result{Code: 1, Stdout: "The agent has no identities.\n"}, errors.New("exited with code 1")
				}
				return engine.Result{Stdout: w.agent}, nil
			}
			return engine.Result{}, nil
		}},
		LookPath: func(t string) (string, error) {
			if t == "fido2-token" && !w.fido2 {
				return "", errors.New("not found")
			}
			return "/fake/bin/" + t, nil
		},
	}
	if err := checkSecurityKeys(x); err != nil {
		t.Fatal(err)
	}
	return strings.Join(strings.Fields(out.String()), " ")
}

func TestDoctorSaysWhatItCanTellAboutSecurityKeys(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("looks for security keys on Linux only")
	}
	hidraw(t, 1)
	out := runDoctorKeys(t, doctorWorld{sk: true, pin: "clientPin", fido2: true,
		agent: "ssh-ed25519 AAAAC3Nza laptop3\nsk-ssh-ed25519@openssh.com AAAAGnNr ssh:fleet\n"})
	for _, want := range []string{
		"ssh can use keys on a security key",
		"a security key is plugged in: /dev/hidraw3",
		"the PIN of /dev/hidraw3 is set",
		"your agent holds 1 key on a security key",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("doctor lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "hidraw0") {
		t.Errorf("took the keyboard for a security key:\n%s", out)
	}
}

func TestDoctorSaysAPINIsNotSet(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("looks for security keys on Linux only")
	}
	hidraw(t, 1)
	out := runDoctorKeys(t, doctorWorld{sk: true, pin: "noclientPin", fido2: true})
	for _, want := range []string{"The PIN of /dev/hidraw3 is not set", "ykman fido access change-pin",
		"your agent holds no key on a security key; ssh-add -K loads them"} {
		if !strings.Contains(out, want) {
			t.Errorf("doctor lacks %q:\n%s", want, out)
		}
	}
}

func TestDoctorWithoutFido2TokenCannotTellThePIN(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("looks for security keys on Linux only")
	}
	hidraw(t, 1)
	out := runDoctorKeys(t, doctorWorld{sk: true})
	if !strings.Contains(out, "can't tell whether its PIN is set: fido2-token (nixpkgs#libfido2) is not on PATH") || strings.Contains(out, "PIN of") {
		t.Errorf("doctor says:\n%s", out)
	}
}

func TestDoctorIsFineWithoutASecurityKey(t *testing.T) {
	hidraw(t, 0)
	out := runDoctorKeys(t, doctorWorld{noSocket: true})
	for _, want := range []string{"this ssh can't use keys on a security key", "no agent: SSH_AUTH_SOCK is not set"} {
		if !strings.Contains(out, want) {
			t.Errorf("doctor lacks %q:\n%s", want, out)
		}
	}
	if runtime.GOOS == "linux" && !strings.Contains(out, "no security key is plugged in") {
		t.Errorf("doctor says:\n%s", out)
	}
	if strings.Contains(out, "PIN") {
		t.Errorf("asked about a PIN with no key:\n%s", out)
	}
}

func TestPINState(t *testing.T) {
	for info, want := range map[string]string{
		strings.Replace(tokenInfo, "%s", "clientPin", 1):   "set",
		strings.Replace(tokenInfo, "%s", "noclientPin", 1): "not set",
		"options: rk, up, noplat\n":                        "",
		"":                                                 "",
	} {
		if got := fleetmgr.PINState(info); got != want {
			t.Errorf("PINState(%q) = %q, want %q", info, got, want)
		}
	}
}

func TestToolFindings(t *testing.T) {
	tools := []Tool{
		{Name: "git", Package: "git", For: "both repositories"},
		{Name: "gh", Package: "gh", Optional: true, For: "adding deploy keys"},
		{Name: "sops", Package: "sops", For: "encrypting secrets"},
	}
	found := toolFindings(tools, func(name string) (string, error) {
		if name == "git" {
			return "/fake/bin/git", nil
		}
		return "", errors.New("not found")
	})
	want := []report.Finding{
		report.OK("git  /fake/bin/git"),
		report.Skip("gh   not found (optional: adding deploy keys); nix shell nixpkgs#gh"),
		report.Fail("sops not found (encrypting secrets); nix shell nixpkgs#sops"),
	}
	if !slices.Equal(found, want) {
		t.Fatalf("findings:\n%q\nwant:\n%q", found, want)
	}
}

// What doctor says of what it read, on any machine: here one that is not
// Linux, so no device is looked for, with an agent holding two keys.
func TestSecurityKeyFindingsOffLinux(t *testing.T) {
	s := securityKeys{sshKeyTypes: "sk-ssh-ed25519@openssh.com\n", goos: "darwin", agent: true,
		agentKeys: "sk-ssh-ed25519@openssh.com AAAA a\nsk-ecdsa-sha2-nistp256@openssh.com BBBB b\n"}
	want := []report.Finding{
		report.OK("ssh can use keys on a security key"),
		report.Skip("can't look for a plugged-in security key on darwin"),
		report.OK("your agent holds 2 keys on a security key"),
	}
	if got := s.findings(); !slices.Equal(got, want) {
		t.Fatalf("findings:\n%q\nwant:\n%q", got, want)
	}
	if n := report.Failures(s.findings()); n != 0 {
		t.Fatalf("%d findings fail", n)
	}
}

func TestSecurityKeyFindingsPINs(t *testing.T) {
	s := securityKeys{sshQueryFailed: true, goos: "linux", devices: []string{"/dev/hidraw3", "/dev/hidraw4", "/dev/hidraw5"},
		fido2Token: true, pins: []pinRead{
			{device: "/dev/hidraw3", info: strings.Replace(tokenInfo, "%s", "clientPin", 1)},
			{device: "/dev/hidraw4", failed: true},
			{device: "/dev/hidraw5", info: "options: rk\n"},
		}}
	want := []report.Finding{
		report.Skip("can't tell whether ssh can use keys on a security key: ssh -Q key failed"),
		report.OK("a security key is plugged in: /dev/hidraw3, /dev/hidraw4, /dev/hidraw5"),
		report.OK("the PIN of /dev/hidraw3 is set"),
		report.Skip("can't tell whether the PIN of /dev/hidraw4 is set: fido2-token could not read it"),
		report.Skip("/dev/hidraw5 says nothing of a PIN"),
		report.Skip("no agent: SSH_AUTH_SOCK is not set"),
	}
	if got := s.findings(); !slices.Equal(got, want) {
		t.Fatalf("findings:\n%q\nwant:\n%q", got, want)
	}
}
