package secrets

import (
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"testing"
)

func TestCheckEnrollmentSum(t *testing.T) {
	doc := "version: 1\nhost: desk1\n"
	s := sha256.Sum256([]byte(doc))
	full := hex.EncodeToString(s[:])
	spaced := regexpFours(full)
	flipped := "0" + full[1:]
	if full[0] == '0' {
		flipped = "1" + full[1:]
	}
	for _, c := range []struct {
		name, given, want string
	}{
		{"the full hash", full, ""},
		{"32 digits", full[:32], ""},
		{"spaces in fours", spaced, ""},
		{"as the screen shows it", "sha256: " + spaced, ""},
		{"capitals", strings.ToUpper(full), ""},
		{"31 digits", full[:31], "at least its first 32"},
		{"empty", "", "no sha256"},
		{"not hex", full[:31] + "g", "hex digits only"},
		{"another file", flipped, "not the file the host made"},
		{"a wrong tail", full[:32] + "0000", "not the file the host made"},
	} {
		err := CheckEnrollmentSum(doc, c.given)
		switch {
		case c.want == "" && err != nil:
			t.Errorf("%s: %v", c.name, err)
		case c.want != "" && (err == nil || !strings.Contains(err.Error(), c.want)):
			t.Errorf("%s: got %v, want %q", c.name, err, c.want)
		}
	}
}

func regexpFours(s string) string {
	var parts []string
	for len(s) > 0 {
		n := min(4, len(s))
		parts = append(parts, s[:n])
		s = s[n:]
	}
	return strings.Join(parts, " ")
}
