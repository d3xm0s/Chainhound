// Package access guards the dashboard with one password: a salted,
// deliberately slow hash on disk, short-lived sessions in memory and a
// throttle against guessing. One investigator, one secret - no user accounts.
package access

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/d3xm0s/chainhound/internal/store"
)

const (
	fileName = "auth.json"
	algoName = "pbkdf2-sha256"

	// Iterations - work factor for new passwords: about a quarter of a second
	// per guess on current hardware, the level recommended for PBKDF2-SHA256
	Iterations    = 600_000
	minIterations = 100_000 // a stored record below this is rejected as tampered or broken
	saltSize      = 16
	keySize       = 32

	// MinPassword and MaxPassword - accepted length in characters
	MinPassword = 10
	MaxPassword = 256
)

// Session lifetime: an idle session ends first, an active one still ends
const (
	sessionIdle = 12 * time.Hour
	SessionLife = 7 * 24 * time.Hour
	maxSessions = 32
)

// Throttle: a few free mistakes, then every further one doubles the wait
const (
	freeAttempts = 5
	maxLock      = 15 * time.Minute
	forgetAfter  = time.Hour
	maxSources   = 2048
	// maxPending - logins allowed to wait for the single derivation slot; more
	// than this is a flood, not a person typing a password
	maxPending = 16
	busyRetry  = 2 * time.Second
	// Under attack - wrong passwords arriving from many sources at once - a
	// source gets one free mistake instead of five. Rotating addresses then
	// buys a guesser a fifth of what it did, and whoever knows the password
	// is not slowed down at all.
	attackWindow = 10 * time.Minute
	attackLevel  = 40
)

var (
	// ErrWrong - the password did not match
	ErrWrong = errors.New("wrong password")
	// ErrDisabled - no password is set, there is nothing to log in to
	ErrDisabled = errors.New("password protection is off")
)

// LockedError - too many wrong attempts, the source has to wait
type LockedError struct{ Retry time.Duration }

func (e *LockedError) Error() string {
	return fmt.Sprintf("too many attempts, try again in %d seconds", int(e.Retry.Seconds())+1)
}

// record - the password as stored on disk
type record struct {
	Algo       string `json:"algo"`
	Iterations int    `json:"iterations"`
	Salt       string `json:"salt"`
	Hash       string `json:"hash"`
	Updated    int64  `json:"updated"`
}

func (r *record) decode() (salt, hash []byte, err error) {
	if r.Algo != algoName || r.Iterations < minIterations || r.Iterations > 50_000_000 {
		return nil, nil, errors.New("unsupported password record")
	}
	if salt, err = base64.StdEncoding.DecodeString(r.Salt); err != nil || len(salt) < 8 {
		return nil, nil, errors.New("malformed password record")
	}
	if hash, err = base64.StdEncoding.DecodeString(r.Hash); err != nil || len(hash) != keySize {
		return nil, nil, errors.New("malformed password record")
	}
	return salt, hash, nil
}

// pbkdf2SHA256 - PBKDF2 (RFC 8018) with HMAC-SHA256
func pbkdf2SHA256(password, salt []byte, iterations, size int) []byte {
	prf := hmac.New(sha256.New, password)
	blocks := (size + sha256.Size - 1) / sha256.Size
	out := make([]byte, 0, blocks*sha256.Size)
	var index [4]byte
	u := make([]byte, 0, sha256.Size)
	for block := 1; block <= blocks; block++ {
		prf.Reset()
		prf.Write(salt)
		binary.BigEndian.PutUint32(index[:], uint32(block))
		prf.Write(index[:])
		u = prf.Sum(u[:0])
		t := append([]byte(nil), u...)
		for i := 1; i < iterations; i++ {
			prf.Reset()
			prf.Write(u)
			u = prf.Sum(u[:0])
			for j := range t {
				t[j] ^= u[j]
			}
		}
		out = append(out, t...)
	}
	return out[:size]
}

// CheckPassword - the rules a new password has to meet
func CheckPassword(password string) error {
	n := utf8.RuneCountInString(password)
	switch {
	case !utf8.ValidString(password) || strings.ContainsAny(password, "\r\n\x00"):
		return errors.New("the password contains characters that cannot be typed back")
	case n < MinPassword:
		return fmt.Errorf("the password is too short: at least %d characters", MinPassword)
	case n > MaxPassword:
		return fmt.Errorf("the password is too long: at most %d characters", MaxPassword)
	case strings.TrimSpace(password) != password:
		return errors.New("the password starts or ends with a space")
	case guessable(password):
		return errors.New("the password is among the first a guesser tries: avoid one repeated character, plain digits, keyboard runs and common passwords")
	}
	return nil
}

