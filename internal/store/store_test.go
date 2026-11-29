package store

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestPrivateOutputs(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX permission bits")
	}
	dir := t.TempDir()
	for _, appendMode := range []bool{false, true} {
		path := filepath.Join(dir, "report")
		if err := os.WriteFile(path, []byte("existing"), 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(path, 0644); err != nil {
			t.Fatal(err)
		}
		if appendMode {
			f, err := OpenPrivateAppend(path)
			if err != nil {
				t.Fatal(err)
			}
			f.Close()
		} else if err := WriteFile(path, []byte("report")); err != nil {
			t.Fatal(err)
		}
		info, err := os.Stat(path)
		if err != nil || info.Mode().Perm() != 0600 {
			t.Fatalf("output permissions: %v (%v)", info, err)
		}
	}
	target := filepath.Join(dir, "target")
	if err := os.WriteFile(target, []byte("original"), 0600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "link")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	if err := WriteFile(link, []byte("report")); err == nil {
		t.Fatal("followed output symlink")
	}
	if f, err := OpenPrivateAppend(link); err == nil {
		f.Close()
		t.Fatal("opened symlink for appending")
	}
	data, err := os.ReadFile(target)
	if err != nil || string(data) != "original" {
		t.Fatalf("symlink target changed: %v", err)
	}
}
