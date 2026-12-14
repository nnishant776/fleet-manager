package secrets

import (
	"runtime"
	"slices"
	"strings"

	"github.com/nnishant776/fleet-manager/tools/fleetmgr/internal/engine"
)

// The variables sops reads an age identity from.
const (
	sopsKeyEnv     = "SOPS_AGE_KEY"
	sopsKeyFileEnv = "SOPS_AGE_KEY_FILE"
	sopsKeyCmdEnv  = "SOPS_AGE_KEY_CMD"
)

// SopsKey is how the run's sops commands get an unlocked identity, and no
// other command does. On Linux it is a sealed file in memory that
// SOPS_AGE_KEY_FILE names (/dev/fd/N), which ps eww, /proc/PID/environ and
// sops' own children do not show, as they would show SOPS_AGE_KEY. sops opens
// it once for each key a file names, and reads it from the start each time.
// Elsewhere it is SOPS_AGE_KEY, as before.
func SopsKey(identity string) engine.HiddenEnv {
	identity = strings.TrimSpace(identity)
	if runtime.GOOS == "linux" {
		return engine.HiddenEnv{Entry: sopsKeyFileEnv + "=" + identity, To: []string{"sops"}, File: true}
	}
	return engine.HiddenEnv{Entry: sopsKeyEnv + "=" + identity, To: []string{"sops"}}
}

// isSopsKey says whether h is an identity for sops (SopsKey, or one from
// before it).
func isSopsKey(h engine.HiddenEnv) bool {
	return slices.Contains(h.To, "sops") &&
		(strings.HasPrefix(h.Entry, sopsKeyEnv+"=") || strings.HasPrefix(h.Entry, sopsKeyFileEnv+"="))
}

// sopsKeyVar is the variable an entry of SopsKey sets.
func sopsKeyVar(h engine.HiddenEnv) string {
	name, _, _ := strings.Cut(h.Entry, "=")
	return name
}
