package flows

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/engine"
	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/ui"
)

var errFailed = errors.New("exited with code 1")

// after is what ran after the first command containing fragment.
func after(cmds []string, fragment string) []string {
	for i, c := range cmds {
		if strings.Contains(c, fragment) {
			return cmds[i+1:]
		}
	}
	return nil
}

func TestAdmittingAHostPutsBackWhenTheCommitFails(t *testing.T) {
	cacheRecovery(t)
	repo := t.TempDir()
	from := filepath.Join(t.TempDir(), "pi.enroll")
	_ = os.WriteFile(from, []byte(enrollDoc), 0o644)
	x, fake, out := newFakeCtx(func(s engine.Spec) (engine.Result, error) {
		switch {
		case s.Name == "sops":
			return engine.Result{Stdout: "sops: encrypted\n"}, nil
		case s.Name == "git" && (strings.Contains(strings.Join(s.Args, " "), "rev-parse --verify") && !strings.HasSuffix(strings.Join(s.Args, " "), "^{commit}")):
			return engine.Result{Code: 1}, errFailed // pi has no branch yet
		case s.Name == "git" && s.Args[0] == "commit":
			return engine.Result{Code: 1, Stderr: "error: no signing key"}, errFailed
		}
		return engine.Result{}, nil
	})
	err := engine.RunWith(x, SecretsHostEnroll, map[string]string{"repo": repo, "recovery": "", "host": "pi", "from": from, "enroll-sha256": sumOf(enrollDoc)})
	if err == nil || !strings.Contains(err.Error(), "Commit") {
		t.Fatalf("got %v\n%s", err, out)
	}
	// The worktree is made for the new branch, and taken away again; the branch
	// does not exist before the commit, so there is none to delete.
	cmds := fake.Commands()
	var made string
	for _, c := range cmds {
		if rest, ok := strings.CutPrefix(c, "git worktree add -q --orphan -b host/pi "); ok {
			made = rest
		}
	}
	if made == "" {
		t.Fatalf("no worktree for host/pi was made:\n%s", strings.Join(cmds, "\n"))
	}
	want := []string{"git worktree remove --force " + made}
	if got := after(cmds, "commit -q"); strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("put back with:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	if !strings.Contains(out.String(), "[stop] Put back what this run changed") {
		t.Errorf("output:\n%s", out)
	}
}

func TestSetupPutsBackAllowedSignersFromItsCopy(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	dir := t.TempDir()
	config, repo := filepath.Join(dir, "config"), filepath.Join(dir, "secrets")
	_ = os.MkdirAll(filepath.Join(config, "fleet"), 0o755)
	_ = os.MkdirAll(repo, 0o755)
	_ = os.WriteFile(filepath.Join(dir, "recovery.age"), []byte("encrypted"), 0o600)
	_ = os.WriteFile(filepath.Join(dir, "signing"), []byte("private"), 0o600)
	_ = os.WriteFile(filepath.Join(dir, "signing.pub"), []byte("ssh-ed25519 AAAAC3NzaNEW fleet\n"), 0o644)
	signers := filepath.Join(config, "fleet", "allowed_signers")
	before := "someone namespaces=\"git\" ssh-ed25519 AAAAC3NzaOTHER\n"
	_ = os.WriteFile(signers, []byte(before), 0o644)
	x, _, out := newFakeCtx(func(s engine.Spec) (engine.Result, error) {
		args := strings.Join(s.Args, " ")
		switch {
		case s.Name == "sh" && strings.Contains(s.Args[1], "age-keygen -y"):
			return engine.Result{Stdout: "age1donerecipient\n"}, nil
		case strings.Contains(args, "cat-file"):
			return engine.Result{Code: 1}, errFailed // not committed: only a copy can put it back
		case strings.Contains(args, " commit "):
			return engine.Result{Code: 1}, errFailed
		}
		return engine.Result{}, nil
	})
	err := engine.RunWith(x, Setup, map[string]string{
		"config": config, "repo": repo, "recovery": filepath.Join(dir, "recovery.age"),
		"signing-key": filepath.Join(dir, "signing"), "label": "me@test",
	})
	if err == nil {
		t.Fatalf("the commit failed, but setup went on:\n%s", out)
	}
	if got, _ := os.ReadFile(signers); string(got) != before {
		t.Errorf("allowed_signers is %q, want it as it was, %q\n%s", got, before, out)
	}
	if !strings.Contains(out.String(), "fleet/allowed_signers is as it was, from the copy fleetmgr kept") {
		t.Errorf("output:\n%s", out)
	}
}

