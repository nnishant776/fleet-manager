// Package trust keeps what the maintainer trusts of each repository, outside
// every checkout: a copy of its fleet/allowed_signers, which commits are
// checked against, and the trusted commit of each of its branches.
//
// A checkout's own signers file cannot be the judge: a pushed commit that
// adds a key, signed with that key, would approve itself once pulled. A
// signed commit is not enough either: an old one, served again, is signed
// too, and a tool that builds on it (publish cuts every host's branch from
// main as a new commit that you sign) would launder the rollback. Hosts
// refuse both with the system they already run and their accepted records;
// this gives the maintainer's machine the same footing.
//
// Both live in $XDG_STATE_HOME/fleet/repos/<id>, where <id> is RepoID of the
// repository's address: allowed_signers, and trusted/<branch>, one line, a
// full commit hash; a branch with a / is a nested path
// (trusted/host/laptop1).
package trust

import (
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/appdirs"
	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/fsx"
)

var scpLike = regexp.MustCompile(`^(?:[^@/:]+@)?([^/:]+):(.+)$`)

// RepoID is a repository's address as a relative path, host/owner/repo,
// the same however the address is written: git@host:o/r.git, ssh://, https://,
// and the git+ forms of flake references.
func RepoID(address string) (string, error) {
	a := strings.TrimPrefix(address, "git+")
	var host, path string
	if m := scpLike.FindStringSubmatch(a); m != nil && !strings.Contains(a, "://") {
		host, path = m[1], m[2]
	} else {
		u, err := url.Parse(a)
		switch {
		case err == nil && u.Scheme == "file" && u.Host == "":
			// A repository on this machine: a mirror, or a test's forge.
			host, path = "file", u.Path
		case err != nil || u.Host == "":
			return "", fmt.Errorf("%q is not a repository address", address)
		default:
			host, path = u.Hostname(), u.Path
		}
	}
	path = strings.TrimSuffix(strings.Trim(path, "/"), ".git")
	parts := strings.Split(path, "/")
	for _, p := range parts {
		if p == "" || p == "." || p == ".." {
			return "", fmt.Errorf("%q is not a repository address", address)
		}
	}
	return strings.ToLower(host) + "/" + path, nil
}

// SignersCopy is where the copy of the signers for the repository at address
// lives.
func SignersCopy(address string) (string, error) {
	id, err := RepoID(address)
	if err != nil {
		return "", err
	}
	dir, err := appdirs.State()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "repos", filepath.FromSlash(id), "allowed_signers"), nil
}

// WriteSignersCopy writes the copy, its folder readable by the owner only.
func WriteSignersCopy(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	return fsx.WriteFile(path, data, 0o644)
}

// ErrNoSignersCopy is returned when there is no copy for a repository yet.
var ErrNoSignersCopy = errors.New("no copy of the keys you trust")

// Signers reads the copy for the repository at address.
func Signers(address string) (path string, keys []SignerKey, err error) {
	path, err = SignersCopy(address)
	if err != nil {
		return "", nil, err
	}
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return path, nil, ErrNoSignersCopy
	}
	if err != nil {
		return path, nil, err
	}
	keys, err = ParseSigners(data)
	return path, keys, err
}

// TrustedPath is where the trusted commit of a branch of the repository at
// address is recorded.
func TrustedPath(address, branch string) (string, error) {
	id, err := RepoID(address)
	if err != nil {
		return "", err
	}
	for _, p := range strings.Split(branch, "/") {
		if p == "" || p == "." || p == ".." {
			return "", fmt.Errorf("%q is not a branch name", branch)
		}
	}
	dir, err := appdirs.State()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "repos", filepath.FromSlash(id), "trusted", filepath.FromSlash(branch)), nil
}

var commitHash = regexp.MustCompile(`^[0-9a-f]{40}([0-9a-f]{24})?$`)

// ReadTrusted is the recorded commit of the branch, or "" when there is none.
func ReadTrusted(address, branch string) (string, error) {
	p, err := TrustedPath(address, branch)
	if err != nil {
		return "", err
	}
	data, err := os.ReadFile(p)
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	rec := strings.TrimSpace(string(data))
	if !commitHash.MatchString(rec) {
		return "", fmt.Errorf("%s does not hold a commit hash: remove it to trust the branch afresh", p)
	}
	return rec, nil
}

// WriteTrusted records commit as the branch's trusted one: atomically, the
// file readable by the owner only, its folders too.
func WriteTrusted(address, branch, commit string) error {
	p, err := TrustedPath(address, branch)
	if err != nil {
		return err
	}
	if !commitHash.MatchString(commit) {
		return fmt.Errorf("%q is not a full commit hash", commit)
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return err
	}
	return fsx.WriteFile(p, []byte(commit+"\n"), 0o600)
}

// RemoveTrusted drops the record of a branch, as the branch goes away. A
// branch without a record is fine.
func RemoveTrusted(address, branch string) error {
	p, err := TrustedPath(address, branch)
	if err != nil {
		return err
	}
	if err := os.Remove(p); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// Records are the trusted commits kept for the repository with the id,
// branch to commit.
func Records(id string) (map[string]string, error) {
	dir, err := appdirs.State()
	if err != nil {
		return nil, err
	}
	root := filepath.Join(dir, "repos", filepath.FromSlash(id), "trusted")
	records := map[string]string{}
	err = filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return nil
			}
			return err
		}
		if d.IsDir() || strings.HasSuffix(p, ".tmp") {
			return nil
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, p)
		if err != nil {
			return err
		}
		records[filepath.ToSlash(rel)] = strings.TrimSpace(string(data))
		return nil
	})
	return records, err
}

// KnownIDs are the repositories that have trusted commits or a copy of their
// signers kept, sorted.
func KnownIDs() ([]string, error) {
	dir, err := appdirs.State()
	if err != nil {
		return nil, err
	}
	root := filepath.Join(dir, "repos")
	var ids []string
	err = filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return nil
			}
			return err
		}
		if !d.IsDir() || p == root {
			return nil
		}
		_, errSigners := os.Stat(filepath.Join(p, "allowed_signers"))
		st, errTrusted := os.Stat(filepath.Join(p, "trusted"))
		if errSigners == nil || (errTrusted == nil && st.IsDir()) {
			rel, err := filepath.Rel(root, p)
			if err != nil {
				return err
			}
			ids = append(ids, filepath.ToSlash(rel))
			return filepath.SkipDir
		}
		return nil
	})
	sort.Strings(ids)
	return ids, err
}
