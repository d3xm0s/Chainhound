package bridge

import (
	"context"
	"net/http"
	"sync"
	"time"

	"github.com/d3xm0s/chainhound/internal/netx"
)

const (
	providerTimeout = 12 * time.Second // budget of one provider inside a fan-out
	requestTimeout  = 9 * time.Second  // budget of one HTTP attempt
	liveTTL         = 30 * time.Second // transfers may still settle, keep answers briefly
	staticTTL       = 12 * time.Hour   // token lists and chain tables
)

// client - dedicated HTTP client so bridge indexers get their own pacing and cache
var client = netx.New(netx.Options{
	Timeout: requestTimeout,
	Retries: 1,
	Pace: map[string]time.Duration{
		"iris-api.circle.com":         45 * time.Millisecond, // documented cap is 35 requests per second
		"li.quest":                    150 * time.Millisecond,
		"chainflip-swap.chainflip.io": 1500 * time.Millisecond, // throttles bursts with 429 and no hint
	},
})

// provider - one bridge indexer behind a uniform lookup surface
// a clean miss is (nil, nil): errors are reserved for transport and API failures
type provider interface {
	info() ProviderInfo
	acceptsTx(k hashKind) bool
	// hashBound reports that byTx answers carry the queried transaction hash on one side
	hashBound() bool
	byTx(ctx context.Context, hash string, k hashKind) ([]Transfer, error)
	acceptsWallet(k addrKind) bool
	byWallet(ctx context.Context, addr string, limit int) ([]Transfer, error)
}

// base - static description and input routing shared by every provider
type base struct {
	key    string
	name   string
	url    string
	note   string
	tx     []hashKind
	wallet []addrKind
	byID   bool // the lookup key is a provider identifier, not a transaction hash
}

func (b base) hashBound() bool { return !b.byID }

func (b base) info() ProviderInfo {
	return ProviderInfo{
		Key: b.key, Name: b.name, URL: b.url, Note: b.note,
		ByTx: len(b.tx) > 0, ByWallet: len(b.wallet) > 0,
	}
}

func (b base) acceptsTx(k hashKind) bool {
	for _, x := range b.tx {
		if x == k {
			return true
		}
	}
	return false
}

func (b base) acceptsWallet(k addrKind) bool {
	for _, x := range b.wallet {
		if x == k {
			return true
		}
	}
	return false
}

// byWallet - default for providers without a wallet index
func (b base) byWallet(context.Context, string, int) ([]Transfer, error) { return nil, nil }

// registry - providers in display and tie-break order
var registry = []provider{
	newAcross(),
	newLayerZero(),
	newWormhole(),
	newMayan(),
	newDeBridge(),
	newCCTP(),
	newMidgard("thorchain", "THORChain", "https://thorchain.net", thorMidgardURL, "https://thorchain.net/tx/"),
	newMidgard("maya", "Maya Protocol", "https://www.mayascan.org", mayaMidgardURL, "https://www.mayascan.org/tx/"),
	newChainflip(),
	newSymbiosis(),
	newAxelar(),
	newLiFi(),
	newSocket(),
	newRelay(),
	newAllbridge(),
}

// fetch - GET with the package defaults: bounded attempt time and a short cache
func fetch(ctx context.Context, url string, opts ...netx.Option) ([]byte, error) {
	all := append([]netx.Option{netx.WithCache(liveTTL)}, opts...)
	return client.Do(ctx, http.MethodGet, url, nil, all...)
}

// fetchPost - POST a JSON document with the same defaults
func fetchPost(ctx context.Context, url string, payload []byte, opts ...netx.Option) ([]byte, error) {
	all := append([]netx.Option{
		netx.WithCache(liveTTL),
		netx.WithHeader("Content-Type", "application/json"),
	}, opts...)
	return client.Do(ctx, http.MethodPost, url, payload, all...)
}

// absent - the remote side answered that the object does not exist
func absent(err error, codes ...int) bool {
	status := netx.Status(err)
	if status == http.StatusNotFound {
		return true
	}
	for _, c := range codes {
		if status == c {
			return true
		}
	}
	return false
}

// clampLimit - keep page sizes inside what indexers accept
func clampLimit(n, lo, hi int) int {
	if n < lo {
		return lo
	}
	if n > hi {
		return hi
	}
	return n
}

// memo - lazily loaded value that is refreshed after a time to live
// a failed load is returned to the caller but not kept, the next call retries
type memo[T any] struct {
	mu  sync.Mutex
	at  time.Time
	val T
	ok  bool
}

func (m *memo[T]) get(ttl time.Duration, load func() (T, bool)) T {
	m.mu.Lock()
	if m.ok && time.Since(m.at) < ttl {
		v := m.val
		m.mu.Unlock()
		return v
	}
	m.mu.Unlock()

	v, ok := load()
	if ok {
		m.mu.Lock()
		m.val, m.ok, m.at = v, true, time.Now()
		m.mu.Unlock()
	}
	return v
}
