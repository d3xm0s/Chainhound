package intel

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"
)

var evmSources = []string{srcBuiltin, srcOFAC, srcBlockscout, srcENS, srcFreeze, srcScamSniffer, srcMEWDarklist, srcGoPlus, srcUniswapTokens}

func TestLookupSanctionedAddress(t *testing.T) {
	newWorld(t)
	ctx := context.Background()
	e := Lookup(ctx, "ethereum", addrRonin)
	ofacSettle(ctx)

	if e.Address != addrRonin || e.Chain != "ethereum" {
		t.Errorf("identity = %q on %q", e.Address, e.Chain)
	}
	if e.Name != "Ronin Exploiter (Lazarus Group)" || e.Category != CatSanctioned {
		t.Errorf("name %q, category %q", e.Name, e.Category)
	}
	if got := strings.Join(flagSources(e, FlagSanctioned), ","); got != "blockscout,builtin,goplus,ofac" {
		t.Errorf("sanctioned flag raised by %s", got)
	}
	if got := strings.Join(flagSources(e, FlagBlockedByIssuer), ","); got != "blockscout,issuer-freeze" {
		t.Errorf("freeze flag raised by %s", got)
	}
	freeze := findFlag(e, FlagBlockedByIssuer, srcFreeze)
	if !strings.Contains(freeze.Detail, "USDT on Ethereum") || !strings.Contains(freeze.Detail, "USDC on Ethereum") {
		t.Errorf("both stablecoin contracts must be named: %q", freeze.Detail)
	}
	if !hasFlag(e, FlagStolenFunds, srcGoPlus) || !hasFlag(e, FlagBlacklistDoubt, srcGoPlus) {
		t.Errorf("GoPlus indicators missing: %+v", e.Flags)
	}
	if e.Flags[0].Severity != SeverityHigh || e.Flags[len(e.Flags)-1].Severity != SeverityMedium {
		t.Errorf("flags must run from grave to mild: %+v", e.Flags)
	}
	if strings.Join(e.Sources, ",") != strings.Join(evmSources, ",") {
		t.Errorf("sources = %v", e.Sources)
	}
	if e.Errors != nil {
		t.Errorf("errors = %v", e.Errors)
	}
	if raw, err := json.Marshal(e); err != nil || !json.Valid(raw) {
		t.Errorf("entity must serialize: %v", err)
	}
}

func TestLookupExchangeAndBareAddress(t *testing.T) {
	newWorld(t)
	for _, chain := range []string{"", "evm", "EVM", " ethereum "} {
		e := Lookup(context.Background(), chain, addrBinance)
		if e.Chain != "ethereum" || e.Category != CatExchange || e.Name != "Binance 14" {
			t.Errorf("chain hint %q: %q on %q filed as %q", chain, e.Name, e.Chain, e.Category)
		}
		if len(e.Flags) != 0 {
			t.Errorf("unexpected flags: %+v", e.Flags)
		}
		if !hasTag(e, TagName, "Binance: Hot Wallet", srcBlockscout) || !hasTag(e, TagCategory, "Exchange", srcBlockscout) {
			t.Errorf("source tags must stay visible next to the curated name: %+v", e.Tags)
		}
	}
}

func TestLookupUnlabeledAddressIsQuietNotClean(t *testing.T) {
	newWorld(t)
	e := Lookup(context.Background(), "", addrNobody)
	if e.Name != "" || e.Category != "" || e.Flags != nil || e.Tags != nil || e.ENS != "" {
		t.Errorf("nothing is known about this address: %+v", e)
	}
	if strings.Join(e.Sources, ",") != strings.Join(evmSources, ",") {
		t.Errorf("every asked source must be listed even when it knew nothing: %v", e.Sources)
	}
	if e.Errors != nil {
		t.Errorf("absence of data is not an error: %v", e.Errors)
	}
}

