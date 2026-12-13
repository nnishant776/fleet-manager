package fleetmgr

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/engine"
)

// A key on a security key (a FIDO2 key, type sk-…) signs only once it is
// touched: for a login, a signed commit or tag, or a signed request. The
// touch is asked for by the key blinking, which is easy to miss, so fleetmgr
// says so before each command that may need one, and after one that failed
// says what to try. A login through a connection the run shares already
// needs no touch, so it says nothing then; each signed commit needs one.
//
// fleetmgr never loads a key into your agent and never picks how long the
// agent keeps it: LoadHint says how you do.

func init() { engine.Watch(watchSecurityKeys) }

// TouchNotice starts what fleetmgr says before a command a security key may
// have to sign for.
const TouchNotice = "Touch your security key when it blinks"

// LoadHint says how to load the keys a security key holds into your agent.
const LoadHint = "To load the keys on your security key into your agent, run ssh-add -K, which asks for its PIN; " +
	"add -t and a time, such as -t 1h, for the agent to forget them after that."

// keyFacts is how the watcher learns about keys and connections; tests
// replace it.
type keyFacts struct {
	// agentKeys lists the public keys the agent at sock holds, one line each.
	agentKeys func(sock string) []string
	// shared says whether a shared connection to dest is open at path.
	shared func(path string, dest []string) bool
	// gitConfig is the signing configuration a git command runs with, its
	// keys in lower case.
	gitConfig func(s engine.Spec, globals []string) map[string]string
}

var realFacts = keyFacts{agentKeys: agentKeys, shared: sharedConnectionOpen, gitConfig: gitSigningConfig}

// watchSecurityKeys watches the commands of real runs only: a test's fake
// commands use no key.
func watchSecurityKeys(x *engine.Ctx, s engine.Spec) func(engine.Result) string {
	if _, real := x.Runner.(engine.Exec); !real {
		return nil
	}
	return securityKeyWatch(x, s, realFacts)
}

func securityKeyWatch(x *engine.Ctx, s engine.Spec, f keyFacts) func(engine.Result) string {
	switch filepath.Base(s.Name) {
	case "ssh":
		return watchLogin(x, s, f)
	case "git":
		return watchGitSigning(x, s, f)
	case "ssh-keygen":
		return watchRequestSigning(x, s, f)
	}
	return nil
}

// login is what an ssh command line says about the login it makes.
type login struct {
	dest           []string // the destination, with -l and -p if given: what -O check needs
	user, host     string
	controlPath    string
	identityAgent  string // "" for SSH_AUTH_SOCK
	identitiesOnly bool
	identityFiles  []string
}

// sshArgFlags are ssh's options that take an argument.
const sshArgFlags = "BbcDEeFIiJLlmOoPpQRSWw"

// parseLogin reads an ssh command line; ok is false for one that logs in
// nowhere, such as ssh -G or ssh -O exit.
func parseLogin(args []string) (l login, ok bool) {
	var port, user string
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			if i+1 < len(args) {
				l.host = args[i+1]
			}
			break
		}
		if !strings.HasPrefix(a, "-") || a == "-" {
			l.host = a
			break
		}
		for j := 1; j < len(a); j++ {
			c := a[j]
			if c == 'G' || c == 'V' {
				return l, false
			}
			if strings.IndexByte(sshArgFlags, c) < 0 {
				continue
			}
			v := a[j+1:]
			if v == "" && i+1 < len(args) {
				i++
				v = args[i]
			}
			switch c {
			case 'O', 'Q':
				return l, false
			case 'i':
				l.identityFiles = append(l.identityFiles, v)
			case 'S':
				l.controlPath = v
			case 'l':
				user = v
			case 'p':
				port = v
			case 'o':
				k, val, found := strings.Cut(v, "=")
				if !found {
					k, val, _ = strings.Cut(v, " ")
				}
				switch strings.ToLower(strings.TrimSpace(k)) {
				case "controlpath":
					l.controlPath = strings.TrimSpace(val)
				case "identityagent":
					l.identityAgent = strings.TrimSpace(val)
				case "identitiesonly":
					l.identitiesOnly = strings.EqualFold(strings.TrimSpace(val), "yes")
				case "identityfile":
					l.identityFiles = append(l.identityFiles, strings.TrimSpace(val))
				}
			}
			break
		}
	}
	if l.host == "" {
		return l, false
	}
	l.user = user
	if u, h, found := strings.Cut(l.host, "@"); found {
		l.user, l.host = u, h
	}
	if user != "" {
		l.dest = append(l.dest, "-l", user)
	}
	if port != "" {
		l.dest = append(l.dest, "-p", port)
	}
	dest := l.host
	if l.user != "" && user == "" {
		dest = l.user + "@" + l.host
	}
	l.dest = append(l.dest, dest)
	return l, true
}

