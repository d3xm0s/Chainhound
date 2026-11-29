package access

import (
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

const testIterations = minIterations // the lowest work factor a record may carry keeps the suite fast

// clock - a hand-driven time source
type clock struct{ t time.Time }

func (c *clock) now() time.Time          { return c.t }
func (c *clock) advance(d time.Duration) { c.t = c.t.Add(d) }

func guard(t *testing.T, password string) (*Guard, *clock, string) {
	t.Helper()
	dir := t.TempDir()
	if password != "" {
		if err := setPassword(dir, password, testIterations); err != nil {
			t.Fatal(err)
		}
	}
	c := &clock{t: time.Unix(1_700_000_000, 0)}
	g := Open(dir)
	g.now = c.now
	return g, c, dir
}

func TestPBKDF2Vectors(t *testing.T) {
	cases := []struct {
		password, salt string
		iterations     int
		size           int
		want           string
	}{
		{"password", "salt", 1, 32, "120fb6cffcf8b32c43e7225256c4f837a86548c92ccc35480805987cb70be17b"},
		{"password", "salt", 2, 32, "ae4d0c95af6b46d32d0adff928f06dd02a303f8ef3c251dfd6e2d85a95474c43"},
		{"password", "salt", 4096, 32, "c5e478d59288c841aa530db6845c4c8d962893a001ce4e11a4963873aa98134a"},
		{"passwordPASSWORDpassword", "saltSALTsaltSALTsaltSALTsaltSALTsalt", 4096, 40,
			"348c89dbcbd32b2f32d814b8116e84cf2b17347ebc1800181c4e2a1fb8dd53e1c635518c7dac47e9"},
	}
	for _, c := range cases {
		got := hex.EncodeToString(pbkdf2SHA256([]byte(c.password), []byte(c.salt), c.iterations, c.size))
		if got != c.want {
			t.Errorf("%q/%q x%d: %s", c.password, c.salt, c.iterations, got)
		}
	}
}

func TestPasswordRules(t *testing.T) {
	for _, bad := range []string{"", "short", strings.Repeat("a", MaxPassword+1), " leading space", "trailing space ", "line\nbreak here", string([]byte{0xff, 0xfe, 'a', 'b', 'c', 'd', 'e', 'f', 'g', 'h'})} {
		if CheckPassword(bad) == nil {
			t.Errorf("accepted %q", bad)
		}
	}
	for _, weak := range []string{"aaaaaaaaaaaa", "1234567890", "202611272026", "Password123", "QWERTYUIOP", "abcdefghijkl", "zyxwvutsrqpo", "ChainHound123"} {
		if CheckPassword(weak) == nil {
			t.Errorf("accepted a password a dictionary reaches at once: %q", weak)
		}
	}
	for _, good := range []string{"correct horse", "пароль-из-слов", strings.Repeat("ab", MaxPassword/2), "4821 9930 1175 6642", "abcdefghij-k"} {
		if err := CheckPassword(good); err != nil {
			t.Errorf("rejected %q: %v", good, err)
		}
	}
}

func TestDisabledWithoutPassword(t *testing.T) {
	g, _, _ := guard(t, "")
	if g.Enabled() {
		t.Fatal("no password must mean no protection")
	}
	if _, err := g.Login("1.2.3.4", "whatever"); !errors.Is(err, ErrDisabled) {
		t.Errorf("login without a password: %v", err)
	}
}

func TestLoginSessionLogout(t *testing.T) {
	g, c, dir := guard(t, "correct horse battery")
	if !g.Enabled() || !HasPassword(dir) {
		t.Fatal("password set but protection is off")
	}
	if _, err := g.Login("1.2.3.4", "wrong horse battery"); !errors.Is(err, ErrWrong) {
		t.Fatalf("wrong password: %v", err)
	}
	token, err := g.Login("1.2.3.4", "correct horse battery")
	if err != nil || len(token) < 40 {
		t.Fatalf("login: %q %v", token, err)
	}
	if !g.Valid(token) || g.Valid(token+"x") || g.Valid("") {
		t.Fatal("session validation is wrong")
	}

	// activity keeps a session alive, but not past its absolute lifetime
	for elapsed := time.Duration(0); elapsed < SessionLife-sessionIdle; elapsed += sessionIdle - time.Minute {
		c.advance(sessionIdle - time.Minute)
		if !g.Valid(token) {
			t.Fatalf("active session expired after %v", elapsed)
		}
	}
	c.advance(sessionIdle - time.Minute)
	c.advance(sessionIdle - time.Minute)
	if g.Valid(token) {
		t.Error("session outlived its absolute lifetime")
	}

	token, _ = g.Login("1.2.3.4", "correct horse battery")
	c.advance(sessionIdle + time.Minute)
	if g.Valid(token) {
		t.Error("idle session survived")
	}

	token, _ = g.Login("1.2.3.4", "correct horse battery")
	g.Logout(token)
	if g.Valid(token) {
		t.Error("session survived logout")
	}
}

func TestThrottle(t *testing.T) {
	g, c, _ := guard(t, "correct horse battery")
	for i := 0; i < freeAttempts; i++ {
		if _, err := g.Login("9.9.9.9", "nope nope nope"); !errors.Is(err, ErrWrong) {
			t.Fatalf("attempt %d: %v", i, err)
		}
	}
	var locked *LockedError
	if _, err := g.Login("9.9.9.9", "correct horse battery"); !errors.As(err, &locked) {
		t.Fatalf("the right password must wait too once the source is locked: %v", err)
	}
	if _, err := g.Login("8.8.8.8", "correct horse battery"); err != nil {
		t.Errorf("another source is not affected: %v", err)
	}

	// each further mistake doubles the wait, up to the ceiling
	prev := time.Duration(0)
	for i := 0; i < 14; i++ {
		c.advance(maxLock + time.Second)
		g.Login("9.9.9.9", "nope nope nope")
		_, err := g.Login("9.9.9.9", "nope nope nope")
		if !errors.As(err, &locked) {
			t.Fatalf("round %d: %v", i, err)
		}
		if locked.Retry < prev || locked.Retry > maxLock {
			t.Fatalf("round %d: wait %v after %v", i, locked.Retry, prev)
		}
		prev = locked.Retry
	}
	if prev != maxLock {
		t.Errorf("the wait must reach the ceiling, got %v", prev)
	}

	c.advance(forgetAfter + time.Minute)
	if _, err := g.Login("9.9.9.9", "correct horse battery"); err != nil {
		t.Errorf("a quiet hour clears the record: %v", err)
	}
}

func TestPasswordChangeEndsSessions(t *testing.T) {
	g, _, dir := guard(t, "correct horse battery")
	token, err := g.Login("1.2.3.4", "correct horse battery")
	if err != nil {
		t.Fatal(err)
	}
	if err := setPassword(dir, "another long password", testIterations); err != nil {
		t.Fatal(err)
	}
	future := time.Now().Add(time.Hour) // make the change visible whatever the file system clock resolution is
	os.Chtimes(path(dir), future, future)
	if g.Valid(token) {
		t.Error("an old session survived a password change")
	}
	if _, err := g.Login("1.2.3.4", "correct horse battery"); !errors.Is(err, ErrWrong) {
		t.Errorf("old password still works: %v", err)
	}
	if _, err := g.Login("1.2.3.4", "another long password"); err != nil {
		t.Errorf("new password: %v", err)
	}

	if removed, err := ClearPassword(dir); !removed || err != nil {
		t.Fatalf("clear: %v %v", removed, err)
	}
	if g.Enabled() {
		t.Error("protection stayed on after the password was removed")
	}
	if removed, _ := ClearPassword(dir); removed {
		t.Error("nothing was left to remove")
	}
}

func TestBrokenRecordKeepsTheDoorShut(t *testing.T) {
	for name, body := range map[string]string{
		"garbage":      "{not json",
		"weak":         `{"algo":"pbkdf2-sha256","iterations":10,"salt":"AAAAAAAAAAAAAAAAAAAAAA==","hash":"AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA="}`,
		"unknown algo": `{"algo":"md5","iterations":600000,"salt":"AAAAAAAAAAAAAAAAAAAAAA==","hash":"AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA="}`,
		"short hash":   `{"algo":"pbkdf2-sha256","iterations":600000,"salt":"AAAAAAAAAAAAAAAAAAAAAA==","hash":"AAAA"}`,
		"empty object": `{}`,
	} {
		dir := t.TempDir()
		if err := os.WriteFile(path(dir), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		g := Open(dir)
		if !g.Enabled() {
			t.Errorf("%s: a damaged record must not open the dashboard", name)
		}
		if _, err := g.Login("1.2.3.4", "anything at all"); err == nil {
			t.Errorf("%s: login succeeded against a damaged record", name)
		}
	}
}

func TestStoredRecordIsPrivateAndSalted(t *testing.T) {
	dir := t.TempDir()
	if err := setPassword(dir, "correct horse battery", testIterations); err != nil {
		t.Fatal(err)
	}
	first, _ := os.ReadFile(path(dir))
	info, _ := os.Stat(path(dir))
	if info.Mode().Perm() != 0o600 {
		t.Errorf("mode %v, want 0600", info.Mode().Perm())
	}
	if strings.Contains(string(first), "correct horse") {
		t.Error("the password is stored in the clear")
	}
	setPassword(dir, "correct horse battery", testIterations)
	second, _ := os.ReadFile(path(dir))
	if string(first) == string(second) {
		t.Error("the same password produced the same record: the salt is not random")
	}
}

// a burst of wrong passwords sent at once is cut off exactly like the same
// attempts sent one after another: queuing behind the slow derivation must
// not buy extra guesses
func TestBurstDoesNotOutrunThrottle(t *testing.T) {
	g, _, _ := guard(t, "correct horse battery")
	const burst = 40
	var wrong, refused atomic.Int32
	var wg sync.WaitGroup
	for i := 0; i < burst; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := g.Login("203.0.113.9", "not the password")
			var locked *LockedError
			switch {
			case errors.Is(err, ErrWrong):
				wrong.Add(1)
			case errors.As(err, &locked):
				refused.Add(1)
			default:
				t.Errorf("unexpected outcome: %v", err)
			}
		}()
	}
	wg.Wait()
	if n := wrong.Load(); n > freeAttempts {
		t.Fatalf("%d guesses were evaluated in one burst, the throttle allows %d", n, freeAttempts)
	}
	if wrong.Load()+refused.Load() != burst {
		t.Fatalf("%d wrong + %d refused, want %d in total", wrong.Load(), refused.Load(), burst)
	}
	g.mu.Lock()
	pending := g.pending
	g.mu.Unlock()
	if pending != 0 {
		t.Fatalf("%d logins still counted as pending after the burst", pending)
	}
	// the right password from the same source waits out the lock like anyone else
	if _, err := g.Login("203.0.113.9", "correct horse battery"); err == nil {
		t.Fatal("a locked source logged in without waiting")
	}
	// and another source is not affected by the flood
	if _, err := g.Login("198.51.100.7", "correct horse battery"); err != nil {
		t.Fatalf("an unrelated source was refused: %v", err)
	}
}

