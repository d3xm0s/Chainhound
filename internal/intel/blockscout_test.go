package intel

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

func TestClassifyTag(t *testing.T) {
	cases := []struct {
		slug, name string
		want       tagClass
	}{
		{"sanctioned", "SANCTIONED", tagClass{CatSanctioned, FlagSanctioned, SeverityHigh}},
		{"ofacsanctioned", "OFAC-Sanctioned", tagClass{CatSanctioned, FlagSanctioned, SeverityHigh}},
		{"ofac-sanctions-lists", "OFAC Sanctions Lists", tagClass{CatSanctioned, FlagSanctioned, SeverityHigh}},
		{"blocked", "BLOCKED", tagClass{"", FlagBlockedByIssuer, SeverityHigh}},
		{"ofac-blocked", "OFAC Blocked", tagClass{"", FlagBlockedByIssuer, SeverityHigh}},
		{"exploit", "Exploit", tagClass{CatExploit, FlagExploit, SeverityHigh}},
		{"attacker", "ATTACKER", tagClass{CatExploit, FlagExploit, SeverityHigh}},
		{"ronin-bridge-exploiter", "Ronin Bridge Exploiter", tagClass{CatExploit, FlagExploit, SeverityHigh}},
		{"bybit-hack-victim", "Bybit Hack Victim", tagClass{}},
		{"phishing", "Phishing", tagClass{CatScam, FlagPhishing, SeverityHigh}},
		{"fake-phishing-1234", "Fake_Phishing1234", tagClass{CatScam, FlagPhishing, SeverityHigh}},
		{"scam", "Scam", tagClass{CatScam, FlagScam, SeverityHigh}},
		{"spam", "Spam", tagClass{CatScam, FlagScam, SeverityMedium}},
		{"mixer", "Mixer", tagClass{CatMixer, FlagMixer, SeverityMedium}},
		{"tornadocash", "Tornado.Cash", tagClass{CatMixer, FlagMixer, SeverityMedium}},
		{"tornadocash-1-eth", "Tornado.Cash: 1 ETH", tagClass{CatMixer, FlagMixer, SeverityMedium}},
		{"exchange", "Exchange", tagClass{category: CatExchange}},
		{"hot-wallet", "HOT WALLET", tagClass{category: CatExchange}},
		{"cold-wallet", "Cold Wallet", tagClass{category: CatExchange}},
		{"deposit-address", "DEPOSIT ADDRESS", tagClass{category: CatExchange}},
		{"fiat-gateway", "Fiat Gateway", tagClass{category: CatExchange}},
		{"coinbase-exchange", "Coinbase Exchange", tagClass{category: CatExchange}},
		{"decentralized-exchange", "Decentralized Exchange", tagClass{category: CatDeFi}},
		{"dex", "DEX", tagClass{category: CatDeFi}},
		{"bridge", "Bridge", tagClass{category: CatBridge}},
		{"cross-chain", "Cross Chain", tagClass{category: CatBridge}},
		{"defi", "DeFi", tagClass{category: CatDeFi}},
		{"lending", "Lending", tagClass{category: CatDeFi}},
		{"router", "Router", tagClass{category: CatDeFi}},
		{"token-contract", "Token Contract", tagClass{category: CatService}},
		{"wbtc-merchant", "WBTC Merchant", tagClass{category: CatService}},
		{"donate", "Donate", tagClass{category: CatService}},
		{"binance", "Binance", tagClass{}},
		{"derivatives", "Derivatives", tagClass{}},
		{"", "Phishing / Scam", tagClass{CatScam, FlagPhishing, SeverityHigh}},
		{"", "", tagClass{}},
	}
	for _, tc := range cases {
		if got := classifyTag(tc.slug, tc.name); got != tc.want {
			t.Errorf("classifyTag(%q, %q) = %+v, want %+v", tc.slug, tc.name, got, tc.want)
		}
	}
}

