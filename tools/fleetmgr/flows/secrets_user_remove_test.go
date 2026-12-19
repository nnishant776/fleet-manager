package flows

import (
	"errors"
	"strings"
	"testing"

	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/engine"
)

// removeWorld is what the fakes answer a user-remove of users/<user>/pi1.yaml
// from: the host's definition, what the host runs, and its branch.
type removeWorld struct {
	listed      bool   // hosts/pi1.yaml lists the user
	noFile      bool   // host/pi1 holds no file of the user's
	keysFromSec bool   // support's keys come from the secrets
	declared    string // sops.secrets of the definition, as nix eval prints it
	systems     string // what the host says of its systems
	unreachable bool   // ssh fails
}

func (self *removeWorld) respond(s engine.Spec) (engine.Result, error) {
	args := strings.Join(s.Args, " ")
	switch s.Name {
	case "git":
		switch {
		case strings.Contains(args, "show") && strings.Contains(args, ":hosts/pi1.yaml"):
			var keys []string
			if self.listed {
				keys = append(keys, "users/olduser")
			}
			return engine.Result{Stdout: sopsFile("pi1", keys, "age1pq1hostrecipient", "age1recoveryrecipient")}, nil
		case strings.Contains(args, "cat-file -e"):
			if self.noFile {
				return engine.Result{Code: 1}, errors.New("exit 1")
			}
		}
	case "nix":
		switch {
		case strings.Contains(args, "conf.fleet.support"):
			return engine.Result{Stdout: `{"keysFromSecrets":` + map[bool]string{true: "true", false: "false"}[self.keysFromSec] + `,"user":"support"}`}, nil
		case strings.Contains(args, "config.sops.secrets"):
			if self.declared == "" {
				return engine.Result{Stdout: "{}"}, nil
			}
			return engine.Result{Stdout: self.declared}, nil
		}
	case "ssh":
		if self.unreachable {
			return engine.Result{Code: 255, Stderr: "ssh: connect to host pi1 port 22: Connection timed out"}, errors.New("exit 255")
		}
		if self.systems == "" {
			return engine.Result{Stdout: "no /run/current-system /nix/store/aaa-nixos-system\nno /nix/var/nix/profiles/system /nix/store/aaa-nixos-system\n"}, nil
		}
		return engine.Result{Stdout: self.systems}, nil
	}
	return engine.Result{}, nil
}

func runUserRemove(t *testing.T, w *removeWorld, user string) (error, *engine.Fake, string) {
	t.Helper()
	cacheRecovery(t)
	forgetTrusted(t)
	x, fake, out := newFakeCtx(w.respond)
	err := engine.RunWith(x, SecretsUserRemove, map[string]string{
		"repo": t.TempDir(), "user": user, "host": "pi1", "flake": "/no/such/flake",
	})
	return err, fake, out.String()
}

// removedNothing fails if the run made a worktree, removed, committed or pushed.
func removedNothing(t *testing.T, fake *engine.Fake) {
	t.Helper()
	for _, c := range fake.Commands() {
		if strings.HasPrefix(c, "git worktree") || strings.HasPrefix(c, "git commit") || strings.HasPrefix(c, "git push") || strings.HasPrefix(c, "rm ") {
			t.Errorf("ran %s", c)
		}
	}
}

func TestUserRemoveDeletesTheFileCommitsAndPushes(t *testing.T) {
	err, fake, out := runUserRemove(t, &removeWorld{keysFromSec: true}, "olduser")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	inOrder(t, fake,
		"conf.fleet.support",
		"config.sops.secrets",
		"ssh -o ForwardAgent=no -o BatchMode=yes -o ConnectTimeout=10 -o ControlMaster=no -o ControlPath=",
		" support@pi1",
		"git worktree add -q",
		"rm -- users/olduser/pi1.yaml",
		"git add users/olduser/pi1.yaml",
		"git commit -q -m 'user-remove: olduser on pi1'",
		"git push origin host/pi1",
	)
	// The host is read for the file of this user on this host, and both of its
	// systems are looked at.
	var ssh []engine.Spec
	for _, s := range hostLogins(fake) {
		if strings.Contains(s.String(), "support@pi1") {
			ssh = append(ssh, s)
		}
	}
	if len(ssh) != 1 || !strings.Contains(ssh[0].String(), `/secrets/users/olduser/pi1.yaml\"`) ||
		!strings.Contains(ssh[0].String(), "/run/current-system /nix/var/nix/profiles/system") {
		t.Errorf("read the host with: %v", ssh)
	}
}

