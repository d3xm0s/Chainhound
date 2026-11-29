// Package store keeps investigator state on disk: watchlists, alerts, case
// files and cached reference lists. Plain JSON files, atomic writes, private
// permissions - readable with any editor and safe against half-written state.
package store

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sync"
)

// EnvHome - environment variable that overrides the data directory
const EnvHome = "CHAINHOUND_HOME"

const (
	dirPerm  = 0o700
	filePerm = 0o600
)

// Dir - resolve and create the data directory: explicit path, then the
// environment override, then ~/.chainhound
func Dir(explicit string) (string, error) {
	dir := explicit
	if dir == "" {
		dir = os.Getenv(EnvHome)
	}
	if dir == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", fmt.Errorf("locate home directory: %w", err)
		}
		dir = filepath.Join(home, ".chainhound")
	}
	return privateDirectory(dir)
}

// Sub - ensure a subdirectory of the data directory exists and return its path
func Sub(dir, name string) (string, error) {
	return privateDirectory(filepath.Join(dir, name))
}

// ReadJSON - load a JSON file into out; found is false when the file does not exist
func ReadJSON(path string, out any) (found bool, err error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if len(data) == 0 {
		return false, nil
	}
	if err := json.Unmarshal(data, out); err != nil {
		return true, fmt.Errorf("parse %s: %w", filepath.Base(path), err)
	}
	return true, nil
}

// WriteJSON - persist v atomically: write a sibling temp file, sync, rename
func WriteJSON(path string, v any) error {
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	return WriteFile(path, append(data, '\n'))
}

// regularTarget rejects links, devices and pipes before writing private data.
func regularTarget(path string) (os.FileInfo, error) {
	info, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err == nil && !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%s is not a regular file", path)
	}
	return info, err
}

// WriteFile - atomic replacement of a file with private permissions
func WriteFile(path string, data []byte) error {
	if _, err := regularTarget(path); err != nil {
		return err
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, dirPerm); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, "."+filepath.Base(path)+".*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := func() { os.Remove(tmpName) }
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		cleanup()
		return err
	}
	if err := tmp.Chmod(filePerm); err != nil {
		tmp.Close()
		cleanup()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		cleanup()
		return err
	}
	if err := tmp.Close(); err != nil {
		cleanup()
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		cleanup()
		return err
	}
	return nil
}

// OpenPrivateAppend opens a regular log for append, restricting permissions on
// an existing log before the first new record can be written.
func OpenPrivateAppend(path string) (*os.File, error) {
	before, err := regularTarget(path)
	if err != nil {
		return nil, err
	}
	if before == nil {
		return os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_APPEND|os.O_WRONLY, filePerm)
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, filePerm)
	if err != nil {
		return nil, err
	}
	opened, err := f.Stat()
	if err == nil && !os.SameFile(before, opened) {
		err = fmt.Errorf("log changed while opening %s", path)
	}
	if err == nil && opened.Mode().Perm() != filePerm {
		err = f.Chmod(filePerm)
	}
	if err != nil {
		f.Close()
		return nil, err
	}
	return f, nil
}

// appendMu - serializes appends, one process owns the data directory
var appendMu sync.Mutex

// AppendLine - add one JSON document as a line to an append-only log
func AppendLine(path string, v any) error {
	data, err := json.Marshal(v)
	if err != nil {
		return err
	}
	appendMu.Lock()
	defer appendMu.Unlock()
	if err := os.MkdirAll(filepath.Dir(path), dirPerm); err != nil {
		return err
	}
	f, err := OpenPrivateAppend(path)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = f.Write(append(data, '\n'))
	return err
}

// ReadLines - stream an append-only log, fn receives every raw line in order;
// malformed trailing lines from an interrupted write are skipped by the caller
func ReadLines(path string, fn func(line []byte)) error {
	f, err := os.Open(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 4<<20)
	for sc.Scan() {
		if len(sc.Bytes()) == 0 {
			continue
		}
		line := make([]byte, len(sc.Bytes()))
		copy(line, sc.Bytes())
		fn(line)
	}
	return sc.Err()
}

var safeName = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]{0,95}$`)

// SafeName - true when s can be used as a file name inside the data directory
func SafeName(s string) bool {
	return safeName.MatchString(s) && s != "." && s != ".."
}
