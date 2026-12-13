package flows

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strings"

	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/engine"
	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/fleetmgr"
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
				missing := 0
				width := 0
				for _, t := range Tools {
					width = max(width, len(t.Name))
				}
				for _, t := range Tools {
					path, err := exec.LookPath(t.Name)
					switch {
					case err == nil:
						x.UI.OK(fmt.Sprintf("%-*s %s", width, t.Name, path))
					case t.Optional:
						x.UI.Skip(fmt.Sprintf("%-*s not found (optional: %s); nix shell nixpkgs#%s", width, t.Name, t.For, t.Package))
					default:
						missing++
						x.UI.Fail(fmt.Sprintf("%-*s not found (%s); nix shell nixpkgs#%s", width, t.Name, t.For, t.Package))
					}
				}
				if missing > 0 {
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

// checkSecurityKeys says what it can tell about security keys on this
// machine, and never fails.
func checkSecurityKeys(x *engine.Ctx) error {
	if q, err := engine.Silently(x, nil, "ssh", "-Q", "key"); err != nil {
		x.UI.Skip("can't tell whether ssh can use keys on a security key: ssh -Q key failed")
	} else if fleetmgr.CanUseSecurityKeys(q) {
		x.UI.OK("ssh can use keys on a security key")
	} else {
		x.UI.Skip("this ssh can't use keys on a security key: it was built without FIDO2")
	}

	var devs []string
	if runtime.GOOS != "linux" {
		x.UI.Skip("can't look for a plugged-in security key on " + runtime.GOOS)
	} else if devs = fleetmgr.SecurityKeys(); len(devs) == 0 {
		x.UI.Skip("no security key is plugged in")
	} else {
		x.UI.OK("a security key is plugged in: " + strings.Join(devs, ", "))
	}

	if _, err := x.LookPath("fido2-token"); len(devs) > 0 && err != nil {
		x.UI.Skip("can't tell whether its PIN is set: fido2-token (nixpkgs#libfido2) is not on PATH")
		devs = nil
	}
	for _, dev := range devs {
		info, err := engine.Silently(x, nil, "fido2-token", "-I", dev)
		switch state := fleetmgr.PINState(info); {
		case err != nil:
			x.UI.Skip("can't tell whether the PIN of " + dev + " is set: fido2-token could not read it")
		case state == "set":
			x.UI.OK("the PIN of " + dev + " is set")
		case state == "not set":
			x.UI.Note("The PIN of " + dev + " is not set. Set one before you make a key on it: ykman fido access change-pin, or fido2-token -S " + dev + ".")
		default:
			x.UI.Skip(dev + " says nothing of a PIN")
		}
	}

	if os.Getenv("SSH_AUTH_SOCK") == "" {
		x.UI.Skip("no agent: SSH_AUTH_SOCK is not set")
		return nil
	}
	keys, _ := engine.Silently(x, nil, "ssh-add", "-L")
	switch n := fleetmgr.HeldOnSecurityKeys(keys); n {
	case 0:
		x.UI.Skip("your agent holds no key on a security key; ssh-add -K loads them, with -t and a time if you want a limit")
	case 1:
		x.UI.OK("your agent holds 1 key on a security key")
	default:
		x.UI.OK(fmt.Sprintf("your agent holds %d keys on a security key", n))
	}
	return nil
}
