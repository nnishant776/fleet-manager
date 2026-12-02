// Package store is fleetmgr-store, the service that keeps each delivery
// host's encrypted bundle and serves the newest one (docs/plans: "The store").
// Anyone may read; the maintainer, with a signed request, and CI, with a
// GitHub Actions OIDC token, may add versions. Nothing is ever overwritten
// or deleted by the service.
package store

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"
)

// The patterns every field is checked against before it is used.
var (
	idPattern        = regexp.MustCompile(`^[0-9a-f]{32}$`)
	hex64Pattern     = regexp.MustCompile(`^[0-9a-f]{64}$`)
	noncePattern     = regexp.MustCompile(`^[0-9a-f]{32}$`)
	timePattern      = regexp.MustCompile(`^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}Z$`)
	principalPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._@+-]{0,127}$`)
	hostnamePattern  = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?(\.[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?)*$`)
	signedPath       = regexp.MustCompile(`^/v1/((upload|retire|revive)/[0-9a-f]{32}|check)$`)
)

// SignedPrefix is the first line of every string the maintainer signs.
const SignedPrefix = "fleet-store-v1"

// Namespace is the sshsig namespace of store requests, so that a request
// can never pass for a commit signature, or the other way round.
const Namespace = "fleet-store"

// Signed is what a maintainer's request signs, one field per line. A field
// that does not apply is "-": the body hash and content id of retire and
// revive, the content id and manifest time of check.
type Signed struct {
	Method       string // PUT or POST
	Host         string // the store's hostname, from its configuration
	Path         string // /v1/upload/<id>, /v1/retire/<id>, /v1/revive/<id> or /v1/check
	BodySHA256   string // 64 hex, or -
	ContentID    string // 64 hex, or -
	ManifestTime string // RFC 3339, UTC, seconds, Z; or -
	Time         string // RFC 3339, UTC, seconds, Z
	Nonce        string // 32 hex
}

// String is the exact text that is signed: each field checked against its
// pattern, then each on its own line, every line LF-terminated.
func (s Signed) String() (string, error) {
	if err := s.check(); err != nil {
		return "", err
	}
	return strings.Join([]string{
		SignedPrefix, s.Method, s.Host, s.Path, s.BodySHA256,
		s.ContentID, s.ManifestTime, s.Time, s.Nonce,
	}, "\n") + "\n", nil
}

func (s Signed) check() error {
	switch s.Method {
	case "PUT", "POST":
	default:
		return fmt.Errorf("method %q", s.Method)
	}
	if !hostnamePattern.MatchString(s.Host) {
		return errors.New("hostname")
	}
	if !signedPath.MatchString(s.Path) {
		return errors.New("path")
	}
	upload := strings.HasPrefix(s.Path, "/v1/upload/")
	check := s.Path == "/v1/check"
	if (s.Method == "PUT") != upload {
		return errors.New("method and path")
	}
	// Upload: every field. Check: the body's hash. Retire and revive: none.
	if !fieldIs(s.BodySHA256, upload || check, hex64Pattern) {
		return errors.New("body sha256")
	}
	if !fieldIs(s.ContentID, upload, hex64Pattern) {
		return errors.New("content id")
	}
	if !fieldIs(s.ManifestTime, upload, timePattern) || (upload && !validTime(s.ManifestTime)) {
		return errors.New("manifest time")
	}
	if !timePattern.MatchString(s.Time) || !validTime(s.Time) {
		return errors.New("time")
	}
	if !noncePattern.MatchString(s.Nonce) {
		return errors.New("nonce")
	}
	return nil
}

// fieldIs: a field that applies matches its pattern; one that does not is "-".
func fieldIs(v string, applies bool, p *regexp.Regexp) bool {
	if !applies {
		return v == "-"
	}
	return p.MatchString(v)
}

// parseTime reads a time of the form 2006-01-02T15:04:05Z, and nothing else.
func parseTime(v string) (time.Time, bool) {
	if !timePattern.MatchString(v) {
		return time.Time{}, false
	}
	t, err := time.Parse(time.RFC3339, v)
	if err != nil || t.UTC().Format(time.RFC3339) != v {
		return time.Time{}, false
	}
	return t, true
}

func validTime(v string) bool {
	_, ok := parseTime(v)
	return ok
}
