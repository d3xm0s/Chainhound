package intel

import (
	"sync"
	"time"
)

const (
	positiveTTL  = 6 * time.Hour    // a source said something about the address
	negativeTTL  = 30 * time.Minute // a source knew nothing, labels appear over time
	breakerPause = 45 * time.Second // quiet period after a source failed
	cacheLimit   = 50000
)

// now - clock used by caches and datasets, tests replace it
var now = time.Now

// factCache - per source memory of what was already asked
type factCache struct {
	mu    sync.Mutex
	items map[string]factItem
}

type factItem struct {
	facts   *facts // nil records a clean miss
	expires time.Time
}

func newFactCache() *factCache {
	return &factCache{items: make(map[string]factItem)}
}

func cacheKey(source, chain, canon string) string {
	return source + "|" + chain + "|" + canon
}

// get - cached answer; ok is false when the source has to be asked again
func (c *factCache) get(key string) (f *facts, ok bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	it, hit := c.items[key]
	if !hit {
		return nil, false
	}
	if now().After(it.expires) {
		delete(c.items, key)
		return nil, false
	}
	return it.facts, true
}

// put - remember an answer, a nil fact set is kept for the shorter negative TTL
func (c *factCache) put(key string, f *facts) {
	ttl := positiveTTL
	if f == nil || f.empty() {
		f, ttl = nil, negativeTTL
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.items) >= cacheLimit {
		c.prune()
	}
	c.items[key] = factItem{facts: f, expires: now().Add(ttl)}
}

// prune - drop expired entries, then arbitrary ones until a quarter is free
func (c *factCache) prune() {
	t := now()
	for k, it := range c.items {
		if t.After(it.expires) {
			delete(c.items, k)
		}
	}
	for k := range c.items {
		if len(c.items) < cacheLimit*3/4 {
			break
		}
		delete(c.items, k)
	}
}

func (c *factCache) reset() {
	c.mu.Lock()
	c.items = make(map[string]factItem)
	c.mu.Unlock()
}

// breaker - keeps a failing source from stalling every following lookup
type breaker struct {
	mu   sync.Mutex
	down map[string]breakerState
}

type breakerState struct {
	until time.Time
	err   string
}

func newBreaker() *breaker {
	return &breaker{down: make(map[string]breakerState)}
}

// blocked - the recorded failure while the source is in its quiet period
func (b *breaker) blocked(source string) (string, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	st, ok := b.down[source]
	if !ok {
		return "", false
	}
	if now().After(st.until) {
		delete(b.down, source)
		return "", false
	}
	return st.err, true
}

func (b *breaker) trip(source, reason string) {
	b.mu.Lock()
	b.down[source] = breakerState{until: now().Add(breakerPause), err: reason}
	b.mu.Unlock()
}

func (b *breaker) reset() {
	b.mu.Lock()
	b.down = make(map[string]breakerState)
	b.mu.Unlock()
}
