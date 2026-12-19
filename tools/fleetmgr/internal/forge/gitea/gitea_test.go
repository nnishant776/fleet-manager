package gitea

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

	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/forge"
	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/run"
)

var repo = forge.Repo{Host: "forge.example.org", Owner: "example-org", Name: "fleet-manager"}

// request is what the fake forge was sent.
type request struct {
	Method, Path, Query, Auth string
	Body                      map[string]any
}

// fake is a forge over TLS that records each request and answers with
// answer; the Forge it gives speaks to it under /sub, with an Admit that
// records each spec.
func fake(t *testing.T, answer func(w http.ResponseWriter, r *http.Request)) (Forge, *[]request, *[]run.Spec) {
	t.Helper()
	var got []request
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		req := request{Method: r.Method, Path: r.URL.Path, Query: r.URL.RawQuery, Auth: r.Header.Get("Authorization")}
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
	f := Forge{
		URL:    srv.URL + "/sub/",
		Token:  "s3cret",
		Client: srv.Client(),
		Admit: func(s run.Spec) error {
			specs = append(specs, s)
			return nil
		},
	}
	return f, &got, &specs
}

func status(code int) func(http.ResponseWriter, *http.Request) {
	return func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(code) }
}

func TestAddDeployKey(t *testing.T) {
	f, got, specs := fake(t, status(http.StatusCreated))
	if err := f.AddDeployKey(context.Background(), repo, "fleet-deploy@laptop3", "ssh-ed25519 AAAA"); err != nil {
		t.Fatal(err)
	}
	want := request{
		Method: "POST",
		Path:   "/sub/api/v1/repos/example-org/fleet-manager/keys",
		Auth:   "token s3cret",
		Body:   map[string]any{"title": "fleet-deploy@laptop3", "key": "ssh-ed25519 AAAA", "read_only": true},
	}
	if len(*got) != 1 || !same(t, (*got)[0], want) {
		t.Fatalf("sent %+v, want %+v", *got, want)
	}
	if len(*specs) != 1 || !(*specs)[0].Changes || (*specs)[0].Name != "POST" ||
		!strings.HasSuffix((*specs)[0].Args[0], "/sub/api/v1/repos/example-org/fleet-manager/keys") {
		t.Fatalf("admitted %+v", *specs)
	}
	if strings.Contains(run.Display((*specs)[0], false), "s3cret") {
		t.Fatal("the line shown has the token")
	}
}

func same(t *testing.T, a, b request) bool {
	t.Helper()
	x, _ := json.Marshal(a)
	y, _ := json.Marshal(b)
	return string(x) == string(y)
}

func TestDeployKeysPages(t *testing.T) {
	f, got, specs := fake(t, func(w http.ResponseWriter, r *http.Request) {
		n := 3
		if r.URL.Query().Get("page") == "1" {
			n = pageSize
		}
		keys := make([]forge.DeployKey, n)
		for i := range keys {
			keys[i] = forge.DeployKey{ID: int64(i + 1), Title: "k", Key: "ssh-ed25519 AAAA", ReadOnly: true}
		}
		_ = json.NewEncoder(w).Encode(keys)
	})
	keys, err := f.DeployKeys(context.Background(), repo)
	if err != nil {
		t.Fatal(err)
	}
	if len(keys) != pageSize+3 {
		t.Fatalf("%d keys, want %d", len(keys), pageSize+3)
	}
	if len(*got) != 2 || (*got)[0].Query != "limit=50&page=1" || (*got)[1].Query != "limit=50&page=2" {
		t.Fatalf("sent %+v", *got)
	}
	for _, s := range *specs {
		if s.Changes {
			t.Fatalf("a list is a change: %+v", s)
		}
	}
}

func TestDeleteDeployKey(t *testing.T) {
	f, got, _ := fake(t, status(http.StatusNoContent))
	if err := f.DeleteDeployKey(context.Background(), repo, 7); err != nil {
		t.Fatal(err)
	}
	if len(*got) != 1 || (*got)[0].Method != "DELETE" || (*got)[0].Path != "/sub/api/v1/repos/example-org/fleet-manager/keys/7" {
		t.Fatalf("sent %+v", *got)
	}
}

