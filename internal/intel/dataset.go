package intel

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/d3xm0s/chainhound/internal/safe"
)

const (
	datasetBudget = 90 * time.Second // ceiling for one background download
	datasetRetry  = 2 * time.Minute  // pause between failed download attempts
)

// errLoading - the list is not in memory yet, the next lookup will have it
var errLoading = errors.New("list is still loading, repeat the lookup shortly")

var (
	dataDirMu sync.RWMutex
	dataDir   string
)

// SetDataDir - where downloaded lists are mirrored on disk
// with an empty directory every list lives in memory only and is fetched again on start
func SetDataDir(dir string) {
	dataDirMu.Lock()
	dataDir = dir
	dataDirMu.Unlock()
}

func currentDataDir() string {
	dataDirMu.RLock()
	defer dataDirMu.RUnlock()
	return dataDir
}

// dataset - a public list kept as an in-memory index with a copy on disk
// the first user waits for it, everyone after that reads the installed index;
// an expired list keeps serving while a fresh copy downloads in the background
type dataset struct {
	name    string                                    // file stem inside the data directory
	ttl     time.Duration                             // how long a download counts as fresh
	fetch   func(ctx context.Context) ([]byte, error) // downloads a JSON payload
	install func(payload []byte) error                // builds the index from a payload
	size    func() int                                // entries in the installed index

	mu       sync.Mutex
	ready    bool
	fetched  time.Time
	lastTry  time.Time
	lastErr  error
	inflight chan struct{}
}

// envelope - on-disk form of a dataset
type envelope struct {
	FetchedAt int64           `json:"fetched_at"`
	Payload   json.RawMessage `json:"payload"`
}

// ensure - make the index usable; waits for the first load until ctx ends
func (d *dataset) ensure(ctx context.Context) error {
	d.mu.Lock()
	if d.ready {
		if now().Sub(d.fetched) >= d.ttl {
			d.startLocked() // stale: refresh behind the scenes, answer from the old copy
		}
		d.mu.Unlock()
		return nil
	}
	if d.inflight == nil && d.lastErr != nil && now().Sub(d.lastTry) < datasetRetry {
		err := d.lastErr
		d.mu.Unlock()
		return err
	}
	done := d.startLocked()
	d.mu.Unlock()

	select {
	case <-done:
		d.mu.Lock()
		defer d.mu.Unlock()
		if d.ready {
			return nil
		}
		if d.lastErr != nil {
			return d.lastErr
		}
		return errLoading
	case <-ctx.Done():
		return errLoading
	}
}

// startLocked - begin a load unless one is already running; d.mu must be held
func (d *dataset) startLocked() chan struct{} {
	if d.inflight != nil {
		return d.inflight
	}
	done := make(chan struct{})
	if d.ready && now().Sub(d.lastTry) < datasetRetry {
		close(done) // a refresh was attempted moments ago
		return done
	}
	d.inflight = done
	d.lastTry = now()
	go d.load(done)
	return done
}

// load - disk first, network second; a failed refresh keeps the copy in memory
func (d *dataset) load(done chan struct{}) {
	defer safe.Recover(nil) // a list that cannot be parsed leaves the previous copy in use
	defer func() {
		d.mu.Lock()
		d.inflight = nil
		d.mu.Unlock()
		close(done)
	}()

	d.mu.Lock()
	first := !d.ready
	d.mu.Unlock()

	if first {
		if env, ok := d.readDisk(); ok && d.install(env.Payload) == nil {
			at := time.Unix(env.FetchedAt, 0)
			d.mu.Lock()
			d.ready, d.fetched, d.lastErr = true, at, nil
			d.mu.Unlock()
			if now().Sub(at) < d.ttl {
				return
			}
		}
	}

	ctx, cancel := context.WithTimeout(context.Background(), datasetBudget)
	defer cancel()
	payload, err := d.fetch(ctx)
	if err == nil {
		err = d.install(payload)
	}
	if err != nil {
		d.mu.Lock()
		d.lastErr = err
		d.mu.Unlock()
		return
	}
	d.commit(payload)
}

