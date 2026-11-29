//go:build unix

package store

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
)

// Return the resolved path so later writes never follow a mutable alias.
func privateDirectory(path string) (string, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	return resolveDirectory(abs, true, 0)
}

// Walk from trusted parents so an entry in a shared directory cannot redirect
// password or notification files. Sticky ancestors such as /tmp are supported.
func resolveDirectory(path string, leaf bool, links int) (string, error) {
	if links > 40 {
		return "", fmt.Errorf("too many symbolic links in data directory %s", path)
	}
	parent := filepath.Dir(path)
	if parent != path {
		resolved, err := resolveDirectory(parent, false, links)
		if err != nil {
			return "", err
		}
		path = filepath.Join(resolved, filepath.Base(path))
	}
	info, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		if err = os.Mkdir(path, dirPerm); err != nil && !errors.Is(err, fs.ErrExist) {
			return "", err
		}
		info, err = os.Lstat(path)
	}
	if err != nil {
		return "", err
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok || int(stat.Uid) != os.Geteuid() && stat.Uid != 0 && (leaf || !namespaceAncestor(path, info, stat.Uid)) {
		return "", fmt.Errorf("unsafe data path %s: expected ownership by this account or root", path)
	}
	if info.Mode()&os.ModeSymlink != 0 {
		if _, err := os.Stat(path); err != nil {
			return "", fmt.Errorf("unavailable data directory link %s: %w", path, err)
		}
		target, err := os.Readlink(path)
		if err != nil {
			return "", err
		}
		if !filepath.IsAbs(target) {
			target = filepath.Join(filepath.Dir(path), target)
		}
		return resolveDirectory(filepath.Clean(target), leaf, links+1)
	}
	if !info.IsDir() {
		return "", fmt.Errorf("data path %s is not a directory", path)
	}
	if leaf && int(stat.Uid) != os.Geteuid() {
		return "", fmt.Errorf("unsafe data directory %s: choose a directory owned by this account", path)
	}
	if info.Mode().Perm()&0o022 != 0 && (leaf || info.Mode()&os.ModeSticky == 0) {
		return "", fmt.Errorf("unsafe data directory %s: group or others can write here; choose a private data directory", path)
	}
	return path, nil
}
