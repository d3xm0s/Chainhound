//go:build unix && !linux

package store

import "os"

func namespaceAncestor(string, os.FileInfo, uint32) bool { return false }