func TestLookupENSIsALowPriorityName(t *testing.T) {
	newWorld(t)
	e := Lookup(context.Background(), "", addrVitalik)
	if e.ENS != "vitalik.eth" || e.Name != "vitalik.eth" {
		t.Errorf("ens %q, name %q", e.ENS, e.Name)
	}
	if !hasTag(e, TagName, "vitalik.eth", srcENS) {
		t.Errorf("tags = %+v", e.Tags)
	}
	for _, tg := range e.Tags {
		if tg.Source == srcENS && !strings.Contains(tg.Detail, "set by the holder") {
			t.Errorf("an ENS name must say that the holder chose it: %q", tg.Detail)
		}
	}
	if e.Category != "" {
		t.Errorf("a name alone files nothing: %q", e.Category)
	}
}

func TestLookupENSRequiresMatchingForwardRecordOnEthereum(t *testing.T) {
	net := newWorld(t)
	net.set("api.ensideas.com/ens/resolve/vitalik.eth", static([]byte(`{"name":"vitalik.eth","address":"`+addrNobody+`"}`)))
	results, err := queryENS(context.Background(), &query{chain: "ethereum", subjects: []subject{classify("ethereum", addrVitalik)}})
	if err != nil || len(results) != 0 {
		t.Fatalf("attributed a reverse-only name: %+v, %v", results, err)
	}
	net.set("api.ensideas.com/ens/resolve/vitalik.eth", failing(503))
	results, err = queryENS(context.Background(), &query{chain: "ethereum", subjects: []subject{classify("ethereum", addrVitalik), classify("ethereum", addrNobody)}})
	partial, ok := err.(*partialError)
	if !ok || !partial.failed[strings.ToLower(addrVitalik)] || partial.failed[strings.ToLower(addrNobody)] || len(results) != 0 {
		t.Fatalf("lost per-address forward lookup coverage: %+v, %v", results, err)
	}
	results, err = queryENS(context.Background(), &query{chain: "base", subjects: []subject{classify("base", addrVitalik)}})
	if err != errNotCovered || len(results) != 0 || net.count(rtENS) != 2 {
		t.Fatalf("used an Ethereum ENS name on Base: %+v, %v", results, err)
	}
}

func TestLookupScamLists(t *testing.T) {
	newWorld(t)
	res := LookupMany(context.Background(), "", []string{addrDrainer, addrPhisher})

	drainer := res[addrDrainer]
	if !hasFlag(drainer, FlagPhishing, srcScamSniffer) || drainer.Category != CatScam {
		t.Errorf("drainer: %+v", drainer)
	}
	phisher := res[addrPhisher]
	fl := findFlag(phisher, FlagPhishing, srcMEWDarklist)
	if !strings.Contains(fl.Detail, "ripple.com.pt") || !strings.Contains(fl.Detail, "reported 2020-11-17") {
		t.Errorf("the report text and date must travel with the flag: %+v", fl)
	}
	if phisher.Category != CatScam {
		t.Errorf("category = %q", phisher.Category)
	}
}

