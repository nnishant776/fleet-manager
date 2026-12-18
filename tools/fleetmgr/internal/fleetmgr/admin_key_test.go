package fleetmgr

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/engine"
)

const yourSupportKey = "sk-ssh-ed25519@openssh.com AAAAGnNrLXNzaC1lZDI1NTE5QG9wZW5zc2guY29tSupport ssh:support"

// yourAgent answers ssh-add -L with the keys an agent of yours holds, and
// sudo as a rule lets it.
func yourAgent(keys ...string) func(engine.Spec) (engine.Result, error) {
	return func(s engine.Spec) (engine.Result, error) {
		switch {
		case s.Name == "ssh-add" && len(s.Args) == 1 && s.Args[0] == "-L":
			if len(keys) == 0 {
				return engine.Result{Code: 1, Stdout: "The agent has no identities.\n"}, errFake
			}
			return engine.Result{Stdout: strings.Join(keys, "\n") + "\n"}, nil
		case s.Name == "ssh" && strings.Contains(strings.Join(s.Args, " "), "sudo -n true"):
			return engine.Result{Stdout: "sudo=key\n"}, nil
		}
		return engine.Result{}, nil
	}
}

var errFake = os.ErrNotExist

// pubFile writes line as a .pub and returns its path.
func pubFile(t *testing.T, line string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "support.pub")
	if err := os.WriteFile(p, []byte(line+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestAKeyFromYourAgentLogsInAloneSharedAndForwardsNothing(t *testing.T) {
	runtime := shortTemp(t)
	t.Setenv("XDG_RUNTIME_DIR", runtime)
	t.Setenv("SSH_AUTH_SOCK", "/run/you/agent")
	x, fake, out := adminCtx(t, engine.Options{Yes: true}, yourAgent("ssh-ed25519 AAAAC3NzaC1lZDI1NTE5Signing signing", yourSupportKey))
	pub := pubFile(t, yourSupportKey)
	x.Values["key"] = pub
	delete(x.Values, "agent")
	var sock string
	f := &engine.Flow{Title: "t", Steps: []engine.Step{
		{Title: "key", Do: engine.Func(StartAgent)},
		{Title: "sudo", Do: engine.Func(AdminSudo)},
		{Title: "a", Do: OnAdmin("id -un")},
		{Title: "b", Do: engine.Func(func(x *engine.Ctx) error { sock = x.Value("admin_control"); return nil })},
	}}
	if err := engine.RunWith(x, f, nil); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	var master engine.Spec
	for _, s := range fake.Ran {
		if s.Name == "ssh-agent" {
			t.Errorf("started an agent: %s", s)
		}
		if s.Name == "ssh" && slices.Contains(s.Args, "-M") {
			master = s
		}
	}
	if len(fake.Started) != 1 {
		t.Fatalf("started %d children, want the shared connection alone", len(fake.Started))
	}
	if x.Value("agent") != "/run/you/agent" || x.Value("agent_dir") != "" {
		t.Errorf("agent %q, agent_dir %q: want yours, and no directory of its own", x.Value("agent"), x.Value("agent_dir"))
	}
	if option(master, "IdentityFile") != pub || option(master, "IdentitiesOnly") != "yes" ||
		option(master, "ForwardAgent") != "no" || master.Args[len(master.Args)-1] != "alice@laptop1" {
		t.Errorf("the shared connection: %s", master)
	}
	var logins []engine.Spec
	for _, s := range fake.Ran {
		if s.Name == "ssh" && !slices.Contains(s.Args, "-M") && !slices.Contains(s.Args, "-O") {
			logins = append(logins, s)
		}
	}
	if len(logins) != 2 {
		t.Fatalf("%d logins, want the sudo check and one more", len(logins))
	}
	for _, s := range logins {
		if option(s, "ForwardAgent") != "no" || option(s, "IdentitiesOnly") != "yes" || option(s, "IdentityFile") != pub ||
			option(s, "ControlPath") != sock || sock == "none" || slices.Contains(s.Args, "-A") {
			t.Errorf("login: %s", s)
		}
		if !slices.Contains(s.Env, "SSH_AUTH_SOCK=/run/you/agent") {
			t.Errorf("login with %v, want your agent", s.Env)
		}
	}
	for _, want := range []string{"your agent holds the key of " + pub, "nothing is forwarded", "alice's sudo needs no password: a rule lets it in"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("did not say %q:\n%s", want, out)
		}
	}
}

func TestAKeyFileGoesInTheOneKeyAgentWhichIsForwarded(t *testing.T) {
	x, fake, out := adminCtx(t, engine.Options{Yes: true}, nil)
	x.Values["key"] = "/keys/home"
	f := &engine.Flow{Title: "t", Steps: []engine.Step{
		{Title: "key", Do: engine.Func(StartAgent)},
		{Title: "a", Do: OnAdmin("id -un")},
	}}
	if err := engine.RunWith(x, f, nil); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if len(fake.Started) != 1 || fake.Ran[0].Name != "ssh-agent" {
		t.Fatalf("started %d children, want the one-key agent alone", len(fake.Started))
	}
	var login engine.Spec
	for _, s := range fake.Ran {
		if s.Name == "ssh" {
			if slices.Contains(s.Args, "-M") {
				t.Errorf("opened a shared connection: %s", s)
			}
			login = s
		}
	}
	if option(login, "ForwardAgent") != "yes" || option(login, "IdentitiesOnly") != "yes" || option(login, "IdentityFile") != "/keys/home" ||
		option(login, "ControlPath") != "none" || !slices.Contains(login.Env, "SSH_AUTH_SOCK="+x.Value("agent")) {
		t.Errorf("login: %s, env %v", login, login.Env)
	}
}

func TestAKeyYourAgentDoesNotHoldStopsWithHowToLoadIt(t *testing.T) {
	t.Setenv("SSH_AUTH_SOCK", "/run/you/agent")
	for name, c := range map[string]struct {
		keys []string
		want string
	}{
		"another key":   {[]string{"ssh-ed25519 AAAAC3NzaC1lZDI1NTE5Signing signing"}, "ssh-add -K"},
		"no key at all": {nil, "ssh-add -K"},
	} {
		t.Run(name, func(t *testing.T) {
			x, fake, _ := adminCtx(t, engine.Options{Yes: true}, yourAgent(c.keys...))
			x.Values["key"] = pubFile(t, yourSupportKey)
			err := StartAgent(x)
			if err == nil || !strings.Contains(err.Error(), "your agent does not hold the key of") || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("got %v", err)
			}
			if len(fake.Started) != 0 {
				t.Error("started an agent")
			}
		})
	}
	t.Run("not on a security key", func(t *testing.T) {
		x, _, _ := adminCtx(t, engine.Options{Yes: true}, yourAgent())
		x.Values["key"] = pubFile(t, "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5Admin admin")
		if err := StartAgent(x); err == nil || !strings.Contains(err.Error(), "give that file with --key") {
			t.Fatalf("got %v", err)
		}
	})
	t.Run("no agent", func(t *testing.T) {
		t.Setenv("SSH_AUTH_SOCK", "")
		x, _, _ := adminCtx(t, engine.Options{Yes: true}, yourAgent(yourSupportKey))
		x.Values["key"] = pubFile(t, yourSupportKey)
		if err := StartAgent(x); err == nil || !strings.Contains(err.Error(), "you have no agent") {
			t.Fatalf("got %v", err)
		}
	})
	t.Run("not a public key", func(t *testing.T) {
		x, _, _ := adminCtx(t, engine.Options{Yes: true}, yourAgent(yourSupportKey))
		x.Values["key"] = pubFile(t, "nonsense")
		if err := StartAgent(x); err == nil || !strings.Contains(err.Error(), "is not a public key") {
			t.Fatalf("got %v", err)
		}
	})
}
