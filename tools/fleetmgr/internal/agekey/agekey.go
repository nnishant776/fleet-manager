// Package agekey holds what the tool knows of age recipients, the public
// halves of age keys: their form, their kind, and how messages show them.
package agekey

import (
	"regexp"
	"strings"
)

var pattern = regexp.MustCompile(`^age1[0-9a-z]+$`)

// Valid says whether recipient has the form of an age recipient: age1, then
// lower-case letters and digits.
func Valid(recipient string) bool { return pattern.MatchString(recipient) }

// PostQuantum says whether an age recipient is a post-quantum one, made by
// age-keygen -pq (ML-KEM-768 with X25519): age1pq1…. A classic X25519
// recipient is age1 and bech32, which never holds a second 1.
func PostQuantum(recipient string) bool { return strings.HasPrefix(recipient, "age1pq1") }

// Short is a recipient as messages show it. A post-quantum one is 1959
// characters long, so only its start is shown, enough to tell keys apart; a
// classic one, 62 characters, is shown whole.
func Short(recipient string) string {
	if len(recipient) <= 70 {
		return recipient
	}
	return recipient[:24] + "…"
}
