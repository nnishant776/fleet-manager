package flows

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/engine"
	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/forge"
	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/forge/gitea"
	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/forge/github"
	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/run"
	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/ui"
)

// forgeCtx is a run whose flake, /inv, has the layout given: nix eval of its
// fleetLayout prints it.
func forgeCtx(layout string, dryRun bool) (*engine.Ctx, *engine.Fake, *bytes.Buffer) {
	var out bytes.Buffer
	fake := &engine.Fake{Respond: func(s engine.Spec) (engine.Result, error) {
		if s.Name == "nix" && strings.Join(s.Args, " ") == "eval --json /inv#fleetLayout" {
			return engine.Result{Stdout: layout}, nil
		}
		return engine.Result{}, errors.New("not in this test: " + s.Name + " " + strings.Join(s.Args, " "))
	}}
	x := &engine.Ctx{Context: context.Background(), UI: ui.NewWith(&out, nil), Runner: fake,
		Options: engine.Options{Yes: true, DryRun: dryRun}, Values: map[string]string{"flake": "/inv"},
		Stdin: strings.NewReader(""), LookPath: func(t string) (string, error) { return "/fake/bin/" + t, nil }}
	return x, fake, &out
}

const giteaLayout = `{"hostBranches":true,"hosts":"config/hosts","users":null,"shared":[],"deliveryUrl":null,` +
	`"forge":{"kind":"gitea","url":"https://Forge.example.org/sub","sshHostKeys":null}}`

func TestForgeOfPicksTheDeclaredForge(t *testing.T) {
	t.Setenv(gitea.TokenVariable, "t0ken")
	x, _, _ := forgeCtx(giteaLayout, false)
	f, ok := forgeOf(x, forge.Repo{Host: "forge.example.org", Owner: "example-org", Name: "inventory"}).(gitea.Forge)
	if !ok {
		t.Fatalf("a repository on the declared forge's host is not asked through its API")
	}
	if f.URL != "https://Forge.example.org/sub" || f.Token != "t0ken" || f.Admit == nil {
		t.Fatalf("forge = %+v", f)
	}
	if got := forgeOf(x, forge.Repo{Host: "other.example.org", Owner: "example-org", Name: "inventory"}); got != nil {
		t.Fatalf("a repository on another host got %T", got)
	}
}

func TestForgeOfGitHubReadsNoLayout(t *testing.T) {
	x, fake, _ := forgeCtx(giteaLayout, false)
	if _, ok := forgeOf(x, forge.Repo{Host: forge.GitHub, Owner: "example-org", Name: "inventory"}).(github.Forge); !ok {
		t.Fatal("a repository on github.com is not GitHub's")
	}
	if len(fake.Ran) != 0 {
		t.Fatalf("ran %v", fake.Ran)
	}
}

func TestForgeOfNoDeclaration(t *testing.T) {
	repo := forge.Repo{Host: "forge.example.org", Owner: "example-org", Name: "inventory"}
	for _, layout := range []string{
		`{"hostBranches":false,"hosts":"hosts","users":null,"shared":[]}`,
		`{"hostBranches":false,"hosts":"hosts","users":null,"shared":[],"forge":{"kind":"github","url":"https://github.com","sshHostKeys":""}}`,
		`not json`,
	} {
		x, _, _ := forgeCtx(layout, false)
		if got := forgeOf(x, repo); got != nil {
			t.Errorf("%s: got %T", layout, got)
		}
	}
	x, fake, _ := forgeCtx(giteaLayout, false)
	delete(x.Values, "flake")
	if got := forgeOf(x, repo); got != nil || len(fake.Ran) != 0 {
		t.Errorf("with no flake: got %T, ran %v", got, fake.Ran)
	}
}

func TestAskableForgeNeedsTheToken(t *testing.T) {
	t.Setenv(gitea.TokenVariable, "")
	x, _, _ := forgeCtx(giteaLayout, false)
	if _, f := askableForge(x, "git@forge.example.org:example-org/inventory.git"); f != nil {
		t.Fatalf("a forge with no token is askable: %T", f)
	}
}

// A call to the declared forge goes through the run's gate: in a dry run it is
// said to be skipped and not sent; otherwise it is sent, with the token.
func TestDeclaredForgeCallsGoThroughTheGate(t *testing.T) {
	var sent []string
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sent = append(sent, r.Method+" "+r.URL.Path+" "+r.Header.Get("Authorization"))
		w.WriteHeader(http.StatusCreated)
	}))
	defer srv.Close()
	saved := forgeClient
	forgeClient = srv.Client()
	defer func() { forgeClient = saved }()
	u, _ := url.Parse(srv.URL)
	layout := strings.Replace(giteaLayout, "https://Forge.example.org/sub", srv.URL, 1)
	remote := "ssh://git@" + u.Hostname() + "/example-org/inventory.git"
	t.Setenv(gitea.TokenVariable, "t0ken")

	x, _, out := forgeCtx(layout, true)
	repo, f := askableForge(x, remote)
	if f == nil {
		t.Fatal("the declared forge is not askable")
	}
	if err := f.AddDeployKey(x.Context, repo, "laptop3", "ssh-ed25519 AAAA"); !errors.Is(err, run.ErrNotRun) {
		t.Fatalf("dry run: err = %v", err)
	}
	if len(sent) != 0 || !strings.Contains(out.String(), "POST "+srv.URL+"/api/v1/repos/example-org/inventory/keys") {
		t.Fatalf("dry run: sent %v, shown:\n%s", sent, out)
	}

	x, _, out = forgeCtx(layout, false)
	repo, f = askableForge(x, remote)
	if err := f.AddDeployKey(x.Context, repo, "laptop3", "ssh-ed25519 AAAA"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if len(sent) != 1 || sent[0] != "POST /api/v1/repos/example-org/inventory/keys token t0ken" {
		t.Fatalf("sent %v", sent)
	}
	if strings.Contains(out.String(), "t0ken") {
		t.Fatalf("the token was shown:\n%s", out)
	}
}
