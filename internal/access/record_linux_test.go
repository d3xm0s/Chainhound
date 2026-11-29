package access

import (
	"os"
	"syscall"
	"testing"
)

func TestPasswordPipeIsRejectedAtStatAndOpen(t *testing.T) {
	g, _, dir := guard(t, "correct horse battery")
	expected := g.fileInfo
	entry := path(dir)
	if err := os.Remove(entry); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(entry, 0600); err != nil {
		t.Fatal(err)
	}
	if !g.Enabled() {
		t.Fatal("a pipe disabled the guard")
	}
	if _, err := g.readRecord(expected); err == nil {
		t.Fatal("read password data from a pipe")
	}
}

func TestSharedWritePermissionsCloseRunningGuard(t *testing.T) {
	g, _, dir := guard(t, "correct horse battery")
	if err := os.Chmod(path(dir), 0660); err != nil {
		t.Fatal(err)
	}
	if _, err := g.Login("local", "correct horse battery"); err == nil {
		t.Fatal("accepted a group-writable password file")
	}
	if err := os.Chmod(dir, 0770); err != nil {
		t.Fatal(err)
	}
	if _, err := ClearPassword(dir); err != nil {
		t.Fatal(err)
	}
	if !g.Enabled() {
		t.Fatal("unsafe directory treated as an intentional password reset")
	}
}