// replace - install a payload obtained outside the regular load cycle
func (d *dataset) replace(payload []byte) error {
	if err := d.install(payload); err != nil {
		return err
	}
	d.commit(payload)
	return nil
}

// commit - mark the installed payload as current and mirror it to disk
func (d *dataset) commit(payload []byte) {
	at := now()
	d.mu.Lock()
	d.ready, d.fetched, d.lastErr = true, at, nil
	d.mu.Unlock()
	d.writeDisk(payload, at)
}

// age - how old the installed copy is, zero when nothing is installed
func (d *dataset) age() time.Duration {
	d.mu.Lock()
	defer d.mu.Unlock()
	if !d.ready {
		return 0
	}
	return now().Sub(d.fetched)
}

// ListState - freshness of one downloaded list, for the interface
type ListState struct {
	Key       string `json:"key"`
	Loaded    bool   `json:"loaded"`
	FetchedAt int64  `json:"fetched_at,omitempty"` // unix seconds of the download in use
	Entries   int    `json:"entries,omitempty"`
	Origin    string `json:"origin,omitempty"` // sanctions list only: treasury or mirror
	Error     string `json:"error,omitempty"`  // last failed download, the loaded copy stays in use
}

// Lists - state of every downloadable list; lists load on first use, so
// "not loaded" right after start is normal
func Lists() []ListState {
	sets := datasets()
	out := make([]ListState, 0, len(sets))
	for _, d := range sets {
		d.mu.Lock()
		st := ListState{Key: d.name, Loaded: d.ready}
		if d.ready {
			st.FetchedAt = d.fetched.Unix()
		}
		if d.lastErr != nil {
			st.Error = describe(d.lastErr)
		}
		d.mu.Unlock()
		if st.Loaded && d.size != nil {
			st.Entries = d.size()
		}
		if d == ofacData && st.Loaded {
			ofac.mu.RLock()
			st.Origin = ofac.origin
			ofac.mu.RUnlock()
		}
		out = append(out, st)
	}
	return out
}

func (d *dataset) path() string {
	dir := currentDataDir()
	if dir == "" {
		return ""
	}
	return filepath.Join(dir, "intel", d.name+".json")
}

func (d *dataset) readDisk() (envelope, bool) {
	var env envelope
	p := d.path()
	if p == "" {
		return env, false
	}
	raw, err := os.ReadFile(p)
	if err != nil {
		return env, false
	}
	if json.Unmarshal(raw, &env) != nil || env.FetchedAt <= 0 || len(env.Payload) == 0 {
		return env, false
	}
	return env, true
}

// writeDisk - atomic replace through a temporary file, failures are not fatal:
// the list simply gets downloaded again on the next start
func (d *dataset) writeDisk(payload []byte, at time.Time) {
	p := d.path()
	if p == "" || !json.Valid(payload) {
		return
	}
	raw, err := json.Marshal(envelope{FetchedAt: at.Unix(), Payload: payload})
	if err != nil {
		return
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return
	}
	tmp, err := os.CreateTemp(filepath.Dir(p), d.name+".*.tmp")
	if err != nil {
		return
	}
	_, werr := tmp.Write(raw)
	cerr := tmp.Close()
	if werr != nil || cerr != nil {
		os.Remove(tmp.Name())
		return
	}
	if err := os.Rename(tmp.Name(), p); err != nil {
		os.Remove(tmp.Name())
	}
}

// forget - drop the in-memory state, tests start from a clean slate with it
func (d *dataset) forget() {
	d.mu.Lock()
	d.ready, d.fetched, d.lastTry, d.lastErr = false, time.Time{}, time.Time{}, nil
	d.mu.Unlock()
}
