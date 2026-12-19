package remote

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// The argument lists are pinned word for word: they are what runs, what a
// person reads, and what the runbooks show.
func TestLoginArgs(t *testing.T) {
	cases := []struct {
		name  string
		login Login
		want  []string
	}{
		{"a login through the run's connection", Login{To: "support@{{.address}}", Control: "{{.ssh_control}}"}, []string{
			"-o", "ForwardAgent=no", "-o", "BatchMode=yes", "-o", "ConnectTimeout=10",
			"-o", "ControlMaster=no", "-o", "ControlPath={{.ssh_control}}", "support@{{.address}}", "id -un"}},
		{"a login of its own", Login{To: "support@pi1"}, []string{
			"-o", "ForwardAgent=no", "-o", "BatchMode=yes", "-o", "ConnectTimeout=10",
			"-o", "ControlMaster=no", "-o", "ControlPath=none", "support@pi1", "id -un"}},
		{"the admin's login with one key", Login{To: "{{.admin}}@{{.address}}", Forward: "{{.admin_forward}}", Key: "{{.admin_key}}", Control: "{{.admin_control}}"}, []string{
			"-o", "ForwardAgent={{.admin_forward}}", "-o", "IdentitiesOnly=yes", "-o", "IdentityFile={{.admin_key}}",
			"-o", "BatchMode=yes", "-o", "ConnectTimeout=10",
			"-o", "ControlMaster=no", "-o", "ControlPath={{.admin_control}}", "{{.admin}}@{{.address}}", "id -un"}},
		{"a login with -v", Login{To: "support@pi1", Verbose: true}, []string{
			"-v", "-o", "ForwardAgent=no", "-o", "BatchMode=yes", "-o", "ConnectTimeout=10",
			"-o", "ControlMaster=no", "-o", "ControlPath=none", "support@pi1", "id -un"}},
		{"a quick look that gives up soon", Login{To: "support@pi1", Timeout: 5, Options: []string{"ServerAliveInterval=5", "ServerAliveCountMax=2"}}, []string{
			"-o", "ForwardAgent=no", "-o", "BatchMode=yes", "-o", "ConnectTimeout=5",
			"-o", "ServerAliveInterval=5", "-o", "ServerAliveCountMax=2",
			"-o", "ControlMaster=no", "-o", "ControlPath=none", "support@pi1", "id -un"}},
	}
	for _, c := range cases {
		if got := c.login.Args("id -un"); !slices.Equal(got, c.want) {
			t.Errorf("%s:\n got %q\nwant %q", c.name, got, c.want)
		}
	}
}

func TestKeyLoginArgs(t *testing.T) {
	base := []string{"-v", "-o", "ForwardAgent=no", "-o", "ConnectTimeout=10", "-o", "ControlMaster=no", "-o", "ControlPath=none",
		"-o", "IdentitiesOnly=yes", "-o", "PreferredAuthentications=publickey"}
	end := []string{"-i", "/k", "support@pi1", "true"}
	cases := []struct {
		name  string
		login KeyLogin
		mid   []string
	}{
		{"in batch mode", KeyLogin{To: "support@pi1", Key: "/k"}, []string{"-o", "BatchMode=yes"}},
		{"with no agent", KeyLogin{To: "support@pi1", Key: "/k", NoAgent: true}, []string{"-o", "IdentityAgent=none", "-o", "BatchMode=yes"}},
		{"asking on the terminal", KeyLogin{To: "support@pi1", Key: "/k", Ask: true}, []string{"-o", "BatchMode=no", "-o", "StrictHostKeyChecking=yes",
			"-o", "PasswordAuthentication=no", "-o", "KbdInteractiveAuthentication=no"}},
	}
	for _, c := range cases {
		want := slices.Concat(base, c.mid, end)
		if got := c.login.Args("true"); !slices.Equal(got, want) {
			t.Errorf("%s:\n got %q\nwant %q", c.name, got, want)
		}
	}
}

