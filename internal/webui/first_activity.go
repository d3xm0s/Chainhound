package webui

import (
	"context"
	"net/http"
	"time"

	"github.com/d3xm0s/chainhound/internal/chains"
	"github.com/d3xm0s/chainhound/internal/osint"
)

func firstActivityHandler(read func(context.Context, string, string) (chains.EVMFirstActivity, error)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		if r.Method != http.MethodGet {
			w.Header().Set("Allow", "GET")
			writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "GET required"})
			return
		}
		address := chains.UserAddress(r.URL.Query().Get("address"))
		chain := r.URL.Query().Get("chain")
		if chains.Detect(address) != "evm" || !isActivityNetwork(chain) {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "an EVM address and supported profile network are required"})
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 55*time.Second)
		defer cancel()
		result, err := read(ctx, chain, address)
		if err != nil {
			writeJSON(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
			return
		}
		var label *osint.Label
		if result.Incoming.Event != nil {
			if found, ok := osint.LookupOnChain(result.Incoming.Event.From, chain); ok {
				label = &found
			}
		}
		writeJSON(w, http.StatusOK, struct {
			chains.EVMFirstActivity
			FundingLabel *osint.Label `json:"funding_label,omitempty"`
			CheckedAt    int64        `json:"checked_at"`
		}{result, label, time.Now().Unix()})
	}
}

func isActivityNetwork(key string) bool {
	switch key {
	case "ethereum", "bsc", "polygon", "arbitrum", "optimism", "base":
		return true
	}
	return false
}
