//go:build !unix

package store

import (
	"os"
	"path/filepath"
)

// Filesystems without POSIX mode bits rely on the account's native ACLs.
func privateDirectory(path string) (string, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(abs, dirPerm); err != nil {
		return "", err
	}
	return filepath.EvalSymlinks(abs)
}