func TestLookupManyAcrossFamilies(t *testing.T) {
	fn := newWorld(t)
	ctx := context.Background()
	upper := "0X" + strings.ToUpper(addrBinance[2:]) // shouted spelling of the same address
	inputs := []string{
		addrRonin, addrBinance, strings.ToLower(addrBinance), "  " + addrNobody + " ", addrRonin,
		addrTronHot, addrTronFrozen, addrBTCNamed, addrBTCPlain, addrXRP, addrTON, addrSolana,
		"garbage", upper, "",
	}
	res := LookupMany(ctx, "", inputs)
	ofacSettle(ctx)

	distinct := map[string]bool{}
	for _, in := range inputs {
		distinct[in] = true
		if res[in] == nil {
			t.Fatalf("no entity for input %q", in)
		}
		if res[in].Address != in {
			t.Errorf("entity for %q echoes %q", in, res[in].Address)
		}
	}
	if len(res) != len(distinct) {
		t.Errorf("%d entities for %d distinct inputs", len(res), len(distinct))
	}

	// every spelling of one address gets the same answer from one upstream request
	for _, in := range []string{addrBinance, strings.ToLower(addrBinance), upper} {
		e := res[in]
		if e.Name != "Binance 14" || e.Category != CatExchange || e.Chain != "ethereum" || !contain(e.Sources, srcBlockscout) {
			t.Errorf("spelling %q: %q filed as %q on %q, sources %v", in, e.Name, e.Category, e.Chain, e.Sources)
		}
	}
	if res["  "+addrNobody+" "].Chain != "ethereum" {
		t.Error("surrounding whitespace must not break classification")
	}

	checks := []struct {
		in, name, category, chain string
	}{
		{addrRonin, "Ronin Exploiter (Lazarus Group)", CatSanctioned, "ethereum"},
		{addrTronHot, "Binance-Hot 2", CatExchange, "tron"},
		{addrTronFrozen, "", CatSanctioned, "tron"},
		{addrBTCNamed, "Binance.com", CatExchange, "bitcoin"},
		{addrBTCPlain, "Binance Cold Wallet", CatExchange, "bitcoin"},
		{addrXRP, "Binance 1", CatExchange, "xrp"},
		{addrTON, "TON Foundation (OLD)", "", "ton"},
		{addrSolana, "", "", "solana"},
	}
	for _, c := range checks {
		e := res[c.in]
		if e.Name != c.name || e.Category != c.category || e.Chain != c.chain {
			t.Errorf("%s: %q filed as %q on %q, want %q / %q / %q", c.in, e.Name, e.Category, e.Chain, c.name, c.category, c.chain)
		}
	}
	if got := strings.Join(res[addrSolana].Sources, ","); got != "builtin,ofac" {
		t.Errorf("solana has only local sources: %s", got)
	}
	if !hasTag(res[addrTronHot], TagCategory, CatExchange, srcTronscan) {
		t.Errorf("inferred category must be visible as a tag: %+v", res[addrTronHot].Tags)
	}

	// malformed input: nothing remote is asked, the reason is stated
	if e := res["garbage"]; e.Errors["input"] == "" || e.Chain != "" || strings.Join(e.Sources, ",") != "builtin,ofac" {
		t.Errorf("garbage: %+v", e)
	}
	if res[""].Errors["input"] != "empty address" {
		t.Errorf("empty input: %+v", res[""])
	}

	// batch mode: one request per batch source, nothing per address on rate limited ones
	wantHits := map[string]int{
		rtMetadata: 1, rtENS: 1, rtEthRPC: 1, rtTonBulk: 1, rtXRPNames: 1,
		rtTronTag: 2, rtWalletExp: 2,
		rtGoPlus: 0, rtTronCall: 0,
	}
	for rt, want := range wantHits {
		if got := fn.count(rt); got != want {
			t.Errorf("%s asked %d times, want %d", rt, got, want)
		}
	}
	if hasFlag(res[addrTronFrozen], FlagBlockedByIssuer, srcFreeze) {
		t.Error("the per-address TRON freeze check belongs to deep lookups only")
	}
	if len(fn.stray) != 0 {
		t.Errorf("requests to unexpected endpoints: %v", fn.stray)
	}
}

func TestLookupDeepTronAddsFreezeAndGoPlus(t *testing.T) {
	fn := newWorld(t)
	e := Lookup(context.Background(), "tron", addrTronFrozen)
	fl := findFlag(e, FlagBlockedByIssuer, srcFreeze)
	if fl.Detail != "USDT on TRON: the issuer blacklisted this address, its balance is frozen" {
		t.Errorf("freeze flag = %+v, errors %v", fl, e.Errors)
	}
	if fn.count(rtTronCall) != 1 || fn.count(rtGoPlus) != 1 {
		t.Errorf("deep lookup asked trongrid %d and goplus %d times", fn.count(rtTronCall), fn.count(rtGoPlus))
	}
	if got := strings.Join(e.Sources, ","); got != "builtin,ofac,issuer-freeze,goplus,tronscan" {
		t.Errorf("sources = %s", got)
	}
	clean := Lookup(context.Background(), "tron", addrTronHot)
	if len(flagSources(clean, FlagBlockedByIssuer)) != 0 {
		t.Errorf("an address the contract reports as fine must not be flagged: %+v", clean.Flags)
	}
}