func TestUserRemoveRefusesSupportsFileOnAHostWhoseSupportKeysComeFromItsSecrets(t *testing.T) {
	err, fake, out := runUserRemove(t, &removeWorld{keysFromSec: true}, "support")
	if err == nil || !strings.Contains(out, "lock support out") || !strings.Contains(out, "conf.fleet.support.enable = false") {
		t.Fatalf("got %v\n%s", err, out)
	}
	removedNothing(t, fake)

	// Support's file on a host whose support keys do not come from its
	// secrets is like any other.
	err, _, out = runUserRemove(t, &removeWorld{}, "support")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
}

func TestUserRemoveRefusesAFileTheDefinitionStillDeclaresSecretsFrom(t *testing.T) {
	w := &removeWorld{declared: `{"users/olduser/authorized_keys":{"key":"authorized_keys","sopsFile":"/var/lib/fleet/secrets/users/olduser/pi1.yaml"},` +
		`"wifi/home":{"key":"wifi/home","sopsFile":"/var/lib/fleet/secrets/hosts/pi1.yaml"}}`}
	err, fake, out := runUserRemove(t, w, "olduser")
	if err == nil || !strings.Contains(out, "still declares secrets from users/olduser/pi1.yaml: users/olduser/authorized_keys.") ||
		strings.Contains(out, "wifi/home.") || !strings.Contains(out, "conf.users.accounts.olduser") {
		t.Fatalf("got %v\n%s", err, out)
	}
	removedNothing(t, fake)
	if len(ranMatching(fake, "support@pi1")) != 0 {
		t.Error("went on to the host after the definition refused")
	}
}

func TestUserRemoveRefusesAFileTheHostStillUses(t *testing.T) {
	for name, w := range map[string]*removeWorld{
		"the next boot":  {systems: "no /run/current-system /nix/store/bbb-nixos-system\nyes /nix/var/nix/profiles/system /nix/store/aaa-nixos-system\n"},
		"the running":    {systems: "yes /run/current-system /nix/store/aaa-nixos-system\nno /nix/var/nix/profiles/system /nix/store/bbb-nixos-system\n"},
		"unknown":        {systems: "no /run/current-system /nix/store/bbb-nixos-system\nunknown /nix/var/nix/profiles/system\n"},
		"half an answer": {systems: "no /run/current-system /nix/store/bbb-nixos-system\n"},
		"unreachable":    {unreachable: true},
	} {
		t.Run(name, func(t *testing.T) {
			err, fake, out := runUserRemove(t, w, "olduser")
			if err == nil {
				t.Fatalf("removed the file:\n%s", out)
			}
			removedNothing(t, fake)
			if name == "the next boot" && !strings.Contains(out, "the system it boots into next on pi1 still decrypts secrets from users/olduser/pi1.yaml") {
				t.Errorf("output:\n%s", out)
			}
		})
	}
}

func TestUserRemoveRefusesAListedUserAndAFileThatIsNotThere(t *testing.T) {
	err, fake, out := runUserRemove(t, &removeWorld{listed: true}, "olduser")
	if err == nil || !strings.Contains(out, "fleetmgr secrets user-retire olduser") {
		t.Fatalf("got %v\n%s", err, out)
	}
	removedNothing(t, fake)

	err, fake, out = runUserRemove(t, &removeWorld{noFile: true}, "olduser")
	if err == nil || !strings.Contains(out, "holds no users/olduser/pi1.yaml") {
		t.Fatalf("got %v\n%s", err, out)
	}
	removedNothing(t, fake)
}
