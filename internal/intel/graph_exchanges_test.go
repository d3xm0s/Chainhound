package intel

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
)

const bitfinexGraphAddress = "0x742d35cc6634c0532925a3b844bc454e4438f44e"

func TestGraphExchangeNeedsUnambiguousEvidence(t *testing.T) {
	var metadata bsMetadata
	if err := json.Unmarshal(fixture(t, "blockscout_metadata_eth.json"), &metadata); err != nil {
		t.Fatal(err)
	}
	if got := namedExchange(metadata.Addresses[addrBinance].Tags); got != "Binance" {
		t.Fatalf("recorded Binance tags: %q", got)
	}
	if got := namedExchange(metadata.Addresses[addrLazarus].Tags); got != "" {
		t.Fatalf("unexpected exchange %q", got)
	}
	name := bsTag{Slug: "acme", Name: "Acme", TagType: "name", Meta: json.RawMessage(`{"main_entity":"Acme","cexDeposit":true}`)}
	if got := namedExchange([]bsTag{name}); got != "Acme" {
		t.Fatalf("explicit deposit: %q", got)
	}
	for _, conflict := range []bsTag{
		{Slug: "dex", Name: "DEX", TagType: "generic"},
		{Slug: "exchange", Name: "MEV Bot", TagType: "generic"},
		{Slug: "exchange-victim", Name: "Exchange victim", TagType: "generic"},
		{Slug: "mev-bot", Name: "MEV Bot", TagType: "generic"},
		{Slug: "theft", Name: "Stolen funds", TagType: "generic"},
		{TagType: "protocol", Name: "OtherCo"},
		{TagType: "name", Name: "Acme", Meta: json.RawMessage(`{"main_entity":"OtherCo"}`)},
	} {
		if got := namedExchange([]bsTag{name, conflict}); got != "" {
			t.Errorf("%+v created an exchange: %s", conflict, got)
		}
	}
	for _, incomplete := range []string{`{"main_entity":"Acme"}`, `{"projectName":"Acme","cexDeposit":true}`, `{"main_entity":"Acme|Another","cexDeposit":true}`} {
		name.Meta = json.RawMessage(incomplete)
		if got := namedExchange([]bsTag{name}); got != "" {
			t.Errorf("%s created an exchange: %s", incomplete, got)
		}
	}
}

func TestGraphExchangeRequestsAreBatchedScopedAndOptional(t *testing.T) {
	fn := newWorld(t)
	// Tags returned by the public mainnet metadata endpoint for this Bitfinex wallet.
	observed := []byte(`{"addresses":{"0x742d35Cc6634C0532925a3b844Bc454e4438f44e":{"tags":[
		{"slug":"hot-wallet","name":"HOT WALLET","tagType":"generic"},
		{"slug":"exchange","name":"Exchange","tagType":"generic"},
		{"slug":"bitfinex-hot-wallet","name":"Bitfinex: Hot Wallet","tagType":"name","meta":{"main_entity":"Bitfinex"}},
		{"slug":"bitfinex","name":"Bitfinex","tagType":"protocol"}
	]}}}`)
	fn.set(rtMetadata, func(r *http.Request, _ []byte) (int, []byte) {
		ids := strings.Split(r.URL.Query().Get("addresses"), ",")
		if len(ids) > metadataChunk {
			t.Errorf("oversized batch: %d", len(ids))
		}
		for _, a := range ids {
			if strings.EqualFold(a, addrBinance) {
				t.Error("queried known Ethereum exchange")
			}
		}
		switch r.URL.Query().Get("chainId") {
		case "1":
			return http.StatusOK, observed
		case "8453":
			return http.StatusServiceUnavailable, nil
		default:
			t.Errorf("unexpected chain %q", r.URL.RawQuery)
			return http.StatusBadRequest, nil
		}
	})
	byChain := map[string]map[string]bool{"ethereum": {bitfinexGraphAddress: true}, "base": {bitfinexGraphAddress: true}, "evm": {bitfinexGraphAddress: true}}
	for i := 0; i < 52; i++ {
		byChain["ethereum"][fmt.Sprintf("0x%040x", i+1)] = true
	}
	ans := GraphExchangeLabels(context.Background(), byChain)
	got := ans["ethereum"][bitfinexGraphAddress]
	if len(ans) != 1 || got.Name != "Bitfinex" || got.SourceURL != bsMetadataURL(1, bitfinexGraphAddress) || fn.total() != 3 {
		t.Fatalf("wrong scope or request count: %+v, %d requests", ans, fn.total())
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	GraphExchangeLabels(ctx, byChain)
	if fn.total() != 3 {
		t.Fatalf("canceled enrichment sent more requests: %d", fn.total())
	}
}

func TestLiveGraphExchangeOutsideCatalog(t *testing.T) {
	requireLive(t)
	result := GraphExchangeLabels(context.Background(), map[string]map[string]bool{"ethereum": {bitfinexGraphAddress: true}})
	got := result["ethereum"][bitfinexGraphAddress]
	if got.Name != "Bitfinex" || got.Source != "Blockscout" {
		t.Fatalf("public source did not return the expected CEX evidence: %+v", got)
	}
	t.Logf("%s: %s", got.Name, got.SourceURL)
}
