package delivery

import (
	"strings"
	"testing"
	"time"
)

const (
	cfg = "1111111111111111111111111111111111111111"
	sec = "2222222222222222222222222222222222222222"
	ua  = "3333333333333333333333333333333333333333"
	ub  = "4444444444444444444444444444444444444444"
	id  = "0123456789abcdef0123456789abcdef"
)

func sample() Manifest {
	return Manifest{Host: "desk1", ID: id, Store: "oci://registry.example.org/fleet", Config: cfg, Secrets: sec,
		Users: []Floor{{"bob", ub}, {"alice", ua}}, NotAfter: time.Date(2026, 12, 16, 8, 30, 0, 0, time.UTC)}
}

const sampleText = "format: 1\n" +
	"host: desk1\n" +
	"id: " + id + "\n" +
	"store: oci://registry.example.org/fleet\n" +
	"config: " + cfg + "\n" +
	"secrets: " + sec + "\n" +
	"user: bob " + ub + "\n" +
	"user: alice " + ua + "\n" +
	"not-after: 2026-12-16T08:30:00Z\n"

// The text is exactly the Interfaces grammar, users in the order given, and
// reads back as the same manifest.
func TestManifestTextAndParseRoundTrip(t *testing.T) {
	text, err := sample().Text()
	if err != nil {
		t.Fatal(err)
	}
	if text != sampleText {
		t.Fatalf("text:\n%s\nwant:\n%s", text, sampleText)
	}
	m, err := Parse(text)
	if err != nil {
		t.Fatal(err)
	}
	if m.Host != "desk1" || m.ID != id || m.Config != cfg || m.Secrets != sec || len(m.Users) != 2 ||
		m.Users[0] != (Floor{"bob", ub}) || m.Users[1] != (Floor{"alice", ua}) || !m.NotAfter.Equal(sample().NotAfter) {
		t.Errorf("parsed %+v", m)
	}
	noUsers := sample()
	noUsers.Users = nil
	text, _ = noUsers.Text()
	if m, err := Parse(text); err != nil || len(m.Users) != 0 {
		t.Errorf("a manifest without users: %v %+v", err, m)
	}
}

// Anything else is refused: other keys, another order, a duplicate, a blank
// line, another form of a value, another format, text before or after.
func TestParseRefusesAnythingElse(t *testing.T) {
	swap := func(a, b string) string { return strings.Replace(sampleText, a, b, 1) }
	cases := map[string]string{
		"no final newline":    strings.TrimSuffix(sampleText, "\n"),
		"CRLF":                strings.ReplaceAll(sampleText, "\n", "\r\n"),
		"a blank line":        swap("host: desk1\n", "host: desk1\n\n"),
		"text before":         "hello\n" + sampleText,
		"text after":          sampleText + "extra: 1\n",
		"a blank line after":  sampleText + "\n",
		"format 2":            swap("format: 1", "format: 2"),
		"no format":           strings.TrimPrefix(sampleText, "format: 1\n"),
		"keys swapped":        swap("host: desk1\nid: "+id, "id: "+id+"\nhost: desk1"),
		"another key":         swap("store:", "url:"),
		"a duplicate host":    swap("host: desk1\n", "host: desk1\nhost: desk1\n"),
		"a duplicate user":    swap("user: alice "+ua, "user: bob "+ua),
		"a user after":        swap("not-after: 2026-12-16T08:30:00Z\n", "not-after: 2026-12-16T08:30:00Z\nuser: carol "+ua+"\n"),
		"a user before":       swap("secrets: "+sec+"\n", "user: carol "+ua+"\nsecrets: "+sec+"\n"),
		"a short commit":      swap("config: "+cfg, "config: 1111111"),
		"an uppercase commit": swap("config: "+cfg, "config: "+strings.ToUpper(strings.Repeat("ab", 20))),
		"a short id":          swap("id: "+id, "id: 0123"),
		"an http store":       swap("oci://", "http://"),
		"an https store":      swap("oci://registry.example.org/fleet", "https://store.example.org"),
		"an upper-case oci":   swap("oci://registry.example.org/fleet", "oci://Registry.example.org/fleet"),
		"an oci query":        swap("oci://registry.example.org/fleet", "oci://registry.example.org/fleet?x=1"),
		"an oci dot-dot":      swap("oci://registry.example.org/fleet", "oci://registry.example.org/fleet/../x"),
		"an oci host alone":   swap("oci://registry.example.org/fleet", "oci://registry.example.org"),
		"a host's bad name":   swap("host: desk1", "host: Desk_1"),
		"a user with spaces":  swap("user: bob "+ub, "user: bob  "+ub),
		"a user without one":  swap("user: bob "+ub, "user: "+ub),
		"a time in a zone":    swap("2026-12-16T08:30:00Z", "2026-12-16T08:30:00+01:00"),
		"a time with parts":   swap("2026-12-16T08:30:00Z", "2026-12-16T08:30:00.5Z"),
		"no not-after":        swap("not-after: 2026-12-16T08:30:00Z\n", ""),
		"a space after":       swap("host: desk1\n", "host: desk1 \n"),
		"no space":            swap("host: desk1", "host:desk1"),
		"a tab":               swap("host: desk1", "host:\tdesk1"),
		"an empty value":      swap("host: desk1", "host: "),
		"a sha256 commit":     swap("config: "+cfg, "config: "+cfg+strings.Repeat("1", 24)),
		"a date that is not":  swap("2026-12-16", "2026-13-45"),
	}
	for name, text := range cases {
		if m, err := Parse(text); err == nil {
			t.Errorf("%s: parsed %+v", name, m)
		}
	}
}

