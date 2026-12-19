package flows

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/engine"
)

const (
	supportOldBlob   = "AAAAC3NzaC1lZDI1NTE5AAAAIDYfq6PvnXB6IQ0y6I5nXffa22bdHVTyPfk/+GZQjKSW"
	supportOldFP     = "SHA256:QN9TH5WZ+2bge38BBh7KaiLfLnQPDvt/hp79cBNv1x4"
	supportLoginBlob = "AAAAC3NzaC1lZDI1NTE5AAAAIAwTT90krbmN+dymDVHBKyrMjDdkqYe86aQ6YEPhrUgB"
	supportNewLine   = `from="192.0.2.0/24" ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIAaJ2zd1Tv4i10L7o8kJBLT2upzNnBOJc13FgTh09Azx fleet`
)

var skLine = "sk-ssh-ed25519@openssh.com " +
	base64.StdEncoding.EncodeToString([]byte("\x00\x00\x00\x1ask-ssh-ed25519@openssh.com test key material")) + " fleet support"

// fakeSupport answers ssh as a host whose support account takes the keys
// accepts returns, the way ssh -v reports which keys it offered and which
// the host accepted; and ssh-add -L as an agent that holds, call by call,
// what agent lists (the last answer repeats; "" holds nothing).
type fakeSupport struct {
	accepts func() []string
	usual   string // the key your usual login offers
	config  string // a key your SSH settings offer besides -i, if any
	agent   []string
	asked   int
	// fidoList and fidoInfo answer fido2-token -L and -I DEV; left empty,
	// gitFacts answers with one security key that has a PIN.
	fidoList string
	fidoInfo map[string]string
}

func (self *fakeSupport) respond(s engine.Spec) (engine.Result, error, bool) {
	switch s.Name {
	case "fido2-token":
		switch {
		case s.Args[0] == "-L" && self.fidoList != "":
			return engine.Result{Stdout: self.fidoList}, nil, true
		case s.Args[0] == "-I" && self.fidoInfo != nil:
			return engine.Result{Stdout: self.fidoInfo[s.Args[1]]}, nil, true
		}
		return engine.Result{}, nil, false
	case "ssh-add":
		out := ""
		if len(self.agent) > 0 {
			out = self.agent[min(self.asked, len(self.agent)-1)]
		}
		self.asked++
		if out == "" {
			return engine.Result{Code: 1, Stdout: "The agent has no identities.\n"}, errors.New("exited with code 1"), true
		}
		return engine.Result{Stdout: out}, nil, true
	case "ssh":
	default:
		return engine.Result{}, nil, false
	}
	if slices.Contains(s.Args, "-O") || slices.Contains(s.Args, "-N") {
		return engine.Result{}, nil, true
	}
	var offered []string
	if i := slices.Index(s.Args, "-i"); i >= 0 {
		id := s.Args[i+1]
		if !strings.HasSuffix(id, ".pub") {
			id += ".pub"
		}
		b, err := os.ReadFile(id)
		if err != nil {
			return engine.Result{Code: 255, Stderr: "no such identity: " + id}, errors.New("exited with code 255"), true
		}
		offered = append(offered, strings.TrimSpace(string(b)))
	} else {
		offered = append(offered, self.usual)
	}
	if self.config != "" {
		offered = append(offered, self.config)
	}
	var stderr strings.Builder
	in := false
	for _, o := range offered {
		fp, _ := fingerprint(o)
		stderr.WriteString("debug1: Offering public key: k " + strings.Fields(o)[0] + " " + fp + " explicit\n")
		for _, a := range self.accepts() {
			if afp, _ := fingerprint(a); afp == fp {
				stderr.WriteString("debug1: Server accepts key: k " + strings.Fields(o)[0] + " " + fp + " explicit\n")
				in = true
				break
			}
		}
		if in {
			break
		}
	}
	if !in {
		stderr.WriteString("support@laptop1: Permission denied (publickey).\n")
		return engine.Result{Code: 255, Stderr: stderr.String()}, errors.New("exited with code 255"), true
	}
	res := engine.Result{Stderr: stderr.String()}
	if s.Args[len(s.Args)-1] == "sudo -n id -u" {
		res.Stdout = "0\n"
	}
	return res, nil, true
}

