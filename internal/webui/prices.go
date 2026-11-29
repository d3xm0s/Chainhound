package webui

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/d3xm0s/chainhound/internal/netx"
)

var priceIDs = map[string]string{
	"BTC": "bitcoin", "ETH": "ethereum", "BNB": "binancecoin",
	"POL": "polygon-ecosystem-token", "SOL": "solana", "TRX": "tron",
	"TON": "the-open-network", "XRP": "ripple", "LTC": "litecoin",
	"DOGE": "dogecoin", "BCH": "bitcoin-cash", "USDC": "usd-coin",
	"USDT": "tether", "DAI": "dai",
}

type priceQuote struct {
	USD     float64 `json:"usd"`
	Updated int64   `json:"last_updated_at"`
}

var priceStore struct {
	sync.Mutex
	quotes      map[string]priceQuote
	nextRefresh time.Time
}

var priceClient = &http.Client{Timeout: 15 * time.Second, Transport: netx.Transport(nil)}

func (q priceQuote) current(now time.Time) bool {
	age := now.Sub(time.Unix(q.Updated, 0))
	return q.USD > 0 && age >= -time.Minute && age <= 15*time.Minute
}

// Keep the original symbol-to-rate JSON shape. Omit absent and expired quotes.
func handlePrices(w http.ResponseWriter, r *http.Request) {
	priceStore.Lock()
	if time.Now().After(priceStore.nextRefresh) {
		quotes, err := fetchQuotes()
		now := time.Now()
		priceStore.nextRefresh = now.Add(30 * time.Second)
		if err == nil {
			priceStore.quotes = quotes
			priceStore.nextRefresh = now.Add(3 * time.Minute)
		}
	}
	out := make(map[string]float64)
	now := time.Now()
	var oldest int64
	for symbol, quote := range priceStore.quotes {
		if quote.current(now) {
			out[symbol] = quote.USD
			if oldest == 0 || quote.Updated < oldest {
				oldest = quote.Updated
			}
		}
	}
	priceStore.Unlock()
	w.Header().Set("Cache-Control", "no-store")
	if len(out) == 0 {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "no current USD quotes available"})
		return
	}
	w.Header().Set("X-Prices-As-Of", time.Unix(oldest, 0).UTC().Format(time.RFC3339))
	writeJSON(w, http.StatusOK, out)
}

func fetchQuotes() (map[string]priceQuote, error) {
	ids := make([]string, 0, len(priceIDs))
	for _, id := range priceIDs {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	query := url.Values{"ids": {strings.Join(ids, ",")}, "vs_currencies": {"usd"}, "include_last_updated_at": {"true"}}
	req, err := http.NewRequest(http.MethodGet, "https://api.coingecko.com/api/v3/simple/price?"+query.Encode(), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "Chainhound/1.1")
	resp, err := priceClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, errors.New(resp.Status)
	}
	var body map[string]priceQuote
	if err = json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&body); err != nil {
		return nil, err
	}
	out := make(map[string]priceQuote)
	now := time.Now()
	for symbol, id := range priceIDs {
		if quote := body[id]; quote.current(now) {
			out[symbol] = quote
		}
	}
	if len(out) == 0 {
		return nil, errors.New("provider returned no current quotes")
	}
	return out, nil
}