func TestTextRefusesABadManifest(t *testing.T) {
	m := sample()
	m.Users = append(m.Users, Floor{"bob", ua})
	if _, err := m.Text(); err == nil {
		t.Error("wrote a manifest that lists a user twice")
	}
	m = sample()
	m.Store = "oci://registry.example.org/fleet\nhost: other"
	if _, err := m.Text(); err == nil {
		t.Error("wrote a store with a newline in it")
	}
}

func signedTag(name, object, msg string) string {
	return "object " + object + "\ntype commit\ntag " + name + "\ntagger Test <t@example.org> 1733140000 +0100\n\n" + msg +
		"-----BEGIN SSH SIGNATURE-----\nU1NIU0lH\n-----END SSH SIGNATURE-----\n"
}

func TestParseTagReadsTheManifestAndTheSigningTime(t *testing.T) {
	tag, err := ParseTag(signedTag("delivery/desk1", cfg, sampleText))
	if err != nil {
		t.Fatal(err)
	}
	if !tag.Tagger.Equal(time.Unix(1733140000, 0)) || tag.Target != cfg || tag.Manifest.Host != "desk1" {
		t.Errorf("tag %+v", tag)
	}
	for name, raw := range map[string]string{
		"unsigned":                strings.TrimSuffix(signedTag("delivery/desk1", cfg, sampleText), "-----BEGIN SSH SIGNATURE-----\nU1NIU0lH\n-----END SSH SIGNATURE-----\n"),
		"another host's tag":      signedTag("delivery/laptop3", cfg, sampleText),
		"pointing elsewhere":      signedTag("delivery/desk1", sec, sampleText),
		"text after the manifest": signedTag("delivery/desk1", cfg, sampleText+"more\n"),
		"no blank line":           strings.Replace(signedTag("delivery/desk1", cfg, sampleText), "\n\n", "\n", 1),
		"a tree":                  strings.Replace(signedTag("delivery/desk1", cfg, sampleText), "type commit", "type tree", 1),
	} {
		if _, err := ParseTag(raw); err == nil {
			t.Errorf("%s: read as a manifest", name)
		}
	}
}

func TestTooLongIsTwiceTheWindow(t *testing.T) {
	tag := Tag{Tagger: time.Date(2026, 12, 2, 0, 0, 0, 0, time.UTC)}
	tag.Manifest.NotAfter = tag.Tagger.Add(28 * 24 * time.Hour)
	if tag.TooLong(Window(14)) {
		t.Error("twice the window is not too long")
	}
	tag.Manifest.NotAfter = tag.Manifest.NotAfter.Add(time.Second)
	if !tag.TooLong(Window(14)) {
		t.Error("more than twice the window is too long")
	}
}

// A manifest may name a registry's oci:// address as well as a store's.
func TestAManifestNamesAnOCIRegistry(t *testing.T) {
	m := sample()
	m.Store = "oci://ghcr.io/example-org/fleet-delivery"
	text, err := m.Text()
	if err != nil {
		t.Fatal(err)
	}
	got, err := Parse(text)
	if err != nil || got.Store != m.Store {
		t.Errorf("read back %q, %v", got.Store, err)
	}
}
