package webui

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/d3xm0s/chainhound/internal/chains"
)

const historyTestAddress = "0x1111111111111111111111111111111111111111"

func requestHistory(t *testing.T, h http.Handler, method, raw string) (int, historyResponse) {
	t.Helper()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(method, "/api/history?"+raw, nil))
	var got historyResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("%d: %s", rec.Code, rec.Body.String())
	}
	if rec.Header().Get("Cache-Control") != "no-store" {
		t.Fatal("history result was cacheable")
	}
	return rec.Code, got
}

func TestHistoryPageIsAtomicAndResumesAtPinnedHead(t *testing.T) {
	const params = "network=base&feed=erc20&address=" + historyTestAddress
	calls := 0
	handler := historyHandler(func(ctx context.Context, c historyCursor) (chains.EVMHistoryPage, error) {
		calls++
		if _, ok := ctx.Deadline(); !ok {
			t.Fatal("missing request deadline")
		}
		if c.Network != "base" || c.Feed != "erc20" || c.Address != historyTestAddress {
			t.Fatalf("wrong scope %+v", c)
		}
		switch calls {
		case 1:
			if c.Position != "" || c.Head != 0 {
				t.Fatal(c)
			}
			return chains.EVMHistoryPage{Head: 100, OldestBlock: 49, RowsRead: 50, Transfers: []chains.Transfer{{TxID: "new"}}, Next: "YmxvY2s6NDk", Provider: "test index"}, nil
		case 2:
			if c.Position != "YmxvY2s6NDk" || c.Head != 100 {
				t.Fatal(c)
			}
			return chains.EVMHistoryPage{Head: 100, Transfers: []chains.Transfer{{TxID: "partial"}}, Next: "do-not-advance", Provider: "test index"}, context.DeadlineExceeded
		default:
			if c.Position != "YmxvY2s6NDk" || c.Head != 100 {
				t.Fatal(c)
			}
			return chains.EVMHistoryPage{Head: 100, Done: true, Provider: "test index"}, nil
		}
	})
	status, page := requestHistory(t, handler, "GET", params)
	if status != 200 || page.Complete || page.NextCursor == "" || page.Head != 100 || page.OldestBlock != 49 || page.RowsRead == nil || *page.RowsRead != 50 || len(page.Transfers) != 1 {
		t.Fatal(status, page)
	}
	next := page.NextCursor
	status, page = requestHistory(t, handler, "GET", params+"&cursor="+url.QueryEscape(next))
	if status != 504 || page.Error == "" || page.NextCursor != next || page.Complete || page.Head != 100 || page.Transfers == nil || len(page.Transfers) != 0 {
		t.Fatal(status, page)
	}
	status, page = requestHistory(t, handler, "GET", params+"&cursor="+url.QueryEscape(next))
	if status != 200 || page.Error != "" || page.NextCursor != "" || !page.Complete || page.Transfers == nil || len(page.Transfers) != 0 {
		t.Fatal(status, page)
	}
}

func TestHistoryRequestValidationAndProviderErrors(t *testing.T) {
	calls := 0
	h := historyHandler(func(context.Context, historyCursor) (chains.EVMHistoryPage, error) {
		calls++
		return chains.EVMHistoryPage{}, errors.New("upstream unavailable")
	})
	const base = "address=" + historyTestAddress + "&network=base&feed=native"
	wrongScope := historyCursor{Version: 1, Address: historyTestAddress, Network: "polygon", Feed: "native", Head: 10, Position: "next"}.encode()
	for _, tc := range []struct {
		method, query string
		code          int
	}{
		{"POST", base, 405}, {"GET", "network=base&feed=native&address=x", 400}, {"GET", "address=" + historyTestAddress + "&network=unknown&feed=native", 400},
		{"GET", "address=" + historyTestAddress + "&network=base&feed=internal", 400}, {"GET", "address=" + historyTestAddress + "&network=ethereum&feed=other", 400},
		{"GET", base + "&cursor=%ZZ", 400}, {"GET", base + "&cursor=" + strings.Repeat("x", 4097), 400}, {"GET", base + "&cursor=" + wrongScope, 400},
		{"GET", base + "&network=base", 400}, {"GET", base, 502},
	} {
		status, res := requestHistory(t, h, tc.method, tc.query)
		if status != tc.code || res.Error == "" || res.Complete || res.Transfers == nil {
			t.Errorf("%s %s: status %d result %+v", tc.method, tc.query, status, res)
		}
	}
	if calls != 1 {
		t.Fatalf("invalid requests reached the provider: %d calls", calls)
	}
}

func TestHistoryRejectsNonAdvancingProviderCursor(t *testing.T) {
	c := historyCursor{Version: 1, Address: historyTestAddress, Network: "ethereum", Feed: "internal", Position: "same"}
	raw := c.encode()
	h := historyHandler(func(context.Context, historyCursor) (chains.EVMHistoryPage, error) {
		return chains.EVMHistoryPage{Next: "same", Transfers: []chains.Transfer{{TxID: "partial"}}}, nil
	})
	status, got := requestHistory(t, h, "GET", "address="+historyTestAddress+"&network=ethereum&feed=internal&cursor="+raw)
	if status != 502 || got.NextCursor != raw || got.Complete || len(got.Transfers) != 0 {
		t.Fatal(status, got)
	}
}

func TestInternalHistoryShowsProgressOnPageWithoutTransfers(t *testing.T) {
	handler := historyHandler(func(context.Context, historyCursor) (chains.EVMHistoryPage, error) {
		return chains.EVMHistoryPage{Provider: "Blockscout", RowsRead: 50, OldestBlock: 26475052, Next: "YQ"}, nil
	})
	status, page := requestHistory(t, handler, "GET", "address="+historyTestAddress+"&network=ethereum&feed=internal")
	if status != 200 || page.Complete || page.NextCursor == "" || page.OldestBlock != 26475052 ||
		page.RowsRead == nil || *page.RowsRead != 50 || len(page.Transfers) != 0 {
		t.Fatalf("missing Blockscout progress: %d %+v", status, page)
	}
}

func TestHistoryRetryKeepsFirstFinalizedHeightWhenIndexLags(t *testing.T) {
	const query = "address=" + historyTestAddress + "&network=polygon&feed=native"
	calls := 0
	h := historyHandler(func(ctx context.Context, c historyCursor) (chains.EVMHistoryPage, error) {
		calls++
		if c.Position != "" {
			t.Fatal("first page was skipped")
		}
		if calls == 1 && c.Head == 0 {
			return chains.EVMHistoryPage{Head: 375}, errors.New("index still catching up")
		}
		if c.Head != 375 {
			t.Fatalf("retry chased a new head: %d", c.Head)
		}
		return chains.EVMHistoryPage{Head: 375, Done: true}, nil
	})
	status, failed := requestHistory(t, h, "GET", query)
	if status != 502 || failed.Complete || failed.Head != 375 || failed.NextCursor == "" {
		t.Fatal(status, failed)
	}
	status, done := requestHistory(t, h, "GET", query+"&cursor="+failed.NextCursor)
	if status != 200 || !done.Complete || done.Head != 375 {
		t.Fatal(status, done)
	}
}