func TestManySourcesGuessingLeaveEachOneMistake(t *testing.T) {
	g, c, _ := guard(t, "correct horse battery")
	source := func(i int) string { return fmt.Sprintf("203.0.113.%d", i) }
	// a guesser rotates addresses: every source spends a single attempt
	for i := 0; i < attackLevel; i++ {
		if _, err := g.Login(source(i), "nope nope nope"); !errors.Is(err, ErrWrong) {
			t.Fatalf("attempt %d: %v", i, err)
		}
	}
	// from here a fresh source is locked after its first mistake, not its fifth
	var locked *LockedError
	g.Login("198.51.100.7", "nope nope nope")
	if _, err := g.Login("198.51.100.7", "nope nope nope"); !errors.As(err, &locked) {
		t.Fatalf("under attack a second guess must wait: %v", err)
	}
	// the investigator, who knows the password, is not slowed down
	if _, err := g.Login("192.0.2.1", "correct horse battery"); err != nil {
		t.Errorf("the right password must still open the door: %v", err)
	}
	// when the flood stops the usual allowance returns
	c.advance(attackWindow + time.Minute)
	for i := 0; i < freeAttempts; i++ {
		if _, err := g.Login("198.51.100.99", "nope nope nope"); !errors.Is(err, ErrWrong) {
			t.Fatalf("quiet again, attempt %d: %v", i, err)
		}
	}
}