// secretsKeys stands for support's login keys in its file on the host's
// secrets branch, which fleetmgr secrets user-keys changes, and which the
// host takes them from.
type secretsKeys struct{ lines []string }

func (self *secretsKeys) respond(s engine.Spec) (engine.Result, error, bool) {
	switch {
	case s.Name == "nix" && strings.HasSuffix(strings.Join(s.Args, " "), "conf.fleet.support.keysFromSecrets"):
		return engine.Result{Stdout: "true"}, nil, true
	case s.Name != "fleetmgr" || len(s.Args) < 2 || s.Args[1] != "user-keys":
		return engine.Result{}, nil, false
	}
	for i := 0; i+1 < len(s.Args); i++ {
		b, _ := os.ReadFile(s.Args[i+1])
		line := strings.TrimSpace(string(b))
		switch s.Args[i] {
		case "--add-authorized-keys":
			self.lines = append(self.lines, line)
		case "--remove-authorized-keys":
			fp, _ := fingerprint(line)
			left := slices.DeleteFunc(slices.Clone(self.lines), func(l string) bool { f, _ := fingerprint(l); return f == fp })
			if len(left) == 0 {
				return engine.Result{Code: 1}, errors.New("its file would hold no login keys"), true
			}
			self.lines = left
		}
	}
	return engine.Result{}, nil, true
}

// secretsCtx is a run against a host that takes support's keys from its
// secrets; keygen, if not nil, stands for ssh-keygen.
func secretsCtx(host *fakeSupport, keys *secretsKeys, keygen func(engine.Spec)) (*engine.Ctx, *engine.Fake, *bytes.Buffer) {
	return newFakeCtx(func(s engine.Spec) (engine.Result, error) {
		if res, err, ok := host.respond(s); ok {
			return res, err
		}
		if res, err, ok := keys.respond(s); ok {
			return res, err
		}
		if s.Name == "ssh-keygen" && keygen != nil {
			keygen(s)
		}
		return engine.Result{}, nil
	})
}