func TestParseBsMeta(t *testing.T) {
	packed := func(doc string) json.RawMessage {
		raw, _ := json.Marshal(doc)
		return raw
	}
	m := parseBsMeta(packed(`{"info":["Blocked By USDC","Blocked By USDT"],"tooltipDescription":"Address blocked by a custodial stablecoin provider"}`))
	if got := m.line(); got != "Blocked By USDC; Blocked By USDT" {
		t.Errorf("info line = %q", got)
	}
	m = parseBsMeta(packed(`{"main_entity":"Binance","tooltipDescription":"Provided by OLI"}`))
	if m.entity != "Binance" || m.line() != "Provided by OLI" {
		t.Errorf("entity %q, line %q", m.entity, m.line())
	}
	m = parseBsMeta(packed(`{"projectName":"Tornado Cash","cexDeposit":true,"data":"note text"}`))
	if m.entity != "Tornado Cash" || !m.cexDeposit || m.data != "note text" {
		t.Errorf("project fallback, deposit mark or data lost: %+v", m)
	}
	// meta shipped as a plain object instead of a packed string
	m = parseBsMeta(json.RawMessage(`{"info":"single line","cexDeposit":"yes"}`))
	if len(m.info) != 1 || m.info[0] != "single line" || m.cexDeposit {
		t.Errorf("object meta: %+v", m)
	}
	// broken, hostile and empty payloads must never panic or invent content
	for _, raw := range []string{``, `null`, `"{"`, `"not json"`, `123`, `[1,2]`, `"{\"info\":{\"a\":1}}"`, `"{\"info\":[1,null,{\"x\":2}]}"`} {
		m := parseBsMeta(json.RawMessage(raw))
		if m.entity != "" || m.cexDeposit || m.tooltip != "" {
			t.Errorf("meta %s produced content: %+v", raw, m)
		}
	}
}

// bsFixture - recorded tags keyed by lowercase address
func bsFixture(t *testing.T, name string) map[string][]bsTag {
	t.Helper()
	var resp bsMetadata
	if err := json.Unmarshal(fixture(t, name), &resp); err != nil {
		t.Fatalf("fixture %s: %v", name, err)
	}
	out := map[string][]bsTag{}
	for a, v := range resp.Addresses {
		out[strings.ToLower(a)] = v.Tags
	}
	return out
}

func bestName(f *facts) string {
	name, weight := "", -1
	for _, n := range f.names {
		if n.weight > weight {
			name, weight = n.value, n.weight
		}
	}
	return name
}

func factFlag(f *facts, code string) (Flag, bool) {
	for _, fl := range f.flags {
		if fl.Code == code {
			return fl, true
		}
	}
	return Flag{}, false
}

