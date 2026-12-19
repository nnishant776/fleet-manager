package forge

import (
	"context"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
)

var _ Packages = API{}

// githubPageSize is how many versions one page of GitHub's list holds, the
// most it gives.
const githubPageSize = 100

// githubVersion is a package version as GitHub's API gives it.
type githubVersion struct {
	ID        int64     `json:"id"`
	CreatedAt time.Time `json:"created_at"`
	Metadata  struct {
		Container struct {
			Tags []string `json:"tags"`
		} `json:"container"`
	} `json:"metadata"`
}

// giteaPackage is a package version as a Gitea's or a Forgejo's API gives
// it: one entry per version, named by its tag, or by its digest when no tag
// names it.
type giteaPackage struct {
	Type      string    `json:"type"`
	Name      string    `json:"name"`
	Version   string    `json:"version"`
	CreatedAt time.Time `json:"created_at"`
}

// githubOwner is where GitHub's API keeps owner's packages: users/<owner>,
// or orgs/<owner> for an organization.
func (self API) githubOwner(ctx context.Context, owner string) ([]string, error) {
	var who struct {
		Type string `json:"type"`
	}
	if err := self.call(ctx, http.MethodGet, []string{"users", url.PathEscape(owner)}, nil, nil, &who); err != nil {
		return nil, err
	}
	if who.Type == "Organization" {
		return []string{"orgs", url.PathEscape(owner)}, nil
	}
	return []string{"users", url.PathEscape(owner)}, nil
}

// PackageVersions lists the versions of owner's container package name,
// page by page.
func (self API) PackageVersions(ctx context.Context, owner, name string) ([]PackageVersion, error) {
	if self.Gitea {
		return self.giteaVersions(ctx, owner, name)
	}
	at, err := self.githubOwner(ctx, owner)
	if err != nil {
		return nil, err
	}
	path := slices.Concat(at, []string{"packages", "container", url.PathEscape(name), "versions"})
	var all []PackageVersion
	for page := 1; ; page++ {
		var got []githubVersion
		query := url.Values{"per_page": {strconv.Itoa(githubPageSize)}, "page": {strconv.Itoa(page)}}
		if err := self.call(ctx, http.MethodGet, path, query, nil, &got); err != nil {
			return nil, err
		}
		for _, v := range got {
			tags := slices.DeleteFunc(slices.Clone(v.Metadata.Container.Tags), func(t string) bool { return t == "" })
			all = append(all, PackageVersion{ID: strconv.FormatInt(v.ID, 10), Tags: tags, Created: v.CreatedAt})
		}
		if len(got) < githubPageSize {
			return all, nil
		}
	}
}

// giteaVersions lists them from a Gitea's or a Forgejo's API, which finds
// packages by a part of their name: only those of exactly this name are
// taken.
func (self API) giteaVersions(ctx context.Context, owner, name string) ([]PackageVersion, error) {
	var all []PackageVersion
	for page := 1; ; page++ {
		var got []giteaPackage
		query := url.Values{"type": {"container"}, "q": {name}, "limit": {strconv.Itoa(pageSize)}, "page": {strconv.Itoa(page)}}
		if err := self.call(ctx, http.MethodGet, []string{"packages", url.PathEscape(owner)}, query, nil, &got); err != nil {
			return nil, err
		}
		for _, p := range got {
			if p.Type != "container" || p.Name != name {
				continue
			}
			v := PackageVersion{ID: p.Version, Created: p.CreatedAt}
			if !strings.HasPrefix(p.Version, "sha256:") {
				v.Tags = []string{p.Version}
			}
			all = append(all, v)
		}
		if len(got) < pageSize {
			return all, nil
		}
	}
}

// DeletePackageVersion deletes the version v of owner's container package
// name.
func (self API) DeletePackageVersion(ctx context.Context, owner, name string, v PackageVersion) error {
	if self.Gitea {
		path := []string{"packages", url.PathEscape(owner), "container", url.PathEscape(name), url.PathEscape(v.ID)}
		return self.call(ctx, http.MethodDelete, path, nil, nil, nil)
	}
	at, err := self.githubOwner(ctx, owner)
	if err != nil {
		return err
	}
	path := slices.Concat(at, []string{"packages", "container", url.PathEscape(name), "versions", url.PathEscape(v.ID)})
	return self.call(ctx, http.MethodDelete, path, nil, nil, nil)
}
