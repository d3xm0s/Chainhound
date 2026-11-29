package intel

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"
)

const (
	liveRonin   = "0x098B716B8Aaf21512996dC57EB0615e2383E2f96"
	liveBinance = "0x28C6c06298d514Db089934071355E5743bf21d60"
)

// liveMixed - a graph-sized address set across every supported family
var liveMixed = []string{
	// evm: exchanges, mixers, sanctioned actors, unlabeled wallets
	"0x098B716B8Aaf21512996dC57EB0615e2383E2f96", "0x28C6c06298d514Db089934071355E5743bf21d60",
	"0x47CE0C6eD5B0Ce3d3A51fdb1C52DC66a7c3c2936", "0x3f5CE5FBFe3E9af3971dD833D26bA9b5C936f0bE",
	"0xd551234ae421e3bcba99a0da6d736074f22192ff", "0x564286362092d8e7936f0549571a803b203aaced",
	"0x0681d8db095565fe8a346fa0277bffde9c0edbbf", "0xbe0eb53f46cd790cd13851d5eff43d12404d33e8",
	"0xa9d1e08c7793af67e9d92fe308d5697fb81d3e43", "0x503828976d22510aad0201ac7ec88293211d23da",
	"0x2910543af39aba0cd09dbb2d50200b3e800a63d2", "0x0a869d79a7052c7f1b55a8ebabbea3420f0d1e13",
	"0x6cc5f688a315f3dc28a7781717a9a798a59fda7b", "0x236f9f97e0e62388479bf9e5ba4889e46b0273c3",
	"0xf89d7b9c864f589bbf53a82105107622b35eaa40", "0x2faf487a4414fe77e2327f0bf4ae2a264a776ad2",
	"0x2b5634c42055806a59e9107ed44d43c426e58258", "0x0d0707963952f2fba59dd06f2b425ace40b492fe",
	"0x75e89d5979e4f6fba9f97c104c2f0afb3f1dcb88", "0x6262998ced04146fa42253a5c0af90ca02dfd2a3",
	"0x53b6936513e738f44fb50d2b9476730c0ab3bfc1", "0xa0e1c89ef1a489c9c7de96311ed5ce5d32c20e4b",
	"0x3cffd56b47b7b41c56258d9c7731abadc360e073", "0x12d66f87a04a9e220743712ce6d9bb1b5616b8fc",
	"0x910cbd523d972eb0a6f4cae4618ad62622b39dbf", "0xd90e2f925da726b50c4ed8d0fb90ad053324f31b",
	"0xd8dA6BF26964aF9D7eEd9e03E53415D37aA96045", "0x104f4A9204a28536c0Bf548eE9F14A7c16c1FE05",
	"0x1715a3e4a142d8b698131108995174f37aeba10d", "0x21a31ee1afc51d94c2efccaa2092ad1028285549",
	// bitcoin
	"1NDyJtNTjmwk5xPNhjgAMu4HDHigtobu1s", "bc1qm34lsc65zpw79lxes69zkqmk6ee3ewf0j77s3h",
	"1A1zP1eP5QGefi2DMPTfTL5SLmv7DivfNa",
	// tron
	"TMuA6YqfCeX8EhbfYEg5y7S4DqzSJireY9", "TV6MuMXfmLbBqPZvBHdwFsDnQeVfnmiuSi",
	"TA3941uFAvmVibSkQ6fMJXxmaSNovX86mz",
	// xrp, ton, solana, litecoin
	"rEb8TK3gBgk5auZkwc6sHnwrGVJH8DuaLh", "rLpvuHZFE46NUyZH5XaMvmYRJZF7aory7t",
	"EQCD39VS5jcptHL8vMjEXrzGaRcCVYto7HUn4bpAOg8xqB2N",
	"9WzDXwBbmkg8ZTbNMqUxvQRAyrZzDsGYdLVL9zYtAWWM",
	"LaMT348PWRnrqeeWArpwQPbuanpXDZGEUz",
}

