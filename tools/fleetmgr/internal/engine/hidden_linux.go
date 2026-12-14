package engine

import (
	"fmt"
	"os"
	"strings"

	"golang.org/x/sys/unix"
)

// hiddenFiles makes each KEY=content entry a sealed file in memory, passed to
// the command as an extra file, and returns the environment that names them
// (KEY=/dev/fd/N) and the files, which the caller closes once the command has
// started. Opening /dev/fd/N reads the file from its start each time, so a
// command may read it more than once, as sops does, once per key in a file.
func hiddenFiles(entries []string) (env []string, files []*os.File, err error) {
	defer func() {
		if err != nil {
			closeAll(files)
			files = nil
		}
	}()
	for i, e := range entries {
		key, content, ok := strings.Cut(e, "=")
		if !ok || key == "" {
			return nil, files, fmt.Errorf("a hidden file needs KEY=content")
		}
		f, err := memoryFile(key, content)
		if err != nil {
			return nil, files, err
		}
		files = append(files, f)
		// ExtraFiles become descriptors 3, 4, … in the command.
		env = append(env, fmt.Sprintf("%s=/dev/fd/%d", key, 3+i))
	}
	return env, files, nil
}

// memoryFile is a file in memory holding content, sealed so that nothing can
// change it. It is close-on-exec here; the command gets it through
// ExtraFiles, at the descriptor hiddenFiles names, and no other command does.
func memoryFile(name, content string) (*os.File, error) {
	fd, err := unix.MemfdCreate("fleetmgr-"+strings.ToLower(name), unix.MFD_CLOEXEC|unix.MFD_ALLOW_SEALING)
	if err != nil {
		return nil, fmt.Errorf("a file in memory for %s: %w", name, err)
	}
	f := os.NewFile(uintptr(fd), name)
	if _, err := f.WriteString(content); err != nil {
		f.Close()
		return nil, fmt.Errorf("writing %s's file in memory: %w", name, err)
	}
	if _, err := unix.FcntlInt(uintptr(fd), unix.F_ADD_SEALS, unix.F_SEAL_SEAL|unix.F_SEAL_SHRINK|unix.F_SEAL_GROW|unix.F_SEAL_WRITE); err != nil {
		f.Close()
		return nil, fmt.Errorf("sealing %s's file in memory: %w", name, err)
	}
	// From the start, for a command that reads the descriptor itself.
	if _, err := f.Seek(0, 0); err != nil {
		f.Close()
		return nil, err
	}
	return f, nil
}

func closeAll(files []*os.File) {
	for _, f := range files {
		f.Close()
	}
}