func TestLookupFreezeOnAskedChain(t *testing.T) {
	fn := newWorld(t)
	e := Lookup(context.Background(), "base", addrRonin)
	fl := findFlag(e, FlagBlockedByIssuer, srcFreeze)
	for _, want := range []string{"USDT on Ethereum", "USDC on Ethereum", "USDC on Base"} {
		if !strings.Contains(fl.Detail, want) {
			t.Errorf("freeze detail %q lacks %q", fl.Detail, want)
		}
	}
	if fn.count(rtEthRPC) != 1 || fn.count(rtBaseRPC) != 1 {
		t.Errorf("rpc batches: ethereum %d, base %d", fn.count(rtEthRPC), fn.count(rtBaseRPC))
	}
	if e.Chain != "base" {
		t.Errorf("chain = %q", e.Chain)
	}
}

func TestRPCFailoverSkipsBrokenEndpoints(t *testing.T) {
	fn := newWorld(t)
	fn.set(rtEthRPC, failing(http.StatusBadRequest))                                                // rejects batches outright
	fn.set("eth.drpc.org", static([]byte(`{"error":{"code":-32600,"message":"batch too large"}}`))) // answers with an object
	fn.set("rpc.mevblocker.io", rpcHandler)

	e := Lookup(context.Background(), "", addrRonin)
	if !hasFlag(e, FlagBlockedByIssuer, srcFreeze) {
		t.Errorf("the third endpoint should have answered: flags %+v, errors %v", e.Flags, e.Errors)
	}
	fn.set("rpc.mevblocker.io", failing(http.StatusBadGateway))
	other := Lookup(context.Background(), "", addrNobody)
	if other.Errors[srcFreeze] == "" || contain(other.Sources, srcFreeze) {
		t.Errorf("all endpoints down must be an error: %+v", other)
	}
}

func TestFreezeRetriesUnansweredGetters(t *testing.T) {
	fn := newWorld(t)
	yes := "0x" + strings.Repeat("0", 63) + "1"
	no := "0x" + strings.Repeat("0", 64)
	fn.set(rtEthRPC, static([]byte(`[{"id":1,"result":"`+yes+`"},{"id":2,"result":"0x"},{"id":99,"result":"`+yes+`"}]`)))
	fn.set("eth.drpc.org", func(_ *http.Request, body []byte) (int, []byte) {
		var req []rpcRequest
		if err := json.Unmarshal(body, &req); err != nil || len(req) != 1 || req[0].ID != 2 {
			t.Errorf("retry batch %s", body)
		}
		return http.StatusOK, []byte(`[{"id":2,"result":"` + no + `"}]`)
	})
	e := Lookup(context.Background(), "ethereum", addrRonin)
	if e.Errors[srcFreeze] != "" || !hasFlag(e, FlagBlockedByIssuer, srcFreeze) || fn.count("eth.drpc.org") != 1 {
		t.Fatalf("recovered call: %+v", e)
	}
}

func TestFreezeKeepsPositiveEvidenceWhenAnotherGetterFails(t *testing.T) {
	fn := newWorld(t)
	yes := "0x" + strings.Repeat("0", 63) + "1"
	fn.set(rtEthRPC, static([]byte(`[{"id":1,"result":"`+yes+`"}]`)))
	fn.set("eth.drpc.org", failing(http.StatusServiceUnavailable))
	fn.set("rpc.mevblocker.io", failing(http.StatusServiceUnavailable))
	e := Lookup(context.Background(), "ethereum", addrRonin)
	if e.Errors[srcFreeze] == "" || contain(e.Sources, srcFreeze) || !hasFlag(e, FlagBlockedByIssuer, srcFreeze) {
		t.Fatalf("partial result: %+v", e)
	}
	if _, hit := cache.get(cacheKey(srcFreeze, "ethereum", strings.ToLower(addrRonin))); hit {
		t.Fatal("partial result cached as complete")
	}
}

