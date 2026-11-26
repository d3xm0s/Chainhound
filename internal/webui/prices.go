// Chainhound - multi-chain investigation engine
// Author: d3xm0s <null0x1sec@proton.me>

package webui

import (
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"time"
)

// priceStore - cached USD rates from the free CoinGecko API
var priceStore = struct {
	sync.Mutex
	data map[string]float64
	ids  map[string]string
	ts   time.Time
}{data: map[string]float64{}, ids: map[string]string{
	"BTC": "bitcoin", "ETH": "ethereum", "BNB": "binancecoin",
	"POL": "matic-network", "SOL": "solana", "TRX": "tron",
	"TON": "the-open-network", "XRP": "ripple", "LTC": "litecoin",
	"DOGE": "dogecoin", "BCH": "bitcoin-cash",
}}

var priceClient = &http.Client{Timeout: 15 * time.Second}

// handlePrices - USD rates keyed by asset symbol, refreshed every 3 minutes
func handlePrices(w http.ResponseWriter, r *http.Request) {
	priceStore.Lock()
	stale := time.Since(priceStore.ts) > 3*time.Minute
	priceStore.Unlock()
	if stale {
		refreshPrices()
	}
	priceStore.Lock()
	out := map[string]float64{"USDT": 1, "USDC": 1, "DAI": 1}
	for k, v := range priceStore.data {
		out[k] = v
	}
	priceStore.Unlock()
	writeJSON(w, http.StatusOK, out)
}

func refreshPrices() {
	seen := map[string]bool{}
	var ids []string
	for _, id := range priceStore.ids {
		if !seen[id] {
			seen[id] = true
			ids = append(ids, id)
		}
	}
	url := "https://api.coingecko.com/api/v3/simple/price?ids=" +
		strings.Join(ids, ",") + "&vs_currencies=usd"
	req, err := http.NewRequest("GET", url, nil)
	if err != nil {
		return
	}
	req.Header.Set("User-Agent", "Chainhound/1.0")
	resp, err := priceClient.Do(req)
	if err != nil {
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return
	}
	var body map[string]map[string]float64
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		return
	}
	priceStore.Lock()
	defer priceStore.Unlock()
	for sym, id := range priceStore.ids {
		if row, ok := body[id]; ok {
			priceStore.data[sym] = row["usd"]
		}
	}
	priceStore.ts = time.Now()
}
