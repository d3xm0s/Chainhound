package webui

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/d3xm0s/chainhound/internal/txscan"
)

func TestFirstSampleKnownInputsAndCandidateCoverage(t *testing.T) {
	address := "1A1zP1eP5QGefi2DMPTfTL5SLmv7DivfNa"
	a, b, c := strings.Repeat("a", 64), strings.Repeat("b", 64), strings.Repeat("c", 64)
	lookup := func(ctx context.Context, hash, chain string) (*txscan.Result, error) {
		row := txscan.Tx{Chain: chain, Hash: hash, Block: 12, Timestamp: 100, Status: txscan.StatusSuccess, InputAddresses: []string{"other", address}, To: "unrelated output"}
		switch hash {
		case b:
			row.Block, row.Timestamp = 11, 110
		case c:
			row.InputAddresses = []string{"other"}
			row.InputsIncomplete = true
		}
		return &txscan.Result{Txs: []txscan.Tx{row}}, nil
	}
	check := func(ids []string) firstSampleResult {
		input, _ := json.Marshal(map[string]any{"address": address, "chain": "bitcoin", "tx_ids": ids})
		rec := httptest.NewRecorder()
		firstSampleHandler(lookup).ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/", bytes.NewReader(input)))
		if rec.Code != http.StatusOK {
			t.Fatal(rec.Code, rec.Body.String())
		}
		var reply firstSampleResult
		if err := json.Unmarshal(rec.Body.Bytes(), &reply); err != nil {
			t.Fatal(err)
		}
		return reply
	}
	result := check([]string{a, b, strings.ToUpper(a), c})
	e := result.Outgoing.Event
	if result.Submitted != 3 || result.Examined != 2 || result.Outgoing.State != "partial" || result.Outgoing.Reason != "read_incomplete" || e == nil || e.TxID != b || e.To != "" || e.From != address || e.Role != "spent_input" {
		t.Fatalf("incorrect subset: %+v, %+v", result, e)
	}
	result = check([]string{b})
	if result.Outgoing.Reason != "sample_only" || result.CheckedAt <= 0 {
		t.Fatal(result)
	}
	result = check(nil)
	if result.Examined != 0 || result.Outgoing.Reason != "empty_sample" {
		t.Fatal(result)
	}
}

func TestFirstSampleRoles(t *testing.T) {
	for _, tc := range []struct {
		role, origin   string
		tx             txscan.Tx
		event, checked bool
	}{
		{"spent_input", "tested", txscan.Tx{InputAddresses: []string{"known"}, InputsIncomplete: true}, false, false},
		{"spent_input", "tested", txscan.Tx{Method: "coinbase"}, false, true},
		{"fee_payer", "tested", txscan.Tx{From: "tested"}, false, false},
		{"fee_payer", "tested", txscan.Tx{From: "other", FeePayer: "tested", To: "not a target"}, true, true},
		{"contract_owner", "tested", txscan.Tx{From: "tested", Status: txscan.StatusFailed}, true, true},
		{"account", "tested", txscan.Tx{From: "another", Movements: []txscan.Movement{{From: "tested"}}}, false, true},
		{"account", "tested", txscan.Tx{From: "tested", Status: txscan.StatusPending}, false, false},
	} {
		tx := tc.tx
		tx.Timestamp, tx.Block = 16, 9
		if tx.Status == "" {
			tx.Status = txscan.StatusSuccess
		}
		e, checked := sampleTxEvent(tc.origin, tc.role, &tx)
		if (e != nil) != tc.event || checked != tc.checked || (e != nil && tc.role == "fee_payer" && e.To != "") {
			t.Errorf("%s: %+v %v", tc.role, e, checked)
		}
	}
}

func TestFirstSampleRequestBounds(t *testing.T) {
	h := firstSampleHandler(func(context.Context, string, string) (*txscan.Result, error) {
		t.Fatal("invalid input reached provider")
		return nil, nil
	})
	a := "1A1zP1eP5QGefi2DMPTfTL5SLmv7DivfNa"
	for _, v := range []map[string]any{
		{"address": a, "chain": "bitcoin", "tx_ids": make([]string, 9)},
		{"address": a, "chain": "bitcoin", "tx_ids": []string{"bad"}},
		{"address": a, "chain": "solana", "tx_ids": []string{}},
	} {
		b, _ := json.Marshal(v)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest("POST", "/", bytes.NewBuffer(b)))
		if rec.Code != 400 {
			t.Fatal(rec.Code)
		}
	}
}