func TestAnInterruptedRotationKeepsTheNewKeyAndSaysTheSyncRunsOn(t *testing.T) {
	dir := t.TempDir()
	oldKey, newKey := filepath.Join(dir, "old"), filepath.Join(dir, "new")
	writePub(t, oldKey+".pub", "ssh-ed25519 "+supportOldBlob)
	host := &fakeSupport{accepts: func() []string { return []string{"ssh-ed25519 " + supportOldBlob} }}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	x, fake, out := newFakeCtx(func(s engine.Spec) (engine.Result, error) {
		args := strings.Join(s.Args, " ")
		switch {
		case s.Name == "ssh-keygen":
			keygen(s)
		case s.Name == "ssh" && strings.Contains(args, "-i "+oldKey) && strings.Contains(args, "systemctl start"):
			cancel() // Ctrl+C during the sync
			return engine.Result{Code: -1}, errors.New("signal: terminated")
		case s.Name == "ssh":
			res, err, _ := host.respond(s)
			return res, err
		case s.Name == "nix" && strings.HasSuffix(args, "conf.fleet.support.keysFromSecrets"):
			// Its keys are in the secrets: the inventory is not written.
			return engine.Result{Stdout: "true"}, nil
		}
		return engine.Result{}, nil
	})
	x.Context = ctx
	err := engine.RunWith(x, SupportKeyRotate, map[string]string{"host": "pi", "flake": "/no/such/flake", "old-key": oldKey, "new-key": newKey,
		"repo": "/secrets", "recovery": "/rec.age"})
	if !errors.Is(err, engine.ErrInterrupted) {
		t.Fatalf("got %v\n%s", err, out)
	}
	for _, want := range []string{
		"– kept: the new key, " + newKey,
		"– kept: the sync on pi may still be running there, and finishes by itself; follow it with: ssh support@pi journalctl -fu config-auto-update",
	} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	if _, err := os.Stat(newKey + ".pub"); err != nil {
		t.Errorf("the new key was removed: %v", err)
	}
	if strings.Contains(strings.Join(fake.Commands(), "\n"), "rm -f") {
		t.Errorf("removed something: %q", fake.Commands())
	}
}

func TestAnInterruptedEnrollmentStillStopsTheAgent(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	host := enrollHost(false, false, false)
	var out bytes.Buffer
	fake := &engine.Fake{Respond: func(s engine.Spec) (engine.Result, error) {
		if s.Name == "ssh" && strings.Contains(s.Args[len(s.Args)-1], "fleetmgr-secrets-sync init") {
			cancel()
			return engine.Result{Code: -1}, errors.New("signal: terminated")
		}
		return host(s)
	}}
	x := &engine.Ctx{
		Context: ctx, UI: ui.NewWith(&out, nil), Runner: fake, Options: engine.Options{Yes: true},
		Values: map[string]string{}, Stdin: strings.NewReader(""),
		LookPath: func(t string) (string, error) { return "/fake/bin/" + t, nil },
	}
	err := engine.RunWith(x, HostEnroll, map[string]string{
		"host": "pi", "flake": "/no/such/flake", "key": "/keys/home", "repo": t.TempDir(), "recovery": "",
		"forge": "true", "register-with": "cat >> /forge/authorized_keys", "sync": "false",
	})
	if !errors.Is(err, engine.ErrInterrupted) {
		t.Fatalf("got %v\n%s", err, &out)
	}
	if len(ranMatching(fake, "kill 4242")) != 1 || !strings.Contains(out.String(), "stopped the one-key agent") {
		t.Errorf("the agent was not stopped: %q\n%s", fake.Commands(), &out)
	}
	if strings.Contains(out.String(), "new identity") {
		t.Errorf("an identity that was never made is reported kept:\n%s", &out)
	}
}

func TestSecretsHostEnrollRefusesAFileThatIsNotTheInstallers(t *testing.T) {
	cacheRecovery(t)
	from := filepath.Join(t.TempDir(), "pi.enroll")
	_ = os.WriteFile(from, []byte(enrollDoc), 0o644)
	x, fake, out := newFakeCtx(func(engine.Spec) (engine.Result, error) { return engine.Result{}, nil })
	other := sumOf(enrollDoc + "# changed\n")
	err := engine.RunWith(x, SecretsHostEnroll, map[string]string{"repo": t.TempDir(), "recovery": "", "host": "pi", "from": from, "enroll-sha256": other})
	if err == nil || !strings.Contains(err.Error()+out.String(), "not the file the host made") {
		t.Fatalf("got %v\n%s", err, out)
	}
	for _, c := range fake.Commands() {
		if strings.HasPrefix(c, "git worktree") || strings.HasPrefix(c, "sops") {
			t.Errorf("ran %s after the refusal", c)
		}
	}
}

func TestSecretsHostRekeyRefusesAFileThatIsNotTheInstallers(t *testing.T) {
	r := listedAlice()
	cacheRecovery(t)
	forgetTrusted(t)
	x, fake, out := newFakeCtx(r.respond)
	from := filepath.Join(t.TempDir(), "nas.enroll")
	doc := "version: 1\nhost: nas\nage_recipient: age1pq1newhost\nsecrets_deploy_pubkey: ssh-ed25519 AAAA x\n"
	_ = os.WriteFile(from, []byte(doc), 0o644)
	other := sumOf(doc + "# changed\n")
	err := engine.RunWith(x, SecretsHostRekey, map[string]string{"repo": t.TempDir(), "recovery": "", "host": "nas", "from": from, "enroll-sha256": other})
	if err == nil || !strings.Contains(err.Error()+out.String(), "not the file the host made") {
		t.Fatalf("got %v\n%s", err, out)
	}
	for _, c := range fake.Commands() {
		if strings.HasPrefix(c, "git worktree") || strings.HasPrefix(c, "sops") || strings.HasPrefix(c, "git commit") {
			t.Errorf("ran %s after the refusal", c)
		}
	}
}
