//go:build !unix

package access

import "os"

func openPasswordFile(path string) (*os.File, error) {
	return os.Open(path)
}

func trustedPermissions(os.FileInfo) bool { return true }
