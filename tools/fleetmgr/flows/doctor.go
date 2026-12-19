package flows

import (
	"errors"
	"fmt"
	"os"
	"runtime"
	"strings"

	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/engine"
	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/fleetmgr"
	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/report"
)

// Tool is a program fleetmgr runs, and where to get it.
type Tool struct {
	Name     string
	Package  string // in nixpkgs
	Optional bool   // only some flows need it
	For      string
}

// Tools are every program a flow may run. The Nix package `fleetmgr` puts all of
// them but nix on PATH; the bare `fleetmgr-static` relies on the machine's own.
var Tools = []Tool{
	{Name: "git", Package: "git", For: "both repositories"},
	{Name: "ssh", Package: "openssh", For: "reaching hosts"},
	{Name: "ssh-agent", Package: "openssh", For: "the one-key agent for admin steps"},
	{Name: "ssh-add", Package: "openssh", For: "the one-key agent for admin steps"},
	{Name: "ssh-keygen", Package: "openssh", For: "keys and signatures"},
	{Name: "sops", Package: "sops", For: "encrypting secrets"},
	{Name: "age", Package: "age", For: "the recovery identity"},
	{Name: "age-keygen", Package: "age", For: "the recovery identity"},
	{Name: "mkpasswd", Package: "mkpasswd", For: "password hashes"},
	{Name: "nix", Package: "nix", For: "reading the configuration"},
	{Name: "nixfmt", Package: "nixfmt", For: "laying out the Nix files it writes"},
	{Name: "fido2-token", Package: "libfido2", Optional: true, For: "checking a security key has a PIN before a key is made on it"},
	{Name: "gh", Package: "gh", Optional: true, For: "adding deploy keys; without it fleetmgr shows the web steps"},
}

// Doctor reports which of the tools are on PATH, and what it can tell about
// security keys.
var Doctor = &engine.Flow{
	Path:  []string{"doctor"},
	Title: "Check this machine has the tools fleetmgr uses",
	Short: "Check this machine has the tools fleetmgr uses",
	Long: "Lists every program fleetmgr runs and whether it is on PATH, with the nixpkgs\n" +
		"package that provides each missing one. Installed through Nix, fleetmgr brings\n" +
		"all of them but nix itself; the bare static binary relies on the machine's own.\n" +
		"Then, for keys kept on a security key, it says whether ssh can use them, whether\n" +
		"one is plugged in, whether its PIN is set, and whether your agent holds its keys.\n" +
		"Those lines only inform: a machine with no security key is fine.",
	Report: true,
	Steps: []engine.Step{
		{
			Title: "Tools on PATH",
			Why:   "fleetmgr shows and runs the same commands you could type, so it needs these programs.",
			Do: engine.Func(func(x *engine.Ctx) error {
				found := toolFindings(Tools, x.LookPath)
				report.Show(x.UI, found...)
				if report.Failures(found) > 0 {
					return errors.New("required tools are missing")
				}
				return nil
			}),
		},
		{
			Title: "Security keys",
			Why: "Only if you keep a key on a security key (a FIDO2 key): fleetmgr logs in and signs with it through your agent, " +
				"and you touch the key when it blinks. Nothing here fails: a machine without one is fine.",
			Do: engine.Func(checkSecurityKeys),
		},
	},
}

// toolFindings are what doctor says of each tool: where it is on PATH, or
// the package to get it from. A missing tool that is not optional fails.
func toolFindings(tools []Tool, lookPath func(string) (string, error)) []report.Finding {
	width := 0
	for _, t := range tools {
		width = max(width, len(t.Name))
	}
	var found []report.Finding
	for _, t := range tools {
		path, err := lookPath(t.Name)
		switch {
		case err == nil:
			found = append(found, report.OK(fmt.Sprintf("%-*s %s", width, t.Name, path)))
		case t.Optional:
			found = append(found, report.Skip(fmt.Sprintf("%-*s not found (optional: %s); nix shell nixpkgs#%s", width, t.Name, t.For, t.Package)))
		default:
			found = append(found, report.Fail(fmt.Sprintf("%-*s not found (%s); nix shell nixpkgs#%s", width, t.Name, t.For, t.Package)))
		}
	}
	return found
}