func TestSourceFailureIsReportedAndPaused(t *testing.T) {
	fn := newWorld(t)
	clock := useClock(t)
	ctx := context.Background()
	fn.set(rtMetadata, failing(http.StatusInternalServerError))

	e := Lookup(ctx, "", addrBinance)
	if !strings.Contains(e.Errors[srcBlockscout], "http 500") {
		t.Fatalf("errors = %v", e.Errors)
	}
	if contain(e.Sources, srcBlockscout) {
		t.Error("a failed source must not count as answered")
	}
	if e.Name != "Binance 14" || !contain(e.Sources, srcBuiltin) {
		t.Errorf("one failing source must not take the others down: %+v", e)
	}

	// within the pause the source is not contacted again and says why
	first := fn.count(rtMetadata)
	e = Lookup(ctx, "", addrGate)
	if fn.count(rtMetadata) != first {
		t.Error("a source that just failed was asked again immediately")
	}
	if !strings.Contains(e.Errors[srcBlockscout], "skipped after a recent failure") {
		t.Errorf("errors = %v", e.Errors)
	}

	// the failure was never cached as "nothing known": once the source is back, it answers
	fn.set(rtMetadata, metadataHandler(t))
	clock.advance(breakerPause + time.Second)
	e = Lookup(ctx, "", addrBinance)
	if e.Errors != nil || !hasTag(e, TagName, "Binance: Hot Wallet", srcBlockscout) {
		t.Errorf("after recovery: errors %v, tags %+v", e.Errors, e.Tags)
	}
}

func TestAnswersAreCachedPerSource(t *testing.T) {
	fn := newWorld(t)
	clock := useClock(t)
	ctx := context.Background()

	Lookup(ctx, "", addrRonin)
	Lookup(ctx, "", addrNobody)
	ofacSettle(ctx)
	settle()
	base := fn.total()

	for i := 0; i < 3; i++ {
		Lookup(ctx, "", addrRonin)
		Lookup(ctx, "", strings.ToLower(addrRonin))
		Lookup(ctx, "", addrNobody)
	}
	if got := fn.total(); got != base {
		t.Errorf("repeat lookups caused %d upstream requests", got-base)
	}

	// a clean miss is retried after 30 minutes, a positive answer is kept for 6 hours
	clock.advance(negativeTTL + time.Minute)
	goplus := fn.count(rtGoPlus)
	Lookup(ctx, "", addrNobody)
	if fn.count(rtGoPlus) != goplus+1 {
		t.Error("an address nothing was known about must be asked again after the negative TTL")
	}
	Lookup(ctx, "", addrRonin)
	if fn.count(rtGoPlus) != goplus+1 {
		t.Error("a positive answer must still be cached")
	}
	clock.advance(positiveTTL)
	Lookup(ctx, "", addrRonin)
	if fn.count(rtGoPlus) != goplus+2 {
		t.Error("a positive answer must expire after its TTL")
	}

	// the same address on another chain is a different question
	Lookup(ctx, "bsc", addrRonin)
	if fn.count(rtGoPlus) != goplus+3 {
		t.Error("answers must be cached per chain")
	}
}

func TestBatchCapOnPerAddressSources(t *testing.T) {
	fn := newWorld(t)
	var inputs []string
	for i := 0; i < 26; i++ {
		inputs = append(inputs, fmt.Sprintf("1BoatSLRHtKNngkdXEeobR76b53LETtp%c%c", b58Alphabet[i], b58Alphabet[i+20]))
	}
	res := LookupMany(context.Background(), "bitcoin", inputs)
	asked, skipped := 0, 0
	for _, in := range inputs {
		e := res[in]
		switch {
		case contain(e.Sources, srcWalletExplorer):
			asked++
		case strings.Contains(e.Errors[srcWalletExplorer], "not asked in batch mode"):
			skipped++
		default:
			t.Errorf("%s: neither asked nor marked as skipped: %+v", in, e)
		}
	}
	distinct := map[string]bool{}
	for _, in := range inputs {
		distinct[in] = true
	}
	if asked != 20 || skipped != len(distinct)-20 || fn.count(rtWalletExp) != 20 {
		t.Errorf("asked %d, skipped %d, requests %d (distinct inputs %d)", asked, skipped, fn.count(rtWalletExp), len(distinct))
	}

	// a single lookup is never capped and fills the gap
	var left string
	for _, in := range inputs {
		if res[in].Errors[srcWalletExplorer] != "" {
			left = in
			break
		}
	}
	e := Lookup(context.Background(), "bitcoin", left)
	if !contain(e.Sources, srcWalletExplorer) || fn.count(rtWalletExp) != 21 {
		t.Errorf("deep lookup of a skipped address: %+v", e)
	}
}

