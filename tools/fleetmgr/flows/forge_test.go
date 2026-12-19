package flows

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/engine"
	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/forge"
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
	t.Setenv(forge.TokenVariable, "t0ken")
	x, _, _ := forgeCtx(giteaLayout, false)
	f, ok := forgeOf(x, forge.Repo{Host: "forge.example.org", Owner: "example-org", Name: "inventory"}).(forge.API)
	if !ok {
		t.Fatalf("a repository on the declared forge's host is not asked through its API")
	}
	if f.Base != "https://Forge.example.org/sub/api/v1" || !f.Gitea || f.Token != "t0ken" || f.Admit == nil {
		t.Fatalf("forge = %+v", f)
	}
	if got := forgeOf(x, forge.Repo{Host: "other.example.org", Owner: "example-org", Name: "inventory"}); got != nil {
		t.Fatalf("a repository on another host got %T", got)
	}
}

func TestForgeOfGitHubReadsNoLayout(t *testing.T) {
	x, fake, _ := forgeCtx(giteaLayout, false)
	if f, ok := forgeOf(x, forge.Repo{Host: forge.GitHub, Owner: "example-org", Name: "inventory"}).(forge.API); !ok || f.Gitea || f.Base != forge.GitHubAPI {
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
	t.Setenv(forge.TokenVariable, "")
	x, _, out := forgeCtx(giteaLayout, false)
	if _, f := askableForge(x, "git@forge.example.org:example-org/inventory.git"); f != nil {
		t.Fatalf("a forge with no token is askable: %T", f)
	}
	if !strings.Contains(out.String(), "forge.example.org's API is not asked: no token in "+forge.TokenVariable) {
		t.Fatalf("the missing token is not said:\n%s", out)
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
	t.Setenv(forge.TokenVariable, "t0ken")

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

// fakeGitHub is GitHub's API for a test, over TLS: until the test ends,
// githubAPI and forgeClient point at it and FLEETMGR_FORGE_TOKEN holds the
// token it takes. It keeps each repository's deploy keys, answers the five
// calls the tools make, and records each request it is sent, "METHOD
// /path", in Calls. When Fail is set, every call that changes something is
// answered with it.
type fakeGitHub struct {
	mu    sync.Mutex
	calls []string
	keys  map[string][]forge.DeployKey // by owner/name
	next  int64
	Fail  int
}

func newFakeGitHub(t *testing.T) *fakeGitHub {
	t.Helper()
	self := &fakeGitHub{keys: map[string][]forge.DeployKey{}}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /repos/{owner}/{name}/keys", func(w http.ResponseWriter, r *http.Request) {
		keys := self.Keys(r.PathValue("owner") + "/" + r.PathValue("name"))
		if r.URL.Query().Get("page") != "1" {
			keys = nil
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(append([]forge.DeployKey{}, keys...))
	})
	mux.HandleFunc("POST /repos/{owner}/{name}/keys", func(w http.ResponseWriter, r *http.Request) {
		var k forge.DeployKey
		if err := json.NewDecoder(r.Body).Decode(&k); err != nil {
			w.WriteHeader(http.StatusUnprocessableEntity)
			return
		}
		self.mu.Lock()
		self.next++
		k.ID = self.next
		repo := r.PathValue("owner") + "/" + r.PathValue("name")
		self.keys[repo] = append(self.keys[repo], k)
		self.mu.Unlock()
		w.WriteHeader(http.StatusCreated)
	})
	mux.HandleFunc("DELETE /repos/{owner}/{name}/keys/{id}", func(w http.ResponseWriter, r *http.Request) {
		id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
		repo := r.PathValue("owner") + "/" + r.PathValue("name")
		self.mu.Lock()
		self.keys[repo] = slices.DeleteFunc(self.keys[repo], func(k forge.DeployKey) bool { return k.ID == id })
		self.mu.Unlock()
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("POST /repos/{owner}/{name}/actions/workflows/{workflow}/dispatches", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("POST /repos/{owner}/{name}/pulls", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusCreated)
	})
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		self.mu.Lock()
		self.calls = append(self.calls, r.Method+" "+r.URL.Path)
		fail := self.Fail
		self.mu.Unlock()
		if r.Header.Get("Authorization") != "Bearer fake-github-token" {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = io.WriteString(w, `{"message":"Bad credentials"}`)
			return
		}
		if fail != 0 && r.Method != http.MethodGet {
			w.WriteHeader(fail)
			_, _ = io.WriteString(w, `{"message":"`+http.StatusText(fail)+`"}`)
			return
		}
		mux.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	savedAPI, savedClient := githubAPI, forgeClient
	githubAPI, forgeClient = srv.URL, srv.Client()
	t.Cleanup(func() { githubAPI, forgeClient = savedAPI, savedClient })
	t.Setenv(forge.TokenVariable, "fake-github-token")
	return self
}

// Calls are the requests sent so far, "METHOD /path".
func (self *fakeGitHub) Calls() []string {
	self.mu.Lock()
	defer self.mu.Unlock()
	return slices.Clone(self.calls)
}

// Keys are the repository's deploy keys, owner/name.
func (self *fakeGitHub) Keys(repo string) []forge.DeployKey {
	self.mu.Lock()
	defer self.mu.Unlock()
	return slices.Clone(self.keys[repo])
}

// AddKey registers a deploy key on the repository, owner/name, as if it had
// been added before the test, and gives its id.
func (self *fakeGitHub) AddKey(repo string, k forge.DeployKey) int64 {
	self.mu.Lock()
	defer self.mu.Unlock()
	self.next++
	k.ID = self.next
	self.keys[repo] = append(self.keys[repo], k)
	return k.ID
}