func TestAConnectionThatCannotEndWithItsProgramEndsWithinTheHour(t *testing.T) {
	linux := strings.Join(MasterArgs("/s", "support@pi1", true), " ")
	other := strings.Join(MasterArgs("/s", "support@pi1", false), " ")
	want := "-N -M -S /s -o ControlPersist=no -o ForwardAgent=no -o ClearAllForwardings=yes " +
		"-o BatchMode=yes -o ConnectTimeout=10 -o ServerAliveInterval=10 support@pi1"
	if linux != want {
		t.Errorf("on Linux:\n got %s\nwant %s", linux, want)
	}
	if strings.Contains(other, "-N") || !strings.HasPrefix(other, "-M -S /s -o RequestTTY=no ") ||
		!strings.HasSuffix(other, "support@pi1 exec sleep 3600") || !strings.Contains(other, "ControlPersist=no") {
		t.Errorf("elsewhere: %s", other)
	}
	withKey := MasterArgs("/s", "support@pi1", true, "-o", "IdentityFile=/k")
	if got := strings.Join(withKey[len(withKey)-3:], " "); got != "-o IdentityFile=/k support@pi1" {
		t.Errorf("the key's options go just before the destination: %q", withKey)
	}
}

func TestTheConnectionsDirectoryFitsASocketPath(t *testing.T) {
	long := filepath.Join(t.TempDir(), strings.Repeat("d", 60))
	if err := os.MkdirAll(long, 0o700); err != nil {
		t.Fatal(err)
	}
	// The temporary directory the test runs with, which is short enough.
	short, err := os.MkdirTemp("", "h-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(short)
	t.Setenv("TMPDIR", short)
	dir := ControlDir(long)
	defer os.RemoveAll(dir)
	if filepath.Dir(dir) != short {
		t.Errorf("made %s, want it in %s: a socket under %s would not fit", dir, short, long)
	}
	if n := len(Socket(dir, "support@a-rather-long-host-name.example.org")); n >= 100 {
		t.Errorf("a socket path would be %d bytes", n)
	}
}

func TestEachDestinationHasASocketOfItsOwn(t *testing.T) {
	a, b := Socket("/d", "support@pi1"), Socket("/d", "admin@pi1")
	if a == b || filepath.Dir(a) != "/d" || Socket("/d", "support@pi1") != a {
		t.Errorf("sockets %s and %s", a, b)
	}
}

func TestTroubleOf(t *testing.T) {
	cases := []struct {
		code   int
		stderr string
		want   Trouble
	}{
		{1, "Permission denied", NoTrouble},
		{255, "ssh: Could not resolve hostname pi1: Name or service not known", UnknownName},
		{255, "@ WARNING: REMOTE HOST IDENTIFICATION HAS CHANGED! @\nHost key verification failed.", ChangedKey},
		{255, "Host key verification failed.", UnknownKey},
		{255, "ssh: connect to host 192.0.2.7 port 22: Connection refused", Refused},
		{255, "ssh: connect to host 192.0.2.7 port 22: Connection timed out", NoAnswer},
		{255, "ssh: connect to host 192.0.2.7 port 22: No route to host", NoAnswer},
		{255, "ssh: connect to host 192.0.2.7 port 22: Network is unreachable", NoAnswer},
		{255, "support@192.0.2.7: Permission denied (publickey).", Denied},
		{255, "kex_exchange_identification: read: Connection reset by peer", NoTrouble},
	}
	for _, c := range cases {
		if got := TroubleOf(c.code, c.stderr); got != c.want {
			t.Errorf("TroubleOf(%d, %q) = %d, want %d", c.code, c.stderr, got, c.want)
		}
	}
}

func TestFacts(t *testing.T) {
	got := Facts("  boot_id=abc \nrevision= 1234\nnoise\nunit=a\nunit=b\n")
	want := map[string]string{"boot_id": "abc", "revision": "1234", "unit": "a\nb"}
	if len(got) != len(want) {
		t.Errorf("Facts = %q, want %q", got, want)
	}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("Facts[%s] = %q, want %q", k, got[k], v)
		}
	}
}

func TestHostName(t *testing.T) {
	if got := HostName("user support\nhostname 192.0.2.7\nport 22\n"); got != "192.0.2.7" {
		t.Errorf("HostName = %q", got)
	}
	if got := HostName("user support\nport 22\n"); got != "" {
		t.Errorf("HostName with none = %q", got)
	}
}

func TestExitArgs(t *testing.T) {
	want := []string{"-o", "ControlPath=/s", "-O", "exit", "support@pi1"}
	if got := ExitArgs("/s", "support@pi1"); !slices.Equal(got, want) {
		t.Errorf("ExitArgs = %q, want %q", got, want)
	}
}
