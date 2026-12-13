package fleetmgr

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/engine"
)

const (
	skLine   = "sk-ssh-ed25519@openssh.com AAAAGnNrLXNzaC1lZDI1NTE5QG9wZW5zc2guY29tAAAAIHardwareKey ssh:fleet"
	softLine = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAISoftwareKey laptop3"
)

// keyFile writes a public key, and optionally its private half's file, and
// returns the private file's path.
func keyFile(t *testing.T, line string, private bool) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "key")
	if err := os.WriteFile(p+".pub", []byte(line+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if private {
		if err := os.WriteFile(p, []byte("handle\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return p
}

// facts answers the watcher with an agent holding held, shared connections
// open to the destinations in open, and a git configuration.
func facts(held []string, open []string, conf map[string]string) (keyFacts, *[]string) {
	var asked []string
	return keyFacts{
		agentKeys: func(sock string) []string { asked = append(asked, "agent "+sock); return held },
		shared: func(path string, dest []string) bool {
			asked = append(asked, "check "+path+" "+strings.Join(dest, " "))
			return slices.Contains(open, dest[len(dest)-1])
		},
		gitConfig: func(engine.Spec, []string) map[string]string { return conf },
	}, &asked
}

func watch(t *testing.T, f keyFacts, name string, args ...string) (string, func(engine.Result) string) {
	t.Helper()
	t.Setenv("SSH_AUTH_SOCK", "/run/agent.sock")
	x, _, out := adminCtx(t, engine.Options{}, nil)
	hint := securityKeyWatch(x, engine.Spec{Name: name, Args: args}, f)
	// Notes are wrapped: compare their words.
	return strings.Join(strings.Fields(out.String()), " "), hint
}

func TestParseLogin(t *testing.T) {
	for _, c := range []struct {
		args []string
		want login
		ok   bool
	}{
		{[]string{"-o", "BatchMode=yes", "-o", "ControlPath=/run/x/%C", "support@pi1", "id"},
			login{dest: []string{"support@pi1"}, user: "support", host: "pi1", controlPath: "/run/x/%C"}, true},
		{[]string{"-A", "-o", "IdentityAgent=none", "-o", "IdentitiesOnly=yes", "-i", "/k", "-l", "alice", "-p2222", "laptop3", "true"},
			login{dest: []string{"-l", "alice", "-p", "2222", "laptop3"}, user: "alice", host: "laptop3", identityAgent: "none",
				identitiesOnly: true, identityFiles: []string{"/k"}}, true},
		{[]string{"-G", "pi1"}, login{}, false},
		{[]string{"-o", "ControlPath=/s", "-O", "exit", "shared"}, login{}, false},
		{[]string{"-o", "BatchMode=yes"}, login{}, false},
	} {
		got, ok := parseLogin(c.args)
		if ok != c.ok || (ok && (!slices.Equal(got.dest, c.want.dest) || got.user != c.want.user || got.host != c.want.host ||
			got.controlPath != c.want.controlPath || got.identityAgent != c.want.identityAgent ||
			got.identitiesOnly != c.want.identitiesOnly || !slices.Equal(got.identityFiles, c.want.identityFiles))) {
			t.Errorf("parseLogin(%q) = %+v, %v; want %+v, %v", c.args, got, ok, c.want, c.ok)
		}
	}
}

func TestALoginWithASecurityKeySaysToTouchIt(t *testing.T) {
	f, asked := facts([]string{softLine, skLine}, nil, nil)
	out, hint := watch(t, f, "ssh", "-o", "BatchMode=yes", "-o", "ControlPath=/run/x/%C", "support@pi1", "id")
	if !strings.Contains(out, TouchNotice+", to log in as support@pi1.") {
		t.Errorf("said:\n%s", out)
	}
	if !slices.Equal(*asked, []string{"agent /run/agent.sock", "check /run/x/%C support@pi1"}) {
		t.Errorf("asked %q", *asked)
	}
	if hint == nil {
		t.Fatal("no hint for a failure")
	}
	if h := hint(engine.Result{Code: 255, Stderr: "support@pi1: Permission denied (publickey)."}); !strings.Contains(h, "ssh-add -K") {
		t.Errorf("a refused login hints %q", h)
	}
	if h := hint(engine.Result{Code: 255, Stderr: "ssh: connect to host pi1 port 22: Connection refused"}); h != "" {
		t.Errorf("an unreachable host hints %q", h)
	}
	if h := hint(engine.Result{Code: 1}); h != "" {
		t.Errorf("a script that failed on the host hints %q", h)
	}
}

func TestALoginThroughAnOpenConnectionSaysNothing(t *testing.T) {
	f, _ := facts([]string{skLine}, []string{"support@pi1"}, nil)
	if out, hint := watch(t, f, "ssh", "-o", "ControlPath=/run/x/%C", "support@pi1", "id"); out != "" || hint != nil {
		t.Errorf("said %q", out)
	}
}

func TestALoginWithoutASecurityKeySaysNothing(t *testing.T) {
	f, _ := facts([]string{softLine}, nil, nil)
	if out, hint := watch(t, f, "ssh", "-o", "ControlPath=none", "support@pi1", "id"); out != "" || hint != nil {
		t.Errorf("said %q", out)
	}
	// One key only, from its file: the agent's keys are not offered.
	f, asked := facts([]string{skLine}, nil, nil)
	soft := keyFile(t, softLine, true)
	if out, _ := watch(t, f, "ssh", "-o", "IdentitiesOnly=yes", "-o", "IdentityAgent=none", "-i", soft, "support@pi1", "id"); out != "" {
		t.Errorf("said %q", out)
	}
	if len(*asked) != 0 {
		t.Errorf("asked %q", *asked)
	}
	if out, hint := watch(t, f, "ssh", "-G", "pi1"); out != "" || hint != nil {
		t.Errorf("ssh -G said %q", out)
	}
}

func TestALoginWithAKeyFileOnASecurityKey(t *testing.T) {
	f, _ := facts(nil, nil, nil)
	hard := keyFile(t, skLine, true)
	out, _ := watch(t, f, "ssh", "-o", "ControlPath=none", "-o", "IdentitiesOnly=yes", "-o", "IdentityAgent=none", "-i", hard, "support@pi1", "true")
	if !strings.Contains(out, TouchNotice) {
		t.Errorf("said %q", out)
	}
}

func TestAOneKeyAgentIsTheOneAsked(t *testing.T) {
	f, asked := facts(nil, nil, nil)
	t.Setenv("SSH_AUTH_SOCK", "/run/agent.sock")
	x, _, _ := adminCtx(t, engine.Options{}, nil)
	securityKeyWatch(x, engine.Spec{Name: "ssh", Args: []string{"-A", "alice@laptop3", "true"}, Env: []string{"SSH_AUTH_SOCK=/tmp/one.sock"}}, f)
	if !slices.Equal(*asked, []string{"agent /tmp/one.sock"}) {
		t.Errorf("asked %q", *asked)
	}
}

func TestGitSigns(t *testing.T) {
	ssh := map[string]string{"gpg.format": "ssh", "user.signingkey": "/k.pub", "commit.gpgsign": "true"}
	for _, c := range []struct {
		args       []string
		conf       map[string]string
		signs      bool
		key, what  string
		globalsLen int
	}{
		{[]string{"-C", "/r", "commit", "-q", "-m", "x"}, ssh, true, "/k.pub", "the commit", 2},
		{[]string{"-c", "gpg.format=ssh", "-c", "user.signingKey=/u.pub", "-c", "commit.gpgSign=true", "commit", "-q"}, ssh, true, "/k.pub", "the commit", 6},
		{[]string{"commit", "--no-gpg-sign", "-m", "x"}, ssh, false, "", "", 0},
		{[]string{"commit", "-m", "x"}, map[string]string{"gpg.format": "openpgp", "user.signingkey": "ABCD", "commit.gpgsign": "true"}, false, "", "", 0},
		{[]string{"commit", "-m", "x"}, map[string]string{"gpg.format": "ssh", "user.signingkey": "/k.pub"}, false, "", "", 0},
		{[]string{"-C", "/r", "commit-tree", "abc", "-S", "-m", "x"}, map[string]string{"gpg.format": "ssh", "user.signingkey": "/k.pub"}, true, "/k.pub", "the commit", 2},
		{[]string{"commit", "-S/other.pub", "-m", "x"}, ssh, true, "/other.pub", "the commit", 0},
		{[]string{"-C", "/r", "tag", "-s", "-f", "delivery/pi1", "abc"}, ssh, true, "/k.pub", "the tag", 2},
		{[]string{"-C", "/r", "tag", "-d", "delivery/pi1"}, ssh, false, "", "", 2},
		{[]string{"-C", "/r", "push", "origin", "main"}, ssh, false, "", "", 2},
	} {
		globals, sub := gitCommand(c.args)
		signs, key, what := gitSigns(sub, c.conf)
		if len(globals) != c.globalsLen || signs != c.signs || key != c.key || what != c.what {
			t.Errorf("git %q: globals %q, signs %v with %q (%s); want %d globals, %v with %q (%s)",
				c.args, globals, signs, key, what, c.globalsLen, c.signs, c.key, c.what)
		}
	}
}

func TestASignedCommitWithASecurityKeySaysToTouchIt(t *testing.T) {
	pub := keyFile(t, skLine, false) + ".pub"
	conf := map[string]string{"gpg.format": "ssh", "user.signingkey": pub, "commit.gpgsign": "true"}
	f, _ := facts([]string{skLine}, nil, conf)
	out, hint := watch(t, f, "git", "-C", "/r", "commit", "-q", "-m", "x")
	if !strings.Contains(out, TouchNotice+", to sign the commit.") {
		t.Errorf("said:\n%s", out)
	}
	if h := hint(engine.Result{Code: 128, Stderr: "error: Signing file failed: agent refused operation"}); !strings.Contains(h, "touched in time") {
		t.Errorf("a failed signature hints %q", h)
	}
	if h := hint(engine.Result{}); h != "" {
		t.Errorf("a success hints %q", h)
	}
	// Not in the agent, and no handle beside it: it cannot sign.
	f, _ = facts([]string{softLine}, nil, conf)
	out, hint = watch(t, f, "git", "-C", "/r", "commit", "-q", "-m", "x")
	if !strings.Contains(out, "not in your agent") || !strings.Contains(out, "ssh-add -K") || strings.Contains(out, TouchNotice) {
		t.Errorf("said:\n%s", out)
	}
	if h := hint(engine.Result{Code: 128}); !strings.Contains(h, "ssh-add -K") {
		t.Errorf("hints %q", h)
	}
	// Its handle is beside it: ssh-keygen signs with that.
	conf["user.signingkey"] = keyFile(t, skLine, true) + ".pub"
	if out, _ = watch(t, f, "git", "commit", "-q"); !strings.Contains(out, TouchNotice) {
		t.Errorf("said:\n%s", out)
	}
	// A key given as its line.
	conf["user.signingkey"] = "key::" + skLine
	f, _ = facts([]string{skLine}, nil, conf)
	if out, _ = watch(t, f, "git", "commit", "-q"); !strings.Contains(out, TouchNotice) {
		t.Errorf("said:\n%s", out)
	}
}

func TestASignedCommitWithASoftwareKeySaysNothing(t *testing.T) {
	pub := keyFile(t, softLine, true) + ".pub"
	f, _ := facts([]string{softLine}, nil, map[string]string{"gpg.format": "ssh", "user.signingkey": pub, "commit.gpgsign": "true"})
	if out, hint := watch(t, f, "git", "commit", "-q"); out != "" || hint != nil {
		t.Errorf("said %q", out)
	}
}

func TestASignedRequestWithASecurityKeySaysToTouchIt(t *testing.T) {
	pub := keyFile(t, skLine, false) + ".pub"
	f, _ := facts([]string{skLine}, nil, nil)
	if out, _ := watch(t, f, "ssh-keygen", "-Y", "sign", "-n", "fleet-store", "-f", pub); !strings.Contains(out, TouchNotice+", to sign the request.") {
		t.Errorf("said %q", out)
	}
	if out, _ := watch(t, f, "ssh-keygen", "-Y", "verify", "-f", pub); out != "" {
		t.Errorf("a verification said %q", out)
	}
}

func TestOnlyRealRunsAreWatched(t *testing.T) {
	x, _, out := adminCtx(t, engine.Options{}, nil)
	if hint := watchSecurityKeys(x, engine.Spec{Name: "ssh", Args: []string{"support@pi1", "id"}}); hint != nil || out.Len() != 0 {
		t.Errorf("a fake run was watched: %q", out)
	}
}

func TestGitSigningConfigReadsTheRepositoryAndTheCommandLine(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	repo := t.TempDir()
	t.Setenv("GIT_CONFIG_GLOBAL", "/dev/null")
	t.Setenv("GIT_CONFIG_SYSTEM", "/dev/null")
	for _, args := range [][]string{{"init", "-q", repo}, {"-C", repo, "config", "gpg.format", "ssh"}, {"-C", repo, "config", "user.signingKey", "/k.pub"}} {
		if out, err := exec.Command("git", args...).CombinedOutput(); err != nil {
			t.Fatalf("git %q: %v: %s", args, err, out)
		}
	}
	conf := gitSigningConfig(engine.Spec{Name: "git"}, []string{"-C", repo, "-c", "commit.gpgSign=true"})
	if conf["gpg.format"] != "ssh" || conf["user.signingkey"] != "/k.pub" || conf["commit.gpgsign"] != "true" {
		t.Errorf("read %v", conf)
	}
}

// FIDODevices reads the devices fido2-token -L lists, on Linux and macOS.
func TestFIDODevices(t *testing.T) {
	list := "/dev/hidraw9: vendor=0x1050, product=0x0407 (Yubico YubiKey OTP+FIDO+CCID)\n" +
		"ioreg://4295291241: vendor=0x1050, product=0x0407 (Yubico YubiKey OTP+FIDO+CCID)\n\n"
	if got, want := FIDODevices(list), []string{"/dev/hidraw9", "ioreg://4295291241"}; !slices.Equal(got, want) {
		t.Errorf("FIDODevices = %q, want %q", got, want)
	}
	if got := FIDODevices("\n"); len(got) != 0 {
		t.Errorf("no devices listed, FIDODevices = %q", got)
	}
}
