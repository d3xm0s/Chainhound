//go:build unix

package access

import (
	"os"
	"syscall"
)

// Do not follow a symlink or block opening a pipe installed between stat and open.
func openPasswordFile(path string) (*os.File, error) {
	return os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
}

// A writable password entry or parent lets a different local account rotate or clear it.
func trustedPermissions(info os.FileInfo) bool {
	st, ok := info.Sys().(*syscall.Stat_t)
	return ok && (st.Uid == 0 || int(st.Uid) == os.Geteuid()) && info.Mode().Perm()&0o022 == 0
}
