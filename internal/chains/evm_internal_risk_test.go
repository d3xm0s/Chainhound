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

	"github.com/d3xm0s/chainhound/internal/chainreg"
)

func TestEthereumRiskIncomingRespectsBlockTimeAndDirection(t *testing.T) {
	for _, broken := range []bool{false, true} {
		t.Run(strconv.FormatBool(broken), func(t *testing.T) {
			frame := payoutFrame(14)
			frame.BlockNumber = "100"
			calls := 0
			useInternalTransport(t, evmTestTransport(func(r *http.Request) (*http.Response, error) {
				calls++
				q := r.URL.Query()
				if q.Get("filter") != "to" || q.Get("include_zero_value") != "false" || r.URL.Path != "/api/v2/addresses/"+internalPayee+"/internal-transactions" {
					t.Fatal(r.URL)
				}
				page := internalPage{}
				if calls == 1 {
					if q.Get("block_number") != "101" || q.Get("transaction_index") != "0" || q.Get("index") != "0" {
						t.Fatal("wrong upper bound", r.URL)
					}
					late, outgoing := payoutFrame(16), payoutFrame(15)
					late.BlockNumber, outgoing.BlockNumber = "100", "100"
					late.Timestamp = "2026-11-26T13:40:24.000000Z"
					outgoing.From, outgoing.To = outgoing.To, outgoing.From
					page.Items = []internalFrame{late, outgoing}
					page.Next = &internalCursor{BlockNumber: "100", TransactionIndex: "8", Index: "15"}
				} else {
					if calls != 2 || q.Get("block_number") != "100" || q.Get("index") != "15" {
						t.Fatal("wrong continuation", r.URL)
					}
					if broken {
						frame.BlockNumber = ""
					}
					page.Items = []internalFrame{frame, frame}
				}
				raw, _ := json.Marshal(page)
				return &http.Response{StatusCode: 200, Body: io.NopCloser(bytes.NewReader(raw))}, nil
			}))
			n := evmNetwork{Name: "ethereum", Native: "ETH", Host: "https://eth.blockscout.com"}
			rows, c := blockscoutRiskIncoming(context.Background(), newInternalAddressHistory(internalPayee, n), 100, 1795700424, 3)
			if c.Succeeded != 2 || c.Incomplete() != broken {
				t.Fatal(c)
			}
			if broken && len(rows) != 0 || !broken && (len(rows) != 1 || rows[0].EventID != "trace:14" || rows[0].AmountExact != "0.0978480683757") {
				t.Fatal(rows)
			}
		})
	}
}

func TestLiveEthereumRiskIncomingPayoutCutoff(t *testing.T) {
	if os.Getenv("CHAINHOUND_LIVE") != "1" {
		t.Skip("set CHAINHOUND_LIVE=1 to query Blockscout")
	}
	const block, paid = 26499732, 1795700423
	for _, cutoff := range []int64{paid + 1, paid} {
		rows, c := ethereumRiskIncoming(context.Background(), internalPayee, block, cutoff, 60)
		found := false
		for _, row := range rows {
			if row.To != internalPayee || row.Timestamp >= cutoff {
				t.Fatal("move outside the funding window", row)
			}
			if row.TxID == internalPayout && row.EventID == "trace:14" && row.AmountExact == "0.0978480683757" {
				found = true
			}
		}
		if found != (cutoff > paid) {
			t.Fatalf("payout at cutoff %d: found=%v, coverage=%+v", cutoff, found, c)
		}
		t.Logf("upper block %d, timestamp < %d: %d incoming, payout=%v, coverage incomplete=%v", block, cutoff, len(rows), found, c.Incomplete())
	}
}

