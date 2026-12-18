// Package fleetmgr knows this fleet's conventions: where the configuration and
// the secrets checkouts are, how hosts are listed, and how fleetmgr reaches a
// host. Flows use it so that a rule like "go in as support and forward
// nothing" is written once.
package fleetmgr

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"

	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/engine"
	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/run"
)

// Upstream is the public configuration repository.
const Upstream = "github:nnishant776/fleet-manager"

// UpstreamURL is the same repository for git.
const UpstreamURL = "https://github.com/nnishant776/fleet-manager"

// UpstreamRaw serves its files by commit.
const UpstreamRaw = "https://raw.githubusercontent.com/nnishant776/fleet-manager"

// FlakeInput is the configuration to read hosts from. With no checkout here
// or in /etc/nixos it is asked for: never main straight from GitHub, which
// nothing has checked the signature of, though what is read from it decides
// where keys are registered and what a host switches to. A run from the menu
// asks for it each time, offering the repositories the tools keep clones of,
// unless FLEETMGR_FLAKE names it.
var FlakeInput = engine.Input{
	Name:   "flake",
	Prompt: "Configuration flake",
	Help: "A checkout or a flake reference, or the name of a repository (fleetmgr repo list), which means the tool's own clone of it; " +
		"defaults to this directory's flake, then /etc/nixos",
	Resolve: func(x *engine.Ctx, v string) (string, error) { return ResolveName(x, "flake", v) },
	Choices: func(*engine.Ctx) ([]string, error) { return Configurations() },
	Other:   "Another: a checkout or a flake reference",
	Ask:     func(x *engine.Ctx) bool { return x.Options.Menu && os.Getenv("FLEETMGR_FLAKE") == "" },
	Default: func(*engine.Ctx) (string, error) {
		if v := os.Getenv("FLEETMGR_FLAKE"); v != "" {
			return v, nil
		}
		for _, dir := range []string{".", "/etc/nixos"} {
			if _, err := os.Stat(filepath.Join(dir, "flake.nix")); err == nil {
				abs, err := filepath.Abs(dir)
				if err != nil {
					return "", err
				}
				return abs, nil
			}
		}
		return "", nil
	},
}

// HostInputs are what every flow on one host asks: the host, how to reach
// it, and as whom.
func HostInputs() []engine.Input {
	return []engine.Input{
		FlakeInput,
		{
			Name:    "host",
			Prompt:  "Which host?",
			Help:    "A host of the configuration (hosts/<name>)",
			Pattern: `^[A-Za-z0-9][A-Za-z0-9-]*$`,
			Choices: Hosts,
		},
		{
			Name:   "address",
			Prompt: "Address to reach it at",
			Help:   "A name or IP address for SSH; defaults to the host's name",
			Default: func(x *engine.Ctx) (string, error) {
				return x.Value("host"), nil
			},
		},
		{
			Name:   "user",
			Prompt: "Account to log in as",
			Help:   "The account to log in as; support by default, which has sudo without a password, so nothing needs forwarding",
			Default: func(*engine.Ctx) (string, error) {
				return "support", nil
			},
		},
	}
}

// NixFlakes turns on what the Nix of the stock installer ISO leaves off; on
// a machine that has them on already it changes nothing.
var NixFlakes = []string{"--extra-experimental-features", "nix-command flakes"}

// Nix is a nix command that works on the installer as well.
func Nix(args ...string) *engine.Command {
	return engine.Cmd("nix", append(append([]string{}, NixFlakes...), args...)...)
}

// Hosts lists the NixOS hosts of the configuration flake.
func Hosts(x *engine.Ctx) ([]string, error) {
	res, err := x.Runner.Run(x.Context, engine.Spec{
		Name: "nix",
		Args: append(append([]string{}, NixFlakes...), "eval", "--json", x.Value("flake")+"#nixosConfigurations", "--apply", "builtins.attrNames"),
	})
	if err != nil {
		return nil, fmt.Errorf("listing hosts: %w: %s", err, strings.TrimSpace(res.Stderr))
	}
	var hosts []string
	if err := json.Unmarshal([]byte(res.Stdout), &hosts); err != nil {
		return nil, fmt.Errorf("listing hosts: %w", err)
	}
	return hosts, nil
}

