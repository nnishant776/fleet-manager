package secrets

import (
	"strings"
	"testing"
)

func TestCheckBundleRecipient(t *testing.T) {
	const age = "age1pq1hostage"
	for name, c := range map[string]struct{ bundle, want string }{
		"absent is allowed":      {"", ""},
		"post-quantum":           {"age1pq1hostbundle", ""},
		"classic is refused":     {"age1vqk5ztslmuzddvyphz46t4v6cnfaedtx6hr36xjcva59fjguas4s7qkzrd", "classic bundle key"},
		"the age key is refused": {age, "same as age_recipient"},
		"malformed is refused":   {"age1pq1UPPER", "malformed bundle_recipient"},
		"not an age key":         {"ssh-ed25519 AAAA", "malformed bundle_recipient"},
	} {
		err := CheckBundleRecipient(c.bundle, age)
		switch {
		case c.want == "" && err != nil:
			t.Errorf("%s: %v", name, err)
		case c.want != "" && (err == nil || !strings.Contains(err.Error(), c.want)):
			t.Errorf("%s: got %v, want it to say %q", name, err, c.want)
		}
	}
}
