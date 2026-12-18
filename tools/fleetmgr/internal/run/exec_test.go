package run

import "testing"

func TestQuoteMatchesWhatAShellWouldNeed(t *testing.T) {
	for in, want := range map[string]string{
		"plain":                 "plain",
		"/var/lib/fleet":        "/var/lib/fleet",
		`["hotspot"]`:           `'["hotspot"]'`,
		"it's":                  `'it'\''s'`,
		"":                      "''",
		"KEY=value with spaces": "'KEY=value with spaces'",
	} {
		if got := Quote(in); got != want {
			t.Errorf("Quote(%q) = %s, want %s", in, got, want)
		}
	}
}