func TestUncoveredNetworkIsNeitherAnsweredNorFailed(t *testing.T) {
	fn := newWorld(t)
	e := Lookup(context.Background(), "mantle", addrNobody)
	if contain(e.Sources, srcGoPlus) || e.Errors[srcGoPlus] != "" {
		t.Errorf("a source that does not cover the network must stay out of the report: %+v", e)
	}
	if fn.count(rtGoPlus) != 0 {
		t.Error("no request for an uncovered network")
	}
	if e.Chain != "mantle" || !contain(e.Sources, srcBlockscout) {
		t.Errorf("other sources still answer: %+v", e)
	}
}

func TestHostileUpstreamStringsAreNeutralized(t *testing.T) {
	fn := newWorld(t)
	evil := "<script>alert(1)</script>\u0007`\"'&"
	fn.set(rtMetadata, func(req *http.Request, _ []byte) (int, []byte) {
		meta, _ := json.Marshal(map[string]any{"info": []string{evil}, "data": evil, "main_entity": evil})
		body, _ := json.Marshal(map[string]any{"addresses": map[string]any{addrNobody: map[string]any{"tags": []map[string]any{
			{"slug": "x", "name": evil + strings.Repeat("A", 500), "tagType": "name", "ordinal": 10, "meta": string(meta)},
			{"slug": "scam", "name": evil, "tagType": "generic", "ordinal": 0, "meta": string(meta)},
			{"slug": "n", "name": "note", "tagType": "note", "meta": string(meta)},
		}}}})
		return http.StatusOK, body
	})
	fn.set(rtENS, static([]byte(`{"names":{"`+addrNobody+`":"<b>x</b>.eth"}}`)))
	fn.set(rtGoPlus, static([]byte(`{"code":1,"message":"ok","result":{"phishing_activities":"1","data_source":"<img src=x onerror=alert(1)>"}}`)))

	e := Lookup(context.Background(), "", addrNobody)
	raw, _ := json.Marshal(e)
	var texts []string
	texts = append(texts, e.Name, e.ENS)
	for _, tg := range e.Tags {
		texts = append(texts, tg.Value, tg.Detail)
	}
	for _, fl := range e.Flags {
		texts = append(texts, fl.Detail)
	}
	for _, s := range texts {
		if strings.ContainsAny(s, "<>\"'&`\u0007\n\r\t") {
			t.Errorf("hostile characters survived: %q", s)
		}
	}
	if n := len([]rune(e.Name)); n == 0 || n > maxNameRunes {
		t.Errorf("name length %d outside limits", n)
	}
	if len(e.Flags) == 0 || len(e.Tags) == 0 {
		t.Errorf("the statements themselves must survive sanitizing: %s", raw)
	}
}

func TestMalformedUpstreamBodiesBecomeErrors(t *testing.T) {
	fn := newWorld(t)
	for _, rt := range []string{rtMetadata, rtENS, rtGoPlus, rtEthRPC, "eth.drpc.org", "rpc.mevblocker.io"} {
		fn.set(rt, static([]byte(`<html>502 Bad Gateway</html>`)))
	}
	e := Lookup(context.Background(), "", addrBinance)
	for _, src := range []string{srcBlockscout, srcENS, srcGoPlus, srcFreeze} {
		if e.Errors[src] == "" {
			t.Errorf("%s swallowed a broken body: errors %v", src, e.Errors)
		}
	}
	if e.Name != "Binance 14" {
		t.Errorf("local sources still answer: %q", e.Name)
	}
}

