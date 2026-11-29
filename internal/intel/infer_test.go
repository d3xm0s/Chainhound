package intel

import "testing"

func TestInferCategory(t *testing.T) {
	cases := map[string]string{
		"Binance-Hot 2":             CatExchange,
		"Binance.com":               CatExchange,
		"KuCoin 11":                 CatExchange,
		"Crypto.com 3":              CatExchange,
		"Gate.io":                   CatExchange,
		"BTC-e.com":                 CatExchange,
		"Huobi.com-2":               CatExchange,
		"OKX":                       CatExchange,
		"HelixMixer":                CatMixer,
		"BitcoinFog":                CatMixer,
		"Blender.io":                CatMixer,
		"Fake Binance support":      "",
		"Binance phishing":          "",
		"Tether Treasury":           "",
		"TON Foundation (OLD)":      "",
		"My Binance savings":        "", // the brand has to lead the tag
		"Gateway Protocol":          "",
		"":                          "",
		"SilkRoadMarketplace":       "",
		"Bybit Exploiter 3":         "",
		"Coinbase impersonator 0x1": "",
	}
	for name, want := range cases {
		if got := inferCategory(name); got != want {
			t.Errorf("inferCategory(%q) = %q, want %q", name, got, want)
		}
	}
}

func TestNamedMarksInference(t *testing.T) {
	f := &facts{}
	f.named("Binance-Hot 2", weightPublic, srcTronscan, "public tag on TRONSCAN")
	f.named("", weightPublic, srcTronscan, "")
	f.named("Tether Treasury", weightPublic, srcTronscan, "")
	if len(f.names) != 2 {
		t.Fatalf("names = %v", f.names)
	}
	if len(f.cats) != 1 || f.cats[0] != CatExchange {
		t.Fatalf("category hints = %v", f.cats)
	}
	var inferred *Tag
	for i := range f.tags {
		if f.tags[i].Kind == TagCategory {
			inferred = &f.tags[i]
		}
	}
	if inferred == nil || inferred.Detail != "inferred from the name Binance-Hot 2" {
		t.Fatalf("the inferred category must say so: %+v", inferred)
	}
}
