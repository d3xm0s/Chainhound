package chains

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
)

func TestBlockscoutTokenFallbackRecoversOnlyACompleteFeed(t *testing.T) {
	for _, failLedger := range []bool{false, true} {
		t.Run(fmt.Sprintf("ledger fails %v", failLedger), func(t *testing.T) {
			tx, block := fmt.Sprintf("0x%064x", 1), fmt.Sprintf("0x%064x", 2)
			token := "0x" + strings.Repeat("c", 40)
			n := evmNetwork{Name: "ethereum", ChainID: 1, Native: "ETH", Host: "https://eth.test", RoutescanFallback: true}
			setPortalFixture(t, func(req *http.Request) (int, string) {
				switch req.URL.Host {
				case "eth.test":
					if strings.HasSuffix(req.URL.Path, "/transactions") {
						return 200, `{"items":[]}`
					}
					// Keep the verified primary event even if both reserve providers fail.
					return 200, fmt.Sprintf(`{"items":[{"log_index":2,"tx_hash":%q,"from":{"hash":%q},"to":{"hash":%q},"total":{"value":"1","decimals":"0"},"token":{"type":"ERC-20","address_hash":%q}},{"token":{"type":"ERC-20"}}]}`, tx, portalTestAddress, portalTestPeer, token)
				case "api.routescan.io":
					if !strings.HasSuffix(req.URL.Path, "/erc20-transfers") {
						t.Fatal("redundant routescan native read", req.URL)
					}
					return 502, ""
				case "proxyetherscan.api.live.ledger.com":
					switch req.URL.Query().Get("action") {
					case "getblockreward":
						return 200, `{"status":"1","message":"OK","result":{"blockNumber":"100","timeStamp":"500"}}`
					case "tokentx":
						if failLedger {
							return 502, ""
						}
						row := ledgerHistoryRow{BlockNumber: "100", BlockHash: block, TimeStamp: "500", TransactionIndex: "1", Hash: tx, From: portalTestAddress, To: portalTestPeer, ContractAddress: token, TokenDecimal: "0", TokenSymbol: "USD", Value: "1"}
						raw, _ := json.Marshal([]ledgerHistoryRow{row, row})
						return 200, fmt.Sprintf(`{"status":"1","message":"OK","result":%s}`, raw)
					}
					t.Fatalf("redundant or unexpected feed request %s", req.URL)
				}
				var call struct{ Method string }
				if err := json.NewDecoder(req.Body).Decode(&call); err != nil {
					t.Fatal(err)
				}
				var result any
				switch call.Method {
				case "eth_chainId":
					result = "0x1"
				case "eth_getBlockByNumber":
					result = map[string]any{"hash": block, "number": "0x64", "timestamp": "0x1f4"}
				case "eth_getTransactionReceipt":
					var logs []evmRPCLog
					for _, idx := range []string{"0x2", "0x3"} {
						logs = append(logs, evmRPCLog{Address: token, BlockNumber: "0x64", BlockHash: block, TxHash: tx, LogIndex: idx, Topics: []string{portalTransferTopic, portalAddressTopic(portalTestAddress), portalAddressTopic(portalTestPeer)}, Data: fmt.Sprintf("0x%064x", 1)})
					}
					result = evmRPCReceipt{Hash: tx, BlockHash: block, Status: "0x1", Logs: logs}
				default:
					t.Fatal(call.Method)
				}
				raw, _ := json.Marshal(result)
				return 200, fmt.Sprintf(`{"jsonrpc":"2.0","id":1,"result":%s}`, raw)
			})
			rows, c := blockscoutHistory(context.Background(), portalTestAddress, n, 25)
			if c.Incomplete() != failLedger {
				t.Fatalf("partial=%v, coverage=%+v", failLedger, c)
			}
			if failLedger {
				if len(rows) != 1 || len(c.Failures) != 3 || len(c.Samples) != 0 {
					t.Fatal(rows, c)
				}
			} else {
				if len(rows) != 2 || rows[0].EventID != "log:2" || rows[1].EventID != "log:3" || len(c.Failures) != 2 || !c.Failures[0].Recovered || !c.Failures[1].Recovered {
					t.Fatal(rows, c)
				}
			}
		})
	}
}