func TestCanceledContextReturnsWhatIsKnown(t *testing.T) {
	newWorld(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	done := make(chan *Entity, 1)
	go func() { done <- Lookup(ctx, "", addrBinance) }()
	select {
	case e := <-done:
		if e == nil || e.Address != addrBinance {
			t.Fatalf("a canceled lookup must still return an entity: %+v", e)
		}
		if e.Name != "Binance 14" {
			t.Errorf("local labels need no network: %+v", e)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("canceled lookup did not return")
	}
}

func TestConcurrentLookupsShareState(t *testing.T) {
	newWorld(t)
	ctx := context.Background()
	inputs := []string{addrRonin, addrBinance, addrNobody, addrTronHot, addrBTCNamed, addrXRP, addrTON, addrVitalik}
	var wg sync.WaitGroup
	for i := 0; i < 24; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			if i%3 == 0 {
				res := LookupMany(ctx, "", inputs)
				if res[addrRonin].Category != CatSanctioned {
					t.Errorf("batch: %+v", res[addrRonin])
				}
				return
			}
			in := inputs[i%len(inputs)]
			if e := Lookup(ctx, "", in); e.Address != in {
				t.Errorf("lookup of %s returned %s", in, e.Address)
			}
		}(i)
	}
	wg.Wait()
}

func TestSourcesDescribeTheRegistry(t *testing.T) {
	infos := Sources()
	seen := map[string]bool{}
	for _, s := range infos {
		if s.Key == "" || s.Name == "" || s.Covers == "" || seen[s.Key] {
			t.Errorf("incomplete or duplicate source description: %+v", s)
		}
		seen[s.Key] = true
	}
	for _, src := range registry {
		if !seen[src.key] {
			t.Errorf("registry source %q is not described", src.key)
		}
		if src.run == nil || src.timeout <= 0 {
			t.Errorf("registry source %q is not runnable", src.key)
		}
	}
	infos[0].Name = "changed"
	if Sources()[0].Name == "changed" {
		t.Error("Sources must hand out a copy")
	}
}

func TestWarmLoadsLists(t *testing.T) {
	fn := newWorld(t)
	ctx := context.Background()
	if err := Warm(ctx); err != nil {
		t.Fatalf("warm: %v", err)
	}
	listRoutes := []string{rtSniffer, rtDarklist, rtXRPNames, rtSDN, rtSDNNotes, rtMirror}
	hits := func() (n int) {
		for _, rt := range listRoutes {
			n += fn.count(rt)
		}
		return n
	}
	if fn.count(rtSniffer) != 1 || fn.count(rtDarklist) != 1 || fn.count(rtXRPNames) != 1 || fn.count(rtSDN) != 1 {
		t.Errorf("lists fetched: sniffer %d, darklist %d, xrp %d, sdn %d", fn.count(rtSniffer), fn.count(rtDarklist), fn.count(rtXRPNames), fn.count(rtSDN))
	}
	loaded := hits()
	res := LookupMany(ctx, "", []string{addrDrainer, addrXRP, addrRonin})
	if !hasFlag(res[addrDrainer], FlagPhishing, srcScamSniffer) || res[addrXRP].Name != "Binance 1" {
		t.Errorf("warmed lists not used: %+v %+v", res[addrDrainer], res[addrXRP])
	}
	if fl := findFlag(res[addrRonin], FlagSanctioned, srcOFAC); !strings.Contains(fl.Detail, "LAZARUS GROUP") {
		t.Errorf("warming must wait for the official sanctions export: %+v", fl)
	}
	if hits() != loaded {
		t.Errorf("lists were downloaded again after warming: %d -> %d requests", loaded, hits())
	}

	states := map[string]ListState{}
	for _, st := range Lists() {
		states[st.Key] = st
	}
	sdn := states["ofac-sdn"]
	if !sdn.Loaded || sdn.Origin != originTreasury || sdn.Entries < 100 || sdn.FetchedAt == 0 || sdn.Error != "" {
		t.Errorf("sanctions list state = %+v", sdn)
	}
	if st := states["scamsniffer-addresses"]; !st.Loaded || st.Entries != 5 {
		t.Errorf("scam list state = %+v", st)
	}
	if st := states["metamask-phishing"]; st.Loaded {
		t.Errorf("domain lists load on first use only: %+v", st)
	}

	settle()
	resetState()
	fn.set(rtDarklist, failing(http.StatusServiceUnavailable))
	err := Warm(ctx)
	if err == nil || !strings.Contains(err.Error(), "mew-darklist") {
		t.Errorf("warm must name the list that failed: %v", err)
	}
	for _, st := range Lists() {
		if st.Key == "mew-darklist" && (st.Loaded || st.Error == "") {
			t.Errorf("failed list state = %+v", st)
		}
	}
}

