package chains

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/d3xm0s/chainhound/internal/routescan"
)

func serveRoutescanPages(t *testing.T, reply func(*http.Request) (int, any)) {
	t.Helper()
	old := httpClient
	t.Cleanup(func() { httpClient = old })
	httpClient = &http.Client{Transport: evmTestTransport(func(r *http.Request) (*http.Response, error) {
		if r.URL.Host != "api.routescan.io" {
			t.Fatalf("unexpected host %q", r.URL.Host)
		}
		code, data := reply(r)
		raw, err := json.Marshal(data)
		if err != nil {
			return nil, err
		}
		return &http.Response{StatusCode: code, Body: io.NopCloser(bytes.NewReader(raw))}, nil
	})}
}

func TestRoutescanNativePages(t *testing.T) {
	for _, mode := range []string{"complete", "failed", "repeated"} {
		t.Run(mode, func(t *testing.T) {
			calls := 0
			serveRoutescanPages(t, func(r *http.Request) (int, any) {
				q := r.URL.Query()
				calls++
				if q.Get("action") != "txlist" || q.Get("offset") != "100" || q.Get("page") != strconv.Itoa(calls) {
					t.Fatalf("unexpected page %s", r.URL)
				}
				page := calls
				if calls == 2 && mode == "failed" {
					return 503, nil
				}
				if mode == "repeated" {
					page = 1
				}
				var rows []routescan.AccountTx
				for i := 0; i < 100; i++ {
					n := (page-1)*100 + i
					tx := routescan.AccountTx{Hash: fmt.Sprintf("0x%064x", n), From: internalPool, To: internalPayee, Timestamp: "1795700423", Value: "1", ReceiptStatus: "1"}
					if page == 1 && i < 75 {
						tx.Value = "0"
					}
					if page == 2 && i == 0 {
						tx.Hash = fmt.Sprintf("0x%064x", 99)
					}
					if page == 2 && i == 1 {
						tx.To, tx.ContractAddress = "", internalPayee
					}
					rows = append(rows, tx)
				}
				return 200, map[string]any{"status": "1", "message": "OK", "result": rows}
			})
			rows, err := routescanNativeTransfers(context.Background(), internalPayee, 120)
			if calls != 2 {
				t.Fatalf("page count %d", calls)
			}
			if mode == "complete" {
				if err != nil || len(rows) != 120 || rows[25].To != internalPayee || rows[25].TxID != fmt.Sprintf("0x%064x", 101) {
					t.Fatalf("lost event, got %d, %v", len(rows), err)
				}
			} else if err == nil || len(rows) != 25 {
				t.Fatalf("lost partial result %d %v", len(rows), err)
			}
		})
	}
}

func TestRoutescanTokenPages(t *testing.T) {
	for _, mode := range []string{"complete", "failed", "repeated", "missing token"} {
		t.Run(mode, func(t *testing.T) {
			calls := 0
			serveRoutescanPages(t, func(r *http.Request) (int, any) {
				calls++
				if r.URL.Path != "/v2/network/mainnet/evm/1/address/"+internalPayee+"/erc20-transfers" || r.URL.Query().Get("limit") != "100" {
					t.Fatal(r.URL)
				}
				if calls == 2 && r.URL.Query().Get("next") != "opaque+/=" {
					t.Fatalf("cursor lost: %s", r.URL)
				}
				if calls == 2 && mode == "failed" {
					return 503, nil
				}
				var rows []map[string]any
				for i := 0; i < 100; i++ {
					n := (calls-1)*100 + i
					if calls == 2 && i == 0 {
						n = 99
					}
					amount := "10"
					if calls == 1 && i < 75 {
						amount = "0"
					}
					rows = append(rows, map[string]any{"txHash": internalPayout, "logIndex": n, "chainId": "1", "tokenDecimals": 1, "tokenAddress": internalPool, "amount": amount, "from": internalPool, "to": internalPayee, "timestamp": "2026-11-26T13:40:23Z"})
				}
				link := map[string]string{"next": "https://untrusted.example/", "nextToken": "opaque+/="}
				if mode == "missing token" {
					delete(link, "nextToken")
				}
				if mode == "repeated" && calls == 2 {
					rows = rows[:1]
				}
				return 200, map[string]any{"items": rows, "link": link}
			})
			rows, err := routescanERC20Transfers(context.Background(), internalPayee, 120)
			if mode == "complete" {
				if calls != 2 || err != nil || len(rows) != 120 || rows[25].EventID != "log:101" {
					t.Fatalf("lost token event: %d %v, calls %d", len(rows), err, calls)
				}
			} else if err == nil || len(rows) != 25 {
				t.Fatalf("lost partial result %d %v", len(rows), err)
			}
		})
	}
}

func TestLiveRoutescanHistoryPagination(t *testing.T) {
	if os.Getenv("CHAINHOUND_LIVE") != "1" {
		t.Skip("set CHAINHOUND_LIVE=1 to query Routescan")
	}
	for _, test := range []struct {
		name, wallet string
		fetch        func(context.Context, string, int) ([]Transfer, error)
	}{
		{"native", "0x28c6c06298d514db089934071355e5743bf21d60", routescanNativeTransfers},
		{"ERC-20", "0xb4e16d0168e52d35cacd2c6185b44281ec28c9dc", routescanERC20Transfers},
	} {
		t.Run(test.name, func(t *testing.T) {
			wallet := test.wallet
			ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
			defer cancel()
			rows, err := test.fetch(ctx, wallet, 110)
			if err != nil || len(rows) != 110 {
				t.Fatalf("%d transfers, %v", len(rows), err)
			}
			seen := make(map[string]bool)
			for _, move := range rows {
				key := move.TxID + "/" + move.EventID
				if seen[key] || (move.From != wallet && move.To != wallet) || !strings.HasPrefix(move.TxID, "0x") || move.Amount <= 0 {
					t.Fatalf("invalid transfer %+v", move)
				}
				seen[key] = true
			}
			t.Logf("%s: %d unique transfers; last %s %s", wallet, len(rows), rows[len(rows)-1].TxID, rows[len(rows)-1].EventID)
		})
	}
}