func TestDispatchWorkflow(t *testing.T) {
	f, got, _ := fake(t, status(http.StatusNoContent))
	if err := f.DispatchWorkflow(context.Background(), repo, "deliver.yml", "main"); err != nil {
		t.Fatal(err)
	}
	want := request{
		Method: "POST",
		Path:   "/sub/api/v1/repos/example-org/fleet-manager/actions/workflows/deliver.yml/dispatches",
		Auth:   "token s3cret",
		Body:   map[string]any{"ref": "main"},
	}
	if len(*got) != 1 || !same(t, (*got)[0], want) {
		t.Fatalf("sent %+v, want %+v", *got, want)
	}
}

func TestDispatchWorkflowOldForge(t *testing.T) {
	f, _, _ := fake(t, status(http.StatusNotFound))
	err := f.DispatchWorkflow(context.Background(), repo, "deliver.yml", "main")
	if err == nil || !strings.Contains(err.Error(), "404 Not Found") || !strings.Contains(err.Error(), "cannot start a workflow") {
		t.Fatalf("err = %v", err)
	}
}

func TestOpenPullRequest(t *testing.T) {
	f, got, _ := fake(t, status(http.StatusCreated))
	if err := f.OpenPullRequest(context.Background(), repo, "main", "signers-laptop3", "Add a signer", "Why."); err != nil {
		t.Fatal(err)
	}
	want := map[string]any{"base": "main", "head": "signers-laptop3", "title": "Add a signer", "body": "Why."}
	x, _ := json.Marshal((*got)[0].Body)
	y, _ := json.Marshal(want)
	if len(*got) != 1 || (*got)[0].Path != "/sub/api/v1/repos/example-org/fleet-manager/pulls" || string(x) != string(y) {
		t.Fatalf("sent %+v", *got)
	}
}

func TestErrorSaysWhatTheForgeAnswered(t *testing.T) {
	f, _, _ := fake(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusUnprocessableEntity)
		_, _ = io.WriteString(w, `{"message":"key is\u001b[31m already in use"}`)
	})
	err := f.AddDeployKey(context.Background(), repo, "t", "ssh-ed25519 AAAA")
	var e *Error
	if !errors.As(err, &e) || e.Status != http.StatusUnprocessableEntity {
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
	f, _, _ := fake(t, func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, other.URL+r.URL.Path, http.StatusTemporaryRedirect)
	})
	err := f.AddDeployKey(context.Background(), repo, "t", "ssh-ed25519 AAAA")
	var e *Error
	if !errors.As(err, &e) || e.Status != http.StatusTemporaryRedirect {
		t.Fatalf("err = %v", err)
	}
	if elsewhere.Load() != 0 {
		t.Fatal("the token was sent where the forge redirected")
	}
}

func TestNotAdmittedIsNotSent(t *testing.T) {
	f, got, _ := fake(t, status(http.StatusCreated))
	f.Admit = func(run.Spec) error { return run.ErrNotRun }
	err := f.AddDeployKey(context.Background(), repo, "t", "ssh-ed25519 AAAA")
	if !errors.Is(err, run.ErrNotRun) {
		t.Fatalf("err = %v", err)
	}
	if len(*got) != 0 {
		t.Fatalf("sent %+v", *got)
	}
}

func TestReady(t *testing.T) {
	for _, c := range []struct {
		f    Forge
		want string
	}{
		{Forge{URL: "https://forge.example.org", Token: "t"}, ""},
		{Forge{URL: "https://forge.example.org/gitea/", Token: "t"}, ""},
		{Forge{URL: "https://forge.example.org"}, "no token: set " + TokenVariable},
		{Forge{URL: "http://forge.example.org", Token: "t"}, "is not https://host[/path]"},
		{Forge{URL: "https://user@forge.example.org", Token: "t"}, "is not https://host[/path]"},
		{Forge{URL: "https://forge.example.org/?a=b", Token: "t"}, "is not https://host[/path]"},
		{Forge{URL: "forge.example.org", Token: "t"}, "is not https://host[/path]"},
	} {
		err := c.f.Ready(context.Background())
		if c.want == "" {
			if err != nil {
				t.Errorf("%s: %v", c.f.URL, err)
			}
		} else if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: err = %v, want %q", c.f.URL, err, c.want)
		}
	}
}

func TestNoAddressNoRequest(t *testing.T) {
	f := Forge{URL: "http://forge.example.org", Token: "t", Admit: func(run.Spec) error {
		t.Fatal("admitted a call to an address that is not https")
		return nil
	}}
	if err := f.DeleteDeployKey(context.Background(), repo, 1); err == nil {
		t.Fatal("no error")
	}
}
