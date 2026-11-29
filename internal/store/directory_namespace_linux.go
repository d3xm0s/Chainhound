//go:build linux

package store

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
)

// Outside the Linux UID map, stat reports a single overflow ID. It cannot
// establish ownership of private storage or writable application directories.
var unmappedRootOwner = sync.OnceValues(func() (uint32, bool) {
	root, err := os.Stat("/")
	if err != nil {
		return 0, false
	}
	st, ok := root.Sys().(*syscall.Stat_t)
	if !ok || st.Uid == 0 {
		return 0, false
	}
	mapping, err := os.ReadFile("/proc/self/uid_map")
	if err != nil || len(strings.TrimSpace(string(mapping))) == 0 {
		return 0, false
	}
	for _, row := range strings.Split(strings.TrimSpace(string(mapping)), "\n") {
		var inside, outside, count uint64
		if _, err := fmt.Sscan(row, &inside, &outside, &count); err != nil {
			return 0, false
		}
		uid := uint64(st.Uid)
		if uid >= inside && uid-inside < count {
			return 0, false
		}
	}
	return st.Uid, true
})

func namespaceAncestor(path string, info os.FileInfo, uid uint32) bool {
	owner, unmapped := unmappedRootOwner()
	if !unmapped || uid != owner {
		return false
	}
	if path == "/" || ((path == "/tmp" || path == "/var/tmp") && info.IsDir() && info.Mode()&os.ModeSticky != 0) {
		return true
	}
	if info.Mode()&os.ModeSymlink != 0 {
		path = filepath.Dir(path)
	}
	var filesystem syscall.Statfs_t
	return syscall.Statfs(path, &filesystem) == nil && filesystem.Flags&syscall.MS_RDONLY != 0
}