func watchLogin(x *engine.Ctx, s engine.Spec, f keyFacts) func(engine.Result) string {
	l, ok := parseLogin(s.Args)
	if !ok {
		return nil
	}
	var types []string
	for _, file := range l.identityFiles {
		types = append(types, keyTypeOf(expandHome(file)))
	}
	if l.identityAgent != "none" && !(l.identitiesOnly && len(l.identityFiles) > 0) {
		for _, line := range f.agentKeys(agentSocket(s, l.identityAgent)) {
			types = append(types, firstField(line))
		}
	}
	if !anySecurityKey(types) {
		return nil
	}
	if l.controlPath != "" && l.controlPath != "none" && f.shared(l.controlPath, l.dest) {
		// It goes through the run's connection: nothing signs.
		return nil
	}
	who := l.host
	if l.user != "" {
		who = l.user + "@" + l.host
	}
	x.UI.Note(TouchNotice + ", to log in as " + who + ".")
	return func(r engine.Result) string {
		if r.Code != 255 || !signingTrouble(r.Stderr) {
			return ""
		}
		return "If your security key did not blink, or was not touched in time, run this again. " + LoadHint
	}
}

// signingTrouble is ssh's or ssh-keygen's word that a key did not sign, or
// was not let in.
func signingTrouble(stderr string) bool {
	for _, s := range []string{"Permission denied", "sign_and_send_pubkey", "agent refused operation",
		"device not found", "Couldn't sign", "Signing", "signing failed", "FIDO", "security key"} {
		if strings.Contains(stderr, s) {
			return true
		}
	}
	return false
}

// gitSigners are the git commands that make a commit, which commit.gpgSign
// signs.
var gitSigners = map[string]bool{"commit": true, "commit-tree": true, "merge": true, "rebase": true,
	"cherry-pick": true, "revert": true, "am": true, "pull": true}

// gitCommand splits a git command line into its global options (-C, -c)
// and its subcommand with what follows.
func gitCommand(args []string) (globals, sub []string) {
	for i := 0; i < len(args); i++ {
		switch a := args[i]; {
		case (a == "-C" || a == "-c") && i+1 < len(args):
			globals = append(globals, a, args[i+1])
			i++
		case strings.HasPrefix(a, "-"):
			globals = append(globals, a)
		default:
			return globals, args[i:]
		}
	}
	return globals, nil
}

// gitSigns says whether a git command signs what it makes, and with which key
// if its options name one, given its configuration.
func gitSigns(sub []string, conf map[string]string) (signs bool, key, what string) {
	if len(sub) == 0 {
		return false, "", ""
	}
	name, opts := sub[0], sub[1:]
	switch {
	case name == "tag":
		what, signs = "the tag", truthy(conf["tag.gpgsign"])
		for i, o := range opts {
			switch {
			case o == "-d" || o == "--delete" || o == "-l" || o == "--list" || o == "-v" || o == "--verify":
				return false, "", ""
			case o == "-s" || o == "--sign":
				signs = true
			case o == "-u" && i+1 < len(opts):
				signs, key = true, opts[i+1]
			case strings.HasPrefix(o, "--local-user="):
				signs, key = true, strings.TrimPrefix(o, "--local-user=")
			case o == "--no-sign":
				signs = false
			}
		}
	case gitSigners[name]:
		what, signs = "the commit", truthy(conf["commit.gpgsign"])
		for _, o := range opts {
			switch {
			case o == "-S" || o == "--gpg-sign":
				signs = true
			case strings.HasPrefix(o, "--gpg-sign="):
				signs, key = true, strings.TrimPrefix(o, "--gpg-sign=")
			case strings.HasPrefix(o, "-S") && !strings.HasPrefix(o, "--"):
				signs, key = true, strings.TrimPrefix(o, "-S")
			case o == "--no-gpg-sign":
				signs = false
			}
		}
	default:
		return false, "", ""
	}
	if !signs || !strings.EqualFold(conf["gpg.format"], "ssh") {
		return false, "", ""
	}
	if key == "" {
		key = conf["user.signingkey"]
	}
	return key != "", key, what
}