func TestAbsorbRecordedTags(t *testing.T) {
	tags := bsFixture(t, "blockscout_metadata_eth.json")
	absorb := func(addr string) *facts {
		f := &facts{}
		absorbBsTags(f, tags[strings.ToLower(addr)], false)
		return f
	}

	t.Run("sanctioned exploiter", func(t *testing.T) {
		f := absorb(addrRonin)
		if got := bestName(f); got != "Ronin Bridge Exploiter" {
			t.Errorf("name = %q", got)
		}
		if got := worstCategory(f.cats); got != CatSanctioned {
			t.Errorf("category = %q", got)
		}
		if fl, ok := factFlag(f, FlagSanctioned); !ok || fl.Detail != "MOF SANCTIONED; OFAC Sanctioned" || fl.Severity != SeverityHigh {
			t.Errorf("sanctioned flag = %+v", fl)
		}
		if fl, ok := factFlag(f, FlagBlockedByIssuer); !ok || fl.Detail != "Blocked By USDC; Blocked By USDT" {
			t.Errorf("freeze flag = %+v", fl)
		}
		exploits := 0
		for _, fl := range f.flags {
			if fl.Code == FlagExploit {
				exploits++
				if fl.Detail != "tagged Exploit" {
					t.Errorf("the class tag states the risk, the name must not repeat it: %q", fl.Detail)
				}
			}
		}
		if exploits != 1 {
			t.Errorf("exploit flag raised %d times", exploits)
		}
		note := false
		for _, tg := range f.tags {
			if tg.Kind == TagNote && strings.Contains(tg.Value, "Ronin bridge") {
				note = true
			}
		}
		if !note {
			t.Error("the source note about the hack was dropped")
		}
	})

	t.Run("exchange hot wallet", func(t *testing.T) {
		f := absorb(addrBinance)
		if got := bestName(f); got != "Binance: Hot Wallet" {
			t.Errorf("the name tag with the highest ordinal must win, got %q", got)
		}
		if got := worstCategory(f.cats); got != CatExchange {
			t.Errorf("category = %q", got)
		}
		if len(f.flags) != 0 {
			t.Errorf("an exchange wallet carries no risk flags here: %+v", f.flags)
		}
		protocol := false
		for _, n := range f.names {
			if n.value == "Binance" && n.weight == weightProtocol {
				protocol = true
			}
		}
		if !protocol {
			t.Error("the protocol tag must stay available as a low priority name")
		}
	})

	t.Run("list markers are not display names", func(t *testing.T) {
		f := absorb(addrLazarus)
		for _, n := range f.names {
			if strings.Contains(n.value, "OFAC") {
				t.Errorf("list membership offered as a name: %q", n.value)
			}
		}
		for _, code := range []string{FlagSanctioned, FlagBlockedByIssuer, FlagExploit} {
			if _, ok := factFlag(f, code); !ok {
				t.Errorf("flag %s missing", code)
			}
		}
	})

	t.Run("mixer pool", func(t *testing.T) {
		f := absorb(addrTornado)
		if got := bestName(f); got != "Tornado.Cash: 1 ETH" {
			t.Errorf("name = %q", got)
		}
		if fl, ok := factFlag(f, FlagMixer); !ok || fl.Severity != SeverityMedium {
			t.Errorf("mixer flag = %+v", fl)
		}
		if got := worstCategory(f.cats); got != CatSanctioned {
			t.Errorf("a sanctioned mixer is filed under the graver category, got %q", got)
		}
	})

	t.Run("exchange deposit address", func(t *testing.T) {
		f := absorb(addrGate)
		if got := worstCategory(f.cats); got != CatExchange {
			t.Errorf("category = %q", got)
		}
	})

	t.Run("credible token contract", func(t *testing.T) {
		f := absorb(addrCompound)
		if len(f.flags) != 0 {
			t.Errorf("a credible token must not be flagged: %+v", f.flags)
		}
		if got := worstCategory(f.cats); got != CatDeFi {
			t.Errorf("category = %q", got)
		}
	})
}

func TestNameTagAloneCanCarryARisk(t *testing.T) {
	var tags []bsTag
	raw := `[{"slug":"fake-phishing442","name":"Fake_Phishing442","tagType":"name","ordinal":10,"meta":"{}"}]`
	if err := json.Unmarshal([]byte(raw), &tags); err != nil {
		t.Fatal(err)
	}
	f := &facts{}
	absorbBsTags(f, tags, false)
	fl, ok := factFlag(f, FlagPhishing)
	if !ok || fl.Detail != "name tag Fake_Phishing442" || fl.Severity != SeverityHigh {
		t.Errorf("flag = %+v", fl)
	}
	if got := worstCategory(f.cats); got != CatScam {
		t.Errorf("category = %q", got)
	}
	if got := bestName(f); got != "Fake_Phishing442" {
		t.Errorf("name = %q", got)
	}
}

func TestAbsorbCrossChainMarksOrigin(t *testing.T) {
	tags := bsFixture(t, "blockscout_metadata_eth.json")
	f := &facts{}
	absorbBsTags(f, tags[strings.ToLower(addrRonin)], true)
	for _, n := range f.names {
		if n.weight >= weightBlockscout {
			t.Errorf("a name borrowed from another chain must rank below a native one: %+v", n)
		}
	}
	for _, tg := range f.tags {
		if !strings.Contains(tg.Detail, crossChainTip) {
			t.Errorf("tag %q does not say where it was seen: %q", tg.Value, tg.Detail)
		}
	}
	for _, fl := range f.flags {
		if !strings.Contains(fl.Detail, crossChainTip) {
			t.Errorf("flag %q does not say where it was seen: %q", fl.Code, fl.Detail)
		}
	}
}

