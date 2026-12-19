package forge

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/run"
)

var testRepo = Repo{Host: "forge.example.org", Owner: "example-org", Name: "fleet-manager"}

// request is what the fake API was sent.
type request struct {
	Method, Path, Query, Auth, Accept, Version string
	Body                                       map[string]any
}

// dialects are the two APIs: GitHub's at the server's root, and a Gitea's
// under /sub/api/v1, with the prefix of each path.
var dialects = []struct {
	name   string
	gitea  bool
	prefix string
}{
	{"github", false, ""},
	{"gitea", true, "/sub/api/v1"},
}

// fake is an API over TLS that records each request and answers with
// answer; the API it gives speaks to it, with an Admit that records each
// spec.
func fake(t *testing.T, gitea bool, answer func(w http.ResponseWriter, r *http.Request)) (API, *[]request, *[]run.Spec) {
	t.Helper()
	var got []request
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		req := request{Method: r.Method, Path: r.URL.Path, Query: r.URL.RawQuery, Auth: r.Header.Get("Authorization"),
			Accept: r.Header.Get("Accept"), Version: r.Header.Get("X-GitHub-Api-Version")}
		if b, _ := io.ReadAll(r.Body); len(b) > 0 {
			if err := json.Unmarshal(b, &req.Body); err != nil {
				t.Errorf("the body is not JSON: %q", b)
			}
		}
		got = append(got, req)
		answer(w, r)
	}))
	t.Cleanup(srv.Close)
	var specs []run.Spec
	f := API{
		Base:   srv.URL,
		Gitea:  gitea,
		Token:  "s3cret",
		Client: srv.Client(),
		Admit: func(s run.Spec) error {
			specs = append(specs, s)
			return nil
		},
	}
	if gitea {
		f.Base = srv.URL + "/sub/api/v1"
	}
	return f, &got, &specs
}

func status(code int) func(http.ResponseWriter, *http.Request) {
	return func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(code) }
}

func same(a, b any) bool {
	x, _ := json.Marshal(a)
	y, _ := json.Marshal(b)
	return string(x) == string(y)
}

func TestAddDeployKey(t *testing.T) {
	for _, d := range dialects {
		f, got, specs := fake(t, d.gitea, status(http.StatusCreated))
		if err := f.AddDeployKey(context.Background(), testRepo, "fleet-deploy@laptop3", "ssh-ed25519 AAAA"); err != nil {
			t.Fatal(d.name, err)
		}
		want := request{
			Method: "POST",
			Path:   d.prefix + "/repos/example-org/fleet-manager/keys",
			Auth:   "Bearer s3cret", Accept: "application/vnd.github+json", Version: "2022-11-28",
			Body: map[string]any{"title": "fleet-deploy@laptop3", "key": "ssh-ed25519 AAAA", "read_only": true},
		}
		if d.gitea {
			want.Auth, want.Accept, want.Version = "token s3cret", "application/json", ""
		}
		if len(*got) != 1 || !same((*got)[0], want) {
			t.Fatalf("%s: sent %+v, want %+v", d.name, *got, want)
		}
		if len(*specs) != 1 || !(*specs)[0].Changes || (*specs)[0].Name != "POST" ||
			!strings.HasSuffix((*specs)[0].Args[0], d.prefix+"/repos/example-org/fleet-manager/keys") {
			t.Fatalf("%s: admitted %+v", d.name, *specs)
		}
		if strings.Contains(run.Display((*specs)[0], false), "s3cret") {
			t.Fatalf("%s: the line shown has the token", d.name)
		}
	}
}

func TestDeployKeysPages(t *testing.T) {
	for _, d := range dialects {
		f, got, specs := fake(t, d.gitea, func(w http.ResponseWriter, r *http.Request) {
			n := 3
			if r.URL.Query().Get("page") == "1" {
				n = pageSize
			}
			keys := make([]DeployKey, n)
			for i := range keys {
				keys[i] = DeployKey{ID: int64(i + 1), Title: "k", Key: "ssh-ed25519 AAAA", ReadOnly: true}
			}
			_ = json.NewEncoder(w).Encode(keys)
		})
		keys, err := f.DeployKeys(context.Background(), testRepo)
		if err != nil {
			t.Fatal(d.name, err)
		}
		if len(keys) != pageSize+3 {
			t.Fatalf("%s: %d keys, want %d", d.name, len(keys), pageSize+3)
		}
		first, second := "page=1&per_page=50", "page=2&per_page=50"
		if d.gitea {
			first, second = "limit=50&page=1", "limit=50&page=2"
		}
		if len(*got) != 2 || (*got)[0].Query != first || (*got)[1].Query != second ||
			(*got)[0].Path != d.prefix+"/repos/example-org/fleet-manager/keys" {
			t.Fatalf("%s: sent %+v", d.name, *got)
		}
		if len(*specs) != 0 {
			t.Fatalf("%s: a list went through the gate: %+v", d.name, *specs)
		}
	}
}

func TestDeleteDeployKey(t *testing.T) {
	for _, d := range dialects {
		f, got, _ := fake(t, d.gitea, status(http.StatusNoContent))
		if err := f.DeleteDeployKey(context.Background(), testRepo, 7); err != nil {
			t.Fatal(d.name, err)
		}
		if len(*got) != 1 || (*got)[0].Method != "DELETE" || (*got)[0].Path != d.prefix+"/repos/example-org/fleet-manager/keys/7" {
			t.Fatalf("%s: sent %+v", d.name, *got)
		}
	}
}