// OnHost runs a shell script on the host over SSH, as the flow's user, with
// no agent forwarded, and never asking for a password or an unknown host key:
// a host whose key is not known yet fails, and says so. Within a run it shares
// the run's connection to the host (connections.go); the options that do
// that are left out of its runbook and of what a dry run shows (LiveOnly).
func OnHost(script string) *engine.Command { return OnHostAs("{{.user}}", script) }

// OnHostAs is OnHost as the account login, templated.
func OnHostAs(login, script string) *engine.Command {
	args := []string{"-o", "ForwardAgent=no", "-o", "BatchMode=yes", "-o", "ConnectTimeout=10"}
	args = append(append(args, shareOptions...), login+"@{{.address}}", script)
	return engine.Cmd("ssh", args...).LiveOnly(shareOptions...).Prepare(controlPath(login)).Before(openConnection(login)).Explain(SSHTrouble(login))
}

// FreshLogin runs a script on the host as the flow's user, like OnHost, but
// over a connection of its own (FreshOptions): it tests that a login works
// now, with the keys the host has now.
func FreshLogin(script string) *engine.Command {
	args := []string{"-o", "ForwardAgent=no", "-o", "BatchMode=yes", "-o", "ConnectTimeout=10"}
	args = append(append(args, FreshOptions...), "{{.user}}@{{.address}}", script)
	return engine.Cmd("ssh", args...).Explain(SSHTrouble("{{.user}}"))
}

// SSHTrouble explains a failure of ssh itself, which exits with 255, from
// its message: the reason in plain words and what to try. login is the
// account, templated. A failure of the command on the host is left as it is.
func SSHTrouble(login string) func(engine.Result) string {
	return func(r engine.Result) string {
		if r.Code != 255 {
			return ""
		}
		e := r.Stderr
		switch {
		case strings.Contains(e, "Could not resolve hostname"):
			return "the name {{.address}} does not resolve to an address: give its IP address with --address"
		case strings.Contains(e, "REMOTE HOST IDENTIFICATION HAS CHANGED"):
			return "{{.address}} shows a different host key from the one this machine knows. If it was reinstalled, " +
				"remove the old key with ssh-keygen -R {{.address}} and check the new one; if not, stop here"
		case strings.Contains(e, "Host key verification failed"):
			return "this machine does not know {{.address}}'s host key yet: log in once with ssh " + login +
				"@{{.address}}, check the fingerprint, and run this again"
		case strings.Contains(e, "Connection refused"):
			return "nothing at {{.address}} accepts SSH: is it the right address, and is sshd running there?"
		case strings.Contains(e, "timed out"), strings.Contains(e, "No route to host"), strings.Contains(e, "Network is unreachable"):
			return "{{.address}} does not answer: is it on, and on a network this machine can reach?"
		case strings.Contains(e, "Permission denied"):
			return login + "@{{.address}} refused the keys this machine offered: is the key in the host's configuration, and loaded (ssh-add -l)? " +
				"A key on a security key is loaded with ssh-add -K, which asks for its PIN; add -t and a time for the agent to forget it after that"
		}
		return ""
	}
}

