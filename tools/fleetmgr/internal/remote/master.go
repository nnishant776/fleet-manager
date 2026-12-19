package remote

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
)

// MasterArgs are ssh's arguments for a connection to dest that other logins
// share, through its socket sock, and that does nothing else: no
// forwarding, and no staying open on its own. Where it does not end with
// the program that started it (endsWithParent false: not Linux), its own
// session is an hour's sleep on the host, and it closes when that ends: a
// program killed outright leaves it open an hour at most. Elsewhere it runs
// no command at all (-N). opts are more arguments, such as the key it logs
// in with.
func MasterArgs(sock, dest string, endsWithParent bool, opts ...string) []string {
	args := []string{"-N", "-M", "-S", sock}
	if !endsWithParent {
		args = []string{"-M", "-S", sock, "-o", "RequestTTY=no"}
	}
	args = append(args, "-o", "ControlPersist=no", "-o", "ForwardAgent=no", "-o", "ClearAllForwardings=yes",
		"-o", "BatchMode=yes", "-o", "ConnectTimeout=10", "-o", "ServerAliveInterval=10")
	args = append(append(args, opts...), dest)
	if !endsWithParent {
		args = append(args, "exec sleep 3600")
	}
	return args
}

// ExitArgs are ssh's arguments that ask the shared connection to dest,
// listening at sock, to close.
func ExitArgs(sock, dest string) []string {
	return []string{"-o", "ControlPath=" + sock, "-O", "exit", dest}
}

// ControlDir makes a private directory for shared connections' sockets, in
// runtimeDir (XDG_RUNTIME_DIR) where it can, else in the temporary
// directory, and returns "" if none can be made. A socket's path must fit
// in 104 bytes on macOS and 108 on Linux, so a base whose path is too long
// for that is passed over.
func ControlDir(runtimeDir string) string {
	for _, base := range []string{runtimeDir, os.TempDir(), "/tmp"} {
		if !filepath.IsAbs(base) || len(base)+len("/fleetmgr-ssh-")+10+1+16 >= 100 {
			continue
		}
		if dir, err := os.MkdirTemp(base, "fleetmgr-ssh-"); err == nil {
			return dir
		}
	}
	return ""
}

// Socket is where the shared connection to dest listens, in dir: a short
// name, so that the path fits.
func Socket(dir, dest string) string {
	sum := sha256.Sum256([]byte(dest))
	return filepath.Join(dir, hex.EncodeToString(sum[:8]))
}
