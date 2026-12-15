// Package delivery is what the maintainer's side of delivery through a store
// needs, apart from running commands: the manifest a delivery/<host> tag
// holds, read and written exactly as the hosts read it, and (store.go) the
// content id, the signed requests and the store's HTTP API. It follows the
// Interfaces section of the host-delivery plan; a change there is a change
// here, and on the hosts and the store too.
package delivery

import (
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Format is the manifest format this code writes and reads.
const Format = 1

// TagPrefix is where a host's manifest lives: the tag delivery/<host>.
const TagPrefix = "delivery/"

// The forms of a manifest's fields.
var (
	hostRe   = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,62}$`)
	idRe     = regexp.MustCompile(`^[0-9a-f]{32}$`)
	commitRe = regexp.MustCompile(`^[0-9a-f]{40}$`)
	timeRe   = regexp.MustCompile(`^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}Z$`)
)

// ValidHost says whether a host's name is one a manifest may hold. A user's
// name has the same form: the grammar leaves it open, and this is the safer
// reading, since it ends up in a ref name too.
func ValidHost(name string) bool { return hostRe.MatchString(name) }

// ValidID says whether a delivery id has its form: 32 hex digits.
func ValidID(id string) bool { return idRe.MatchString(id) }

// ValidCommit says whether a commit has the form a manifest takes: 40 hex.
func ValidCommit(c string) bool { return commitRe.MatchString(c) }

// Floor is one user line: the user's branch, user/<name>, as the maintainer
// saw it when signing. A host takes that commit or one that descends from it.
type Floor struct {
	User   string
	Commit string
}

// Manifest is what a delivery/<host> tag's message says, field by field.
type Manifest struct {
	Host     string
	ID       string
	Store    string
	Config   string  // the inventory's host/<name> tip
	Secrets  string  // the secrets repository's host/<name> tip
	Users    []Floor // in the order hosts/<name>.yaml lists them
	NotAfter time.Time
}

// FormatTime writes a time as the manifest and the store take it: RFC 3339,
// UTC, whole seconds, Z.
func FormatTime(t time.Time) string { return t.UTC().Format("2006-01-02T15:04:05Z") }

// ParseTime reads a time in that form, and only that form.
func ParseTime(s string) (time.Time, error) {
	if !timeRe.MatchString(s) {
		return time.Time{}, fmt.Errorf("%q is not a time of the form YYYY-MM-DDTHH:MM:SSZ", s)
	}
	t, err := time.Parse("2006-01-02T15:04:05Z", s)
	if err != nil {
		return time.Time{}, fmt.Errorf("%q is not a time: %w", s, err)
	}
	return t, nil
}

// Check says what is wrong with a manifest's fields, if anything.
func (m Manifest) Check() error {
	switch {
	case !ValidHost(m.Host):
		return fmt.Errorf("host %q is not a host's name", m.Host)
	case !ValidID(m.ID):
		return fmt.Errorf("id %q is not 32 hex digits", m.ID)
	case !validStore(m.Store):
		return fmt.Errorf("store %q is not an https:// or oci:// address on one line", m.Store)
	case !ValidCommit(m.Config):
		return fmt.Errorf("config %q is not a commit", m.Config)
	case !ValidCommit(m.Secrets):
		return fmt.Errorf("secrets %q is not a commit", m.Secrets)
	case m.NotAfter.IsZero():
		return errors.New("not-after is not set")
	}
	seen := map[string]bool{}
	for _, u := range m.Users {
		switch {
		case !ValidHost(u.User):
			return fmt.Errorf("user %q is not a user's name", u.User)
		case seen[u.User]:
			return fmt.Errorf("user %s is listed twice", u.User)
		case !ValidCommit(u.Commit):
			return fmt.Errorf("user %s: %q is not a commit", u.User, u.Commit)
		}
		seen[u.User] = true
	}
	return nil
}

// validStore is where a host fetches from, as a manifest may hold it: a
// store's base address, https:// with a host and nothing that would break
// the line, or a registry's oci://<registry>/<repository> (oci.go).
func validStore(s string) bool {
	if IsOCI(s) {
		_, err := ParseOCI(s)
		return err == nil
	}
	host, ok := strings.CutPrefix(s, "https://")
	return ok && host != "" && !strings.ContainsAny(s, " \t\r\n") && !strings.HasPrefix(host, "/")
}

// Text is the manifest as the tag's message: exactly the fields, one per
// line, in their order, each line ending in LF, nothing before or after.
func (m Manifest) Text() (string, error) {
	if err := m.Check(); err != nil {
		return "", err
	}
	var b strings.Builder
	fmt.Fprintf(&b, "format: %d\n", Format)
	fmt.Fprintf(&b, "host: %s\n", m.Host)
	fmt.Fprintf(&b, "id: %s\n", m.ID)
	fmt.Fprintf(&b, "store: %s\n", m.Store)
	fmt.Fprintf(&b, "config: %s\n", m.Config)
	fmt.Fprintf(&b, "secrets: %s\n", m.Secrets)
	for _, u := range m.Users {
		fmt.Fprintf(&b, "user: %s %s\n", u.User, u.Commit)
	}
	fmt.Fprintf(&b, "not-after: %s\n", FormatTime(m.NotAfter))
	return b.String(), nil
}

// Parse reads a tag's message as a manifest, strictly: exactly the lines of
// format 1, in their order, each ending in LF, with nothing before, between or
// after them. Any other key, order, duplicate or form is refused.
func Parse(text string) (Manifest, error) {
	var m Manifest
	if !strings.HasSuffix(text, "\n") {
		return m, errors.New("the manifest does not end with a newline")
	}
	lines := strings.Split(strings.TrimSuffix(text, "\n"), "\n")
	field := func(i int, key string) (string, error) {
		if i >= len(lines) {
			return "", fmt.Errorf("line %d: %s is missing", i+1, key)
		}
		v, ok := strings.CutPrefix(lines[i], key+": ")
		if !ok {
			return "", fmt.Errorf("line %d: want %s:, have %q", i+1, key, lines[i])
		}
		if v == "" || strings.ContainsAny(v, " \t\r") && key != "user" {
			return "", fmt.Errorf("line %d: %q is not a value for %s", i+1, v, key)
		}
		return v, nil
	}
	v, err := field(0, "format")
	if err != nil {
		return m, err
	}
	if v != strconv.Itoa(Format) {
		return m, fmt.Errorf("format %q is not one this fleetmgr reads (%d)", v, Format)
	}
	for i, f := range []struct {
		key string
		to  *string
	}{{"host", &m.Host}, {"id", &m.ID}, {"store", &m.Store}, {"config", &m.Config}, {"secrets", &m.Secrets}} {
		if *f.to, err = field(i+1, f.key); err != nil {
			return m, err
		}
	}
	i := 6
	for ; i < len(lines) && strings.HasPrefix(lines[i], "user: "); i++ {
		v, _ := field(i, "user")
		parts := strings.Split(v, " ")
		if len(parts) != 2 {
			return m, fmt.Errorf("line %d: want user: <name> <commit>, have %q", i+1, lines[i])
		}
		m.Users = append(m.Users, Floor{User: parts[0], Commit: parts[1]})
	}
	v, err = field(i, "not-after")
	if err != nil {
		return m, err
	}
	if m.NotAfter, err = ParseTime(v); err != nil {
		return m, fmt.Errorf("line %d: not-after: %w", i+1, err)
	}
	if i+1 != len(lines) {
		return m, fmt.Errorf("line %d: %q follows not-after", i+2, lines[i+1])
	}
	if err := m.Check(); err != nil {
		return m, err
	}
	return m, nil
}

// Tag is a delivery tag as git keeps it: the annotated tag object, whose
// message is the manifest and whose tagger date is when it was signed.
type Tag struct {
	Name     string    // delivery/<host>
	Target   string    // the commit it points at, the manifest's config
	Tagger   time.Time // the signing time
	Manifest Manifest
}

// sigStart begins the SSH signature git puts after a signed tag's message.
const sigStart = "-----BEGIN SSH SIGNATURE-----\n"

// ParseTag reads a tag object as git cat-file tag prints it: its headers,
// a blank line, the manifest, then the signature. Whether the signature is
// good is for git verify-tag to say; this checks that the tag is a manifest,
// pointing at the commit the manifest names as config, named after its host.
func ParseTag(raw string) (Tag, error) {
	var t Tag
	head, rest, ok := strings.Cut(raw, "\n\n")
	if !ok {
		return t, errors.New("the tag has no message")
	}
	headers := map[string]string{}
	for _, line := range strings.Split(head, "\n") {
		k, v, ok := strings.Cut(line, " ")
		if !ok || headers[k] != "" {
			return t, fmt.Errorf("the tag's header %q is not one line of a tag", line)
		}
		headers[k] = v
	}
	if headers["type"] != "commit" {
		return t, fmt.Errorf("the tag points at a %s, not a commit", headers["type"])
	}
	t.Name, t.Target = headers["tag"], headers["object"]
	tagger, err := taggerTime(headers["tagger"])
	if err != nil {
		return t, err
	}
	t.Tagger = tagger
	msg, _, signed := strings.Cut(rest, sigStart)
	if !signed {
		return t, errors.New("the tag is not signed with SSH")
	}
	if t.Manifest, err = Parse(msg); err != nil {
		return t, fmt.Errorf("the manifest: %w", err)
	}
	switch {
	case t.Name != TagPrefix+t.Manifest.Host:
		return t, fmt.Errorf("the tag %s holds the manifest of %s", t.Name, t.Manifest.Host)
	case t.Target != t.Manifest.Config:
		return t, fmt.Errorf("the tag points at %s, but its manifest names config %s", t.Target, t.Manifest.Config)
	}
	return t, nil
}

// taggerTime reads the time of a tagger line: name <email> seconds zone.
func taggerTime(line string) (time.Time, error) {
	end := strings.LastIndex(line, "> ")
	if end < 0 {
		return time.Time{}, fmt.Errorf("the tagger %q has no date", line)
	}
	f := strings.Fields(line[end+2:])
	if len(f) != 2 {
		return time.Time{}, fmt.Errorf("the tagger %q has no date", line)
	}
	secs, err := strconv.ParseInt(f[0], 10, 64)
	if err != nil {
		return time.Time{}, fmt.Errorf("the tagger's date %q is not a time", f[0])
	}
	return time.Unix(secs, 0).UTC(), nil
}

// Window is how long a manifest is good for, from a number of days.
func Window(days int) time.Duration { return time.Duration(days) * 24 * time.Hour }

// TooLong says whether a manifest's not-after is more than twice the window
// after its tagger date, which hosts refuse.
func (t Tag) TooLong(window time.Duration) bool { return t.Manifest.NotAfter.Sub(t.Tagger) > 2*window }
