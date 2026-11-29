package chains

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"strconv"
	"testing"
)

func TestLiveInternalReserveCoversPendingAddressAndResumesInsideTransaction(t *testing.T) {
	if os.Getenv("CHAINHOUND_LIVE") != "1" {
		t.Skip("set CHAINHOUND_LIVE=1 to query Ethereum history providers")
	}
	ctx, cancel := context.WithTimeout(context.Background(), ethereumInternalTimeout)
	defer cancel()
	const peer = "0x8ecb3fec6d480d3840eeedde2e5de733622b3aa4"
	cursor := internalCursor{BlockNumber: "26484254", TransactionIndex: "0", Index: "0"}
	empty, err := ReadEthereumInternalHistoryPage(ctx, peer, cursor.encode(peer))
	if err != nil || !empty.Done || empty.Next != "" || len(empty.Transfers) != 0 {
		t.Fatalf("complete empty history unavailable: %+v %v", empty, err)
	}
	t.Logf("wallet %s through block 26484253: source %s, complete=%v", peer, empty.Provider, empty.Done)
	network := NewEVM().Networks[0]
	cursor = internalCursor{BlockNumber: "26499732", TransactionIndex: "120", Index: "15"}
	p, err := internalReservePage(ctx, internalPool, network, cursor, internalPage{}, nil)
	if err != nil || p.Next == "" || p.Done || p.RowsRead < 2 {
		t.Fatalf("incomplete reserve page: %+v %v", p, err)
	}
	var paid bool
	for _, row := range p.Transfers {
		if row.TxID == internalPayout {
			if row.EventID != "trace:14" || row.AmountExact != "0.0978480683757" {
				t.Fatal("replayed the already committed commission", row)
			}
			paid = true
		}
	}
	if !paid {
		t.Fatal("lost the uncommitted sibling payout")
	}
	next, err := ReadEthereumInternalHistoryPage(ctx, internalPool, p.Next)
	if err != nil || next.Next == p.Next {
		t.Fatal("cannot resume after reserve", err)
	}
	for _, row := range next.Transfers {
		if row.TxID == internalPayout {
			t.Fatal("replayed the payment on resume", row)
		}
	}
	t.Logf("reserve %d raw rows, %d verified events through block %d; next page %s with %d transfers", p.RowsRead, len(p.Transfers), p.OldestBlock, next.Provider, len(next.Transfers))
}

func TestInternalReserveProgressesWithinDenseBlock(t *testing.T) {
	const height = 100
	txHash := func(i int) string { return fmt.Sprintf("0x%064x", i) }
	lastRPC := ""
	setPortalFixture(t, func(r *http.Request) (int, string) {
		if r.URL.Host == "proxyetherscan.api.live.ledger.com" {
			if r.URL.Query().Get("action") == "getblockreward" {
				return 200, `{"status":"1","message":"OK","result":{"blockNumber":"100","timeStamp":"500"}}`
			}
			indices := []int{9, 8, 7, 6, 5, 4}
			if r.URL.Query().Get("page") == "2" {
				indices = []int{4, 3}
			}
			var rows []ledgerHistoryRow
			for _, i := range indices {
				rows = append(rows, ledgerHistoryRow{Hash: txHash(i), From: internalPool, To: internalPayee, BlockNumber: "100", TransactionIndex: strconv.Itoa(i), Type: "call", IsError: "1", Value: "1"})
			}
			body, _ := json.Marshal(rows)
			return 200, `{"status":"1","message":"OK","result":` + string(body) + "}"
		}
		var req struct {
			Method string
			Params []json.RawMessage
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Fatal(err)
		}
		var out any
		switch req.Method {
		case "eth_chainId":
			out = "0x1"
		case "eth_getBlockByNumber":
			out = map[string]string{"hash": txHash(11), "number": "0x64", "timestamp": "0x1f4"}
		case "eth_getTransactionByHash":
			if err := json.Unmarshal(req.Params[0], &lastRPC); err != nil {
				t.Fatal(err)
			}
			out = map[string]string{"hash": lastRPC, "blockNumber": "0x64", "transactionIndex": "0x5"}
		default:
			t.Fatal(req.Method)
		}
		raw, _ := json.Marshal(out)
		return 200, `{"jsonrpc":"2.0","id":1,"result":` + string(raw) + "}"
	})
	network := NewEVM().Networks[0]
	start := internalCursor{BlockNumber: "101", TransactionIndex: "0", Index: "0"}
	first, err := internalReservePage(context.Background(), internalPayee, network, start, internalPage{}, nil)
	p, e := decodeInternalCursor(internalPayee, first.Next)
	if err != nil || e != nil || first.RowsRead != 5 || first.Done || first.OldestBlock != height || p.TransactionIndex != "5" || p.Index != "0" || lastRPC != txHash(5) {
		t.Fatal(first, p, lastRPC, err, e)
	}
	again, err := internalReservePage(context.Background(), internalPayee, network, p, internalPage{}, nil)
	older, e := decodeInternalCursor(internalPayee, again.Next)
	if err != nil || e != nil || again.Done || !older.before(p) || older.BlockNumber != "100" || older.TransactionIndex != "0" || len(again.Transfers) != 0 {
		t.Fatal(again, older, err, e)
	}
}

func TestInternalReserveChecksKnownPartialRowsInsidePage(t *testing.T) {
	t0, _ := payoutFrame(14).transfer(internalPool, evmNetwork{Name: "ethereum", Native: "ETH"})
	frame := payoutFrame(14)
	frame.BlockNumber, frame.TxIndex = "100", "2"
	bound := internalCursor{BlockNumber: "100", TransactionIndex: "2", Index: "15"}
	if err := reconcileInternalPage([]Transfer{t0}, []internalFrame{frame}, nil, &bound); err != nil {
		t.Fatal("older event belongs to next page", err)
	}
	bound.Index = "12"
	if err := reconcileInternalPage([]Transfer{t0}, []internalFrame{frame}, nil, &bound); err == nil {
		t.Fatal("reserve silently dropped known event")
	}
	wrong := t0
	wrong.AmountExact = "10"
	if err := reconcileInternalPage([]Transfer{t0}, nil, []Transfer{wrong}, nil); err == nil {
		t.Fatal("inconsistent amount accepted")
	}
	if err := reconcileInternalPage([]Transfer{t0}, nil, []Transfer{t0}, nil); err != nil {
		t.Fatal(err)
	}
}
