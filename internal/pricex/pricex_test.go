package pricex

import (
	"context"
	"os"
	"testing"
	"time"
)

func TestKeys(t *testing.T) {
	if got := NativeKey("ethereum"); got != "coingecko:ethereum" {
		t.Errorf("native key %q", got)
	}
	if got := NativeKey("nowhere"); got != "" {
		t.Errorf("unknown chain produced %q", got)
	}
	if got := TokenKey("bsc", "0x55d398326f99059fF775485246999027B3197955"); got != "bsc:0x55d398326f99059ff775485246999027b3197955" {
		t.Errorf("evm token key %q", got)
	}
	// base58 contracts are case-sensitive and must stay untouched
	if got := TokenKey("tron", "TR7NHqjeKQxGTCi8q8ZY4pL8otSzgjLj6t"); got != "tron:TR7NHqjeKQxGTCi8q8ZY4pL8otSzgjLj6t" {
		t.Errorf("tron token key %q", got)
	}
	if got := TokenKey("bitcoin", "x"); got != "" {
		t.Errorf("chain without contract pricing produced %q", got)
	}
	if got := dedupe([]string{"b", "", "a", "b", "bad key", "x,y"}); len(got) != 2 || got[0] != "a" || got[1] != "b" {
		t.Errorf("dedupe: %v", got)
	}
}

func TestLiveRates(t *testing.T) {
	if os.Getenv("CHAINHOUND_LIVE") == "" {
		t.Skip("set CHAINHOUND_LIVE=1 to query the price API")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	usdt := TokenKey("ethereum", "0xdAC17F958D2ee523a2206206994597C13D831ec7")
	eth := NativeKey("ethereum")
	now, err := At(ctx, 0, []string{usdt, eth, "ethereum:0x000000000000000000000000000000000000dead"})
	if err != nil {
		t.Fatal(err)
	}
	if now[usdt] < 0.9 || now[usdt] > 1.1 || now[eth] <= 0 {
		t.Errorf("live rates: %v", now)
	}
	if len(now) != 2 {
		t.Errorf("an unpriced key came back with a rate: %v", now)
	}
	// 2022-03-30: ETH traded around 3400 USD
	past, err := At(ctx, 1648598400, []string{eth})
	if err != nil {
		t.Fatal(err)
	}
	if past[eth] < 3000 || past[eth] > 3800 {
		t.Errorf("historical ETH rate %v", past[eth])
	}
}

func TestQuoteKeyPreservesBase58Case(t *testing.T) {
	if quoteKey("tron:TXab") == quoteKey("tron:TXAb") {
		t.Fatal("distinct base58 addresses share a price key")
	}
	evm := "ethereum:0xdAC17F958D2ee523a2206206994597C13D831ec7"
	if quoteKey(evm) != "ethereum:0xdac17f958d2ee523a2206206994597c13d831ec7" {
		t.Fatal(quoteKey(evm))
	}
}