// commonPasswords - the long entries of public breach top lists, lowercase.
// The dashboard may be reachable from a network, and these are tried first.
var commonPasswords = map[string]bool{
	"1234567890": true, "12345678910": true, "123456789a": true, "1234567890a": true, "1234567890q": true,
	"0123456789": true, "0987654321": true, "9876543210": true, "1234512345": true, "1122334455": true,
	"qwertyuiop": true, "qwertyuiop123": true, "qwerty12345": true, "qwerty123456": true, "qwertyqwerty": true,
	"1q2w3e4r5t": true, "1q2w3e4r5t6y": true, "1qaz2wsx3edc": true, "qazwsxedcrfv": true, "asdfghjkl123": true,
	"password123": true, "password1234": true, "password12345": true, "passwordpassword": true, "password!@#": true,
	"p@ssw0rd123": true, "p@ssword123": true, "passw0rd123": true, "mypassword123": true, "changeme123": true,
	"admin123456": true, "adminadmin": true, "administrator": true, "rootrootroot": true, "testtesttest": true,
	"test1234567": true, "letmein12345": true, "welcome12345": true, "iloveyou123": true, "trustno1trustno1": true,
	"chainhound": true, "chainhound1": true, "chainhound123": true, "investigator": true, "blockchain123": true,
}

// guessable - passwords a dictionary reaches at once, whatever their length
func guessable(password string) bool {
	lower := []rune(strings.ToLower(password))
	if commonPasswords[string(lower)] {
		return true
	}
	same, digits, up, down := true, true, true, true
	for i, r := range lower {
		same = same && r == lower[0]
		digits = digits && r >= '0' && r <= '9'
		if i > 0 {
			up = up && r == lower[i-1]+1
			down = down && r == lower[i-1]-1
		}
	}
	return same || up || down || (digits && len(lower) < 16)
}

func path(dir string) string { return filepath.Join(dir, fileName) }

// SetPassword - store a new password in the data directory
func SetPassword(dir, password string) error {
	return setPassword(dir, password, Iterations)
}

func setPassword(dir, password string, iterations int) error {
	if err := CheckPassword(password); err != nil {
		return err
	}
	salt := make([]byte, saltSize)
	if _, err := rand.Read(salt); err != nil {
		return fmt.Errorf("random source failed: %w", err)
	}
	rec := record{
		Algo: algoName, Iterations: iterations,
		Salt:    base64.StdEncoding.EncodeToString(salt),
		Hash:    base64.StdEncoding.EncodeToString(pbkdf2SHA256([]byte(password), salt, iterations, keySize)),
		Updated: time.Now().Unix(),
	}
	return store.WriteJSON(path(dir), rec)
}

// ClearPassword - remove the password; false when none was set
func ClearPassword(dir string) (bool, error) {
	err := os.Remove(path(dir))
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	return err == nil, err
}

// HasPassword - true when a password record exists in the data directory
func HasPassword(dir string) bool {
	_, err := os.Lstat(path(dir))
	return !errors.Is(err, os.ErrNotExist)
}

type session struct {
	created time.Time
	seen    time.Time
}

type attempts struct {
	fails int
	last  time.Time
	until time.Time
}

// Guard - password check, sessions and throttle of one running server
type Guard struct {
	file      string
	directory os.FileInfo
	now       func() time.Time

	mu       sync.Mutex
	rec      *record // nil while no password is set
	broken   error   // the record exists but cannot be used
	fileInfo os.FileInfo
	absentIn os.FileInfo // directory snapshot where removal was confirmed
	sessions map[[sha256.Size]byte]*session
	sources  map[string]*attempts
	overflow attempts
	swept    time.Time
	failed   []time.Time // recent wrong passwords from all sources, oldest first

	slow    chan struct{} // one password derivation at a time keeps the CPU for the investigator
	pending int           // logins waiting for or holding the derivation slot
}

// Open - a guard over the data directory; it follows password changes made
// while the server runs
func Open(dir string) *Guard {
	directory, _ := os.Lstat(dir)
	g := &Guard{
		directory: directory,
		file:      path(dir),
		now:       time.Now,
		sessions:  map[[sha256.Size]byte]*session{},
		sources:   map[string]*attempts{},
		slow:      make(chan struct{}, 1),
	}
	g.mu.Lock()
	g.reload()
	g.mu.Unlock()
	return g
}

