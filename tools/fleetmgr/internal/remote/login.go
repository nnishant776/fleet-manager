// Package remote is how an admin's machine reaches a host over SSH: the
// command lines of a login, of the connection a run's logins share, and of
// a login that tests a key; what a failed login's message means; and the
// key=value facts a host reports. It builds argument lists from plain
// strings, whatever they hold (a caller may pass templates, such as
// {{.address}}, to fill in later), and runs nothing.
package remote

import "strconv"

// Login is a login to a host that runs a script there, with no agent
// forwarded unless Forward says so, never asking for a password or an
// unknown host key (BatchMode): a host whose key is not known fails, and
// says so.
type Login struct {
	To      string // user@address
	Verbose bool   // ssh -v, for code that reads which key the host took
	// Forward is ForwardAgent's value; empty is no.
	Forward string
	// Key logs in with that key alone: IdentitiesOnly, with Key as the
	// IdentityFile, a private key file or the .pub of a key an agent holds.
	Key string
	// Timeout is how long, in seconds, it waits to connect; 0 is 10.
	Timeout int
	// Options are more ssh -o settings, such as ServerAliveInterval=5.
	Options []string
	// Control is the socket of a connection the login goes through, shared
	// with other logins (Master); empty is a connection of the login's own.
	Control string
}

// Args are ssh's arguments for the login, to run script on the host.
func (self Login) Args(script string) []string {
	var args []string
	if self.Verbose {
		args = append(args, "-v")
	}
	forward := self.Forward
	if forward == "" {
		forward = "no"
	}
	args = append(args, "-o", "ForwardAgent="+forward)
	if self.Key != "" {
		args = append(args, KeyOptions(self.Key)...)
	}
	timeout := self.Timeout
	if timeout == 0 {
		timeout = 10
	}
	args = append(args, "-o", "BatchMode=yes", "-o", "ConnectTimeout="+strconv.Itoa(timeout))
	for _, o := range self.Options {
		args = append(args, "-o", o)
	}
	args = append(args, ControlOptions(self.Control)...)
	return append(args, self.To, script)
}

// KeyOptions make a login, or a shared connection, log in with key alone:
// a private key file, or the .pub of a key an agent holds.
func KeyOptions(key string) []string {
	return []string{"-o", "IdentitiesOnly=yes", "-o", "IdentityFile=" + key}
}

// ControlOptions make a login go through the connection whose socket is
// control, if it is open, and never open one that stays; an empty control
// makes it open a connection of its own, never one that is shared, nor one
// the person's own SSH settings keep: for a login that tests a key, or that
// the host lets someone in now, with the keys it has now.
func ControlOptions(control string) []string {
	if control == "" {
		control = "none"
	}
	return []string{"-o", "ControlMaster=no", "-o", "ControlPath=" + control}
}

// ConfigArgs are the arguments of ssh -G for a login as to: the settings
// ssh would log in with, after the person's own SSH settings (HostName).
func ConfigArgs(to string) []string { return []string{"-G", to} }