// checkSecurityKeys says what it can tell about security keys on this
// machine, and never fails.
func checkSecurityKeys(x *engine.Ctx) error {
	report.Show(x.UI, readSecurityKeys(x).findings()...)
	return nil
}

// securityKeys is what doctor reads of this machine's security keys.
type securityKeys struct {
	sshKeyTypes    string // what ssh -Q key prints
	sshQueryFailed bool
	goos           string
	devices        []string // the FIDO devices plugged in; looked for on Linux only
	fido2Token     bool     // fido2-token is on PATH
	pins           []pinRead
	agent          bool   // SSH_AUTH_SOCK is set
	agentKeys      string // what ssh-add -L prints
}

// pinRead is what fido2-token -I says of a device.
type pinRead struct {
	device string
	info   string
	failed bool
}

// readSecurityKeys reads what securityKeys holds, running only commands
// that change nothing.
func readSecurityKeys(x *engine.Ctx) securityKeys {
	var s securityKeys
	q, err := engine.Silently(x, nil, "ssh", "-Q", "key")
	s.sshKeyTypes, s.sshQueryFailed = q, err != nil
	s.goos = runtime.GOOS
	if s.goos == "linux" {
		s.devices = fleetmgr.SecurityKeys()
	}
	_, err = x.LookPath("fido2-token")
	s.fido2Token = err == nil
	if s.fido2Token {
		for _, dev := range s.devices {
			info, err := engine.Silently(x, nil, "fido2-token", "-I", dev)
			s.pins = append(s.pins, pinRead{device: dev, info: info, failed: err != nil})
		}
	}
	s.agent = os.Getenv("SSH_AUTH_SOCK") != ""
	if s.agent {
		s.agentKeys, _ = engine.Silently(x, nil, "ssh-add", "-L")
	}
	return s
}

// findings are what doctor says of what it read. None fails: a machine
// without a security key is fine.
func (self securityKeys) findings() []report.Finding {
	var found []report.Finding
	switch {
	case self.sshQueryFailed:
		found = append(found, report.Skip("can't tell whether ssh can use keys on a security key: ssh -Q key failed"))
	case fleetmgr.CanUseSecurityKeys(self.sshKeyTypes):
		found = append(found, report.OK("ssh can use keys on a security key"))
	default:
		found = append(found, report.Skip("this ssh can't use keys on a security key: it was built without FIDO2"))
	}

	switch {
	case self.goos != "linux":
		found = append(found, report.Skip("can't look for a plugged-in security key on "+self.goos))
	case len(self.devices) == 0:
		found = append(found, report.Skip("no security key is plugged in"))
	default:
		found = append(found, report.OK("a security key is plugged in: "+strings.Join(self.devices, ", ")))
	}

	if len(self.devices) > 0 && !self.fido2Token {
		found = append(found, report.Skip("can't tell whether its PIN is set: fido2-token (nixpkgs#libfido2) is not on PATH"))
	}
	for _, p := range self.pins {
		switch state := fleetmgr.PINState(p.info); {
		case p.failed:
			found = append(found, report.Skip("can't tell whether the PIN of "+p.device+" is set: fido2-token could not read it"))
		case state == "set":
			found = append(found, report.OK("the PIN of "+p.device+" is set"))
		case state == "not set":
			found = append(found, report.Note("The PIN of "+p.device+" is not set. Set one before you make a key on it: ykman fido access change-pin, or fido2-token -S "+p.device+"."))
		default:
			found = append(found, report.Skip(p.device+" says nothing of a PIN"))
		}
	}

	if !self.agent {
		return append(found, report.Skip("no agent: SSH_AUTH_SOCK is not set"))
	}
	switch n := fleetmgr.HeldOnSecurityKeys(self.agentKeys); n {
	case 0:
		found = append(found, report.Skip("your agent holds no key on a security key; ssh-add -K loads them, with -t and a time if you want a limit"))
	case 1:
		found = append(found, report.OK("your agent holds 1 key on a security key"))
	default:
		found = append(found, report.OK(fmt.Sprintf("your agent holds %d keys on a security key", n)))
	}
	return found
}
