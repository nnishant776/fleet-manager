package forge

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"
)

var pushed = time.Date(2026, 11, 1, 10, 0, 0, 0, time.UTC)

// githubPackages answers GitHub's owner and versions calls: owner is a user,
// or an organization when org, and the package has n versions, the first
// untagged and the others tagged v<i>.
func githubPackages(org bool, n int) func(http.ResponseWriter, *http.Request) {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/users/example-org":
			kind := "User"
			if org {
				kind = "Organization"
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"login": "example-org", "type": kind})
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/packages/container/fleet-delivery/versions"):
			from := 0
			if r.URL.Query().Get("page") == "2" {
				from = githubPageSize
			}
			var page []map[string]any
			for i := from; i < n && i < from+githubPageSize; i++ {
				tags := []string{}
				if i > 0 {
					tags = append(tags, fmt.Sprintf("v%d", i))
				}
				page = append(page, map[string]any{
					"id": 1000 + i, "name": fmt.Sprintf("sha256:%064d", i), "created_at": pushed.Format(time.RFC3339),
					"metadata": map[string]any{"package_type": "container", "container": map[string]any{"tags": tags}},
				})
			}
			_ = json.NewEncoder(w).Encode(append([]map[string]any{}, page...))
		case r.Method == http.MethodDelete:
			w.WriteHeader(http.StatusNoContent)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}
}

func TestGitHubPackageVersions(t *testing.T) {
	for _, org := range []bool{false, true} {
		f, got, specs := fake(t, false, githubPackages(org, githubPageSize+2))
		versions, err := f.PackageVersions(context.Background(), "example-org", "fleet-delivery")
		if err != nil {
			t.Fatal(err)
		}
		if len(versions) != githubPageSize+2 {
			t.Fatalf("%d versions, want %d", len(versions), githubPageSize+2)
		}
		first, last := versions[0], versions[len(versions)-1]
		if first.ID != "1000" || len(first.Tags) != 0 || !first.Created.Equal(pushed) {
			t.Fatalf("first = %+v", first)
		}
		if last.ID != fmt.Sprint(1000+githubPageSize+1) || len(last.Tags) != 1 || last.Tags[0] != fmt.Sprintf("v%d", githubPageSize+1) {
			t.Fatalf("last = %+v", last)
		}
		owner := "/users/example-org"
		if org {
			owner = "/orgs/example-org"
		}
		want := owner + "/packages/container/fleet-delivery/versions"
		if len(*got) != 3 || (*got)[1].Path != want || (*got)[1].Query != "page=1&per_page=100" ||
			(*got)[2].Path != want || (*got)[2].Query != "page=2&per_page=100" {
			t.Fatalf("org %v: sent %+v", org, *got)
		}
		if len(*specs) != 0 {
			t.Fatalf("a list went through the gate: %+v", *specs)
		}
	}
}

func TestGitHubDeletePackageVersion(t *testing.T) {
	for _, org := range []bool{false, true} {
		f, got, specs := fake(t, false, githubPackages(org, 1))
		if err := f.DeletePackageVersion(context.Background(), "example-org", "fleet-delivery", PackageVersion{ID: "1007"}); err != nil {
			t.Fatal(err)
		}
		want := "/users/example-org/packages/container/fleet-delivery/versions/1007"
		if org {
			want = "/orgs/example-org/packages/container/fleet-delivery/versions/1007"
		}
		if len(*got) != 2 || (*got)[1].Method != "DELETE" || (*got)[1].Path != want {
			t.Fatalf("org %v: sent %+v", org, *got)
		}
		if len(*specs) != 1 || !(*specs)[0].Changes || (*specs)[0].Name != "DELETE" || !strings.HasSuffix((*specs)[0].Args[0], want) {
			t.Fatalf("admitted %+v", *specs)
		}
	}
}

func TestGiteaPackageVersions(t *testing.T) {
	f, got, _ := fake(t, true, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode([]map[string]any{
			{"type": "container", "name": "fleet-delivery", "version": "0123456789abcdef0123456789abcdef", "created_at": pushed.Format(time.RFC3339)},
			{"type": "container", "name": "fleet-delivery", "version": "sha256:" + strings.Repeat("a", 64), "created_at": pushed.Format(time.RFC3339)},
			// Found by the part of its name that matches, and of another type:
			// neither is this package.
			{"type": "container", "name": "fleet-delivery-old", "version": "init", "created_at": pushed.Format(time.RFC3339)},
			{"type": "generic", "name": "fleet-delivery", "version": "1.0", "created_at": pushed.Format(time.RFC3339)},
		})
	})
	versions, err := f.PackageVersions(context.Background(), "example-org", "fleet-delivery")
	if err != nil {
		t.Fatal(err)
	}
	if len(versions) != 2 {
		t.Fatalf("versions = %+v", versions)
	}
	if v := versions[0]; v.ID != "0123456789abcdef0123456789abcdef" || len(v.Tags) != 1 || v.Tags[0] != v.ID || !v.Created.Equal(pushed) {
		t.Fatalf("tagged = %+v", v)
	}
	if v := versions[1]; !strings.HasPrefix(v.ID, "sha256:") || len(v.Tags) != 0 {
		t.Fatalf("untagged = %+v", v)
	}
	if len(*got) != 1 || (*got)[0].Path != "/sub/api/v1/packages/example-org" ||
		(*got)[0].Query != "limit=50&page=1&q=fleet-delivery&type=container" {
		t.Fatalf("sent %+v", *got)
	}
}

func TestGiteaDeletePackageVersion(t *testing.T) {
	f, got, specs := fake(t, true, status(http.StatusNoContent))
	if err := f.DeletePackageVersion(context.Background(), "example-org", "fleet-delivery", PackageVersion{ID: "0123456789abcdef0123456789abcdef"}); err != nil {
		t.Fatal(err)
	}
	want := "/sub/api/v1/packages/example-org/container/fleet-delivery/0123456789abcdef0123456789abcdef"
	if len(*got) != 1 || (*got)[0].Method != "DELETE" || (*got)[0].Path != want {
		t.Fatalf("sent %+v", *got)
	}
	if len(*specs) != 1 || (*specs)[0].Name != "DELETE" {
		t.Fatalf("admitted %+v", *specs)
	}
}

func TestPackageVersionsError(t *testing.T) {
	f, _, _ := fake(t, false, status(http.StatusForbidden))
	_, err := f.PackageVersions(context.Background(), "example-org", "fleet-delivery")
	if err == nil || !strings.Contains(err.Error(), "403") {
		t.Fatalf("err = %v", err)
	}
}