func writePub(t *testing.T, file, line string) {
	t.Helper()
	if err := os.WriteFile(file, []byte(line+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
}

// On a host whose folder lists support's keys, the new key is added there,
// committed, pushed and published before the host syncs with the old key,
// and the old one is taken out only once the new one logs in.
func TestSupportKeyRotationInOrder(t *testing.T) {
	def := "{ ... }:\n{\n  conf.fleet.support.sshKeys = [\n    \"ssh-ed25519 " + supportOldBlob + " admin@old\"\n  ];\n}\n"
	var e *hostSetEnv
	listed := func() []string {
		d := e.read("default.nix")
		var items []string
		if strings.Contains(d, supportOldBlob) {
			items = append(items, "ssh-ed25519 "+supportOldBlob+" admin@old")
		}
		if strings.Contains(d, "IAaJ2zd1Tv4i10L7o8kJBLT2upzNnBOJc13FgTh09Azx") {
			items = append(items, supportNewLine)
		}
		return items
	}
	e = newHostSetEnv(t, def, func(string, string) optionInfo {
		v, _ := json.Marshal(listed())
		return optionInfo{Exists: true, Type: "listOf", Elem: "str", Prio: 100, Files: []string{"config/hosts/laptop1/default.nix"},
			Defined: true, HasValue: true, Value: v}
	})
	dir := t.TempDir()
	oldKey, newKey := filepath.Join(dir, "old"), filepath.Join(dir, "new")
	writePub(t, oldKey+".pub", "ssh-ed25519 "+supportOldBlob+" admin@laptop")
	if err := os.WriteFile(oldKey, []byte("private\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	host := &fakeSupport{accepts: listed}
	x, fake, out := newFakeCtx(func(s engine.Spec) (engine.Result, error) {
		args := strings.Join(s.Args, " ")
		if res, err, ok := host.respond(s); ok {
			return res, err
		}
		switch {
		case s.Name == "ssh-keygen":
			keygenPair(s)
			return engine.Result{}, nil
		case s.Name == "nix" && strings.HasSuffix(args, "conf.fleet.support.keysFromSecrets"):
			return engine.Result{Stdout: "false"}, nil
		case s.Name == "nix" && strings.Contains(args, "c.config.conf.fleet.delivery or null"):
			return engine.Result{Stdout: `{"laptop1":null}`}, nil
		}
		return e.respond(s)
	})
	err := engine.RunWith(x, SupportKeyRotate, map[string]string{
		"host": "laptop1", "flake": e.inv, "old-key": oldKey, "new-key": newKey, "from": "192.0.2.0/24",
	})
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	inOrder(t, fake,
		"-i "+oldKey+" support@laptop1 'sudo -n id -u'",
		"ssh-keygen -t ed25519-sk -O resident -O application=ssh:fleet-support",
		"commit -q -m 'feat(hosts): laptop1, a new support key'",
		"push origin HEAD:refs/heads/main",
		"-i "+oldKey+" support@laptop1 'sudo -n systemctl start config-auto-update'",
		"-i "+newKey+" support@laptop1 'sudo -n id -u'",
		"commit -q -m 'feat(hosts): laptop1, a support key removed'",
		"push origin HEAD:refs/heads/main",
		"-i "+newKey+" support@laptop1 'sudo -n systemctl start config-auto-update'",
		"-i "+newKey+" support@laptop1 'sudo -n id -u'",
		"-i "+oldKey+".pub support@laptop1 true",
	)
	if ranAny(fake, "verify-required") {
		t.Error("the hardware key asks for its PIN on every login, which fleetmgr's logins cannot give")
	}
	for _, s := range fake.Ran {
		if s.Name == "ssh" && slices.Contains(s.Args, "-i") && !(slices.Contains(s.Args, "IdentitiesOnly=yes") && slices.Contains(s.Args, "-v")) {
			t.Errorf("a key's login offers other agent keys, or cannot tell which key got in: %s", s)
		}
	}
	d := e.read("default.nix")
	if strings.Contains(d, supportOldBlob) || !strings.Contains(d, `"from=\"192.0.2.0/24\" ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIAaJ2zd1Tv4i10L7o8kJBLT2upzNnBOJc13FgTh09Azx fleet"`) {
		t.Errorf("default.nix:\n%s", d)
	}
	if !strings.Contains(out.String(), "✓ the host refuses "+oldKey+".pub") {
		t.Errorf("output:\n%s", out)
	}
}

// The last key of conf.fleet.support.sshKeys is never taken out.
func TestSupportKeyRemoveRefusesTheLastListedKey(t *testing.T) {
	def := "{ ... }:\n{\n  conf.fleet.support.sshKeys = [\n    \"ssh-ed25519 " + supportOldBlob + " admin@old\"\n  ];\n}\n"
	e := newHostSetEnv(t, def, func(string, string) optionInfo {
		v, _ := json.Marshal([]string{"ssh-ed25519 " + supportOldBlob + " admin@old"})
		return optionInfo{Exists: true, Type: "listOf", Elem: "str", Prio: 100, Files: []string{"config/hosts/laptop1/default.nix"},
			Defined: true, HasValue: true, Value: v}
	})
	dir := t.TempDir()
	oldKey, login := filepath.Join(dir, "old.pub"), filepath.Join(dir, "login.pub")
	writePub(t, oldKey, "ssh-ed25519 "+supportOldBlob+" admin@laptop")
	writePub(t, login, "ssh-ed25519 "+supportLoginBlob+" me@laptop")
	// The login key gets in, from wherever the host takes it.
	host := &fakeSupport{accepts: func() []string { return []string{"ssh-ed25519 " + supportOldBlob, "ssh-ed25519 " + supportLoginBlob} }}
	x, fake, out := newFakeCtx(func(s engine.Spec) (engine.Result, error) {
		if res, err, ok := host.respond(s); ok {
			return res, err
		}
		if s.Name == "nix" && strings.HasSuffix(strings.Join(s.Args, " "), "conf.fleet.support.keysFromSecrets") {
			return engine.Result{Stdout: "false"}, nil
		}
		return e.respond(s)
	})
	err := engine.RunWith(x, SupportKeyRemove, map[string]string{"host": "laptop1", "flake": e.inv, "key": oldKey, "login-key": login})
	if err == nil || !strings.Contains(out.String(), "it is the last key in conf.fleet.support.sshKeys") {
		t.Fatalf("err %v\n%s", err, out)
	}
	if ranAny(fake, "commit -q") || !strings.Contains(e.read("default.nix"), supportOldBlob) {
		t.Errorf("the last key was taken out:\n%s", e.read("default.nix"))
	}
}

// A hardware key: made with no verify-required, tested from its handle file,
// then, once you have loaded it into your agent yourself, tested from there,
// and only then is the handle file deleted. fleetmgr runs ssh-add only to
// list what your agent holds.
func TestSupportKeyAddHardwareLoadsThenDeletesTheHandle(t *testing.T) {
	dir := t.TempDir()
	key := filepath.Join(dir, "yubikey")
	keys := &secretsKeys{lines: []string{"ssh-ed25519 " + supportOldBlob + " admin@old"}}
	host := &fakeSupport{accepts: func() []string { return keys.lines }, usual: "ssh-ed25519 " + supportOldBlob, agent: []string{"", skLine + "\n"}}
	x, fake, out := secretsCtx(host, keys, func(engine.Spec) {
		writePub(t, key+".pub", skLine)
		if err := os.WriteFile(key, []byte("-----BEGIN OPENSSH PRIVATE KEY-----\nhandle\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	})
	if err := engine.RunWith(x, SupportKeyAdd, map[string]string{"host": "laptop1", "flake": "/inv", "repo": dir, "recovery": "", "key": key}); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	inOrder(t, fake,
		"support@laptop1 'sudo -n id -u'",
		"ssh-keygen -t ed25519-sk -O resident -O application=ssh:fleet-support -C 'fleet support' -f "+key,
		"secrets user-keys support laptop1 --add-authorized-keys",
		"sudo -n systemctl start config-auto-update",
		"-o IdentityAgent=none -o BatchMode=no",
		"-i "+key+" support@laptop1 'sudo -n id -u'",
		"ssh-add -L",
		"ssh-add -L",
		"-i "+key+".pub support@laptop1 'sudo -n id -u'",
	)
	for _, s := range fake.Ran {
		if s.Name == "ssh-add" && !slices.Equal(s.Args, []string{"-L"}) {
			t.Errorf("fleetmgr loaded a key itself: %s", s)
		}
	}
	if ranAny(fake, "verify-required") {
		t.Error("the key asks for the PIN on every login")
	}
	if fileExists(key) || !fileExists(key+".pub") {
		t.Errorf("the handle file should be gone and the .pub kept: handle %v, pub %v\n%s", fileExists(key), fileExists(key+".pub"), out)
	}
	for _, want := range []string{"ssh-add -K", "deleted " + key, "ssh-keygen -K fetches"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	if !slices.ContainsFunc(keys.lines, func(l string) bool { return strings.HasPrefix(l, "sk-ssh-ed25519@openssh.com") }) {
		t.Errorf("support's keys: %q", keys.lines)
	}
}

// If your agent does not hold the key, the handle file stays, and the run
// says why it matters.
func TestSupportKeyAddKeepsTheHandleUntilTheAgentHoldsTheKey(t *testing.T) {
	dir := t.TempDir()
	key := filepath.Join(dir, "yubikey")
	writePub(t, key+".pub", skLine)
	if err := os.WriteFile(key, []byte("handle\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	keys := &secretsKeys{lines: []string{"ssh-ed25519 " + supportOldBlob}}
	host := &fakeSupport{accepts: func() []string { return keys.lines }, usual: "ssh-ed25519 " + supportOldBlob}
	x, fake, out := secretsCtx(host, keys, nil)
	if err := engine.RunWith(x, SupportKeyAdd, map[string]string{"host": "laptop1", "flake": "/inv", "repo": dir, "recovery": "", "key": key}); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if ranAny(fake, "ssh-keygen") {
		t.Error("a key that is there was made again")
	}
	if !fileExists(key) || !strings.Contains(out.String(), "stays: with the security key and a touch it opens support without the PIN") {
		t.Errorf("the handle file should stay, and the run say why:\n%s", out)
	}
}

// A new key the host refuses fails its test, even when your SSH settings
// offer a key that gets in: the test checks which key the host accepted.
func TestSupportKeyTestSeesWhichKeyGotIn(t *testing.T) {
	dir := t.TempDir()
	key, old := filepath.Join(dir, "backup"), filepath.Join(dir, "old")
	writePub(t, old+".pub", "ssh-ed25519 "+supportOldBlob)
	keys := &secretsKeys{lines: []string{"ssh-ed25519 " + supportOldBlob}}
	// The host never takes the new key; your SSH settings name the old one.
	host := &fakeSupport{accepts: func() []string { return []string{"ssh-ed25519 " + supportOldBlob} }, config: "ssh-ed25519 " + supportOldBlob}
	x, fake, out := secretsCtx(host, keys, func(s engine.Spec) { keygen(s) })
	err := engine.RunWith(x, SupportKeyRotate, map[string]string{"host": "laptop1", "flake": "/inv", "repo": dir, "recovery": "",
		"old-key": old, "new-key": key, "kind": "software"})
	if err == nil || !strings.Contains(out.String(), "the host let support in with another key ("+supportOldFP+"), not "+key) {
		t.Fatalf("err %v\n%s", err, out)
	}
	if ranAny(fake, "--remove-authorized-keys") {
		t.Error("the old key was removed although the new one was not proven")
	}
	inOrder(t, fake, "ssh-keygen -t ed25519 -a 100 -C 'fleet support' -f "+key)
}

// Removal: another key you keep must let support in, before and after; then
// the removed key must be refused.
func TestSupportKeyRemoveInOrder(t *testing.T) {
	dir := t.TempDir()
	old, login := filepath.Join(dir, "old.pub"), filepath.Join(dir, "login.pub")
	writePub(t, old, "ssh-ed25519 "+supportOldBlob+" admin@old")
	writePub(t, login, "ssh-ed25519 "+supportLoginBlob+" me@laptop")
	keys := &secretsKeys{lines: []string{"ssh-ed25519 " + supportOldBlob + " admin@old", "ssh-ed25519 " + supportLoginBlob + " me@laptop"}}
	host := &fakeSupport{accepts: func() []string { return keys.lines }}
	x, fake, out := secretsCtx(host, keys, nil)
	if err := engine.RunWith(x, SupportKeyRemove, map[string]string{"host": "laptop1", "flake": "/inv", "repo": dir, "recovery": "",
		"key": old, "login-key": login}); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	inOrder(t, fake,
		"-i "+login+" support@laptop1 'sudo -n id -u'",
		"secrets user-keys support laptop1 --remove-authorized-keys "+old,
		"-i "+login+" support@laptop1 'sudo -n systemctl start config-auto-update'",
		"-i "+login+" support@laptop1 'sudo -n id -u'",
		"-o IdentityAgent=none -o BatchMode=yes -i "+old+" support@laptop1 true",
	)
	if len(keys.lines) != 1 || !strings.Contains(keys.lines[0], supportLoginBlob) {
		t.Errorf("support's keys: %q", keys.lines)
	}
	if !strings.Contains(out.String(), "✓ the host refuses "+old) {
		t.Errorf("output:\n%s", out)
	}
}

// The key to remove is never the only way in: not as the login key, and
// not as the key your usual login gets in with.
func TestSupportKeyRemoveNeedsAnotherWayIn(t *testing.T) {
	dir := t.TempDir()
	old := filepath.Join(dir, "old.pub")
	writePub(t, old, "ssh-ed25519 "+supportOldBlob)
	for name, inputs := range map[string]map[string]string{
		"login key": {"login-key": old},
		"usual":     {},
	} {
		t.Run(name, func(t *testing.T) {
			keys := &secretsKeys{lines: []string{"ssh-ed25519 " + supportOldBlob}}
			host := &fakeSupport{accepts: func() []string { return keys.lines }, usual: "ssh-ed25519 " + supportOldBlob}
			x, fake, out := secretsCtx(host, keys, nil)
			in := map[string]string{"host": "laptop1", "flake": "/inv", "repo": dir, "recovery": "", "key": old}
			for k, v := range inputs {
				in[k] = v
			}
			err := engine.RunWith(x, SupportKeyRemove, in)
			if err == nil || ranAny(fake, "user-keys") {
				t.Fatalf("the only way in was removed: err %v\n%s", err, out)
			}
			if !strings.Contains(out.String(), "is the key to remove") && !strings.Contains(out.String(), "the only key that let support in is the one to remove") {
				t.Errorf("output:\n%s", out)
			}
		})
	}
}

// The removed key is refused only if ssh offered it, and the host did not
// accept it.
func TestRefusedNeedsTheKeyOffered(t *testing.T) {
	lines := "debug1: Offering public key: /k ED25519 SHA256:aaa explicit\n" +
		"debug1: Server accepts key: /other ED25519 SHA256:bbb explicit\n"
	if got := sshKeyLines(lines, "Offering public key: "); !slices.Equal(got, []string{"SHA256:aaa"}) {
		t.Errorf("offered: %q", got)
	}
	if got := lastAccepted(lines); got != "SHA256:bbb" {
		t.Errorf("accepted: %q", got)
	}
	if lastAccepted("Permission denied (publickey).") != "" {
		t.Error("a refused login named a key")
	}
}

// fingerprint agrees with ssh-keygen -l, with or without options before the
// key.
func TestFingerprintAgreesWithSSHKeygen(t *testing.T) {
	for _, line := range []string{
		"ssh-ed25519 " + supportOldBlob,
		`from="192.0.2.0/24",no-pty ssh-ed25519 ` + supportOldBlob + " admin@old",
	} {
		if got, err := fingerprint(line); err != nil || got != supportOldFP {
			t.Errorf("fingerprint(%q) = %q, %v", line, got, err)
		}
	}
	if _, err := fingerprint("not a key"); err == nil {
		t.Error("a line with no key had a fingerprint")
	}
}

// Each kind of key is made the way the plan says: a hardware key resident,
// touch only; software and post-quantum keys with a passphrase asked.
func TestKeygenArgs(t *testing.T) {
	for kind, want := range map[string]string{
		"hardware": "-t ed25519-sk -O resident -O application=ssh:fleet-support -C fleet support -f k",
		"software": "-t ed25519 -a 100 -C fleet support -f k",
		"pq":       "-t mldsa44-ed25519 -a 100 -C fleet support -f k",
	} {
		if got := strings.Join(keygenArgs(kind, "k"), " "); got != want {
			t.Errorf("%s: %s", kind, got)
		}
	}
}

// keygenPair is keygen that leaves the private half too, as ssh-keygen does.
func keygenPair(s engine.Spec) {
	keygen(s)
	if i := slices.Index(s.Args, "-f"); i >= 0 && i+1 < len(s.Args) {
		_ = os.WriteFile(s.Args[i+1], []byte("private\n"), 0o600)
	}
}

// What fido2-token says of a YubiKey: -L, and -I's options line with and
// without a PIN set.
const (
	fidoListOne = "/dev/hidraw0: vendor=0x1050, product=0x0407 (Yubico YubiKey OTP+FIDO+CCID)\n"
	fidoListTwo = fidoListOne + "/dev/hidraw1: vendor=0x1050, product=0x0407 (Yubico YubiKey OTP+FIDO+CCID)\n"
	fidoPINSet  = "options: rk, up, noplat, noalwaysUv, credMgmt, authnrCfg, clientPin, largeBlobs, pinUvAuthToken\n"
	fidoNoPIN   = "options: rk, up, noplat, noalwaysUv, credMgmt, authnrCfg, noclientPin, largeBlobs, pinUvAuthToken\n"
)

// A hardware key is made only on a security key with a FIDO2 PIN: without
// one, nothing guards loading the key but holding the security key. Every
// security key plugged in must have one, since making the key uses whichever
// is touched; none plugged in, or no fido2-token to ask, is refused too.
func TestHardwareKeyNeedsAPIN(t *testing.T) {
	for _, c := range []struct {
		name   string
		flow   *engine.Flow
		list   string
		info   map[string]string
		noTool bool
		dryRun bool
		want   []string // in the output; none: it goes on and makes the key
	}{
		{name: "PIN set", flow: SupportKeyAdd},
		{name: "PIN set, rotate", flow: SupportKeyRotate},
		{name: "no PIN", flow: SupportKeyAdd, info: map[string]string{"/dev/hidraw0": fidoNoPIN},
			want: []string{"the security key at /dev/hidraw0 has no FIDO2 PIN", "ykman fido access change-pin", "fido2-token -S /dev/hidraw0"}},
		{name: "no PIN, rotate", flow: SupportKeyRotate, info: map[string]string{"/dev/hidraw0": fidoNoPIN},
			want: []string{"the security key at /dev/hidraw0 has no FIDO2 PIN"}},
		{name: "none plugged in", flow: SupportKeyAdd, list: "\n", want: []string{"no security key is plugged in: plug in the security key"}},
		{name: "no fido2-token", flow: SupportKeyAdd, noTool: true, want: []string{"fido2-token is not on PATH", "install libfido2"}},
		{name: "two, one without a PIN", flow: SupportKeyAdd, list: fidoListTwo,
			info: map[string]string{"/dev/hidraw0": fidoPINSet, "/dev/hidraw1": fidoNoPIN},
			want: []string{"the security key at /dev/hidraw1 has no FIDO2 PIN", "plug in only the one to use"}},
		{name: "says nothing of a PIN", flow: SupportKeyAdd, info: map[string]string{"/dev/hidraw0": "aaguid: 0\n"},
			want: []string{"whether the security key at /dev/hidraw0 has a PIN is not known"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			key, old := filepath.Join(dir, "yubikey"), filepath.Join(dir, "old")
			writePub(t, old+".pub", "ssh-ed25519 "+supportOldBlob)
			keys := &secretsKeys{lines: []string{"ssh-ed25519 " + supportOldBlob}}
			host := &fakeSupport{accepts: func() []string { return keys.lines }, usual: "ssh-ed25519 " + supportOldBlob,
				fidoList: c.list, fidoInfo: c.info}
			x, fake, out := secretsCtx(host, keys, func(engine.Spec) { writePub(t, key+".pub", skLine) })
			if c.noTool {
				x.LookPath = func(tool string) (string, error) {
					if tool == "fido2-token" {
						return "", errors.New("not found")
					}
					return "/fake/bin/" + tool, nil
				}
			}
			in := map[string]string{"host": "laptop1", "flake": "/inv", "repo": dir, "recovery": "", "key": key, "kind": "hardware"}
			if c.flow == SupportKeyRotate {
				in = map[string]string{"host": "laptop1", "flake": "/inv", "repo": dir, "recovery": "", "old-key": old, "new-key": key, "kind": "hardware"}
			}
			err := engine.RunWith(x, c.flow, in)
			made := ranAny(fake, "ssh-keygen -t ed25519-sk")
			if len(c.want) == 0 {
				if !made || !strings.Contains(out.String(), "✓ the security key at /dev/hidraw0 has a PIN") {
					t.Fatalf("a security key with a PIN was refused: err %v\n%s", err, out)
				}
				return
			}
			if err == nil || made {
				t.Fatalf("the key was made: err %v\n%s", err, out)
			}
			for _, w := range c.want {
				if !strings.Contains(flatText(out.String()), w) {
					t.Errorf("output lacks %q:\n%s", w, out)
				}
			}
		})
	}
}

// A dry run says what it would check, and asks no security key.
func TestHardwareKeyPINCheckInADryRun(t *testing.T) {
	dir := t.TempDir()
	keys := &secretsKeys{lines: []string{"ssh-ed25519 " + supportOldBlob}}
	host := &fakeSupport{accepts: func() []string { return keys.lines }, usual: "ssh-ed25519 " + supportOldBlob}
	x, fake, out := secretsCtx(host, keys, nil)
	x.Options.DryRun = true
	_ = engine.RunWith(x, SupportKeyAdd, map[string]string{"host": "laptop1", "flake": "/inv", "repo": dir, "recovery": "", "key": filepath.Join(dir, "k"), "kind": "hardware"})
	if ranAny(fake, "fido2-token") || !strings.Contains(flatText(out.String()), "dry run: would list the security keys plugged in (fido2-token -L), and check each has a FIDO2 PIN") {
		t.Errorf("commands %q\n%s", fake.Commands(), out)
	}
}

// flatText joins the lines the output wraps.
func flatText(s string) string { return strings.Join(strings.Fields(s), " ") }
