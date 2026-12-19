package remote

// KeyLogin is a login that tests a key: it offers Key alone, a key file or
// the .pub of a key an agent holds, by public key only, over a connection
// of its own, with -v, so that the caller can read which key the host
// accepted.
type KeyLogin struct {
	To  string // user@address
	Key string // what ssh -i takes
	// NoAgent keeps ssh from taking any key from an agent, for a key file
	// tried alone.
	NoAgent bool
	// Ask lets the login ask on the terminal, for a security key's PIN or
	// touch: no batch mode, so the host's key must be known already, and no
	// password or keyboard login in its place.
	Ask bool
}

// Args are ssh's arguments for the login, to run script on the host.
func (self KeyLogin) Args(script string) []string {
	args := []string{"-v", "-o", "ForwardAgent=no", "-o", "ConnectTimeout=10"}
	args = append(args, ControlOptions("")...)
	args = append(args, "-o", "IdentitiesOnly=yes", "-o", "PreferredAuthentications=publickey")
	if self.NoAgent {
		args = append(args, "-o", "IdentityAgent=none")
	}
	if self.Ask {
		args = append(args, "-o", "BatchMode=no", "-o", "StrictHostKeyChecking=yes",
			"-o", "PasswordAuthentication=no", "-o", "KbdInteractiveAuthentication=no")
	} else {
		args = append(args, "-o", "BatchMode=yes")
	}
	return append(args, "-i", self.Key, self.To, script)
}
