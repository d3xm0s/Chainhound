package chains

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestBlockscoutFollowsCursorUntilItHasEnoughDistinctTransfers(t *testing.T) {
	const addr = "0x1111111111111111111111111111111111111111"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if q.Get("type") != "ERC-20" {
			t.Errorf("lost original query: %v", q)
		}
		rows := []string{"first", "", "first"}
		var next map[string]any
		switch q.Get("block_number") {
		case "":
			next = map[string]any{"block_number": 42, "index": 0}
		case "42":
			rows = []string{"first", "second", "third"}
			if q.Get("index") != "0" {
				t.Errorf("lost zero index: %v", q)
			}
			next = map[string]any{"block_number": 41, "index": 1}
		default:
			t.Error("read beyond requested sample")
		}
		json.NewEncoder(w).Encode(map[string]any{"items": rows, "next_page_params": next})
	}))
	defer srv.Close()
	rows, err := blockscoutPages(context.Background(), srv.URL+"/token-transfers?type=ERC-20", 2, addr, func(hash string) (Transfer, error) {
		return Transfer{TxID: hash, From: addr, EventID: "log:1"}, nil
	})
	if err != nil || len(rows) != 2 || rows[1].TxID != "second" {
		t.Fatalf("rows %v, err %v", rows, err)
	}
}

func TestBlockscoutRepeatedCursorKeepsVerifiedPartialPage(t *testing.T) {
	const addr = "0x1111111111111111111111111111111111111111"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"items":["tx"],"next_page_params":{"index":1}}`))
	}))
	defer srv.Close()
	rows, err := blockscoutPages(context.Background(), srv.URL, 25, addr, func(hash string) (Transfer, error) { return Transfer{TxID: hash, From: addr, EventID: "native"}, nil })
	if err == nil || len(rows) != 1 {
		t.Fatalf("rows %v, err %v", rows, err)
	}
}