func TestQueuedLoginFollowsPasswordRotation(t *testing.T) {
	const oldPassword = "correct horse battery"
	g, _, dir := guard(t, oldPassword)
	before, err := os.Stat(path(dir))
	if err != nil {
		t.Fatal(err)
	}

	g.slow <- struct{}{}
	done := make(chan error, 1)
	go func() {
		_, err := g.Login("local", oldPassword)
		done <- err
	}()
	deadline := time.Now().Add(3 * time.Second)
	for {
		g.mu.Lock()
		queued := g.pending > 0
		g.mu.Unlock()
		if queued {
			break
		}
		if time.Now().After(deadline) {
			<-g.slow
			t.Fatal("login did not reach the derivation queue")
		}
		time.Sleep(time.Millisecond)
	}
	err = setPassword(dir, "replacement passphrase", testIterations)
	if err == nil {
		// Atomic updates can have equal size and timestamp on coarse file systems.
		err = os.Chtimes(path(dir), before.ModTime(), before.ModTime())
	}
	<-g.slow
	if err != nil {
		t.Fatal(err)
	}
	if err := <-done; !errors.Is(err, ErrWrong) {
		t.Fatalf("pending login completed with a replaced credential: %v", err)
	}
	if _, err := g.Login("local", "replacement passphrase"); err != nil {
		t.Fatalf("new credential refused: %v", err)
	}
}

