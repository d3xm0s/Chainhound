package evmx

import (
	"context"
	"strings"
	"sync"
	"time"

	"github.com/d3xm0s/chainhound/internal/chainreg"
)

// call data of the three read-only ERC-20 methods the engine relies on
var (
	selSymbol    = selectorOf("symbol()")
	selDecimals  = selectorOf("decimals()")
	selBalanceOf = selectorOf("balanceOf(address)")
)

const (
	metaTTL        = 12 * time.Hour   // symbol and decimals do not change in practice
	metaMissTTL    = 10 * time.Minute // retry contracts that did not answer
	metaCacheLimit = 8192
	maxABIString   = 256
)

// TokenMeta - what a token contract says about itself
type TokenMeta struct {
	Symbol      string // sanitized, a shortened address when the contract has none
	Decimals    int
	HasDecimals bool // false when decimals() did not answer: amounts stay raw
}

type metaEntry struct {
	meta    TokenMeta
	expires time.Time
}

var metaCache = struct {
	sync.Mutex
	items map[string]metaEntry
}{items: map[string]metaEntry{}}

func metaGet(key string) (TokenMeta, bool) {
	metaCache.Lock()
	defer metaCache.Unlock()
	e, ok := metaCache.items[key]
	if !ok || time.Now().After(e.expires) {
		return TokenMeta{}, false
	}
	return e.meta, true
}

func metaPut(key string, m TokenMeta, ttl time.Duration) {
	metaCache.Lock()
	defer metaCache.Unlock()
	if len(metaCache.items) >= metaCacheLimit {
		now := time.Now()
		for k, e := range metaCache.items {
			if now.After(e.expires) {
				delete(metaCache.items, k)
			}
		}
		if len(metaCache.items) >= metaCacheLimit {
			metaCache.items = map[string]metaEntry{}
		}
	}
	metaCache.items[key] = metaEntry{meta: m, expires: time.Now().Add(ttl)}
}

// TokenMetadata - symbol and decimals for token contracts on a chain.
// Tracked assets answer from the registry, everything else is read from the
// contract and cached. A contract that does not answer still gets an entry:
// the shortened address as symbol and HasDecimals false.
func (c *Client) TokenMetadata(ctx context.Context, chain chainreg.Chain, addrs []string) map[string]TokenMeta {
	out := make(map[string]TokenMeta, len(addrs))
	var missing []string
	for _, raw := range addrs {
		addr := lowerAddr(raw)
		if _, done := out[addr]; done || addr == "" {
			continue
		}
		if a, ok := trackedAsset(chain.Key, addr); ok {
			out[addr] = TokenMeta{Symbol: a.Symbol, Decimals: a.Decimals, HasDecimals: true}
			continue
		}
		if m, ok := metaGet(chain.Key + ":" + addr); ok {
			out[addr] = m
			continue
		}
		out[addr] = TokenMeta{Symbol: shortAddr(addr)}
		missing = append(missing, addr)
	}
	if len(missing) == 0 {
		return out
	}

	calls := make([]Call, 0, len(missing)*2)
	for _, addr := range missing {
		calls = append(calls,
			Call{Method: "eth_call", Params: []any{map[string]string{"to": addr, "data": selSymbol}, "latest"}},
			Call{Method: "eth_call", Params: []any{map[string]string{"to": addr, "data": selDecimals}, "latest"}},
		)
	}
	replies, err := c.Batch(ctx, chain, calls)
	if err != nil {
		return out // placeholders stay, nothing is cached: the chain did not answer
	}
	for i, addr := range missing {
		m := TokenMeta{Symbol: shortAddr(addr)}
		complete := true
		if sym, ok := decodeSymbol(replies[i*2]); ok {
			m.Symbol = sym
		} else {
			complete = false
		}
		if dec, ok := decodeDecimals(replies[i*2+1]); ok {
			m.Decimals, m.HasDecimals = dec, true
		} else {
			complete = false
		}
		ttl := metaTTL
		if !complete {
			ttl = metaMissTTL
		}
		metaPut(chain.Key+":"+addr, m, ttl)
		out[addr] = m
	}
	return out
}

// decodeSymbol - symbol() result: an ABI string, or bytes32 on older tokens
func decodeSymbol(r Reply) (string, bool) {
	hexData, ok := replyString(r)
	if !ok {
		return "", false
	}
	data, ok := hexBytes(hexData)
	if !ok || len(data) == 0 {
		return "", false
	}
	sym := SanitizeSymbol(strings.ToValidUTF8(abiString(data), ""))
	return sym, sym != ""
}

// abiString - decode a dynamic string, falling back to a zero padded bytes32
func abiString(data []byte) string {
	if len(data) >= 64 {
		if off, ok := wordInt(word(data, 0)); ok && off%32 == 0 && off+32 <= len(data) {
			if n, ok := wordInt(data[off : off+32]); ok && n <= maxABIString && off+32+n <= len(data) {
				return string(data[off+32 : off+32+n])
			}
		}
	}
	if len(data) >= 32 {
		return strings.TrimRight(string(data[:32]), "\x00")
	}
	return ""
}

// decodeDecimals - decimals() result, values outside the uint256 digit range are rejected
func decodeDecimals(r Reply) (int, bool) {
	hexData, ok := replyString(r)
	if !ok {
		return 0, false
	}
	data, ok := hexBytes(hexData)
	if !ok || len(data) < 32 {
		return 0, false
	}
	n, ok := wordInt(word(data, 0))
	if !ok || n > 77 {
		return 0, false
	}
	return n, true
}