// OnAdmin runs a script on the host as the admin account, logging in with the
// key the value "key" names (IdentitiesOnly: no other key an agent holds), as
// StartAgent set it up. A key file is in the agent StartAgent started, which
// holds it alone and is forwarded: admin's sudo may check that key through
// it. The .pub of a key your agent holds, such as one on a security key, logs
// in from your agent, which holds your other keys too, so nothing is
// forwarded; and it goes through the run's shared connection to the host, as
// OnHost does, so that a security key is touched once per run. Where its sudo
// takes a password instead (AdminSudo), the script starts with sudoPrelude
// and the password comes first on stdin. Use it only until the host has
// support (OnHost).
func OnAdmin(script string) *engine.Command {
	share := []string{"-o", "ControlMaster=no", "-o", "ControlPath={{.admin_control}}"}
	args := []string{"-o", "ForwardAgent={{.admin_forward}}", "-o", "IdentitiesOnly=yes", "-o", "IdentityFile={{.admin_key}}",
		"-o", "BatchMode=yes", "-o", "ConnectTimeout=10"}
	args = append(append(args, share...), "{{.admin}}@{{.address}}", "{{.admin_prelude}}"+script)
	return engine.Cmd("ssh", args...).LiveOnly(share...).Prepare(adminControlPath).Before(openAdminConnection).
		Env("SSH_AUTH_SOCK={{.agent}}").StdinSecretFirst("admin_password", "the sudo password").Explain(SSHTrouble("{{.admin}}"))
}

// FromYourAgent says whether the value "key" names the .pub of a key your
// agent holds, rather than a private key file: by its name, ending in .pub.
func FromYourAgent(x *engine.Ctx) bool { return strings.HasSuffix(x.Value("key"), ".pub") }

// adminControlPath fills in OnAdmin's key, forwarding and ControlPath. A key
// from your agent forwards nothing, whatever was set before, and goes through
// the run's shared connection to the host. The one-key agent is forwarded,
// unless StartAgent said otherwise, and so has a connection of its own, as a
// shared connection forwards nothing.
func adminControlPath(x *engine.Ctx) error {
	x.Values["admin_key"] = x.Value("key")
	if FromYourAgent(x) {
		x.Values["admin_forward"] = "no"
		return controlPathAs("admin_control", "{{.admin}}")(x)
	}
	if _, ok := x.Values["admin_forward"]; !ok {
		x.Values["admin_forward"] = "yes"
	}
	x.Values["admin_control"] = "none"
	return nil
}

// openAdminConnection opens the run's connection to the host for a key from
// your agent, logging in with that key alone.
func openAdminConnection(x *engine.Ctx) error {
	if !FromYourAgent(x) {
		return nil
	}
	return openConnectionWith("{{.admin}}", "-o", "IdentitiesOnly=yes", "-o", "IdentityFile={{.key}}")(x)
}

// StartAgent sets up the one key the admin logins use, the value "key". A
// private key file goes in an ssh-agent started for it, holding it alone,
// for an hour at most; its socket is kept as "agent", and it is forwarded.
// Your own agent, with your other keys, is never forwarded. The agent is a
// child of fleetmgr (engine.Ctx.Start): StopAgent stops it, and it never
// outlives fleetmgr. The .pub of a key your agent holds starts no agent: the
// logins take that key from yours, and forward nothing (useYourAgent).
func StartAgent(x *engine.Ctx) error {
	// No sudo password until AdminSudo finds one is needed.
	if _, ok := x.Values["admin_prelude"]; !ok {
		x.Values["admin_prelude"], x.Values["admin_password"] = "", ""
	}
	if FromYourAgent(x) {
		return useYourAgent(x)
	}
	dir, err := os.MkdirTemp("", "fleetmgr-agent-")
	if err != nil {
		return err
	}
	x.Values["agent_dir"] = dir
	x.Values["agent"] = filepath.Join(dir, "agent.sock")
	x.Values["admin_forward"] = "yes"
	s := engine.Spec{Name: "ssh-agent", Args: []string{"-D", "-a", x.Value("agent"), "-t", "3600"}, Ready: x.Value("agent")}
	x.UI.Command(run.Display(s, x.Options.DryRun))
	child, err := x.Start(s)
	if err != nil {
		return fmt.Errorf("the one-key agent did not start: %w", err)
	}
	agents.Store(x, child)
	x.Values["agent_pid"] = strconv.Itoa(child.Pid())
	x.UI.OK("started; it forgets its key within the hour, and stops when fleetmgr does")
	_, err = engine.Cmd("ssh-add", "{{.key}}").Env("SSH_AUTH_SOCK={{.agent}}").ReadOnly().Prompts().
		OK("holds {{.key}} only").Run(x)
	return err
}