// recordInfo treats only an absent entry in the original directory as an
// intentional password removal. A dangling link is an invalid existing entry.
func (g *Guard) recordInfo() (os.FileInfo, error) {
	info, err := os.Lstat(g.file)
	dir, dirErr := os.Lstat(filepath.Dir(g.file))
	if dirErr != nil || !dir.IsDir() || !trustedPermissions(dir) || g.directory == nil || !os.SameFile(dir, g.directory) {
		g.absentIn = nil
		return nil, errors.New("password directory unavailable or replaced")
	}
	if errors.Is(err, os.ErrNotExist) {
		if previous := g.absentIn; previous == nil || !previous.ModTime().Equal(dir.ModTime()) || previous.Size() != dir.Size() {
			if err := g.confirmAbsent(dir); err != nil {
				g.absentIn = nil
				return nil, err
			}
			g.absentIn = dir
		}
		return nil, os.ErrNotExist
	}
	g.absentIn = nil
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || !trustedPermissions(info) || info.Size() == 0 || info.Size() > maxRecordSize {
		return nil, errors.New("invalid password file type, permissions or size")
	}
	return info, nil
}

// Confirm a transition to passwordless mode using the opened original directory.
// A temporary mount change during a path lookup must not look like passwd -clear.
func (g *Guard) confirmAbsent(expected os.FileInfo) error {
	const changed = "password directory changed while checking removal"
	dir, err := openPasswordFile(filepath.Dir(g.file))
	if err != nil {
		return errors.New(changed)
	}
	defer dir.Close()
	info, err := dir.Stat()
	if err != nil || !os.SameFile(info, expected) || !trustedPermissions(info) {
		return errors.New(changed)
	}
	for {
		names, err := dir.Readdirnames(64)
		for _, name := range names {
			if name == fileName {
				return errors.New(changed)
			}
		}
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return errors.New(changed)
		}
	}
}

const maxRecordSize = 4096

func sameRecord(a, b os.FileInfo) bool {
	return a != nil && b != nil && b.Mode().IsRegular() && os.SameFile(a, b) &&
		a.Size() == b.Size() && a.ModTime().Equal(b.ModTime())
}

func (g *Guard) readRecord(expected os.FileInfo) (*record, error) {
	file, err := openPasswordFile(g.file)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !sameRecord(expected, info) {
		return nil, errors.New("password file changed before reading")
	}
	body, err := io.ReadAll(io.LimitReader(file, maxRecordSize+1))
	if err != nil || int64(len(body)) != expected.Size() {
		return nil, errors.New("incomplete or oversized password file")
	}
	var rec record
	if err := json.Unmarshal(body, &rec); err != nil {
		return nil, err
	}
	if _, _, err := rec.decode(); err != nil {
		return nil, err
	}
	current, err := g.recordInfo()
	if err != nil || !sameRecord(expected, current) {
		return nil, errors.New("password file changed during reading")
	}
	return &rec, nil
}

// reload - pick up a changed record; a new password ends every session
func (g *Guard) reload() {
	info, err := g.recordInfo()
	if err == nil && sameRecord(g.fileInfo, info) {
		return
	}
	if g.rec != nil || len(g.sessions) > 0 {
		clear(g.sessions)
	}
	g.rec, g.fileInfo, g.broken = nil, nil, nil
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			g.broken = err
		}
		return
	}
	g.rec, g.broken = g.readRecord(info)
	if g.broken == nil {
		g.fileInfo = info
	}
}

// Enabled - true when the dashboard is protected. A record that exists but
// cannot be read keeps the door shut: nobody logs in until it is set again.
func (g *Guard) Enabled() bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.reload()
	return g.rec != nil || g.broken != nil
}

// Login - check a password for a source address and open a session
func (g *Guard) Login(source, password string) (token string, err error) {
	g.mu.Lock()
	g.reload()
	rec, broken := g.rec, g.broken
	if rec == nil && broken == nil {
		g.mu.Unlock()
		return "", ErrDisabled
	}
	if wait := g.locked(source); wait > 0 {
		g.mu.Unlock()
		return "", &LockedError{Retry: wait}
	}
	if g.pending >= maxPending {
		g.mu.Unlock()
		return "", &LockedError{Retry: busyRetry}
	}
	g.pending++
	g.mu.Unlock()
	leave := func() {
		g.mu.Lock()
		g.pending--
		g.mu.Unlock()
	}
	if broken != nil {
		leave()
		return "", fmt.Errorf("the stored password cannot be read, set it again with the passwd command")
	}

	salt, want, err := rec.decode()
	if err != nil {
		leave()
		return "", err
	}
	ok := false
	if utf8.RuneCountInString(password) <= MaxPassword {
		g.slow <- struct{}{}
		defer func() { <-g.slow }()
		// attempts that queued behind a slow derivation are judged again when
		// their turn comes: a burst sent at once must not outrun the throttle
		g.mu.Lock()
		wait := g.locked(source)
		g.mu.Unlock()
		if wait > 0 {
			leave()
			return "", &LockedError{Retry: wait}
		}
		got := pbkdf2SHA256([]byte(password), salt, rec.Iterations, keySize)
		ok = subtle.ConstantTimeCompare(got, want) == 1
	}

	g.mu.Lock()
	defer g.mu.Unlock()
	g.pending--
	if !ok {
		g.fail(source)
		return "", ErrWrong
	}
	// The password may have changed on disk while the derivation was queued.
	g.reload()
	if g.rec != rec {
		return "", ErrWrong
	}
	delete(g.sources, source)
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", fmt.Errorf("random source failed: %w", err)
	}
	token = base64.RawURLEncoding.EncodeToString(raw)
	now := g.now()
	g.prune(now)
	g.sessions[sha256.Sum256([]byte(token))] = &session{created: now, seen: now}
	return token, nil
}

