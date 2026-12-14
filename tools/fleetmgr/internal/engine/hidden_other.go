//go:build !linux

package engine

import (
	"errors"
	"os"
)

// hiddenFiles: files in memory are Linux's (memfd); elsewhere a flow passes
// such values in the environment instead (HiddenEnv without File).
func hiddenFiles(entries []string) ([]string, []*os.File, error) {
	if len(entries) > 0 {
		return nil, nil, errors.New("hidden files in memory need Linux")
	}
	return nil, nil, nil
}

func closeAll([]*os.File) {}
