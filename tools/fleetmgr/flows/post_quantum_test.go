package flows

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/engine"
)

// classicAge is a classic age recipient, as age-keygen without -pq makes.
const classicAge = "age1ql3z7hjy54pw3hyww5ayyfg7zqgvc7w3j2elw8zmrj2kg5sfn9aqmcac8p"

func TestSecretsHostEnrollRefusesAClassicKeyForANewHost(t *testing.T) {
	cacheRecovery(t)
	from := filepath.Join(t.TempDir(), "pi.enroll")
	_ = os.WriteFile(from, []byte(strings.Replace(enrollDoc, "age1pq1testrecipient", classicAge, 1)), 0o644)
	x, fake, out := newFakeCtx(func(s engine.Spec) (engine.Result, error) {
		if s.Name == "git" && strings.Contains(strings.Join(s.Args, " "), "rev-parse --verify") && !strings.HasSuffix(strings.Join(s.Args, " "), "^{commit}") {
			return engine.Result{Code: 1}, errFailed // pi has no branch yet
		}
		return engine.Result{}, nil
	})
	err := engine.RunWith(x, SecretsHostEnroll, map[string]string{"repo": t.TempDir(), "recovery": "", "host": "pi", "from": from, "enroll-sha256": sumOf(strings.Replace(enrollDoc, "age1pq1testrecipient", classicAge, 1))})
	if err == nil || !strings.Contains(out.String(), "names a classic age key") || !strings.Contains(out.String(), "fleetmgr host rekey") {
		t.Fatalf("got %v\n%s", err, out)
	}
	for _, c := range fake.Commands() {
		if strings.HasPrefix(c, "git worktree") || strings.HasPrefix(c, "sops") {
			t.Errorf("ran %s", c)
		}
	}
}

func runSecretsHostRekey(t *testing.T, r *userRepo, recipient, deployKey string) (error, *engine.Fake, string) {
	t.Helper()
	cacheRecovery(t)
	forgetTrusted(t)
	x, fake, out := newFakeCtx(r.respond)
	from := filepath.Join(t.TempDir(), "nas.enroll")
	_ = os.WriteFile(from, []byte("version: 1\nhost: nas\nage_recipient: "+recipient+"\nsecrets_deploy_pubkey: "+deployKey+"\n"), 0o644)
	err := engine.RunWith(x, SecretsHostRekey, map[string]string{"repo": t.TempDir(), "recovery": "", "host": "nas", "from": from})
	return err, fake, out.String()
}

func TestSecretsHostRekeyRefusesAClassicKey(t *testing.T) {
	err, fake, out := runSecretsHostRekey(t, listedAlice(), classicAge, "ssh-ed25519 AAAA x")
	if err == nil || !strings.Contains(out, "names a classic age key") {
		t.Fatalf("got %v\n%s", err, out)
	}
	for _, c := range fake.Commands() {
		if strings.HasPrefix(c, "git worktree") || strings.HasPrefix(c, "sops rotate") {
			t.Errorf("ran %s", c)
		}
	}
}

func TestSecretsHostRekeyShowsTheDeployKeyOnlyWhenItIsNew(t *testing.T) {
	// The record on host/nas names the deploy key the new enrollment file names.
	r := listedAlice()
	r.enroll = "version: 1\nhost: nas\nage_recipient: age1hostrecipient\nsecrets_deploy_pubkey: ssh-ed25519 AAAA x\n"
	err, _, out := runSecretsHostRekey(t, r, "age1pq1newhost", "ssh-ed25519 AAAA x")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if strings.Contains(out, "Secrets deploy key of nas") || !strings.Contains(out, "the deploy keys are the ones the old record names") {
		t.Errorf("showed a deploy key that is registered already:\n%s", out)
	}

	// Another deploy key is shown, to register.
	r = listedAlice()
	r.enroll = "version: 1\nhost: nas\nage_recipient: age1hostrecipient\nsecrets_deploy_pubkey: ssh-ed25519 BBBB old\n"
	err, _, out = runSecretsHostRekey(t, r, "age1pq1newhost", "ssh-ed25519 AAAA x")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if !strings.Contains(out, "Secrets deploy key of nas") || !strings.Contains(out, "its deploy keys are new") {
		t.Errorf("did not show the new deploy key:\n%s", out)
	}
}

func TestUserEnrollRefusesAClassicKey(t *testing.T) {
	r := &userRepo{hosts: []string{"nas"}, hostFile: map[string]bool{"nas": true}}
	err, fake, out := runUserEnroll(t, r, userEnrollDoc("alice", classicAge, aliceKey))
	if err == nil || !strings.Contains(out, "names a classic age key") || !strings.Contains(out, "fleetmgr user init") {
		t.Fatalf("got %v\n%s", err, out)
	}
	for _, c := range fake.Commands() {
		if strings.HasPrefix(c, "git worktree") || strings.HasPrefix(c, "sops") {
			t.Errorf("ran %s", c)
		}
	}
}