func requireLive(t *testing.T) {
	t.Helper()
	if os.Getenv("CHAINHOUND_LIVE") != "1" {
		t.Skip("set CHAINHOUND_LIVE=1 to run tests against public APIs")
	}
}

func dump(t *testing.T, v any) {
	t.Helper()
	raw, _ := json.MarshalIndent(v, "", "  ")
	t.Logf("%s", raw)
}

// independentSources - distinct non-curated sources that raised a flag
func independentSources(e *Entity, code string) map[string]bool {
	set := map[string]bool{}
	for _, f := range e.Flags {
		if f.Code == code && f.Source != srcBuiltin {
			set[f.Source] = true
		}
	}
	return set
}

func TestLiveLookupSanctioned(t *testing.T) {
	requireLive(t)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	start := time.Now()
	e := Lookup(ctx, "ethereum", liveRonin)
	t.Logf("cold lookup took %s", time.Since(start).Round(time.Millisecond))
	dump(t, e)

	if e.Category != CatSanctioned {
		t.Errorf("category = %q, want %q", e.Category, CatSanctioned)
	}
	if got := independentSources(e, FlagSanctioned); len(got) < 2 {
		t.Errorf("sanctioned flag raised by %v, want at least two independent sources", got)
	}
	if got := independentSources(e, FlagBlockedByIssuer); !got[srcFreeze] {
		t.Errorf("issuer freeze not confirmed on chain, flags from %v", got)
	}
	if len(e.Errors) > 0 {
		t.Errorf("sources failed: %v", e.Errors)
	}

	start = time.Now()
	Lookup(ctx, "ethereum", liveRonin)
	t.Logf("cached lookup took %s", time.Since(start).Round(time.Microsecond))
}

func TestLiveLookupExchange(t *testing.T) {
	requireLive(t)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	start := time.Now()
	e := Lookup(ctx, "", liveBinance)
	t.Logf("lookup took %s", time.Since(start).Round(time.Millisecond))
	dump(t, e)

	if e.Category != CatExchange {
		t.Errorf("category = %q, want %q", e.Category, CatExchange)
	}
	if !strings.Contains(e.Name, "Binance") {
		t.Errorf("name = %q, want it to mention Binance", e.Name)
	}
	if e.Chain != "ethereum" {
		t.Errorf("chain = %q, want ethereum for a bare evm address", e.Chain)
	}
}

func TestLiveLookupMany(t *testing.T) {
	requireLive(t)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	resetState()

	start := time.Now()
	res := LookupMany(ctx, "", liveMixed)
	took := time.Since(start)
	t.Logf("%d addresses labeled in %s (cold caches)", len(liveMixed), took.Round(time.Millisecond))
	if took > 15*time.Second {
		t.Errorf("batch lookup took %s, budget is 15s", took)
	}
	if len(res) != len(liveMixed) {
		t.Fatalf("got %d entities for %d inputs", len(res), len(liveMixed))
	}
	named := 0
	for _, in := range liveMixed {
		e := res[in]
		if e == nil {
			t.Fatalf("no entity for %s", in)
		}
		if e.Address != in {
			t.Errorf("entity address %q does not echo the input %q", e.Address, in)
		}
		if e.Name != "" {
			named++
		}
		t.Logf("%-48s %-12s %-10s %-34q flags=%d sources=%v errors=%v",
			in, e.Chain, e.Category, e.Name, len(e.Flags), e.Sources, e.Errors)
	}
	if named < 25 {
		t.Errorf("only %d of %d addresses got a name", named, len(liveMixed))
	}

	start = time.Now()
	LookupMany(ctx, "", liveMixed)
	t.Logf("repeat with warm caches took %s", time.Since(start).Round(time.Millisecond))
}

