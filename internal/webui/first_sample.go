package webui

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/d3xm0s/chainhound/internal/chains"
	"github.com/d3xm0s/chainhound/internal/safe"
	"github.com/d3xm0s/chainhound/internal/txscan"
)

type firstSampleEvent struct {
	TxID      string `json:"tx_id"`
	Chain     string `json:"chain"`
	Kind      string `json:"kind"`
	Role      string `json:"role"`
	From      string `json:"from"`
	To        string `json:"to,omitempty"`
	Timestamp int64  `json:"timestamp"`
	Block     int64  `json:"block,omitempty"`
	Status    string `json:"status"`
}

type firstSampleResult struct {
	Address   string `json:"address"`
	Chain     string `json:"chain"`
	Source    string `json:"source"`
	CheckedAt int64  `json:"checked_at"`
	Examined  int    `json:"examined"`
	Submitted int    `json:"submitted"`
	Outgoing  struct {
		State  string            `json:"state"`
		Reason string            `json:"reason"`
		Event  *firstSampleEvent `json:"event,omitempty"`
	} `json:"outgoing"`
}

var sampleRoles = map[string]string{
	"bitcoin": "spent_input", "bitcoin-cash": "spent_input", "litecoin": "spent_input", "dogecoin": "spent_input",
	"solana": "fee_payer", "tron": "contract_owner", "xrp": "account", "ton": "",
}

func handleFirstSample(w http.ResponseWriter, r *http.Request) {
	firstSampleHandler(txscan.Inspect)(w, r)
}

type inspectSampleTx func(context.Context, string, string) (*txscan.Result, error)

func firstSampleHandler(inspect inspectSampleTx) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", "POST")
			writeJSON(w, 405, map[string]string{"error": "use POST"})
			return
		}
		var q struct {
			Address string   `json:"address"`
			Chain   string   `json:"chain"`
			IDs     []string `json:"tx_ids"`
		}
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&q); err != nil || dec.Decode(&struct{}{}) != io.EOF || len(q.IDs) > 8 {
			writeJSON(w, 400, map[string]string{"error": "send an address, network and up to 8 candidate transaction hashes"})
			return
		}
		address := chains.UserAddressOnNetwork(q.Address, q.Chain)
		role, ok := sampleRoles[q.Chain]
		if !ok || address == "" {
			writeJSON(w, 400, map[string]string{"error": "expected a supported non-EVM address and matching network"})
			return
		}
		ids := make([]string, 0, len(q.IDs))
		seen := map[string]bool{}
		for _, id := range q.IDs {
			if !txscan.ValidHashForChain(id, q.Chain) {
				writeJSON(w, 400, map[string]string{"error": "invalid transaction hash for network"})
				return
			}
			if q.Chain != "solana" && q.Chain != "ton" {
				id = strings.ToLower(id)
			}
			if !seen[id] {
				ids = append(ids, id)
				seen[id] = true
			}
		}
		result := firstSampleResult{Address: address, Chain: q.Chain, Source: "txscan", Submitted: len(ids)}
		result.Outgoing.State = "unavailable"
		switch {
		case role == "":
			result.Outgoing.Reason = "signer_unavailable"
		case len(ids) == 0:
			result.Outgoing.Reason = "empty_sample"
		default:
			ctx, cancel := context.WithTimeout(r.Context(), 16*time.Second)
			checkSample(ctx, inspect, ids, role, &result)
			cancel()
		}
		result.CheckedAt = time.Now().Unix()
		writeJSON(w, 200, result)
	}
}

func checkSample(ctx context.Context, inspect inspectSampleTx, ids []string, role string, out *firstSampleResult) {
	type check struct {
		event    *firstSampleEvent
		examined bool
	}
	results := make([]check, len(ids))
	jobs := make(chan int, len(ids))
	for i := range ids {
		jobs <- i
	}
	close(jobs)
	var wg sync.WaitGroup
	for worker := 0; worker < min(2, len(ids)); worker++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer safe.Recover(nil) // what this worker did not get to stays unexamined
			for i := range jobs {
				if ctx.Err() != nil {
					return
				}
				res, err := inspect(ctx, ids[i], out.Chain)
				if err != nil || res == nil {
					continue
				}
				for j := range res.Txs {
					tx := &res.Txs[j]
					hashOK := tx.Hash == ids[i] || (out.Chain != "solana" && strings.EqualFold(tx.Hash, ids[i]))
					if !hashOK || tx.Chain != out.Chain {
						continue
					}
					results[i].event, results[i].examined = sampleTxEvent(out.Address, role, tx)
					break
				}
			}
		}()
	}
	wg.Wait()
	tied := false
	for _, r := range results {
		if r.examined {
			out.Examined++
		}
		e, first := r.event, out.Outgoing.Event
		if e == nil {
			continue
		}
		// Block, ledger or slot height determines the order even when a miner timestamp regresses.
		if first == nil || e.Block < first.Block {
			out.Outgoing.Event = e
			tied = false
		} else if e.Block == first.Block {
			tied = true
		}
	}
	if out.Examined > 0 {
		out.Outgoing.State = "partial"
	}
	switch {
	case out.Examined < len(ids):
		out.Outgoing.Reason = "read_incomplete"
	case out.Outgoing.Event == nil:
		out.Outgoing.Reason = "no_match"
	case tied:
		out.Outgoing.Reason = "timestamp_tie"
	default:
		out.Outgoing.Reason = "sample_only"
	}
}

func sampleTxEvent(address, role string, tx *txscan.Tx) (*firstSampleEvent, bool) {
	if tx.Block <= 0 || tx.Status == txscan.StatusPending || tx.Timestamp <= 0 {
		return nil, false
	}
	origin, dest := tx.From, tx.To
	switch role {
	case "spent_input":
		if tx.Method == "coinbase" {
			return nil, true
		}
		origin, dest = "", ""
		for _, input := range tx.InputAddresses {
			if chains.CanonicalAddress(input) == address {
				origin = address
				break
			}
		}
		if origin == "" {
			return nil, !tx.InputsIncomplete && len(tx.InputAddresses) > 0
		}
	case "fee_payer":
		origin, dest = tx.FeePayer, ""
	}
	if origin == "" {
		return nil, false
	}
	if chains.CanonicalAddress(origin) != address {
		return nil, true
	}
	return &firstSampleEvent{TxID: tx.Hash, Chain: tx.Chain, Kind: "transaction", Role: role, From: address, To: dest, Timestamp: tx.Timestamp, Block: tx.Block, Status: tx.Status}, true
}
