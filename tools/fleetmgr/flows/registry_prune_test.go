package flows

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/delivery"
	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/engine"
	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/forge"
	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/ui"
)

const (
	pruneRegistry = "ghcr.example.org"
	pruneStore    = "oci://" + pruneRegistry + "/example-org/fleet-delivery"
	liveID        = "0123456789abcdef0123456789abcdef"
	leavingID     = "abcdefabcdefabcdefabcdefabcdefab"
	retiredID     = "fedcba9876543210fedcba9876543210"
)

var pruneNow = time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)

const day = 24 * time.Hour

func TestPruneReason(t *testing.T) {
	inUse := map[string]bool{liveID: true}
	retired := 28 * day
	for _, c := range []struct {
		name    string
		v       forge.PackageVersion
		deleted bool
	}{
		{"untagged, two days old", forge.PackageVersion{Created: pruneNow.Add(-2 * day)}, true},
		{"untagged, an hour old", forge.PackageVersion{Created: pruneNow.Add(-time.Hour)}, false},
		{"untagged, with no time", forge.PackageVersion{}, false},
		{"untagged, pushed after now", forge.PackageVersion{Created: pruneNow.Add(time.Hour)}, false},
		{"an id in use, long ago", forge.PackageVersion{Tags: []string{liveID}, Created: pruneNow.Add(-90 * day)}, false},
		{"an id no host uses, past twice the window", forge.PackageVersion{Tags: []string{retiredID}, Created: pruneNow.Add(-29 * day)}, true},
		{"an id no host uses, inside twice the window", forge.PackageVersion{Tags: []string{retiredID}, Created: pruneNow.Add(-27 * day)}, false},
		{"an id no host uses, beside one in use", forge.PackageVersion{Tags: []string{retiredID, liveID}, Created: pruneNow.Add(-90 * day)}, false},
		{"another tag", forge.PackageVersion{Tags: []string{"init"}, Created: pruneNow.Add(-90 * day)}, false},
	} {
		if got := pruneReason(c.v, inUse, pruneNow, retired); (got != "") != c.deleted {
			t.Errorf("%s: reason %q, want deleted %v", c.name, got, c.deleted)
		}
	}
}

// fakePackages is GitHub's packages API for one user's package: it lists
// versions and records the deletes.
type fakePackages struct {
	mu       sync.Mutex
	versions []map[string]any
	deleted  []string
}

func newFakePackages(t *testing.T, versions []map[string]any) *fakePackages {
	t.Helper()
	self := &fakePackages{versions: versions}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /users/example-org", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"login": "example-org", "type": "User"})
	})
	mux.HandleFunc("GET /users/example-org/packages/container/fleet-delivery/versions", func(w http.ResponseWriter, r *http.Request) {
		page := []map[string]any{}
		if r.URL.Query().Get("page") == "1" {
			page = self.versions
		}
		_ = json.NewEncoder(w).Encode(page)
	})
	mux.HandleFunc("DELETE /users/example-org/packages/container/fleet-delivery/versions/{id}", func(w http.ResponseWriter, r *http.Request) {
		self.mu.Lock()
		self.deleted = append(self.deleted, r.PathValue("id"))
		self.mu.Unlock()
		w.WriteHeader(http.StatusNoContent)
	})
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer fake-github-token" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		mux.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	savedAPI, savedClient, savedRegistry, savedNow := githubAPI, forgeClient, githubRegistry, deliveryNow
	githubAPI, forgeClient, githubRegistry = srv.URL, srv.Client(), pruneRegistry
	deliveryNow = func() time.Time { return pruneNow }
	t.Cleanup(func() {
		githubAPI, forgeClient, githubRegistry, deliveryNow = savedAPI, savedClient, savedRegistry, savedNow
	})
	t.Setenv(forge.TokenVariable, "fake-github-token")
	return self
}