func watchGitSigning(x *engine.Ctx, s engine.Spec, f keyFacts) func(engine.Result) string {
	globals, sub := gitCommand(s.Args)
	if len(sub) == 0 || (sub[0] != "tag" && !gitSigners[sub[0]]) {
		return nil
	}
	signs, key, what := gitSigns(sub, f.gitConfig(s, globals))
	if !signs {
		return nil
	}
	return watchSigning(x, s, f, key, what)
}

// watchRequestSigning watches ssh-keygen -Y sign, which fleetmgr deliver
// signs its requests to a store with.
func watchRequestSigning(x *engine.Ctx, s engine.Spec, f keyFacts) func(engine.Result) string {
	signs, key := false, ""
	for i, a := range s.Args {
		if a == "-Y" && i+1 < len(s.Args) && s.Args[i+1] == "sign" {
			signs = true
		}
		if a == "-f" && i+1 < len(s.Args) {
			key = s.Args[i+1]
		}
	}
	if !signs || key == "" {
		return nil
	}
	return watchSigning(x, s, f, key, "the request")
}

// watchSigning speaks for a signature by key, a public key line (key::…),
// or a key file or its .pub, if it is on a security key.
func watchSigning(x *engine.Ctx, s engine.Spec, f keyFacts, key, what string) func(engine.Result) string {
	line, file := "", ""
	if l, ok := strings.CutPrefix(key, "key::"); ok {
		line = l
	} else {
		file = expandHome(key)
		line = pubKeyLine(file)
	}
	if !isSecurityKey(firstField(line)) {
		return nil
	}
	// Signed with the key's own file (a security key's handle) where there is
	// one, as ssh-keygen does given the .pub beside it, else through the agent.
	loaded := file != "" && fileExistsHere(strings.TrimSuffix(file, ".pub"))
	for _, held := range f.agentKeys(agentSocket(s, "")) {
		if sameKey(held, line) {
			loaded = true
		}
	}
	if !loaded {
		x.UI.Note("The key that signs " + what + " is on a security key, and not in your agent. " + LoadHint)
	} else {
		x.UI.Note(TouchNotice + ", to sign " + what + ".")
	}
	return func(r engine.Result) string {
		if r.Code == 0 {
			return ""
		}
		if loaded {
			return "If your security key did not blink, or was not touched in time, run this again. " + LoadHint
		}
		return LoadHint
	}
}

// keyTypeOf is the type of the key in a key file, from its .pub, or "".
func keyTypeOf(file string) string { return firstField(pubKeyLine(file)) }

// pubKeyLine is the public key line for a key file: the file itself if it
// is the .pub, else the .pub beside it, or "".
func pubKeyLine(file string) string {
	if file == "" {
		return ""
	}
	for _, p := range []string{file, file + ".pub"} {
		if !strings.HasSuffix(p, ".pub") {
			continue
		}
		if b, err := os.ReadFile(p); err == nil {
			return strings.TrimSpace(string(b))
		}
	}
	return ""
}

// isSecurityKey says whether a key type is one a security key holds, such
// as sk-ssh-ed25519@openssh.com, or its certificate.
func isSecurityKey(keyType string) bool { return strings.HasPrefix(keyType, "sk-") }

func anySecurityKey(types []string) bool {
	for _, t := range types {
		if isSecurityKey(t) {
			return true
		}
	}
	return false
}

// sameKey compares two public key lines by type and key, not comment.
func sameKey(a, b string) bool {
	fa, fb := strings.Fields(a), strings.Fields(b)
	return len(fa) >= 2 && len(fb) >= 2 && fa[0] == fb[0] && fa[1] == fb[1]
}

func firstField(s string) string {
	if f := strings.Fields(s); len(f) > 0 {
		return f[0]
	}
	return ""
}

func truthy(v string) bool {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "true", "yes", "on", "1":
		return true
	}
	return false
}

func expandHome(p string) string {
	if rest, ok := strings.CutPrefix(p, "~/"); ok {
		if home, err := os.UserHomeDir(); err == nil {
			return filepath.Join(home, rest)
		}
	}
	return p
}

func fileExistsHere(p string) bool { _, err := os.Stat(p); return err == nil }

// agentSocket is the agent a command uses: IdentityAgent's, if it names
// one, else SSH_AUTH_SOCK as the command gets it.
func agentSocket(s engine.Spec, identityAgent string) string {
	switch {
	case identityAgent == "none":
		return ""
	case identityAgent != "" && identityAgent != "SSH_AUTH_SOCK":
		return expandHome(os.ExpandEnv(identityAgent))
	}
	sock := os.Getenv("SSH_AUTH_SOCK")
	for _, kv := range s.Env {
		if v, ok := strings.CutPrefix(kv, "SSH_AUTH_SOCK="); ok {
			sock = v
		}
	}
	return sock
}

