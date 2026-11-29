package chains

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
)

func TestBlockbookPageVerifiesRequestedRange(t *testing.T) {
	blockHash := "0x" + strings.Repeat("b", 64)
	txHash := "0x" + strings.Repeat("c", 64)
	for _, test := range []struct {
		scenario string
		ok       bool
		events   int
	}{
		{"native and token", true, 2}, {"empty index", true, 0},
		{"wrong index hash", false, 0}, {"out of range candidate", false, 0},
		{"missing page", false, 0}, {"partial page", false, 0}, {"no receipts", false, 0},
	} {
		t.Run(test.scenario, func(t *testing.T) {
			net := evmNetwork{Name: "base", Native: "ETH", ChainID: 8453, RPC: "https://blockbook-rpc.test"}
			setPortalFixture(t, func(r *http.Request) (int, string) {
				if r.URL.Host == "base.trezor.io" {
					switch r.URL.Path {
					case "/api/v2/block-index/12":
						hash := blockHash
						if test.scenario == "wrong index hash" {
							hash = "0x" + strings.Repeat("1", 64)
						}
						return 200, fmt.Sprintf(`{"blockHash":%q}`, hash)
					case "/api/v2/address/" + portalTestAddress:
						q := r.URL.Query()
						if q.Get("to") != "12" || q.Get("from") != "5" || q.Get("details") != "txids" || q.Get("page") != "1" {
							t.Fatal(q)
						}
						ids := fmt.Sprintf("[%q]", txHash)
						if test.scenario == "empty index" {
							ids = "[]"
						}
						page, pages := 1, 1
						if test.scenario == "missing page" {
							page = 2
						}
						if test.scenario == "partial page" {
							pages = 2
						}
						return 200, fmt.Sprintf(`{"page":%d,"totalPages":%d,"itemsOnPage":64,"address":%q,"txs":7,"txids":%s}`, page, pages, portalTestAddress, ids)
					}
				}
				var rpc struct{ Method string }
				if err := json.NewDecoder(r.Body).Decode(&rpc); err != nil {
					t.Fatal(err)
				}
				var result string
				switch rpc.Method {
				case "eth_chainId":
					result = `"0x2105"`
				case "eth_getBlockByNumber":
					result = fmt.Sprintf(`{"hash":%q,"number":"0xc","timestamp":"0x67890123"}`, blockHash)
				case "eth_getTransactionByHash":
					number := "0xc"
					if test.scenario == "out of range candidate" {
						number = "0xd"
					}
					result = fmt.Sprintf(`{"hash":%q,"from":%q,"to":%q,"value":"0x123","transactionIndex":"0x2","blockNumber":%q,"blockHash":%q}`, txHash, portalTestAddress, portalTestPeer, number, blockHash)
				case "eth_getTransactionReceipt":
					logs := fmt.Sprintf(`[{"transactionHash":%q,"blockHash":%q,"blockNumber":"0xc","logIndex":"0x3","address":%q,"topics":[%q,%q,%q],"data":"0x%064x"}]`, txHash, blockHash, portalTestContract, portalTransferTopic, portalAddressTopic(portalTestPeer), portalAddressTopic(portalTestAddress), 65535)
					if test.scenario == "no receipts" {
						logs = "null"
					}
					result = fmt.Sprintf(`{"transactionHash":%q,"blockHash":%q,"status":"0x1","logs":%s}`, txHash, blockHash, logs)
				default:
					t.Fatalf("unexpected request %s %s", r.URL, rpc.Method)
				}
				return 200, fmt.Sprintf(`{"jsonrpc":"2.0","id":1,"result":%s}`, result)
			})
			rows, last, err := blockbookPage(context.Background(), portalTestAddress, net, 5, 12)
			if (err == nil) != test.ok || len(rows) != test.events || (test.ok && last != 12) || (!test.ok && last != 4) {
				t.Fatalf("rows=%v cursor=%d err=%v", rows, last, err)
			}
			if len(rows) == 2 && (rows[0].transfer.EventID != "native" || rows[0].value.Int64() != 0x123 || rows[1].transfer.EventID != "log:3" || rows[1].value.Int64() != 65535) {
				t.Fatalf("incorrect transfer identity or value: %+v", rows)
			}
		})
	}
}
