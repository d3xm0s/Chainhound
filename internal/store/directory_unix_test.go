//go:build unix

package store

import (
	"os"
	"path/filepath"
	"testing"
)

func TestPrivateDirectoryRejectsSharedWriteAccess(t *testing.T) {
	base := t.TempDir()
	shared := filepath.Join(base, "shared")
	if err := os.Mkdir(shared, dirPerm); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(shared, 0770); err != nil {
		t.Fatal(err)
	}
	if _, err := Dir(shared); err == nil {
		t.Fatal("accepted writable data directory")
	}
	if _, err := Dir(filepath.Join(shared, "state")); err == nil {
		t.Fatal("accepted replaceable data directory")
	}
	if _, err := os.Stat(filepath.Join(shared, "state")); !os.IsNotExist(err) {
		t.Fatalf("created state under an unsafe parent: %v", err)
	}
	info, err := os.Stat(shared)
	if err != nil || info.Mode().Perm() != 0770 {
		t.Fatalf("changed the operator's permissions: %v", err)
	}
}

func TestPrivateDirectoryResolvesOwnedAliasAndChecksTarget(t *testing.T) {
	base := t.TempDir()
	if _, err := Dir(filepath.Join(base, "actual")); err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(base, "alias")
	if err := os.Symlink("actual", alias); err != nil {
		t.Fatal(err)
	}
	want, err := filepath.EvalSymlinks(filepath.Join(base, "actual"))
	if err != nil {
		t.Fatal(err)
	}
	got, err := Dir(alias)
	if err != nil || got != want {
		t.Fatalf("private alias resolved to %q, %v", got, err)
	}
	if err := os.Chmod(want, 0777); err != nil {
		t.Fatal(err)
	}
	if _, err := Dir(alias); err == nil {
		t.Fatal("accepted writable alias target")
	}
}

func TestMissingAliasTargetIsNotRecreated(t *testing.T) {
	base := t.TempDir()
	alias := filepath.Join(base, "alias")
	if err := os.Symlink("missing", alias); err != nil {
		t.Fatal(err)
	}
	if _, err := Dir(alias); err == nil {
		t.Fatal("accepted a dangling alias")
	}
	if _, err := os.Stat(filepath.Join(base, "missing")); !os.IsNotExist(err) {
		t.Fatalf("created missing alias target: %v", err)
	}
}