func TestLiveSingleFamilies(t *testing.T) {
	requireLive(t)
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()

	cases := []struct {
		chain, addr, wantName string
		wantFlag              string
	}{
		{"tron", "TMuA6YqfCeX8EhbfYEg5y7S4DqzSJireY9", "Binance", ""},
		{"tron", "TA3941uFAvmVibSkQ6fMJXxmaSNovX86mz", "", FlagBlockedByIssuer},
		{"bitcoin", "1NDyJtNTjmwk5xPNhjgAMu4HDHigtobu1s", "Binance", ""},
		{"xrp", "rEb8TK3gBgk5auZkwc6sHnwrGVJH8DuaLh", "Binance", ""},
		{"ton", "EQCD39VS5jcptHL8vMjEXrzGaRcCVYto7HUn4bpAOg8xqB2N", "TON Foundation", ""},
		{"bsc", liveBinance, "Binance", ""},
	}
	for _, tc := range cases {
		start := time.Now()
		e := Lookup(ctx, tc.chain, tc.addr)
		t.Logf("%s %s took %s", tc.chain, tc.addr, time.Since(start).Round(time.Millisecond))
		dump(t, e)
		if tc.wantName != "" && !strings.Contains(e.Name, tc.wantName) {
			t.Errorf("%s: name = %q, want it to mention %q", tc.addr, e.Name, tc.wantName)
		}
		if tc.wantFlag != "" && len(independentSources(e, tc.wantFlag)) == 0 {
			t.Errorf("%s: flag %q missing", tc.addr, tc.wantFlag)
		}
	}
}

func TestLiveWarmSanctionsAndLists(t *testing.T) {
	requireLive(t)
	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Second)
	defer cancel()
	settle()
	resetState()

	start := time.Now()
	if err := Warm(ctx); err != nil {
		t.Errorf("warm: %v", err)
	}
	t.Logf("warm with the official sanctions export took %s", time.Since(start).Round(time.Millisecond))
	for _, st := range Lists() {
		t.Logf("%+v", st)
		switch st.Key {
		case "ofac-sdn":
			if !st.Loaded || st.Origin != originTreasury || st.Entries < 500 {
				t.Errorf("sanctions list state: %+v", st)
			}
		case "scamsniffer-addresses", "mew-darklist", "xrp-well-known":
			if !st.Loaded || st.Entries < 100 {
				t.Errorf("list state: %+v", st)
			}
		}
	}

	res := LookupMany(ctx, "", []string{liveRonin, "12QtD5BFwRsdNsAZY76UVE1xyCGNTojH9h"})
	fl := findFlag(res[liveRonin], FlagSanctioned, srcOFAC)
	if !strings.Contains(fl.Detail, "LAZARUS GROUP") || !strings.Contains(fl.Detail, "DPRK") {
		t.Errorf("the official export must name the listed entity and program: %+v", fl)
	}
	btc := res["12QtD5BFwRsdNsAZY76UVE1xyCGNTojH9h"]
	if btc.Category != CatSanctioned || btc.Chain != "bitcoin" {
		t.Errorf("sanctioned bitcoin address: %+v", btc)
	}
}

func TestLiveCheckDomain(t *testing.T) {
	requireLive(t)
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()

	start := time.Now()
	rep := CheckDomain(ctx, "https://metamask.io/download")
	t.Logf("first check with cold lists took %s: %+v", time.Since(start).Round(time.Millisecond), *rep)
	if rep.Listed || !rep.Allowlisted || len(rep.Sources) != 2 {
		t.Errorf("a well-known legitimate site: %+v", rep)
	}

	// take a currently listed host from the list itself, hardcoded phishing hosts go stale
	snifferBlock.mu.RLock()
	var listed string
	if n := len(snifferBlock.hosts); n > 0 {
		listed = snifferBlock.hosts[n/2]
	}
	snifferBlock.mu.RUnlock()
	if listed == "" {
		t.Fatal("blocklist did not load")
	}
	start = time.Now()
	rep = CheckDomain(ctx, "wallet."+listed)
	t.Logf("warm check took %s: %+v", time.Since(start).Round(time.Microsecond), *rep)
	if !rep.Listed || rep.Matches[0].Entry != listed {
		t.Errorf("a subdomain of a listed host: %+v", rep)
	}
}
