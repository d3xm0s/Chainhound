package intel

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"
)

const (
	rtUniswapTokens = "cdn.jsdelivr.net/npm/@uniswap/default-token-list@latest/build/uniswap-default.tokenlist.json"
	wethEthereum    = "0xC02aaA39b223FE8D0A0e5C4F27eAD9083C756Cc2"
	uniswapFixture  = `{"name":"Uniswap Labs Default","tokens":[
		{"chainId":1,"address":"0xC02aaA39b223FE8D0A0e5C4F27eAD9083C756Cc2","name":"Wrapped Ether","symbol":"WETH"},
		{"chainId":8453,"address":"0x4200000000000000000000000000000000000006","name":"Wrapped Ether","symbol":"WETH"}
	]}`
)

func TestUniswapTokenLookup(t *testing.T) {
	fn := newWorld(t)
	ctx := context.Background()
	result := LookupMany(ctx, "ethereum", []string{wethEthereum, addrNobody})
	const label = "Token contract: Wrapped Ether (WETH)"
	e := result[wethEthereum]
	if !hasTag(e, TagNote, label, srcUniswapTokens) || hasTag(e, TagName, label, srcUniswapTokens) || e.Name != "" || e.Category != "" || len(e.Flags) != 0 {
		t.Fatalf("token metadata changed entity attribution: %+v", e)
	}
	for _, e := range []*Entity{result[addrNobody], Lookup(ctx, "base", wethEthereum)} {
		if !contain(e.Sources, srcUniswapTokens) || hasTag(e, TagNote, label, srcUniswapTokens) {
			t.Fatalf("unexpected token match or missing source: %+v", e)
		}
	}
	if e := Lookup(ctx, "polygon", wethEthereum); contain(e.Sources, srcUniswapTokens) || e.Errors[srcUniswapTokens] != "" {
		t.Fatalf("uncovered network counted as queried: %+v", e)
	}
	if fn.count(rtUniswapTokens) != 1 {
		t.Fatalf("downloaded the list %d times", fn.count(rtUniswapTokens))
	}
}

func TestUniswapTokenFailure(t *testing.T) {
	fn := newWorld(t)
	fn.set(rtUniswapTokens, failing(http.StatusServiceUnavailable))
	e := Lookup(context.Background(), "ethereum", wethEthereum)
	if e.Errors[srcUniswapTokens] == "" || contain(e.Sources, srcUniswapTokens) {
		t.Fatalf("upstream failure not attributed: %+v", e)
	}
}

func TestUniswapTokenListRejectsInvalidRefresh(t *testing.T) {
	newWorld(t)
	if err := uniswapTokenData.replace([]byte(uniswapFixture)); err != nil {
		t.Fatal(err)
	}
	for _, input := range []string{
		`{"tokens":[`, `{"name":"Uniswap Labs Default","tokens":[]}`,
		strings.Replace(uniswapFixture, "Uniswap Labs Default", "Other list", 1),
		strings.Replace(uniswapFixture, wethEthereum, "invalid", 1),
		strings.Replace(uniswapFixture, `"chainId":1`, `"chainId":0`, 1),
		strings.Replace(uniswapFixture, `"symbol":"WETH"`, `"symbol":""`, 1),
	} {
		if err := uniswapTokenData.replace([]byte(input)); err == nil {
			t.Fatalf("accepted invalid refresh: %s", input)
		}
	}
	if e := Lookup(context.Background(), "ethereum", wethEthereum); !hasTag(e, TagNote, "Token contract: Wrapped Ether (WETH)", srcUniswapTokens) {
		t.Fatalf("invalid refresh displaced good data: %+v", e)
	}
}

func TestLiveUniswapTokenList(t *testing.T) {
	requireLive(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	s := classify("ethereum", wethEthereum)
	rows, err := queryUniswapTokens(ctx, &query{chain: s.chain, subjects: []subject{s}})
	if err != nil {
		t.Fatal(err)
	}
	b := newBuilder(wethEthereum, s.chain)
	b.absorb(srcUniswapTokens, rows[s.canon])
	e := b.finish()
	if !hasTag(e, TagNote, "Token contract: Wrapped Ether (WETH)", srcUniswapTokens) {
		t.Fatalf("unexpected WETH result: %+v", e)
	}
	t.Logf("%s %s: %+v (%d supported entries)", s.chain, wethEthereum, e.Tags[0], uniswapTokenData.size())
}