func TestDispatchWorkflow(t *testing.T) {
	for _, d := range dialects {
		f, got, _ := fake(t, d.gitea, status(http.StatusNoContent))
		if err := f.DispatchWorkflow(context.Background(), testRepo, "deliver.yml", "main"); err != nil {
			t.Fatal(d.name, err)
		}
		if len(*got) != 1 || (*got)[0].Method != "POST" ||
			(*got)[0].Path != d.prefix+"/repos/example-org/fleet-manager/actions/workflows/deliver.yml/dispatches" ||
			!same((*got)[0].Body, map[string]any{"ref": "main"}) {
			t.Fatalf("%s: sent %+v", d.name, *got)
		}
	}
}

// Only a Gitea's 404 says the forge may be too old to start a workflow.
func TestDispatchWorkflowNotFound(t *testing.T) {
	for _, d := range dialects {
		f, _, _ := fake(t, d.gitea, status(http.StatusNotFound))
		err := f.DispatchWorkflow(context.Background(), testRepo, "deliver.yml", "main")
		if err == nil || !strings.Contains(err.Error(), "404 Not Found") ||
			strings.Contains(err.Error(), "cannot start a workflow") != d.gitea {
			t.Fatalf("%s: err = %v", d.name, err)
		}
	}
}

func TestOpenPullRequest(t *testing.T) {
	for _, d := range dialects {
		f, got, _ := fake(t, d.gitea, status(http.StatusCreated))
		if err := f.OpenPullRequest(context.Background(), testRepo, "main", "signers-laptop3", "Add a signer", "Why."); err != nil {
			t.Fatal(d.name, err)
		}
		want := map[string]any{"base": "main", "head": "signers-laptop3", "title": "Add a signer", "body": "Why."}
		if len(*got) != 1 || (*got)[0].Path != d.prefix+"/repos/example-org/fleet-manager/pulls" || !same((*got)[0].Body, want) {
			t.Fatalf("%s: sent %+v", d.name, *got)
		}
	}
}

func TestErrorSaysWhatTheForgeAnswered(t *testing.T) {
	f, _, _ := fake(t, false, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusUnprocessableEntity)
		_, _ = io.WriteString(w, `{"message":"key is\u001b[31m already in use"}`)
	})
	err := f.AddDeployKey(context.Background(), testRepo, "t", "ssh-ed25519 AAAA")
	if e, ok := errors.AsType[*APIError](err); !ok || e.Status != http.StatusUnprocessableEntity {
		t.Fatalf("err = %v", err)
	}
	if !strings.HasPrefix(err.Error(), "POST https://") ||
		!strings.HasSuffix(err.Error(), "/keys: the forge answered 422 Unprocessable Entity: key is [31m already in use") {
		t.Fatalf("err = %q", err)
	}
}

func TestRedirectIsNotFollowed(t *testing.T) {
	var elsewhere atomic.Int32
	other := httptest.NewTLSServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { elsewhere.Add(1) }))
	t.Cleanup(other.Close)
	f, _, _ := fake(t, false, func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, other.URL+r.URL.Path, http.StatusTemporaryRedirect)
	})
	err := f.AddDeployKey(context.Background(), testRepo, "t", "ssh-ed25519 AAAA")
	if e, ok := errors.AsType[*APIError](err); !ok || e.Status != http.StatusTemporaryRedirect {
		t.Fatalf("err = %v", err)
	}
	if elsewhere.Load() != 0 {
		t.Fatal("the token was sent where the forge redirected")
	}
}

// An owner or a name is one path element, whatever it holds.
func TestPathElementsAreEscaped(t *testing.T) {
	f, got, _ := fake(t, false, status(http.StatusNoContent))
	odd := Repo{Host: "github.com", Owner: "a%2F..", Name: "b?c"}
	if err := f.DeleteDeployKey(context.Background(), odd, 1); err != nil {
		t.Fatal(err)
	}
	if len(*got) != 1 || (*got)[0].Path != "/repos/a%2F../b?c/keys/1" || (*got)[0].Query != "" {
		t.Fatalf("sent %+v", *got)
	}
}

func TestNotAdmittedIsNotSent(t *testing.T) {
	f, got, _ := fake(t, false, status(http.StatusCreated))
	f.Admit = func(run.Spec) error { return run.ErrNotRun }
	err := f.AddDeployKey(context.Background(), testRepo, "t", "ssh-ed25519 AAAA")
	if !errors.Is(err, run.ErrNotRun) {
		t.Fatalf("err = %v", err)
	}
	if len(*got) != 0 {
		t.Fatalf("sent %+v", *got)
	}
}

func TestReady(t *testing.T) {
	for _, c := range []struct {
		f    API
		want string
	}{
		{API{Base: GitHubAPI, Token: "t"}, ""},
		{API{Base: "https://forge.example.org/gitea/api/v1", Gitea: true, Token: "t"}, ""},
		{API{Base: GitHubAPI}, "no token in " + TokenVariable},
		{API{Base: "http://forge.example.org/api/v1", Token: "t"}, "is not https://host[/path]"},
		{API{Base: "https://user@forge.example.org", Token: "t"}, "is not https://host[/path]"},
		{API{Base: "https://forge.example.org/?a=b", Token: "t"}, "is not https://host[/path]"},
		{API{Base: "forge.example.org", Token: "t"}, "is not https://host[/path]"},
	} {
		err := c.f.Ready(context.Background())
		if c.want == "" {
			if err != nil {
				t.Errorf("%s: %v", c.f.Base, err)
			}
		} else if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: err = %v, want %q", c.f.Base, err, c.want)
		}
	}
}

func TestNoAddressNoRequest(t *testing.T) {
	f := API{Base: "http://forge.example.org", Token: "t", Admit: func(run.Spec) error {
		t.Fatal("admitted a call to an address that is not https")
		return nil
	}}
	if err := f.DeleteDeployKey(context.Background(), testRepo, 1); err == nil {
		t.Fatal("no error")
	}
}
