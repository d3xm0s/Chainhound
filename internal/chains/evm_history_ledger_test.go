package chains

import (
	"context"
	"encoding/json"
	"fmt"
	"math/big"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestFullLedgerRowsKeepsWholeTransactionsAcrossProviderPages(t *testing.T) {
	// Block 21 contains 68 events. The second transaction crosses the 50-row
	// explorer boundary, and must be delivered as a group before block 20.
	var input []ledgerHistoryRow
	for _, group := range []struct{ block, tx, count int }{{30, 5, 2}, {21, 4, 7}, {21, 3, 55}, {21, 2, 6}, {5, 1, 1}} {
		for i := 0; i < group.count; i++ {
			input = append(input, ledgerHistoryRow{BlockNumber: strconv.Itoa(group.block), BlockHash: fmt.Sprintf("0x%064x", group.block), Hash: fmt.Sprintf("0x%064x", group.tx)})
		}
	}
	setPortalFixture(t, func(req *http.Request) (int, string) {
		q := req.URL.Query()
		if q.Get("sort") != "desc" || q.Get("address") != portalTestAddress {
			t.Fatal(q)
		}
		lo, _ := strconv.Atoi(q.Get("startblock"))
		hi, _ := strconv.Atoi(q.Get("endblock"))
		page, _ := strconv.Atoi(q.Get("page"))
		size, _ := strconv.Atoi(q.Get("offset"))
		var all []ledgerHistoryRow
		for _, row := range input {
			h, _ := strconv.Atoi(row.BlockNumber)
			if lo <= h && h <= hi {
				all = append(all, row)
			}
		}
		start := min(len(all), (page-1)*size)
		rows := append([]ledgerHistoryRow{}, all[start:min(len(all), start+size)]...)
		data, _ := json.Marshal(rows)
		return 200, fmt.Sprintf(`{"status":"1","message":"OK","result":%s}`, data)
	})
	p := &ledgerHistoryPosition{high: 120}
	var delivered []ledgerHistoryRow
	for i, want := range []int{2, 7, 61, 1} {
		got, next, err := fullLedgerRows(context.Background(), evmNetwork{ChainID: 1}, portalTestAddress, "tokentx", *p)
		if err != nil || len(got) != want || (next == nil) != (i == 3) {
			t.Fatalf("page %d: %d rows, next=%+v, err=%v", i, len(got), next, err)
		}
		if len(delivered) > 0 && got[0].Hash == delivered[len(delivered)-1].Hash {
			t.Fatalf("transaction split across output pages at %d", i)
		}
		delivered = append(delivered, got...)
		if next != nil {
			cursor := next.encode("scope")
			decoded, err := historyPosition(cursor, "scope", 120, historyPageSize("tokentx"))
			if err != nil || decoded != *next {
				t.Fatalf("cursor %v %v", decoded, err)
			}
			if _, err := historyPosition(cursor, "wrong-address", 120, 50); err == nil {
				t.Fatal("reused cursor across scopes")
			}
			p = next
		}
	}
	if !slices.Equal(delivered, input) {
		t.Fatal("lost or duplicated a transfer between pages")
	}
}

func TestLedgerFeedRequiresConfirmedEmptyAndRange(t *testing.T) {
	h := fmt.Sprintf("0x%064x", 1)
	for _, tc := range []struct {
		reply string
		ok    bool
	}{
		{`{"status":"0","message":"No transactions found","result":[]}`, true},
		{`{"status":"0","message":"NOTOK","result":[]}`, false},
		{`{"status":"1","message":"OK","result":null}`, false},
		{fmt.Sprintf(`{"status":"1","message":"OK","result":[{"blockNumber":"11","blockHash":%q,"hash":%q}]}`, h, h), false},
	} {
		t.Run(tc.reply, func(t *testing.T) {
			setPortalFixture(t, func(*http.Request) (int, string) { return 200, tc.reply })
			rows, err := ledgerHistoryPageRows(context.Background(), evmNetwork{ChainID: 1}, portalTestAddress, "txlist", 0, 10, 50, 1)
			if (err == nil) != tc.ok || len(rows) != 0 {
				t.Fatal(rows, err)
			}
		})
	}
}

func TestLedgerTransferVerifiesIdenticalLogsWhenReceiptsPruned(t *testing.T) {
	n := evmNetwork{Name: "base", ChainID: 8453, Native: "ETH", RPC: "https://rpc.test"}
	row := ledgerHistoryRow{From: portalTestAddress, To: portalTestPeer, Hash: fmt.Sprintf("0x%064x", 2), BlockHash: fmt.Sprintf("0x%064x", 3), BlockNumber: "42", TimeStamp: "1700000000", TransactionIndex: "2", ContractAddress: "0x" + strings.Repeat("3", 40), Value: "100", TokenSymbol: "TEST", TokenDecimal: "2"}
	setPortalFixture(t, func(req *http.Request) (int, string) {
		if req.URL.Host == "rpc.test" {
			return 502, ""
		}
		q := req.URL.Query()
		if q.Get("action") != "getLogs" || q.Get("fromBlock") != "42" || q.Get("toBlock") != "42" || q.Get("address") != row.ContractAddress {
			t.Fatal(q)
		}
		var logs []evmRPCLog
		for _, idx := range []string{"0x", "0xa"} {
			logs = append(logs, evmRPCLog{
				Address: row.ContractAddress, BlockNumber: "0x2a", BlockHash: row.BlockHash,
				TxHash: row.Hash, LogIndex: idx, Data: fmt.Sprintf("0x%064x", 100),
				Topics: []string{portalTransferTopic, portalAddressTopic(portalTestAddress), portalAddressTopic(portalTestPeer)},
			})
		}
		data, _ := json.Marshal(logs)
		return 200, fmt.Sprintf(`{"status":"1","message":"OK","result":%s}`, data)
	})
	rpc := indexedRPC(context.Background(), n)
	seen := map[string]bool{}
	for _, id := range []string{"log:0", "log:10"} {
		got, ok, err := row.transfer(portalTestAddress, n, "tokentx", 42, rpc, seen)
		if !ok || err != nil || got.t.EventID != id || got.t.Amount != 1 {
			t.Fatal(got, ok, err)
		}
	}
	if _, _, err := row.transfer(portalTestAddress, n, "tokentx", 42, rpc, seen); err == nil {
		t.Fatal("reused an already matched log")
	}
	row.To = "0x" + strings.Repeat("8", 40)
	if _, _, err := row.transfer(portalTestAddress, n, "tokentx", 42, rpc, map[string]bool{}); err == nil {
		t.Fatal("accepted log with unrelated recipient")
	}
}

func TestCombinedSampleRanksAnEntireAirdropBeforeOlderNativeCalls(t *testing.T) {
	n := evmNetwork{Name: "base", ChainID: 8453, Native: "ETH", RPC: "https://rpc.test"}
	hash, block, contract := fmt.Sprintf("0x%064x", 1), fmt.Sprintf("0x%064x", 96), "0x"+strings.Repeat("a", 40)
	var token []ledgerHistoryRow
	var logs []evmRPCLog
	for i := 0; i < 30; i++ {
		to := fmt.Sprintf("0x%040x", i+2)
		token = append(token, ledgerHistoryRow{BlockNumber: "96", BlockHash: block, Hash: hash, From: portalTestAddress, To: to, Value: "1", TimeStamp: "1700000000", TransactionIndex: "1", TokenDecimal: "0", TokenSymbol: "TEST", ContractAddress: contract})
		logs = append(logs, evmRPCLog{BlockNumber: "0x60", BlockHash: block, TxHash: hash, Address: contract, Topics: []string{portalTransferTopic, portalAddressTopic(portalTestAddress), portalAddressTopic(to)}, Data: fmt.Sprintf("0x%064x", 1), LogIndex: fmt.Sprintf("0x%x", i)})
	}
	setPortalFixture(t, func(req *http.Request) (int, string) {
		if req.URL.Host == "rpc.test" {
			receipt := evmRPCReceipt{Hash: hash, BlockHash: block, Status: "0x1", Logs: logs}
			raw, _ := json.Marshal(receipt)
			return 200, fmt.Sprintf(`{"jsonrpc":"2.0","id":1,"result":%s}`, raw)
		}
		q := req.URL.Query()
		var rows []ledgerHistoryRow
		switch {
		case q.Get("action") == "tokentx" && q.Get("startblock") == "0" && q.Get("endblock") == "100":
			rows = token[:25] // first page omits the newest five receipt logs in the same transaction
		case q.Get("action") == "tokentx" && q.Get("startblock") == "96" && q.Get("endblock") == "96":
			rows = token
		case q.Get("action") == "txlist" && q.Get("startblock") == "0" && q.Get("endblock") == "100":
			for i := 0; i < 25; i++ {
				rows = append(rows, ledgerHistoryRow{BlockNumber: strconv.Itoa(95 - i), BlockHash: fmt.Sprintf("0x%064x", 95-i), Hash: fmt.Sprintf("0x%064x", 100+i), From: portalTestAddress, To: portalTestPeer, Value: "0"})
			}
		default:
			t.Fatalf("unneeded earlier native activity or missing block boundary: %s", req.URL)
		}
		raw, _ := json.Marshal(rows)
		return 200, fmt.Sprintf(`{"status":"1","message":"OK","result":%s}`, raw)
	})
	events, err := ledgerCombinedSample(context.Background(), portalTestAddress, n, 100, 3)
	rows := sortedLedgerRows(events)
	if err != nil || len(rows) != 30 || rows[0].EventID != "log:29" || rows[2].EventID != "log:27" {
		t.Fatal(rows, err)
	}
}

func TestLedgerFirstPageShrinksTruncatedCalldataResponses(t *testing.T) {
	var sizes []string
	setPortalFixture(t, func(req *http.Request) (int, string) {
		q := req.URL.Query()
		sizes = append(sizes, q.Get("offset"))
		if q.Get("page") != "1" || q.Get("endblock") != "100" {
			t.Fatal("changed query range", q)
		}
		if q.Get("offset") != "2" {
			return 200, `{"result":[{"value":"0","input":"`
		}
		return 200, `{"status":"0","message":"No transactions found","result":[]}`
	})
	rows, size, err := ledgerFirstPage(context.Background(), evmNetwork{ChainID: 1}, portalTestAddress, "txlist", 100, 8)
	if err != nil || len(rows) != 0 || size != 2 || !slices.Equal(sizes, []string{"8", "4", "2"}) {
		t.Fatal(sizes, size, rows, err)
	}
}

func TestContiguousReserveSampleRecoversAddressIndexFailure(t *testing.T) {
	t.Setenv("CHAINHOUND_EVM_LOOKBACK_BLOCKS", "")
	n := evmNetwork{Name: "base", ChainID: 8453, Native: "ETH", RPC: "https://rpc.test", LedgerIndex: true}
	setPortalFixture(t, func(req *http.Request) (int, string) {
		if req.URL.Host == "portal.sqd.dev" {
			return 529, ""
		}
		if req.URL.Host == "proxyetherscan.api.live.ledger.com" {
			return 502, ""
		}
		var call struct{ Method string }
		if err := json.NewDecoder(req.Body).Decode(&call); err != nil {
			t.Fatal(err)
		}
		result := `"0x2105"`
		if call.Method == "eth_getBlockByNumber" {
			result = fmt.Sprintf(`{"number":"0x64","hash":%q}`, fmt.Sprintf("0x%064x", 1))
		}
		return 200, fmt.Sprintf(`{"id":1,"result":%s}`, result)
	})
	reserve := indexReader{"test index", func(_ context.Context, _ string, _ evmNetwork, lo, hi int64) ([]portalEvent, int64, error) {
		if lo != 53 || hi != 100 {
			t.Fatalf("unexpected scan %d-%d", lo, hi)
		}
		return []portalEvent{{transfer: Transfer{TxID: "newest", Asset: "ETH", AssetID: "native", EventID: "native"}, value: big.NewInt(1), block: hi}}, hi, nil
	}}
	rows, c := indexedTransfers(context.Background(), portalTestAddress, n, 1, []indexReader{reserve})
	if len(rows) != 1 || len(c.Failures) != 2 || !c.Failures[0].Recovered || !c.Failures[1].Recovered || c.Incomplete() {
		t.Fatal(rows, c)
	}
}

func TestHistoryFailureKeepsFinalizedHead(t *testing.T) {
	setPortalFixture(t, func(req *http.Request) (int, string) {
		if req.Method == "GET" {
			return 502, ""
		}
		var call struct{ Method string }
		if err := json.NewDecoder(req.Body).Decode(&call); err != nil {
			t.Fatal(err)
		}
		result := `"0x2105"`
		if call.Method == "eth_getBlockByNumber" {
			result = fmt.Sprintf(`{"number":"0x64","hash":%q}`, fmt.Sprintf("0x%064x", 1))
		}
		return 200, fmt.Sprintf(`{"jsonrpc":"2.0","id":1,"result":%s}`, result)
	})
	page, err := ReadEVMHistoryPage(context.Background(), "base", portalTestAddress, "native", "", 0)
	if err == nil || page.Head != 100 || page.Done || page.Next != "" || len(page.Transfers) != 0 {
		t.Fatal(page, err)
	}
}

func TestHistoryKeepsHealthyRPCWhenPreferredHistoryNodeIsUnavailable(t *testing.T) {
	for _, chain := range []struct {
		name string
		id   string
	}{{"ethereum", "0x1"}, {"polygon", "0x89"}} {
		t.Run(chain.name, func(t *testing.T) {
			var healthyEndpoint string
			setPortalFixture(t, func(req *http.Request) (int, string) {
				if req.Method == "GET" {
					switch req.URL.Query().Get("action") {
					case "getblockreward":
						return 200, `{"status":"1","message":"OK","result":{"blockNumber":"100","timeStamp":"1000"}}`
					case "txlist":
						return 200, `{"status":"0","message":"No transactions found","result":[]}`
					default:
						t.Fatalf("unexpected index query %s", req.URL)
					}
				}
				if healthyEndpoint == "" {
					healthyEndpoint = req.URL.Host
				}
				if req.URL.Host != healthyEndpoint {
					return 502, ""
				}
				var call struct{ Method string }
				if err := json.NewDecoder(req.Body).Decode(&call); err != nil {
					t.Fatal(err)
				}
				if call.Method == "eth_chainId" {
					return 200, fmt.Sprintf(`{"id":1,"result":%q}`, chain.id)
				}
				return 200, fmt.Sprintf(`{"id":1,"result":{"number":"0x64","timestamp":"0x3e8","hash":"0x%064x"}}`, 100)
			})
			page, err := ReadEVMHistoryPage(context.Background(), chain.name, portalTestAddress, "native", "", 0)
			if err != nil || !page.Done || page.Head != 100 || len(page.Transfers) != 0 {
				t.Fatalf("valid empty page: %+v, %v", page, err)
			}
		})
	}
}

func TestHistoryRetriesReceiptAtTheOriginalFinalizedBlock(t *testing.T) {
	hash := fmt.Sprintf("0x%064x", 42)
	block := fmt.Sprintf("0x%064x", 100)
	for _, fork := range []bool{false, true} {
		t.Run(fmt.Sprintf("fork=%t", fork), func(t *testing.T) {
			var nodes []string
			var receipts, accountPages int
			setPortalFixture(t, func(req *http.Request) (int, string) {
				if req.Method == "GET" {
					q := req.URL.Query()
					switch q.Get("action") {
					case "getblockreward":
						if q.Get("blockno") != "100" {
							t.Fatal("snapshot changed", q)
						}
						return 200, `{"status":"1","message":"OK","result":{"blockNumber":"100","timeStamp":"1000"}}`
					case "tokentx":
						accountPages++
						if q.Get("endblock") != "100" {
							t.Fatal("snapshot query changed", q)
						}
						row := ledgerHistoryRow{From: portalTestPeer, To: portalTestAddress, Hash: hash, BlockHash: block, BlockNumber: "100", TransactionIndex: "0", TimeStamp: "1000", Value: "1", ContractAddress: portalTestContract, TokenSymbol: "TEST", TokenDecimal: "0"}
						data, _ := json.Marshal([]ledgerHistoryRow{row})
						return 200, fmt.Sprintf(`{"status":"1","message":"OK","result":%s}`, data)
					case "getLogs":
						return 502, ""
					default:
						t.Fatalf("unexpected query %s", req.URL)
					}
				}
				idx := slices.Index(nodes, req.URL.Host)
				if idx < 0 {
					idx = len(nodes)
					nodes = append(nodes, req.URL.Host)
				}
				var call struct {
					Method string
					Params []any
				}
				if err := json.NewDecoder(req.Body).Decode(&call); err != nil {
					t.Fatal(err)
				}
				switch call.Method {
				case "eth_chainId":
					if idx == 1 {
						return 200, `{"id":1,"result":"0x89"}`
					}
					return 200, `{"id":1,"result":"0x1"}`
				case "eth_getBlockByNumber":
					if idx == 1 {
						t.Fatal("read from wrong chain")
					}
					number, h := "0x64", block
					if idx > 1 && call.Params[0] == "finalized" {
						number, h = "0x65", fmt.Sprintf("0x%064x", 101)
					} else if idx > 1 && fork {
						h = fmt.Sprintf("0x%064x", 900)
					}
					return 200, fmt.Sprintf(`{"id":1,"result":{"number":%q,"timestamp":"0x3e8","hash":%q}}`, number, h)
				case "eth_getTransactionReceipt":
					if deadline, ok := req.Context().Deadline(); !ok || time.Until(deadline) > 7*time.Second {
						t.Fatal("a stalled receipt can consume the entire page deadline")
					}
					if idx == 0 {
						return 502, ""
					}
					if idx == 1 || fork {
						t.Fatal("queried receipt on the wrong history")
					}
					receipts++
					log := evmRPCLog{TxHash: hash, BlockHash: block, BlockNumber: "0x64", Address: portalTestContract, Topics: []string{portalTransferTopic, portalAddressTopic(portalTestPeer), portalAddressTopic(portalTestAddress)}, Data: fmt.Sprintf("0x%064x", 1), LogIndex: "0x3"}
					data, _ := json.Marshal(evmRPCReceipt{Hash: hash, BlockHash: block, Status: "0x1", Logs: []evmRPCLog{log}})
					return 200, fmt.Sprintf(`{"id":1,"result":%s}`, data)
				default:
					t.Fatalf("unexpected method %s", call.Method)
				}
				return 400, ""
			})
			page, err := ReadEVMHistoryPage(context.Background(), "ethereum", portalTestAddress, "erc20", "", 0)
			if page.Head != 100 || accountPages != 1 || len(nodes) < 3 {
				t.Fatalf("lost snapshot or reloaded index: %+v %v %d", page, nodes, accountPages)
			}
			if fork {
				if err == nil || page.Done || len(page.Transfers) > 0 {
					t.Fatalf("accepted inconsistent block: %+v, %v", page, err)
				}
				return
			}
			if err != nil || !page.Done || receipts != 1 || len(page.Transfers) != 1 || page.Transfers[0].EventID != "log:3" || page.Transfers[0].TxID != hash {
				t.Fatalf("did not recover independently verified receipt: %+v %v", page, err)
			}
		})
	}
}
