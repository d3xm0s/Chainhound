package netx

import (
	"bytes"
	"sync"
	"time"
)

const (
	// maxCachedBody - larger answers are fetched again instead of kept: a few
	// of them would crowd everything else out
	maxCachedBody = 4 << 20
	// maxCacheBytes - memory the cache may hold in total. A server that runs
	// for weeks must not grow with every large answer it has ever seen.
	maxCacheBytes = 64 << 20
)

// ttlCache - in-memory response cache with per-entry expiry, bounded both in
// entries and in bytes
type ttlCache struct {
	mu    sync.Mutex
	limit int
	bytes int64
	items map[string]cacheItem
}

type cacheItem struct {
	data    []byte
	expires time.Time
}

func newTTLCache(limit int) *ttlCache {
	return &ttlCache{limit: limit, items: make(map[string]cacheItem)}
}

func (c *ttlCache) get(key string) ([]byte, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	it, ok := c.items[key]
	if !ok {
		return nil, false
	}
	if time.Now().After(it.expires) {
		c.drop(key)
		return nil, false
	}
	return bytes.Clone(it.data), true
}

func (c *ttlCache) put(key string, data []byte, ttl time.Duration) {
	if len(data) > maxCachedBody {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.drop(key)
	c.makeRoom(int64(len(data)))
	c.items[key] = cacheItem{data: bytes.Clone(data), expires: time.Now().Add(ttl)}
	c.bytes += int64(len(data))
}

// drop - remove one entry and give its bytes back
func (c *ttlCache) drop(key string) {
	if it, ok := c.items[key]; ok {
		c.bytes -= int64(len(it.data))
		delete(c.items, key)
	}
}

// makeRoom - free a slot and need bytes: expired entries go first, then the
// entries closest to expiry
func (c *ttlCache) makeRoom(need int64) {
	full := func() bool { return len(c.items) >= c.limit || c.bytes+need > maxCacheBytes }
	if !full() {
		return
	}
	now := time.Now()
	for k, it := range c.items {
		if now.After(it.expires) {
			c.drop(k)
		}
	}
	for full() && len(c.items) > 0 {
		var oldestKey string
		var oldest time.Time
		for k, it := range c.items {
			if oldestKey == "" || it.expires.Before(oldest) {
				oldestKey, oldest = k, it.expires
			}
		}
		c.drop(oldestKey)
	}
}
