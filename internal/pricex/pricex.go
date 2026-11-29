// Package pricex values assets in USD at a given moment. An amount of stolen
// funds only makes sense at the rate of the day it moved, so every lookup is
// tied to a timestamp. Rates come from the keyless DefiLlama price API.
package pricex

import (
	"context"
	"encoding/hex"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/d3xm0s/chainhound/internal/chainreg"
	"github.com/d3xm0s/chainhound/internal/netx"
)

const (
	api       = "https://coins.llama.fi"
	batchSize = 60
	// minConfidence - rates below this are noise from illiquid pools
	minConfidence = 0.7
)

// NativeKey - pricing key of the native asset of a chain, empty when unknown
func NativeKey(chain string) string {
	c, ok := chainreg.ByKey(chain)
	if !ok || c.Gecko == "" {
		return ""
	}
	return "coingecko:" + c.Gecko
}

// TokenKey - pricing key of a token contract on a chain, empty when the chain is not priced
func TokenKey(chain, contract string) string {
	c, ok := chainreg.ByKey(chain)
	if !ok || c.Llama == "" || contract == "" {
		return ""
	}
	if c.Family == chainreg.FamilyEVM {
		contract = strings.ToLower(contract)
	}
	return c.Llama + ":" + contract
}

type quote struct {
	Price      float64  `json:"price"`
	Confidence *float64 `json:"confidence"`
}

type answer struct {
	Coins map[string]quote `json:"coins"`
}

// At - USD rates for the given keys at a unix timestamp; ts <= 0 means now.
// Keys without a trustworthy rate are simply absent from the result.
func At(ctx context.Context, ts int64, keys []string) (map[string]float64, error) {
	out := map[string]float64{}
	uniq := dedupe(keys)
	if len(uniq) == 0 {
		return out, nil
	}
	// rates of the past never change, live rates go stale fast
	ttl := 90 * time.Second
	base := api + "/prices/current/"
	if ts > 0 && time.Now().Unix()-ts > 3600 {
		ttl = 24 * time.Hour
		base = api + "/prices/historical/" + strconv.FormatInt(ts-ts%300, 10) + "/"
	}
	var firstErr error
	for start := 0; start < len(uniq); start += batchSize {
		end := start + batchSize
		if end > len(uniq) {
			end = len(uniq)
		}
		var resp answer
		u := base + url.PathEscape(strings.Join(uniq[start:end], ",")) + "?searchWidth=6h"
		if err := netx.GetJSON(ctx, u, &resp, netx.WithCache(ttl), netx.WithTimeout(12*time.Second), netx.WithRetries(1)); err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		quotes := make(map[string]float64, len(resp.Coins))
		for k, q := range resp.Coins {
			if q.Price > 0 && (q.Confidence == nil || *q.Confidence >= minConfidence) {
				quotes[quoteKey(k)] = q.Price
			}
		}
		for _, key := range uniq[start:end] {
			if value, ok := quotes[quoteKey(key)]; ok {
				out[key] = value
			}
		}
	}
	return out, firstErr
}

// Providers can echo EVM addresses with different checksum capitalization.
// Base58 addresses retain their exact identity.
func quoteKey(key string) string {
	chain, id, ok := strings.Cut(key, ":")
	if ok && len(id) == 42 && strings.HasPrefix(id, "0x") {
		if _, err := hex.DecodeString(id[2:]); err == nil {
			return chain + ":" + strings.ToLower(id)
		}
	}
	return key
}

func dedupe(keys []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, k := range keys {
		if k == "" || seen[k] || strings.ContainsAny(k, " ,/?#") {
			continue
		}
		seen[k] = true
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