// quickly is a context for the watcher's own small commands, which must
// never hold a run up.
func quickly() (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), 3*time.Second)
}

// agentKeys lists the keys the agent at sock holds: ssh-add -L.
func agentKeys(sock string) []string {
	if sock == "" {
		return nil
	}
	ctx, cancel := quickly()
	defer cancel()
	cmd := exec.CommandContext(ctx, "ssh-add", "-L")
	cmd.Env = append(os.Environ(), "SSH_AUTH_SOCK="+sock)
	out, err := cmd.Output()
	if err != nil {
		return nil
	}
	return strings.Split(strings.TrimSpace(string(out)), "\n")
}

// sharedConnectionOpen asks ssh whether a shared connection is open: ssh -O
// check.
func sharedConnectionOpen(path string, dest []string) bool {
	ctx, cancel := quickly()
	defer cancel()
	args := append([]string{"-o", "ControlPath=" + path, "-O", "check"}, dest...)
	return exec.CommandContext(ctx, "ssh", args...).Run() == nil
}

// gitSigningConfig reads the configuration a git command signs with, its
// -C and -c included.
func gitSigningConfig(s engine.Spec, globals []string) map[string]string {
	ctx, cancel := quickly()
	defer cancel()
	args := append(append([]string{}, globals...), "config", "--get-regexp",
		`^(commit\.gpgsign|tag\.gpgsign|gpg\.format|user\.signingkey)$`)
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = s.Dir
	cmd.Env = append(os.Environ(), s.Env...)
	out, _ := cmd.Output()
	conf := map[string]string{}
	for _, line := range strings.Split(string(out), "\n") {
		if k, v, ok := strings.Cut(line, " "); ok {
			conf[strings.ToLower(k)] = v
		}
	}
	return conf
}

// HidrawRoot is where Linux lists HID devices; tests replace it.
var HidrawRoot = "/sys/class/hidraw"

// fidoUsagePage is how a HID report descriptor says the device speaks FIDO:
// a Usage Page item with two bytes of data (0x06), page 0xF1D0, little-endian.
var fidoUsagePage = []byte{0x06, 0xD0, 0xF1}

// SecurityKeys lists the security keys plugged in, as the /dev/hidraw…
// devices libfido2 opens: those whose report descriptor has the FIDO usage
// page. Linux only; elsewhere it finds none.
func SecurityKeys() []string {
	entries, err := os.ReadDir(HidrawRoot)
	if err != nil {
		return nil
	}
	var devs []string
	for _, e := range entries {
		desc, err := os.ReadFile(filepath.Join(HidrawRoot, e.Name(), "device", "report_descriptor"))
		if err == nil && bytes.Contains(desc, fidoUsagePage) {
			devs = append(devs, "/dev/"+e.Name())
		}
	}
	return devs
}

// FIDODevices reads fido2-token -L: the path of each security key, as
// fido2-token -I takes it, which is what comes before ": " ("/dev/hidraw9:
// vendor=…" on Linux, "ioreg://…: vendor=…" on macOS).
func FIDODevices(list string) []string {
	var devs []string
	for _, line := range strings.Split(list, "\n") {
		if dev, _, ok := strings.Cut(strings.TrimSpace(line), ": "); ok && dev != "" {
			devs = append(devs, dev)
		}
	}
	return devs
}

// PINState reads fido2-token -I's options line: "set", "not set", or "" if
// the key has no PIN at all, or the line is not there.
func PINState(info string) string {
	for _, line := range strings.Split(info, "\n") {
		opts, ok := strings.CutPrefix(strings.TrimSpace(line), "options:")
		if !ok {
			continue
		}
		for _, o := range strings.Split(opts, ",") {
			switch strings.TrimSpace(o) {
			case "clientPin":
				return "set"
			case "noclientPin":
				return "not set"
			}
		}
	}
	return ""
}

// CanUseSecurityKeys reads ssh -Q key: whether this ssh can use keys on a
// security key, which needs it built with FIDO2.
func CanUseSecurityKeys(sshQueryKey string) bool {
	for _, t := range strings.Fields(sshQueryKey) {
		if t == "sk-ssh-ed25519@openssh.com" {
			return true
		}
	}
	return false
}

// HeldOnSecurityKeys counts the keys on a security key among an agent's
// keys (ssh-add -L).
func HeldOnSecurityKeys(agentKeys string) int {
	n := 0
	for _, line := range strings.Split(agentKeys, "\n") {
		if isSecurityKey(firstField(line)) {
			n++
		}
	}
	return n
}
