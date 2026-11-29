package intel

import (
	"strings"
	"testing"
)

func TestWorstCategoryOrdering(t *testing.T) {
	order := []string{CatService, CatDeFi, CatBridge, CatExchange, CatMixer, CatScam, CatExploit, CatSanctioned}
	for i := 1; i < len(order); i++ {
		milder, graver := order[i-1], order[i]
		if got := worstCategory([]string{milder, graver, milder}); got != graver {
			t.Errorf("%s against %s resolved to %q", milder, graver, got)
		}
		if got := worstCategory([]string{graver, milder}); got != graver {
			t.Errorf("the order of hints must not matter: %s, %s gave %q", graver, milder, got)
		}
	}
	if got := worstCategory(nil); got != "" {
		t.Errorf("no hints must give no category, got %q", got)
	}
	if got := worstCategory([]string{"made-up", ""}); got != "" {
		t.Errorf("unknown vocabulary must be ignored, got %q", got)
	}
}

func TestCategoryHintsStayInsideTheVocabulary(t *testing.T) {
	f := &facts{}
	for _, c := range []string{CatExchange, "Exchange", "cex", "", "exchange "} {
		f.category(c)
	}
	if len(f.cats) != 1 || f.cats[0] != CatExchange {
		t.Errorf("category hints = %v", f.cats)
	}
}

func TestBuilderPrefersCuratedLabel(t *testing.T) {
	b := newBuilder("0xabc", "ethereum")

	curated := &facts{}
	curated.name("Kraken 4", weightBuiltin, srcBuiltin, "curated label")
	curated.category(CatExchange)

	public := &facts{}
	public.name("Some Exploiter", weightBlockscout+10, srcBlockscout, "")
	public.category(CatExploit)
	public.flag(FlagExploit, SeverityHigh, srcBlockscout, "tagged Exploit")

	b.ok(srcBlockscout)
	b.absorb(srcBlockscout, public)
	b.ok(srcBuiltin)
	b.absorb(srcBuiltin, curated)
	e := b.finish()

	if e.Name != "Kraken 4" || e.Category != CatExchange {
		t.Errorf("curated label must win name and category: %q / %q", e.Name, e.Category)
	}
	if !hasFlag(e, FlagExploit, srcBlockscout) {
		t.Error("flags of other sources stay visible next to a curated label")
	}
	if strings.Join(e.Sources, ",") != srcBuiltin+","+srcBlockscout {
		t.Errorf("sources must follow the registry order: %v", e.Sources)
	}
	if e.Errors != nil {
		t.Errorf("no failures must leave errors nil: %v", e.Errors)
	}
}

func TestBuilderSanctionsListingOverridesCuratedCategory(t *testing.T) {
	b := newBuilder("0xabc", "ethereum")
	curated := &facts{}
	curated.name("Garantex", weightBuiltin, srcBuiltin, "curated label")
	curated.category(CatExchange)
	listing := &facts{listed: true}
	listing.name("GARANTEX EUROPE OU", weightSanction, srcOFAC, "entity on the OFAC SDN list")
	listing.category(CatSanctioned)
	listing.flag(FlagSanctioned, SeverityHigh, srcOFAC, "OFAC SDN list")
	b.absorb(srcBuiltin, curated)
	b.absorb(srcOFAC, listing)
	e := b.finish()
	if e.Category != CatSanctioned {
		t.Errorf("an address on a government sanctions list is never shown as %q", e.Category)
	}
	if e.Name != "Garantex" {
		t.Errorf("the curated name stays: %q", e.Name)
	}
}

