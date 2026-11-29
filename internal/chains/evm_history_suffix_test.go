package chains

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"reflect"
	"slices"
	"strconv"
	"testing"
)

func TestPolygonHistoryResumesInterruptedBlock(t *testing.T) {
	const head = 400
	hash := func(i int) string { return fmt.Sprintf("0x%064x", i) }
	for _, feed := range []string{"native", "erc20"} {
		t.Run(feed, func(t *testing.T) {
			failing, caughtUp, fork := true, false, false
			var checked []string
			var queriedIndex []string
			setPortalFixture(t, func(req *http.Request) (int, string) {
				if req.Method == http.MethodGet {
					q := req.URL.Query()
					switch q.Get("action") {
					case "getblockreward":
						h := q.Get("blockno")
						queriedIndex = append(queriedIndex, h)
						if h == "400" && !caughtUp {
							return 200, `{"status":"0","message":"No record found","result":null}`
						}
						return 200, fmt.Sprintf(`{"status":"1","message":"OK","result":{"blockNumber":%q,"timeStamp":"1000"}}`, h)
					case "txlist", "tokentx":
						if q.Get("endblock") != "399" {
							t.Fatalf("reread part of block 400: %v", q)
						}
						return 200, `{"status":"0","message":"No transactions found","result":[]}`
					default:
						t.Fatalf("unexpected index request %v", q)
					}
				}
				var rpc struct {
					Method string
					Params []any
				}
				if err := json.NewDecoder(req.Body).Decode(&rpc); err != nil {
					t.Fatal(err)
				}
				var result any
				switch rpc.Method {
				case "eth_chainId":
					result = "0x89"
				case "eth_getBlockByNumber":
					n := head
					if rpc.Params[0] != "finalized" {
						i, err := strconv.ParseInt(rpc.Params[0].(string), 0, 32)
						if err != nil {
							t.Fatal(err)
						}
						n = int(i)
					}
					id := hash(n)
					if n == head && fork {
						id = hash(n + 1000)
					}
					b := map[string]any{"number": fmt.Sprintf("0x%x", n), "hash": id, "timestamp": "0x3e8"}
					if rpc.Params[1] == true {
						if n != head {
							t.Fatalf("unexpected full block %d", n)
						}
						var txs []map[string]any
						for i := 0; i < 3; i++ {
							txs = append(txs, map[string]any{"hash": hash(i + 1), "blockHash": id, "blockNumber": "0x190", "transactionIndex": fmt.Sprintf("0x%x", i), "from": portalTestPeer, "to": portalTestAddress, "value": "0x1"})
						}
						b["transactions"] = txs
					}
					result = b
				case "eth_getBlockReceipts":
					return 502, ""
				case "eth_getTransactionReceipt":
					tx := rpc.Params[0].(string)
					checked = append(checked, tx)
					i := slices.Index([]string{hash(1), hash(2), hash(3)}, tx)
					if i < 0 {
						t.Fatal(tx)
					}
					if i == 1 && failing {
						return 504, ""
					}
					var logs = []evmRPCLog{}
					// The newer transaction has two distinct self-transfer logs.
					count := 1
					if i == 2 {
						count = 2
					}
					for j := 0; j < count; j++ {
						logs = append(logs, evmRPCLog{Address: portalTestContract, TxHash: tx, BlockHash: hash(head), BlockNumber: "0x190", LogIndex: fmt.Sprintf("0x%x", i*2+j), Topics: []string{portalTransferTopic, portalAddressTopic(portalTestAddress), portalAddressTopic(portalTestAddress)}, Data: fmt.Sprintf("0x%064x", 1000000+i)})
					}
					result = map[string]any{"transactionHash": tx, "transactionIndex": fmt.Sprintf("0x%x", i), "blockNumber": "0x190", "blockHash": hash(head), "status": "0x1", "logs": logs}
				case "eth_call":
					if rpc.Params[0].(map[string]any)["data"] == "0x313ce567" {
						result = "0x6"
					} else {
						result = fmt.Sprintf("0x%-064s", "55534443")
					}
				default:
					t.Fatalf("unexpected RPC method %s", rpc.Method)
				}
				buf, err := json.Marshal(result)
				if err != nil {
					t.Fatal(err)
				}
				return 200, fmt.Sprintf(`{"jsonrpc":"2.0","id":1,"result":%s}`, buf)
			})

			read := func(cursor string, h uint64) (EVMHistoryPage, error) {
				return ReadEVMHistoryPage(context.Background(), "polygon", portalTestAddress, feed, cursor, h)
			}
			first, err := read("", 0)
			wantRows := 1
			if feed == "erc20" {
				wantRows = 2
			}
			if err != nil || first.Head != head || first.Done || len(first.Transfers) != wantRows || first.Transfers[0].TxID != hash(3) {
				t.Fatalf("partial page: %+v, %v", first, err)
			}
			if feed == "erc20" && (first.Transfers[0].EventID != "log:5" || first.Transfers[1].EventID != "log:4") {
				t.Fatal(first.Transfers)
			}
			scope := fmt.Sprintf("%x", sha256.Sum256([]byte(fmt.Sprintf("polygon/%s/%s/%d", portalTestAddress, feed, head))))[:24]
			pos, err := historyPosition(first.Next, scope, head, 50)
			if err != nil || pos.high != head || pos.blockHash != hash(head) || pos.nextTx != 1 {
				t.Fatal(pos, err)
			}
			if _, err = historyPosition(first.Next, "another scope", head, 50); err == nil {
				t.Fatal("accepted cursor outside its scope")
			}
			caughtUp = true
			queriedIndex = nil
			noProgress, err := read(first.Next, head)
			if err == nil || noProgress.Done || len(noProgress.Transfers) != 0 {
				t.Fatalf("declared progress on failed receipt: %+v %v", noProgress, err)
			}
			failing = false
			fork = true
			if _, err = read(first.Next, head); err == nil {
				t.Fatal("accepted replacement for pinned block")
			}
			fork = false
			checked = nil
			second, err := read(first.Next, head)
			if err != nil || second.Done || second.Next == first.Next || len(second.Transfers) != 2 || second.Transfers[0].TxID != hash(2) || second.Transfers[1].TxID != hash(1) || !slices.Equal(checked, []string{hash(2), hash(1)}) || len(queriedIndex) != 0 {
				t.Fatalf("resumed page %+v, receipts=%v, explorer=%v, err=%v", second, checked, queriedIndex, err)
			}
			replay, err := read(first.Next, head)
			if err != nil || !reflect.DeepEqual(second, replay) {
				t.Fatalf("replay changed page %+v %v", replay, err)
			}
			last, err := read(second.Next, head)
			if err != nil || !last.Done || last.Head != head || len(last.Transfers) != 0 || !slices.Equal(queriedIndex, []string{"399"}) {
				t.Fatalf("incorrect handoff to index: %+v %v %v", last, queriedIndex, err)
			}
		})
	}
}

func TestHistoryVerificationCommitsOnlyWholeIndexedBlocks(t *testing.T) {
	n := evmNetwork{Name: "polygon", Native: "POL"}
	var rows []ledgerHistoryRow
	for i, h := range []int{403, 403, 399, 399} {
		rows = append(rows, ledgerHistoryRow{
			BlockNumber: strconv.Itoa(h), BlockHash: fmt.Sprintf("0x%064x", h),
			Hash: fmt.Sprintf("0x%064x", i+1), TransactionIndex: strconv.Itoa(i), TimeStamp: "1000",
			From: portalTestPeer, To: portalTestAddress, Value: "1", ReceiptStatus: "1",
		})
	}
	rows[1].Value = "0" // A verified empty row also advances the frontier.
	rows[3].ReceiptStatus = ""
	events, committed, err := verifiedLedgerTransfers(context.Background(), rows, portalTestAddress, n, "txlist")
	if err == nil || committed != 2 || len(events) != 1 || events[0].TxID != rows[0].Hash {
		t.Fatalf("partial indexed block leaked into checkpoint: %v, rows=%d, err=%v", events, committed, err)
	}
}
