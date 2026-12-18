// Package fsx holds file operations the standard library lacks.
package fsx

import (
	"io/fs"
	"os"
	"path/filepath"
)

// WriteFile replaces the file at path with data, all at once: a reader sees
// the old file or the new one, never a part. The data goes to a temporary
// file of its own beside path, with perm, is synced, and is then renamed
// over path; two writers at once each finish with a whole file. The folder
// must exist. The temporary file is named .NAME-RANDOM.tmp, which a reader of
// the folder skips by its .tmp.
func WriteFile(path string, data []byte, perm fs.FileMode) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+"-*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if err := tmp.Chmod(perm); err != nil {
		tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}
