package remote

import "strings"

// Trouble is what went wrong with ssh itself, read from its message; the
// caller says it in its own words.
type Trouble int

const (
	// NoTrouble: ssh did its part. A failure, if any, is the command's on
	// the host.
	NoTrouble Trouble = iota
	// UnknownName: the host's name resolves to no address.
	UnknownName
	// ChangedKey: the host shows a different key from the one known for it.
	ChangedKey
	// UnknownKey: no key is known for the host yet.
	UnknownKey
	// Refused: nothing at the address accepts SSH.
	Refused
	// NoAnswer: the address does not answer.
	NoAnswer
	// Denied: the host refused every key offered.
	Denied
)

// TroubleOf reads a login's exit code and stderr. ssh exits with 255 when
// it failed itself; any other code is the command's on the host, and is no
// trouble of ssh's.
func TroubleOf(code int, stderr string) Trouble {
	if code != 255 {
		return NoTrouble
	}
	switch {
	case strings.Contains(stderr, "Could not resolve hostname"):
		return UnknownName
	case strings.Contains(stderr, "REMOTE HOST IDENTIFICATION HAS CHANGED"):
		return ChangedKey
	case strings.Contains(stderr, "Host key verification failed"):
		return UnknownKey
	case strings.Contains(stderr, "Connection refused"):
		return Refused
	case strings.Contains(stderr, "timed out"), strings.Contains(stderr, "No route to host"), strings.Contains(stderr, "Network is unreachable"):
		return NoAnswer
	case strings.Contains(stderr, "Permission denied"):
		return Denied
	}
	return NoTrouble
}