func TestPartialBatchFailureIsReportedPerAddress(t *testing.T) {
	fn := newWorld(t)
	broken := "TKHuVq1oKVruCGLvqVexFs6dawKv6fQgFs"
	quiet := "TMuA6YqfCeX8EhbfYEg5y7S4DqzSJireY9"
	tag := fixture(t, "tronscan_tag.json")
	fn.set(rtTronTag, func(req *http.Request, _ []byte) (int, []byte) {
		switch req.URL.Query().Get("address") {
		case broken:
			return http.StatusBadGateway, []byte("upstream down")
		case addrTronHot:
			return http.StatusOK, tag
		}
		return http.StatusOK, []byte(`{"chainTags":{}}`)
	})
	ctx := context.Background()
	res := LookupMany(ctx, "tron", []string{addrTronHot, quiet, broken})

	if res[addrTronHot].Name != "Binance-Hot 2" || res[addrTronHot].Errors != nil {
		t.Errorf("answered address: %+v", res[addrTronHot])
	}
	if !contain(res[quiet].Sources, srcTronscan) || res[quiet].Errors != nil {
		t.Errorf("an address the source knew nothing about is an answer, not a failure: %+v", res[quiet])
	}
	if res[broken].Errors[srcTronscan] == "" || contain(res[broken].Sources, srcTronscan) {
		t.Errorf("the failed address must say so: %+v", res[broken])
	}

	// one failure out of three does not pause the source, and only the failed address is asked again
	before := fn.count(rtTronTag)
	res = LookupMany(ctx, "tron", []string{addrTronHot, quiet, broken})
	if got := fn.count(rtTronTag) - before; got != 1 {
		t.Errorf("repeat lookup sent %d requests, want 1 for the address that failed", got)
	}
	if strings.Contains(res[broken].Errors[srcTronscan], "skipped after a recent failure") {
		t.Error("a mostly successful batch must not trip the pause")
	}
}

func TestResolveEthereumAddressRequiresRequestedRecord(t *testing.T) {
	net := newWorld(t)
	const name = "wallet.eth"
	for _, tc := range []struct {
		doc, want string
		invalid   bool
	}{
		{`{"name":"WaLlEt.eth","address":"` + addrNobody + `"}`, addrNobody, false},
		{`{"name":"other.eth","address":"` + addrNobody + `"}`, "", true},
		{`{"name":"wallet.eth","address":null}`, "", false},
		{`{"name":null,"address":null}`, "", false},
		{`{"name":"wallet.eth"}`, "", true},
		{`{"name":"wallet.eth","address":"0x0000000000000000000000000000000000000000"}`, "", false},
		{`{"name":"wallet.eth","address":"not-a-wallet"}`, "", true},
	} {
		net.set("api.ensideas.com/ens/resolve/"+name, static([]byte(tc.doc)))
		got, err := ResolveEthereumAddress(context.Background(), name)
		if got != tc.want || (err != nil) != tc.invalid {
			t.Errorf("record %s produced %q, %v", tc.doc, got, err)
		}
	}
}