func (self *fakePackages) Deleted() []string {
	self.mu.Lock()
	defer self.mu.Unlock()
	return slices.Clone(self.deleted)
}

func version(id int, age time.Duration, tags ...string) map[string]any {
	return map[string]any{
		"id": id, "created_at": pruneNow.Add(-age).Format(time.RFC3339),
		"metadata": map[string]any{"package_type": "container", "container": map[string]any{"tags": append([]string{}, tags...)}},
	}
}

// pruneManifestTag is the tag delivery/<host> as git cat-file tag prints it, its
// manifest naming id at store.
func pruneManifestTag(t *testing.T, host, id, store string) string {
	t.Helper()
	config := strings.Repeat("c", 40)
	m := delivery.Manifest{Host: host, ID: id, Store: store, Config: config, Secrets: strings.Repeat("d", 40), NotAfter: pruneNow.Add(7 * day)}
	text, err := m.Text()
	if err != nil {
		t.Fatal(err)
	}
	return fmt.Sprintf("object %s\ntype commit\ntag delivery/%s\ntagger Maintainer <maintainer@example.org> %d +0000\n\n%s",
		config, host, pruneNow.Add(-7*day).Unix(), text) +
		"-----BEGIN SSH SIGNATURE-----\nU1NIU0lH\n-----END SSH SIGNATURE-----\n"
}

// pruneCtx is a run of registry prune's own steps on the inventory /inv:
// nix gives settings, and origin has the manifests tags, host to tag text.
func pruneCtx(t *testing.T, settings string, tags map[string]string, dryRun bool) (*engine.Ctx, *bytes.Buffer) {
	t.Helper()
	var out bytes.Buffer
	fake := &engine.Fake{Respond: func(s engine.Spec) (engine.Result, error) {
		args := strings.Join(s.Args, " ")
		switch {
		case s.Name == "nix" && strings.Contains(args, "/inv#nixosConfigurations"):
			return engine.Result{Stdout: settings}, nil
		case s.Name == "git" && strings.Contains(args, " fetch "):
			return engine.Result{}, nil
		case s.Name == "git" && strings.Contains(args, " for-each-ref "):
			var refs []string
			for _, h := range slices.Sorted(func(yield func(string) bool) {
				for h := range tags {
					if !yield(h) {
						return
					}
				}
			}) {
				refs = append(refs, "refs/fleet/delivery/"+h)
			}
			return engine.Result{Stdout: strings.Join(refs, "\n") + "\n"}, nil
		case s.Name == "git" && strings.Contains(args, " cat-file tag refs/fleet/delivery/"):
			h := args[strings.LastIndex(args, "/")+1:]
			return engine.Result{Stdout: tags[h]}, nil
		}
		return engine.Result{}, errors.New("not in this test: " + s.Name + " " + args)
	}}
	x := &engine.Ctx{Context: context.Background(), UI: ui.NewWith(&out, nil), Runner: fake,
		Options: engine.Options{Yes: true, DryRun: dryRun}, Values: map[string]string{"flake": "/inv"},
		Stdin: strings.NewReader(""), LookPath: func(t string) (string, error) { return "/fake/bin/" + t, nil }}
	return x, &out
}

// pruneSteps runs the flow's own steps, after the checkout's checks.
func pruneSteps(x *engine.Ctx) error {
	s := engine.State[registryPrune](x)
	for _, step := range []func(*engine.Ctx) error{s.readIDs, s.listVersions, s.deleteVersions} {
		if err := step(x); err != nil {
			return err
		}
	}
	return nil
}

var pruneSettings = `{"desk1":{"url":"` + pruneStore + `","id":"` + liveID + `","windowDays":14,"maxBytes":33554432,"secretsUrl":null},"laptop1":null}`