// locked - how long the source still has to wait
func (g *Guard) locked(source string) time.Duration {
	now := g.now()
	a := g.sources[source]
	if a == nil && len(g.sources) >= maxSources {
		if g.swept.IsZero() || now.Sub(g.swept) >= time.Minute {
			for key, old := range g.sources {
				if !now.Before(old.until) {
					delete(g.sources, key)
				}
			}
			g.swept = now
		}
		if len(g.sources) >= maxSources {
			a = &g.overflow
		}
	}
	if a == nil {
		return 0
	}
	if now.Sub(a.last) > forgetAfter {
		if a == &g.overflow {
			g.overflow = attempts{}
		} else {
			delete(g.sources, source)
		}
		return 0
	}
	if now.Before(a.until) {
		return a.until.Sub(now)
	}
	return 0
}

// fail - count a wrong attempt and extend the wait once the free ones are spent
func (g *Guard) fail(source string) {
	now := g.now()
	a := g.sources[source]
	if a == nil {
		if len(g.sources) >= maxSources {
			// Never reset existing locks to make room for a new source.
			a = &g.overflow
		} else {
			a = &attempts{}
			g.sources[source] = a
		}
	}
	free := freeAttempts
	if g.underAttack(now) {
		free = 1
	}
	g.failed = append(g.failed, now)
	a.fails++
	a.last = now
	if a.fails >= free {
		wait := time.Second << uint(min(a.fails-free, 20))
		if wait > maxLock {
			wait = maxLock
		}
		a.until = now.Add(wait)
	}
}

// underAttack - wrong passwords keep arriving, more than one person mistyping
// could produce. Old entries leave the record as it is read.
func (g *Guard) underAttack(now time.Time) bool {
	first := 0
	for first < len(g.failed) && now.Sub(g.failed[first]) > attackWindow {
		first++
	}
	if extra := len(g.failed) - first - 2*attackLevel; extra > 0 {
		first += extra // the level is all that matters, not how far above it the count is
	}
	g.failed = append(g.failed[:0], g.failed[first:]...)
	return len(g.failed) >= attackLevel
}

// prune - drop expired sessions and keep the table small
func (g *Guard) prune(now time.Time) {
	var oldest [sha256.Size]byte
	var oldestSeen time.Time
	for k, s := range g.sessions {
		if now.Sub(s.seen) > sessionIdle || now.Sub(s.created) > SessionLife {
			delete(g.sessions, k)
			continue
		}
		if oldestSeen.IsZero() || s.seen.Before(oldestSeen) {
			oldest, oldestSeen = k, s.seen
		}
	}
	if len(g.sessions) >= maxSessions {
		delete(g.sessions, oldest)
	}
}

// Valid - true when the token belongs to a live session
func (g *Guard) Valid(token string) bool {
	return g.valid(token, true)
}

// Active checks continuing subscriptions without counting a server event as user activity.
func (g *Guard) Active(token string) bool {
	return g.valid(token, false)
}

func (g *Guard) valid(token string, touch bool) bool {
	if token == "" || len(token) > 128 {
		return false
	}
	key := sha256.Sum256([]byte(token))
	g.mu.Lock()
	defer g.mu.Unlock()
	g.reload()
	s := g.sessions[key]
	if s == nil {
		return false
	}
	now := g.now()
	if now.Sub(s.seen) > sessionIdle || now.Sub(s.created) > SessionLife {
		delete(g.sessions, key)
		return false
	}
	if touch {
		s.seen = now
	}
	return true
}

// Logout - end the session of a token
func (g *Guard) Logout(token string) {
	if token == "" {
		return
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	delete(g.sessions, sha256.Sum256([]byte(token)))
}