// useYourAgent checks that your agent holds the key whose .pub the value
// "key" names, and has the admin logins take it from there, forwarding
// nothing.
func useYourAgent(x *engine.Ctx) error {
	pub := x.Value("key")
	line, err := os.ReadFile(pub)
	if err != nil {
		return fmt.Errorf("%s: %w", pub, err)
	}
	want := strings.Fields(string(line))
	if len(want) < 2 {
		return errors.New(pub + " is not a public key")
	}
	hint := "load it into your agent with ssh-add and its key file, or give that file with --key"
	if strings.HasPrefix(want[0], "sk-") {
		hint = LoadHint
	}
	sock := os.Getenv("SSH_AUTH_SOCK")
	if sock == "" {
		return errors.New("you have no agent (SSH_AUTH_SOCK is not set) to hold the key of " + pub + ": " + hint)
	}
	// It lists nothing, and fails, for an agent that holds no key.
	held, _ := engine.Silently(x, []string{"SSH_AUTH_SOCK=" + sock}, "ssh-add", "-L")
	found := false
	for _, l := range strings.Split(held, "\n") {
		if f := strings.Fields(l); len(f) >= 2 && f[0] == want[0] && f[1] == want[1] {
			found = true
			break
		}
	}
	if !found {
		return errors.New("your agent does not hold the key of " + pub + ": " + hint)
	}
	x.Values["agent"], x.Values["admin_forward"] = sock, "no"
	x.UI.OK("your agent holds the key of " + pub + ": " + x.Value("admin") + " logs in with it, through one connection for the run, " +
		"and nothing is forwarded, as your agent holds your other keys too")
	return nil
}

// agents are the one-key agents runs started, by run.
var agents sync.Map

// StopAgent stops the agent StartAgent made, if it did, and removes its
// directory.
func StopAgent(x *engine.Ctx) {
	if c, ok := agents.LoadAndDelete(x); ok {
		child := c.(engine.Child)
		if err := child.Stop(); err != nil {
			x.UI.Fail("could not stop the one-key agent; stop it with: kill " + strconv.Itoa(child.Pid()))
		} else {
			x.UI.Skip("stopped the one-key agent")
		}
	}
	if dir := x.Value("agent_dir"); dir != "" {
		_ = os.RemoveAll(dir)
	}
}

// StillRunning notes, while c runs, that an interruption leaves what it
// started on the host running there, where it finishes by itself, and how
// to follow it: unit is the systemd unit it runs as, login the account to
// look with.
func StillRunning(c *engine.Command, what, unit, login string) *engine.Command {
	key := "running " + unit
	return c.Before(func(x *engine.Ctx) error {
		x.Running(key, what+" on {{.host}} may still be running there, and finishes by itself; follow it with: ssh "+
			login+"@{{.address}} journalctl -fu "+unit)
		return nil
	}).After(func(x *engine.Ctx) error {
		x.Running(key, "")
		return nil
	})
}

// Creates registers, before c runs, removing the files it is about to
// create (templated), should it not finish. Once it has, they stay, and the
// note says so.
func Creates(c *engine.Command, note string, files ...string) *engine.Command {
	key := "create " + strings.Join(files, " ")
	return c.Before(func(x *engine.Ctx) error {
		var paths []string
		for _, f := range files {
			p, err := x.Expand(f)
			if err != nil {
				return err
			}
			paths = append(paths, p)
		}
		x.Undo(key, engine.Cmd("rm", append([]string{"-f", "--"}, paths...)...).OK("removed what it had started to write"))
		return nil
	}).After(func(x *engine.Ctx) error {
		x.Done(key)
		x.Kept(key, note)
		return nil
	})
}
