package chains

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"testing"
)

func TestPolygonHistoryBlockReceipts(t *testing.T) {
	const size = 14
	hash := func(i int) string { return fmt.Sprintf("0x%064x", i+1) }
	block := evmRPCBlock{Hash: hash(100), Number: "0x64", Timestamp: "0x10"}
	var receipts []polygonHistoryReceipt
	for i := 0; i < size; i++ {
		block.Transactions = append(block.Transactions, evmRPCTransaction{Hash: hash(i)})
		receipts = append(receipts, polygonHistoryReceipt{
			evmRPCReceipt: evmRPCReceipt{Hash: hash(i), BlockHash: block.Hash, Status: "0x1", Logs: []evmRPCLog{}},
			BlockNumber:   block.Number, TransactionIndex: fmt.Sprintf("0x%x", i),
		})
	}
	receipts[0].Logs = []evmRPCLog{{
		TxHash: hash(0), BlockHash: block.Hash, BlockNumber: block.Number, LogIndex: "0x7", Address: portalTestContract,
		Topics: []string{portalTransferTopic, portalAddressTopic(portalTestPeer), portalAddressTopic(portalTestAddress)},
		Data:   fmt.Sprintf("0x%064x", 1000000),
	}}
	for _, test := range []string{"valid", "missing receipt", "wrong transaction", "wrong index", "wrong block", "unavailable", "extra receipt", "unverified individual receipt"} {
		t.Run(test, func(t *testing.T) {
			var bulk, individual int
			setPortalFixture(t, func(req *http.Request) (int, string) {
				var call struct {
					Method string
					Params []json.RawMessage
				}
				if err := json.NewDecoder(req.Body).Decode(&call); err != nil {
					t.Fatal(err)
				}
				var result any
				switch call.Method {
				case "eth_getBlockByNumber":
					if string(call.Params[0]) != `"0x64"` || string(call.Params[1]) != "true" {
						t.Fatal(call.Params)
					}
					result = block
				case "eth_getBlockReceipts":
					bulk++
					batch := append([]polygonHistoryReceipt(nil), receipts...)
					switch test {
					case "missing receipt":
						batch = batch[1:]
					case "wrong transaction":
						batch[0].Hash = batch[1].Hash
					case "wrong index":
						batch[0].TransactionIndex = "0x1"
					case "wrong block":
						batch[0].BlockHash = hash(999)
					case "extra receipt":
						batch = append(batch, batch[0])
					case "unavailable", "unverified individual receipt":
						return 503, ""
					}
					result = batch
				case "eth_getTransactionReceipt":
					expected := size - individual - 1
					individual++
					if expected < 0 || string(call.Params[0]) != strconv.Quote(hash(expected)) {
						t.Fatalf("individual receipt out of order: %s at position %d", call.Params[0], expected)
					}
					receipt := receipts[expected]
					if test == "unverified individual receipt" {
						receipt.TransactionIndex = "0x0"
					}
					result = receipt
				case "eth_call":
					if string(call.Params[1]) != `"0x64"` {
						t.Fatal("metadata query moved beyond the selected block")
					}
					result = "0x6"
				default:
					t.Fatal(call.Method)
				}
				buf, err := json.Marshal(result)
				if err != nil {
					t.Fatal(err)
				}
				return 200, fmt.Sprintf(`{"id":1,"result":%s}`, buf)
			})
			read := func(pinned string, pos *int) ([]Transfer, int, string, error) {
				ctx := context.Background()
				n := evmNetwork{Name: "polygon", ChainID: 137, Native: "POL", RPC: "https://polygon.test"}
				return readPolygonHistoryBlock(ctx, indexedRPC(ctx, n), n, portalTestAddress, "erc20", 100, pinned, pos)
			}
			rows, next, pinned, err := read("", nil)
			if test == "extra receipt" || test == "unverified individual receipt" {
				if err == nil || pinned != "" || len(rows) != 0 {
					t.Fatalf("committed unverified page: %v %d %s %v", rows, next, pinned, err)
				}
				return
			}
			if err != nil || pinned != block.Hash || bulk != 1 {
				t.Fatalf("first page: next=%d hash=%s bulk=%d err=%v", next, pinned, bulk, err)
			}
			if test == "valid" {
				if individual != 0 {
					t.Fatal("read individual receipts after verifying the batch")
				}
			} else {
				if next != 1 || individual != 12 || len(rows) != 0 {
					t.Fatalf("empty verified page: next=%d receipts=%d rows=%v", next, individual, rows)
				}
				rows, next, pinned, err = read(pinned, &next)
				if individual != size || bulk != 1 {
					t.Fatalf("resume: bulk=%d individual=%d", bulk, individual)
				}
			}
			if err != nil || pinned != block.Hash || next != -1 || len(rows) != 1 || rows[0].TxID != hash(0) || rows[0].EventID != "log:7" || rows[0].AmountExact != "1" {
				t.Fatalf("final page: rows=%+v next=%d hash=%s err=%v", rows, next, pinned, err)
			}
		})
	}
}
