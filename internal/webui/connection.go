package webui

import (
	"context"
	"net/http"
	"net/url"
	"strconv"

	"time"

	"github.com/d3xm0s/chainhound/internal/chains"
	"github.com/d3xm0s/chainhound/internal/connection"
)

type connectionIndex interface {
	connection.Reader
	Head(context.Context) (int64, error)
}

type connectionResponse struct {
	connection.Result
	Source          string            `json:"source"`
	ExcludedSources map[string]string `json:"excluded_sources,omitempty"`
}

func blockParam(q url.Values, key string) (int64, bool) {
	if q.Get(key) == "" {
		return 0, true
	}
	n, err := strconv.ParseUint(q.Get(key), 10, 63)
	return int64(n), err == nil
}

func connectionHandler(index connectionIndex) http.HandlerFunc {
	slots := make(chan struct{}, 2)
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		fail := func(code int, reason string) { writeJSON(w, code, map[string]string{"error": reason}) }
		if r.Method != http.MethodGet {
			w.Header().Set("Allow", "GET")
			fail(http.StatusMethodNotAllowed, "use GET")
			return
		}
		q := r.URL.Query()
		a := chains.UserAddress(q.Get("from"))
		b := chains.UserAddress(q.Get("to"))
		zero := "0x0000000000000000000000000000000000000000"
		if chains.Detect(a) != "evm" || chains.Detect(b) != "evm" || a == b || a == zero || b == zero {
			fail(http.StatusBadRequest, "enter two distinct nonzero Ethereum addresses")
			return
		}
		opts := connection.Options{MaxIntermediaries: 2, ExcludeServices: true}
		var err error
		if value := q.Get("max_intermediaries"); value != "" {
			opts.MaxIntermediaries, err = strconv.Atoi(value)
			if err != nil || opts.MaxIntermediaries < 0 || opts.MaxIntermediaries > 2 {
				fail(http.StatusBadRequest, "max_intermediaries must be 0, 1 or 2")
				return
			}
		}
		if value := q.Get("exclude_services"); value != "" {
			opts.ExcludeServices, err = strconv.ParseBool(value)
			if err != nil {
				fail(http.StatusBadRequest, "exclude_services must be true or false")
				return
			}
		}
		lo, okLo := blockParam(q, "from_block")
		hi, okHi := blockParam(q, "to_block")
		fixedEnd := q.Get("to_block") != ""
		if !okLo || !okHi || (fixedEnd && lo > hi) {
			fail(http.StatusBadRequest, "invalid inclusive Ethereum block range")
			return
		}
		select {
		case slots <- struct{}{}:
			defer func() { <-slots }()
		default:
			w.Header().Set("Retry-After", "5")
			fail(http.StatusTooManyRequests, "two connection searches are already running")
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 120*time.Second)
		defer cancel()
		const source = "Routescan · Ethereum RPC"
		head, err := index.Head(ctx)
		if err != nil {
			result := connection.Result{Status: "incomplete", FromBlock: lo, Gaps: []string{"Could not establish a finalized indexed block: " + err.Error()}}
			writeJSON(w, http.StatusOK, connectionResponse{Result: result, Source: source})
			return
		}
		if !fixedEnd {
			hi = head
		}
		if hi > head || lo > hi {
			fail(http.StatusBadRequest, "range exceeds the finalized indexed block "+strconv.FormatInt(head, 10))
			return
		}
		opts.FromBlock, opts.ToBlock = lo, hi
		result := connection.Search(ctx, index, a, b, opts)
		resp := connectionResponse{Result: result, Source: source}
		if len(result.Excluded) > 0 {
			resp.ExcludedSources = make(map[string]string, len(result.Excluded))
			for address := range result.Excluded {
				resp.ExcludedSources[address] = connection.ServiceSource(address)
			}
		}
		writeJSON(w, http.StatusOK, resp)
	}
}