func TestLedgerInternalReserveUsesTransactionTraces(t *testing.T) {
	for _, state := range []string{"same ledger IDs", "parent reverted", "wrong block"} {
		t.Run(state, func(t *testing.T) {
			n := evmNetwork{Name: "ethereum", Native: "ETH", Host: "https://eth.test", ChainID: 1, RPC: "https://rpc.test"}
			first, second := payoutFrame(14), payoutFrame(15)
			var txChecks int
			setPortalFixture(t, func(r *http.Request) (int, string) {
				if r.URL.Host == "rpc.test" {
					var req struct{ Method string }
					if json.NewDecoder(r.Body).Decode(&req) != nil {
						t.Fatal("invalid RPC request")
					}
					if req.Method == "eth_chainId" {
						return 200, `{"jsonrpc":"2.0","id":1,"result":"0x1"}`
					}
					return 200, fmt.Sprintf(`{"jsonrpc":"2.0","id":1,"result":{"number":"0x64","timestamp":"0x1f4","hash":"0x%s"}}`, strings.Repeat("a", 64))
				}
				if r.URL.Query().Get("action") == "getblockreward" {
					return 200, `{"status":"1","message":"OK","result":{"blockNumber":"100","timeStamp":"500"}}`
				}
				if r.URL.Query().Get("action") != "txlistinternal" || r.URL.Query().Get("endblock") != "100" {
					t.Fatal(r.URL)
				}
				row := fmt.Sprintf(`{"hash":%q,"from":%q,"to":%q,"value":%q,"type":"call","blockNumber":"100","timeStamp":"1795700423","traceId":"0_1_1","isError":"0"}`, internalPayout, internalPool, internalPayee, first.Value)
				return 200, `{"status":"1","message":"OK","result":[` + row + "," + row + "]}"
			})
			useInternalTransport(t, evmTestTransport(func(r *http.Request) (*http.Response, error) {
				var data any
				if strings.HasSuffix(r.URL.Path, "/internal-transactions") {
					if state == "parent reverted" {
						reverted := "Parent reverted"
						first.Error, second.Error = &reverted, &reverted
					}
					data = internalPage{Items: []internalFrame{first, second}}
				} else {
					txChecks++
					height := 100
					if state == "wrong block" {
						height = 101
					}
					data = map[string]any{"hash": internalPayout, "status": "ok", "timestamp": first.Timestamp, "block_number": height}
				}
				raw, _ := json.Marshal(data)
				return &http.Response{StatusCode: 200, Body: io.NopCloser(bytes.NewReader(raw))}, nil
			}))
			got, err := ledgerRiskInternal(context.Background(), n, internalPayee, 100, 1795700424, 60)
			if txChecks != 1 || (err != nil) != (state == "wrong block") {
				t.Fatalf("tx checks %d, err %v", txChecks, err)
			}
			if state == "same ledger IDs" {
				if len(got) != 2 || got[0].EventID != "trace:15" || got[1].EventID != "trace:14" {
					t.Fatal("lost distinct, verified payouts", got)
				}
			} else if len(got) != 0 {
				t.Fatal("accepted unverifiable or reverted payouts", got)
			}
		})
	}
}

func TestLiveEthereumRiskInternalReserve(t *testing.T) {
	if os.Getenv("CHAINHOUND_LIVE") != "1" {
		t.Skip("set CHAINHOUND_LIVE=1 to query Ledger, Ethereum RPC and Blockscout")
	}
	reg, _ := chainreg.ByKey("ethereum")
	n := evmNetwork{Name: "ethereum", Native: "ETH", Host: "https://eth.blockscout.com", ChainID: 1, RPC: reg.RPC[0]}
	ctx, stop := context.WithTimeout(context.Background(), ethereumInternalTimeout)
	defer stop()
	rows, err := ledgerRiskInternal(ctx, n, internalPayee, 26499732, 1795700424, 1)
	if err != nil || len(rows) != 1 || rows[0].TxID != internalPayout || rows[0].EventID != "trace:14" || rows[0].AmountExact != "0.0978480683757" {
		t.Fatal(rows, err)
	}
	const peer = "0x8ecb3fec6d480d3840eeedde2e5de733622b3aa4"
	moves, c := ethereumRiskIncoming(ctx, peer, 26484253, 1795514111, 60)
	if len(moves) != 0 || c.Incomplete() {
		t.Fatal(moves, c)
	}
	t.Logf("verified trace %s in %s; incoming to %s at block 26484253: %d, sources %+v", rows[0].EventID, rows[0].TxID, peer, len(moves), c.Sources)
}