func TestPassiveSessionCheckDoesNotExtendIdleLifetime(t *testing.T) {
	g, c, _ := guard(t, "correct horse battery")
	token, err := g.Login("local", "correct horse battery")
	if err != nil {
		t.Fatal(err)
	}
	c.advance(sessionIdle - time.Minute)
	if !g.Active(token) {
		t.Fatal("active session refused")
	}
	c.advance(2 * time.Minute)
	if g.Active(token) {
		t.Fatal("server activity extended idle lifetime")
	}
}

func TestMissingOrReplacedDirectoryKeepsGuardClosed(t *testing.T) {
	g, _, dir := guard(t, "correct horse battery")
	saved := dir + "-saved"
	if err := os.Rename(dir, saved); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(saved) })
	if !g.Enabled() {
		t.Fatal("removing the entire data directory cleared the password")
	}
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if !g.Enabled() {
		t.Fatal("an empty replacement directory cleared the password")
	}
	if err := setPassword(dir, "other directory credential", testIterations); err != nil {
		t.Fatal(err)
	}
	if _, err := g.Login("local", "other directory credential"); err == nil {
		t.Fatal("accepted a password from a replacement directory")
	}
}

func TestFullSourceTablePreservesLiveLocks(t *testing.T) {
	g, c, _ := guard(t, "")
	for i := 0; i < maxSources; i++ {
		g.sources[fmt.Sprint(i)] = &attempts{last: c.now(), until: c.now().Add(maxLock)}
	}
	for i := 0; i < freeAttempts; i++ {
		g.fail("overflow")
	}
	if g.locked("0") <= 0 || g.locked("another new source") <= 0 {
		t.Fatal("a full table discarded an existing lock or left new entries unbounded")
	}
	if len(g.sources) > maxSources {
		t.Fatal("the source table grew")
	}
	c.advance(maxLock + time.Minute)
	if g.locked("another new source") != 0 {
		t.Fatal("expired locks blocked a new source")
	}
}

func TestPasswordRecordMustBeSmallRegularFile(t *testing.T) {
	for _, name := range []string{"empty", "oversized", "directory", "dangling", "linked"} {
		t.Run(name, func(t *testing.T) {
			g, _, dir := guard(t, "correct horse battery")
			token, err := g.Login("local", "correct horse battery")
			if err != nil {
				t.Fatal(err)
			}
			entry := path(dir)
			moved := filepath.Join(dir, "original.json")
			if err := os.Rename(entry, moved); err != nil {
				t.Fatal(err)
			}
			switch name {
			case "empty":
				err = os.WriteFile(entry, nil, 0600)
			case "oversized":
				original, readErr := os.ReadFile(moved)
				if readErr != nil {
					t.Fatal(readErr)
				}
				err = os.WriteFile(entry, append(original, []byte(strings.Repeat(" ", maxRecordSize))...), 0600)
			case "directory":
				err = os.Mkdir(entry, 0700)
			case "dangling":
				err = os.Symlink(filepath.Join(dir, "absent"), entry)
			case "linked":
				err = os.Symlink(moved, entry)
			}
			if err != nil {
				t.Fatal(err)
			}
			if !g.Enabled() || g.Valid(token) {
				t.Fatal("invalid record opened access or retained a session")
			}
			if _, err := g.Login("local", "correct horse battery"); err == nil {
				t.Fatal("invalid record accepted")
			}
			if _, err := ClearPassword(dir); err != nil {
				t.Fatal(err)
			}
			if g.Enabled() {
				t.Fatal("intentional password reset did not clear the guard")
			}
		})
	}
}

func TestPasswordRemovalConfirmedInOpenedDirectory(t *testing.T) {
	g, _, dir := guard(t, "correct horse battery")
	if err := g.confirmAbsent(g.directory); err == nil {
		t.Fatal("passwordless transition accepted while the entry still exists")
	}
	if _, err := ClearPassword(dir); err != nil {
		t.Fatal(err)
	}
	if err := g.confirmAbsent(g.directory); err != nil {
		t.Fatalf("valid passwordless transition refused: %v", err)
	}
}
