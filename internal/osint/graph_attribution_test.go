package osint

import (
	"net/url"
	"strings"
	"testing"
)

func TestGraphAttributionRequiresPublishedEvidenceOnTheSameNetwork(t *testing.T) {
	const pool = "0x12d66f87a04a9e220743712ce6d9bb1b5616b8fc"
	const diamond = "0x1231deb6f5749ef6ce6943a275a1d3e7486f4eae"
	tests := []struct{ address, chain, kind, name, risk string }{
		{strings.ToUpper(pool), "ethereum", "contract", "Tornado Cash 0.1 ETH", "mixer"},
		{pool, "base", "", "", ""}, {pool, "evm", "", "", ""}, {pool, "", "", "", ""},
		{diamond, "base", "contract", "LI.FI Diamond", ""},
		{diamond, "ethereum", "contract", "LI.FI Diamond", ""},
		{"0xf977814e90da44bfa03b6295a0616a897441acec", "ethereum", "exchange", "Binance", ""},
		{"0x000000000035b5e5ad9019092c665357240f594e", "ethereum", "bot", "MEV Bot", ""},
		{"3Beer3irc1vgs76ENA4coqsEQpGZeM5CTd", "bitcoin", "person", "Greg Walker", ""},
		{"3beer3irc1vgs76ena4coqseqpgzem5ctd", "bitcoin", "", "", ""},
		{"0x098b716b8aaf21512996dc57eb0615e2383e2f96", "ethereum", "attacker", "Lazarus Group", "sanctioned"},
		{"0x098b716b8aaf21512996dc57eb0615e2383e2f96", "base", "", "", ""},
		{"0xd43e25cc32a0abdb3928fea6dfec436af8f77cd2", "ethereum", "", "", ""},
	}
	for _, tc := range tests {
		got, ok := GraphAttributionOnChain(tc.address, tc.chain)
		if ok != (tc.kind != "") || got.Kind != tc.kind || got.Name != tc.name || got.RiskCategory != tc.risk {
			t.Errorf("%s/%s: %+v, found %v", tc.chain, tc.address, got, ok)
		}
	}
	catalog := GraphAttributionCatalog()
	for chain, records := range catalog {
		for address, fact := range records {
			link, err := url.Parse(fact.SourceURL)
			if err != nil || link.Scheme != "https" || link.Host == "" || fact.Source == "" || fact.Name == "" || fact.Kind == "" {
				t.Errorf("missing public evidence for %s/%s: %+v", chain, address, fact)
			}
		}
	}
	delete(catalog["ethereum"], pool)
	if _, ok := GraphAttributionOnChain(pool, "ethereum"); !ok {
		t.Fatal("mutating a graph snapshot must not change subsequent classifications")
	}
}

func TestLegacyLabelsRespectExplicitNetwork(t *testing.T) {
	for _, tc := range []struct{ addr, chain string }{
		{"0x28c6c06298d514db089934071355e5743bf21d60", "base"},
		{"0x098b716b8aaf21512996dc57eb0615e2383e2f96", "arbitrum"},
		{"34xp4vRoCGJym3xR7yCVPFHoCNxv4Twseo", "bitcoin-cash"},
		{"TR7NHqjeKQxGTCi8q8ZY4pL8otSzgjLj6t", "solana"},
		{"0x08638ec1f205be3902fa8bced4790c0307d5a1ff", "ethereum"},
		{"0x75497999432b8701330fb68058bd21918c02ac59", "ethereum"},
	} {
		if got, ok := LookupOnChain(tc.addr, tc.chain); ok {
			t.Errorf("label leaked onto %s: %+v", tc.chain, got)
		}
	}
}
