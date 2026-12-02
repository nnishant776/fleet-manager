package store

import (
	"strings"
	"testing"
)

const (
	id1 = "0123456789abcdef0123456789abcdef"
	h64 = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	c64 = "cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc"
	n32 = "0123456789abcdef0123456789abcdef"
)

func TestSignedStringIsExact(t *testing.T) {
	s := Signed{
		Method: "PUT", Host: "store.example.org", Path: "/v1/upload/" + id1,
		BodySHA256: h64, ContentID: c64, ManifestTime: "2026-12-01T10:00:00Z",
		Time: "2026-12-02T10:00:00Z", Nonce: n32,
	}
	got, err := s.String()
	if err != nil {
		t.Fatal(err)
	}
	want := "fleet-store-v1\nPUT\nstore.example.org\n/v1/upload/" + id1 + "\n" + h64 + "\n" + c64 +
		"\n2026-12-01T10:00:00Z\n2026-12-02T10:00:00Z\n" + n32 + "\n"
	if got != want {
		t.Fatalf("got %q\nwant %q", got, want)
	}

	retire := Signed{Method: "POST", Host: "store.example.org", Path: "/v1/retire/" + id1,
		BodySHA256: "-", ContentID: "-", ManifestTime: "-", Time: "2026-12-02T10:00:00Z", Nonce: n32}
	got, err = retire.String()
	if err != nil {
		t.Fatal(err)
	}
	if want := "fleet-store-v1\nPOST\nstore.example.org\n/v1/retire/" + id1 + "\n-\n-\n-\n2026-12-02T10:00:00Z\n" + n32 + "\n"; got != want {
		t.Fatalf("got %q\nwant %q", got, want)
	}

	check := Signed{Method: "POST", Host: "store.example.org", Path: "/v1/check",
		BodySHA256: h64, ContentID: "-", ManifestTime: "-", Time: "2026-12-02T10:00:00Z", Nonce: n32}
	if _, err := check.String(); err != nil {
		t.Fatal(err)
	}
}

func TestSignedStringRefusesBadFields(t *testing.T) {
	good := Signed{
		Method: "PUT", Host: "store.example.org", Path: "/v1/upload/" + id1,
		BodySHA256: h64, ContentID: c64, ManifestTime: "2026-12-01T10:00:00Z",
		Time: "2026-12-02T10:00:00Z", Nonce: n32,
	}
	cases := map[string]func(*Signed){
		"method GET":              func(s *Signed) { s.Method = "GET" },
		"method lowercase":        func(s *Signed) { s.Method = "put" },
		"POST on upload":          func(s *Signed) { s.Method = "POST" },
		"newline in host":         func(s *Signed) { s.Host = "store.example.org\nPUT" },
		"uppercase host":          func(s *Signed) { s.Host = "Store.example.org" },
		"host with port":          func(s *Signed) { s.Host = "store.example.org:443" },
		"read path":               func(s *Signed) { s.Path = "/v1/bundles/" + id1 },
		"short id":                func(s *Signed) { s.Path = "/v1/upload/0123" },
		"uppercase id":            func(s *Signed) { s.Path = "/v1/upload/" + strings.ToUpper(id1) },
		"dot dot":                 func(s *Signed) { s.Path = "/v1/upload/../retire/" + id1 },
		"trailing newline path":   func(s *Signed) { s.Path = "/v1/upload/" + id1 + "\n" },
		"body hash dash":          func(s *Signed) { s.BodySHA256 = "-" },
		"body hash uppercase":     func(s *Signed) { s.BodySHA256 = strings.ToUpper(h64) },
		"content id short":        func(s *Signed) { s.ContentID = c64[:63] },
		"manifest time dash":      func(s *Signed) { s.ManifestTime = "-" },
		"manifest time offset":    func(s *Signed) { s.ManifestTime = "2026-12-01T10:00:00+01:00" },
		"manifest time fraction":  func(s *Signed) { s.ManifestTime = "2026-12-01T10:00:00.5Z" },
		"manifest time not real":  func(s *Signed) { s.ManifestTime = "2026-02-30T10:00:00Z" },
		"time missing":            func(s *Signed) { s.Time = "" },
		"time with newline":       func(s *Signed) { s.Time = "2026-12-02T10:00:00Z\n" },
		"nonce short":             func(s *Signed) { s.Nonce = n32[:31] },
		"nonce uppercase":         func(s *Signed) { s.Nonce = strings.ToUpper(n32) },
		"nonce with extra fields": func(s *Signed) { s.Nonce = n32 + "\nx" },
	}
	for name, change := range cases {
		s := good
		change(&s)
		if _, err := s.String(); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	retire := Signed{Method: "POST", Host: "store.example.org", Path: "/v1/retire/" + id1,
		BodySHA256: h64, ContentID: "-", ManifestTime: "-", Time: "2026-12-02T10:00:00Z", Nonce: n32}
	if _, err := retire.String(); err == nil {
		t.Error("retire with a body hash: accepted")
	}
	check := Signed{Method: "POST", Host: "store.example.org", Path: "/v1/check",
		BodySHA256: "-", ContentID: "-", ManifestTime: "-", Time: "2026-12-02T10:00:00Z", Nonce: n32}
	if _, err := check.String(); err == nil {
		t.Error("check with no body hash: accepted")
	}
}

func TestParseTime(t *testing.T) {
	for v, ok := range map[string]bool{
		"2026-12-02T10:00:00Z":      true,
		"2026-12-02T10:00:00z":      false,
		"2026-12-02 10:00:00Z":      false,
		"2026-12-02T10:00:00+00:00": false,
		"2026-13-02T10:00:00Z":      false,
		"2026-12-02T24:00:00Z":      false,
		"":                          false,
	} {
		if _, got := parseTime(v); got != ok {
			t.Errorf("parseTime(%q) = %v", v, got)
		}
	}
}