func TestMetadataDecodingIsTolerant(t *testing.T) {
	raw := `{"addresses":{"0xAbC0000000000000000000000000000000000001":{"tags":[
		{"slug":17,"name":42,"tagType":"name","ordinal":"7","meta":null},
		{"slug":"scam","name":"<img src=x onerror=alert(1)>","tagType":"generic","ordinal":null,"meta":"{broken"},
		{"slug":null,"name":null,"tagType":null},
		{"tagType":"token_reputation","name":"Scam token","slug":"scam-token","meta":"{\"data\":\"scam\"}"},
		{"tagType":"note","name":"note_0","meta":"{\"data\":\"line one\\nline two\"}"}
	]}}}`
	var resp bsMetadata
	if err := json.Unmarshal([]byte(raw), &resp); err != nil {
		t.Fatalf("tolerant decoding failed: %v", err)
	}
	f := &facts{}
	for _, entry := range resp.Addresses {
		absorbBsTags(f, entry.Tags, false)
	}
	if len(f.names) != 1 || f.names[0].value != "42" || f.names[0].weight != weightBlockscout+7 {
		t.Errorf("numeric name with a string ordinal: %+v", f.names)
	}
	for _, tg := range f.tags {
		if strings.ContainsAny(tg.Value+tg.Detail, "<>\"'&\n") {
			t.Errorf("markup or line breaks survived in %+v", tg)
		}
	}
	if fl, ok := factFlag(f, FlagScam); !ok || fl.Source != srcBlockscout {
		t.Errorf("scam flag missing: %+v", f.flags)
	}
}

func TestQueryBlockscoutConsultsMainnetForOtherChains(t *testing.T) {
	fn := newWorld(t)
	s := classify("bsc", addrBinance)
	got, err := queryBlockscout(context.Background(), &query{chain: "bsc", family: famEVM, subjects: []subject{s}})
	if err != nil {
		t.Fatal(err)
	}
	if fn.count(rtMetadata) != 2 {
		t.Fatalf("metadata asked %d times, want once per chain", fn.count(rtMetadata))
	}
	f := got[s.canon]
	if f == nil {
		t.Fatal("no facts for a labeled address")
	}
	if got := bestName(f); got != "Binance 14" {
		t.Errorf("the name known on the asked chain must win, got %q", got)
	}
	if got := worstCategory(f.cats); got != CatExchange {
		t.Errorf("category borrowed from mainnet = %q", got)
	}
	native, borrowed := 0, 0
	for _, tg := range f.tags {
		if strings.Contains(tg.Detail, crossChainTip) {
			borrowed++
		} else {
			native++
		}
		if tg.Value == "Binance 14" && strings.Contains(tg.Detail, crossChainTip) {
			t.Error("a tag present on the asked chain must not be repeated as borrowed")
		}
	}
	if native == 0 || borrowed == 0 {
		t.Errorf("expected native and borrowed tags, got %d and %d", native, borrowed)
	}
}

func TestQueryBlockscoutChunksLargeSets(t *testing.T) {
	fn := newWorld(t)
	var subjects []subject
	for i := 0; i < 120; i++ {
		subjects = append(subjects, classify("", fakeEVM(i)))
	}
	if _, err := queryBlockscout(context.Background(), &query{chain: "ethereum", family: famEVM, subjects: subjects}); err != nil {
		t.Fatal(err)
	}
	if got := fn.count(rtMetadata); got != 3 {
		t.Errorf("120 addresses took %d requests, want 3 chunks of at most %d", got, metadataChunk)
	}
}

// fakeEVM - deterministic syntactically valid address number i
func fakeEVM(i int) string {
	const hexdigits = "0123456789abcdef"
	b := []byte("0x00000000000000000000000000000000000f0000")
	b[len(b)-1] = hexdigits[i%16]
	b[len(b)-2] = hexdigits[(i/16)%16]
	b[len(b)-3] = hexdigits[(i/256)%16]
	return string(b)
}
