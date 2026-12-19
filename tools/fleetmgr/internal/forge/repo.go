// Package forge speaks of the forge that hosts the fleet's repositories:
// GitHub, or a Gitea or Forgejo of your own: a repository's address, read the
// same however it is written, and the forge's HTTP API.
package forge

import (
	"fmt"
	"net/url"
	"regexp"
	"strings"
)

var scpLike = regexp.MustCompile(`^(?:[^@/:]+@)?([^/:]+):(.+)$`)

// Split is a repository's address as its host, lower-cased, and its path,
// the same however the address is written: git@host:o/r.git, ssh://,
// https://, and the git+ forms of flake references. A repository on this
// machine, file:///…, has the host "file".
func Split(address string) (host, path string, err error) {
	a := strings.TrimPrefix(address, "git+")
	if m := scpLike.FindStringSubmatch(a); m != nil && !strings.Contains(a, "://") {
		host, path = m[1], m[2]
	} else {
		u, err := url.Parse(a)
		switch {
		case err == nil && u.Scheme == "file" && u.Host == "":
			// A repository on this machine: a mirror, or a test's forge.
			host, path = "file", u.Path
		case err != nil || u.Host == "":
			return "", "", fmt.Errorf("%q is not a repository address", address)
		default:
			host, path = u.Hostname(), u.Path
		}
	}
	path = strings.TrimSuffix(strings.Trim(path, "/"), ".git")
	for _, p := range strings.Split(path, "/") {
		if p == "" || p == "." || p == ".." {
			return "", "", fmt.Errorf("%q is not a repository address", address)
		}
	}
	return strings.ToLower(host), path, nil
}

// GitHub is the host of github.com's repositories.
const GitHub = "github.com"

// Repo is a repository on a forge: its host, and its owner and name.
type Repo struct{ Host, Owner, Name string }

// ParseRepo reads the address of a repository on a forge, which names an
// owner and a repository: a path of two parts.
func ParseRepo(address string) (Repo, error) {
	host, path, err := Split(address)
	if err != nil {
		return Repo{}, err
	}
	owner, name, ok := strings.Cut(path, "/")
	if host == "file" || !ok || strings.Contains(name, "/") {
		return Repo{}, fmt.Errorf("%q is not the address of a repository on a forge, owner/name", address)
	}
	return Repo{Host: host, Owner: owner, Name: name}, nil
}

// Slug is owner/name, as the forge's own tools name the repository.
func (self Repo) Slug() string { return self.Owner + "/" + self.Name }

// OnGitHub says whether the repository is on github.com.
func (self Repo) OnGitHub() bool { return self.Host == GitHub }

// Same says whether two repositories are one: the same host, and the same
// owner and name, which GitHub reads in any case.
func (self Repo) Same(other Repo) bool {
	if self.Host != other.Host {
		return false
	}
	if self.OnGitHub() {
		return strings.EqualFold(self.Slug(), other.Slug())
	}
	return self.Slug() == other.Slug()
}