// pruneVersions are the package's versions: what no host takes, and what is
// kept.
func pruneVersions() []map[string]any {
	return []map[string]any{
		version(1, 3*day),             // untagged: deleted
		version(2, time.Hour),         // untagged, too new: kept
		version(3, 90*day, liveID),    // desk1's: kept
		version(4, 40*day, retiredID), // no host uses it: deleted
		version(5, 20*day, retiredID), // no host uses it, inside twice the window: kept
		version(6, 90*day, "init"),    // another tag: kept
		version(7, 40*day, leavingID), // a manifest on origin names it: kept
	}
}

func TestRegistryPruneDeletesWhatNoHostTakes(t *testing.T) {
	f := newFakePackages(t, pruneVersions())
	x, out := pruneCtx(t, pruneSettings, map[string]string{"laptop1": pruneManifestTag(t, "laptop1", leavingID, pruneStore)}, false)
	if err := pruneSteps(x); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if got := f.Deleted(); !slices.Equal(got, []string{"1", "4"}) {
		t.Fatalf("deleted %v, want [1 4]\n%s", got, out)
	}
	for _, want := range []string{"2 ids in use, at 1 registry", "7 versions, 2 that no host takes", "untagged, 3 days old", "tagged " + retiredID + ", an id no host uses, 40 days old"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("the run does not say %q:\n%s", want, out)
		}
	}
}

func TestRegistryPruneDryRunDeletesNothing(t *testing.T) {
	f := newFakePackages(t, pruneVersions())
	x, out := pruneCtx(t, pruneSettings, nil, true)
	if err := pruneSteps(x); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if got := f.Deleted(); len(got) != 0 {
		t.Fatalf("a dry run deleted %v", got)
	}
	// Without the manifest, the leaving host's id is not in use: listed too.
	if !strings.Contains(out.String(), "7 versions, 3 that no host takes") {
		t.Fatalf("the dry run does not list them:\n%s", out)
	}
}

func TestRegistryPruneWithNoIDInUseDeletesNothing(t *testing.T) {
	f := newFakePackages(t, pruneVersions())
	x, out := pruneCtx(t, `{"laptop1":null}`, nil, false)
	err := pruneSteps(x)
	if err == nil || !strings.Contains(err.Error(), "no host's id is in use") {
		t.Fatalf("err = %v\n%s", err, out)
	}
	if got := f.Deleted(); len(got) != 0 {
		t.Fatalf("deleted %v", got)
	}
}

func TestRegistryPruneStopsOnABadManifest(t *testing.T) {
	f := newFakePackages(t, pruneVersions())
	x, out := pruneCtx(t, pruneSettings, map[string]string{"laptop1": "object x\ntype commit\n\nnot a manifest\n"}, false)
	err := pruneSteps(x)
	if err == nil || !strings.Contains(err.Error(), "is not a manifest") {
		t.Fatalf("err = %v\n%s", err, out)
	}
	if got := f.Deleted(); len(got) != 0 {
		t.Fatalf("deleted %v", got)
	}
}

func TestRegistryPruneAtAnUnknownRegistry(t *testing.T) {
	newFakePackages(t, nil)
	x, _ := pruneCtx(t, `{"desk1":{"url":"oci://registry.example.org/example-org/fleet-delivery","id":"`+liveID+`","windowDays":14}}`, nil, false)
	x.Runner.(*engine.Fake).Respond = func(next func(engine.Spec) (engine.Result, error)) func(engine.Spec) (engine.Result, error) {
		return func(s engine.Spec) (engine.Result, error) {
			// No forge is declared: the layout names none.
			if s.Name == "nix" && strings.Contains(strings.Join(s.Args, " "), "#fleetLayout") {
				return engine.Result{Stdout: `{"hostBranches":true,"hosts":"config/hosts","users":null,"shared":[],"deliveryUrl":null,"forge":null}`}, nil
			}
			return next(s)
		}
	}(x.Runner.(*engine.Fake).Respond)
	err := pruneSteps(x)
	if err == nil || !strings.Contains(err.Error(), "no forge the tools know runs this registry") {
		t.Fatalf("err = %v", err)
	}
}
