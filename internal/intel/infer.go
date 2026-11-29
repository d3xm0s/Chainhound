package intel

import "strings"

// Explorer name tags carry no category, yet "Binance-Hot 2" plainly is an
// exchange wallet. The inference below is deliberately narrow: only the
// leading brand of a tag is matched against well-known custodial venues, and
// the resulting tag says that it was inferred.

// exchangeBrands - custodial exchanges, written as the leading tokens of a tag
var exchangeBrands = wordSet(`binance coinbase kraken okx okex bybit kucoin huobi htx gateio bitfinex
	bitstamp mexc bitget cryptocom gemini upbit bithumb poloniex bitmex deribit ftx btce bittrex
	bitflyer coincheck korbit coinone lbank bingx whitebit bitmart hitbtc coinex phemex probit
	bitkub indodax wazirx coindcx bitso luno paribu btcturk bitvavo bitpanda exmo garantex cexio
	okcoin digifinex ascendex bitrue tokocrypto`)

// mixerMarks - fragments that identify a mixing service in a tag
var mixerMarks = []string{"mixer", "tumbler", "bitcoinfog", "blenderio", "sinbadio", "tornadocash"}

// distrust - words that turn a brand mention into a warning instead of an attribution
var distrust = []string{"fake", "phish", "scam", "hack", "exploit", "impersonat", "drainer"}

// inferCategory - category suggested by an entity name, empty when nothing is certain
func inferCategory(name string) string {
	low := strings.ToLower(name)
	for _, w := range distrust {
		if strings.Contains(low, w) {
			return ""
		}
	}
	tokens := strings.FieldsFunc(low, func(r rune) bool {
		return !(r >= 'a' && r <= 'z') && !(r >= '0' && r <= '9')
	})
	if len(tokens) == 0 {
		return ""
	}
	joined := strings.Join(tokens, "")
	for _, mark := range mixerMarks {
		if strings.Contains(joined, mark) {
			return CatMixer
		}
	}
	if exchangeBrands[tokens[0]] {
		return CatExchange
	}
	if len(tokens) > 1 && exchangeBrands[tokens[0]+tokens[1]] {
		return CatExchange
	}
	return ""
}

// named - record a name from a source that has no category vocabulary and
// add the category its leading brand implies, marked as inferred
func (f *facts) named(value string, weight int, source, detail string) {
	before := len(f.names)
	f.name(value, weight, source, detail)
	if len(f.names) == before {
		return
	}
	if cat := inferCategory(f.names[before].value); cat != "" {
		f.category(cat)
		f.tag(TagCategory, cat, source, "inferred from the name "+f.names[before].value)
	}
}