func TestBuilderNamePreference(t *testing.T) {
	cases := []struct {
		hints []nameHint
		want  string
	}{
		{[]nameHint{{"vitalik.eth", weightENS}, {"LAZARUS GROUP", weightSanction}}, "LAZARUS GROUP"},
		{[]nameHint{{"LAZARUS GROUP", weightSanction}, {"Ronin Bridge Exploiter", weightBlockscout + 10}}, "Ronin Bridge Exploiter"},
		{[]nameHint{{"Binance 14", weightBlockscout}, {"Binance: Hot Wallet", weightBlockscout + 10}, {"Binance", weightProtocol}}, "Binance: Hot Wallet"},
		{[]nameHint{{"community name", weightUnverified}, {"verified name", weightVerified}}, "verified name"},
		{[]nameHint{{"first", weightPublic}, {"second", weightPublic}}, "first"},
		{[]nameHint{{"borrowed", weightCrossChain + 10}, {"native", weightBlockscout}}, "native"},
		{nil, ""},
	}
	for _, tc := range cases {
		b := newBuilder("x", "ethereum")
		b.names = tc.hints
		if got := b.finish().Name; got != tc.want {
			t.Errorf("hints %v picked %q, want %q", tc.hints, got, tc.want)
		}
	}
}

func TestFlagsAreOrderedAndDeduplicated(t *testing.T) {
	b := newBuilder("x", "ethereum")
	b.entity.Flags = []Flag{
		{Code: FlagMixer, Severity: SeverityMedium, Source: srcGoPlus},
		{Code: FlagGasAbuse, Severity: SeverityLow, Source: srcGoPlus},
		{Code: FlagSanctioned, Severity: SeverityHigh, Source: srcGoPlus, Detail: "reported by SlowMist"},
		{Code: FlagSanctioned, Severity: SeverityHigh, Source: srcOFAC, Detail: "OFAC SDN list"},
		{Code: FlagBlockedByIssuer, Severity: SeverityHigh, Source: srcFreeze, Detail: "USDT on Ethereum"},
		{Code: FlagBlockedByIssuer, Severity: SeverityHigh, Source: srcFreeze, Detail: "USDC on Ethereum"},
		{Code: FlagBlockedByIssuer, Severity: SeverityHigh, Source: srcFreeze, Detail: "USDT on Ethereum"},
		{Code: FlagMixer, Severity: SeverityHigh, Source: srcGoPlus},
	}
	e := b.finish()

	var got []string
	for _, f := range e.Flags {
		got = append(got, f.Severity+":"+f.Code+":"+f.Source)
	}
	want := []string{
		"high:blocked-by-issuer:issuer-freeze",
		"high:mixer:goplus",
		"high:sanctioned:ofac",
		"high:sanctioned:goplus",
		"low:gas-abuse:goplus",
	}
	if strings.Join(got, " ") != strings.Join(want, " ") {
		t.Errorf("flags =\n %v\nwant\n %v", got, want)
	}
	if d := e.Flags[0].Detail; d != "USDT on Ethereum; USDC on Ethereum" {
		t.Errorf("details of the same flag from one source must be joined once: %q", d)
	}
}

func TestTagsAreOrderedAndDeduplicated(t *testing.T) {
	b := newBuilder("x", "ethereum")
	b.entity.Tags = []Tag{
		{Kind: TagNote, Value: "a note", Source: srcBlockscout},
		{Kind: TagCategory, Value: "Exchange", Source: srcBlockscout},
		{Kind: TagName, Value: "Binance 14", Source: srcBlockscout},
		{Kind: TagName, Value: "binance 14", Source: srcBlockscout},
		{Kind: TagName, Value: "Binance 14", Source: srcBuiltin},
		{Kind: TagCategory, Value: "Exchange", Source: srcBlockscout, Detail: "again"},
	}
	e := b.finish()
	var got []string
	for _, tg := range e.Tags {
		got = append(got, tg.Kind+":"+tg.Value+":"+tg.Source)
	}
	want := "name:Binance 14:blockscout name:Binance 14:builtin category:Exchange:blockscout note:a note:blockscout"
	if strings.Join(got, " ") != want {
		t.Errorf("tags = %v", got)
	}
}

func TestEmptyEntityHasNilCollections(t *testing.T) {
	e := newBuilder("x", "ethereum").finish()
	if e.Flags != nil || e.Tags != nil || e.Sources != nil || e.Errors != nil {
		t.Errorf("an entity without data must serialize without empty collections: %+v", e)
	}
}
