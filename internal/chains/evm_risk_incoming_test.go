package chains

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestRiskTokenReadsOnlyEarlierIncomingContractLogs(t *testing.T) {
	const self = "0x1111111111111111111111111111111111111111"
	const from = "0x2222222222222222222222222222222222222222"
	const token = "0x3333333333333333333333333333333333333333"
	n := evmNetwork{Name: "ethereum", Native: "ETH", ChainID: 1, RPC: "https://rpc.test"}
	for _, name := range []string{"empty", "earlier", "archive", "reserve", "unavailable"} {
		t.Run(name, func(t *testing.T) {
			actions := map[string]int{}
			setPortalFixture(t, func(r *http.Request) (int, string) {
				if r.URL.Host == "rpc.test" {
					var call struct {
						Method string
						Params []json.RawMessage
					}
					if json.NewDecoder(r.Body).Decode(&call) != nil || call.Method != "eth_call" {
						t.Fatal("unexpected RPC", call)
					}
					if name == "archive" {
						return 200, `{"id":1,"error":{"code":-32000,"message":"historical state unavailable"}}`
					}
					if strings.Contains(string(call.Params[0]), "313ce567") {
						return 200, `{"id":1,"result":"0x0"}`
					}
					return 200, `{"id":1,"result":"0x5553444300000000000000000000000000000000000000000000000000000000"}`
				}
				q := r.URL.Query()
				action := q.Get("action")
				actions[action]++
				switch action {
				case "getblocknobytime":
					if q.Get("timestamp") != "110" || q.Get("closest") != "after" {
						t.Fatal(q)
					}
					return 200, `{"status":"1","message":"OK","result":"100"}`
				case "getblockreward":
					return 200, `{"status":"1","message":"OK","result":{"blockNumber":"100","timeStamp":"110"}}`
				case "getLogs":
					if q.Get("address") != token || q.Get("toBlock") != "100" || q.Get("topic2") != "0x"+strings.Repeat("0", 24)+self[2:] || q.Get("topic0") != evmTransferTopic {
						t.Fatal(q)
					}
					switch name {
					case "empty":
						return 200, `{"status":"0","message":"No records found","result":[]}`
					case "earlier", "archive":
						var logs []map[string]any
						for i, ts := range []string{"0x50", "0x6e"} {
							logs = append(logs, map[string]any{"blockHash": fmt.Sprintf("0x%064x", i+1), "blockNumber": "0x55", "transactionHash": fmt.Sprintf("0x%064x", i+3), "logIndex": "0x0", "timeStamp": ts, "address": token, "topics": []string{evmTransferTopic, "0x" + strings.Repeat("0", 24) + from[2:], "0x" + strings.Repeat("0", 24) + self[2:]}, "data": fmt.Sprintf("0x%064x", 8)})
						}
						b, _ := json.Marshal(logs)
						return 200, `{"status":"1","message":"OK","result":` + string(b) + `}`
					default:
						return 500, ""
					}
				case "tokentx":
					if name == "archive" {
						if q.Get("contractaddress") != token || q.Get("address") != self || q.Get("startblock") != "85" || q.Get("endblock") != "85" {
							t.Fatal(q)
						}
						row := map[string]string{"hash": fmt.Sprintf("0x%064x", 3), "blockHash": fmt.Sprintf("0x%064x", 1), "blockNumber": "85", "contractAddress": token, "from": from, "to": self, "value": "8", "tokenDecimal": "2", "tokenSymbol": "HIST"}
						b, _ := json.Marshal([]map[string]string{row})
						return 200, `{"status":"1","message":"OK","result":` + string(b) + `}`
					}
					if q.Get("contractaddress") != token || q.Get("address") != self || q.Get("endblock") != "100" {
						t.Fatal(q)
					}
					if name == "reserve" {
						return 200, `{"status":"0","message":"No transactions found","result":[]}`
					}
					return 500, ""
				}
				t.Fatalf("unrelated feed requested: %s", r.URL)
				return 0, ""
			})
			rows, c := (&EVM{Networks: []evmNetwork{n}}).IncomingTransfers(context.Background(), self, token, 110, 60)
			if c.Incomplete() != (name == "unavailable") {
				t.Fatal(c)
			}
			if (actions["tokentx"] != 0) != (name == "reserve" || name == "unavailable" || name == "archive") {
				t.Fatal(actions)
			}
			if name == "earlier" {
				if len(rows) != 1 || rows[0].EventID != "log:0" || rows[0].AmountExact != "8" || rows[0].AssetID != token || rows[0].To != self || rows[0].Timestamp != 80 {
					t.Fatal(rows)
				}
			} else if name == "archive" {
				if len(rows) != 1 || rows[0].AmountExact != "0.08" || rows[0].Asset != "HIST" {
					t.Fatal(rows)
				}
			} else if len(rows) != 0 {
				t.Fatal(rows)
			}
		})
	}
}

func TestRiskNativeEthereumReadsSignedAndInternalTransfers(t *testing.T) {
	n := evmNetwork{Name: "ethereum", Native: "ETH", ChainID: 1, RPC: "https://rpc.test"}
	const before = "1795700424"
	const block = "26499732"
	gotSigned, gotInternal := false, false
	setPortalFixture(t, func(r *http.Request) (int, string) {
		q := r.URL.Query()
		if r.URL.Host == "eth.blockscout.com" {
			if !strings.HasSuffix(r.URL.Path, "/internal-transactions") || q.Get("filter") != "to" {
				t.Fatal(r.URL)
			}
			gotInternal = true
			frame := payoutFrame(14)
			frame.BlockNumber = block
			b, _ := json.Marshal(internalPage{Items: []internalFrame{frame}})
			return 200, string(b)
		}
		switch q.Get("action") {
		case "getblocknobytime":
			return 200, `{"status":"1","message":"OK","result":"` + block + `"}`
		case "getblockreward":
			return 200, `{"status":"1","message":"OK","result":{"blockNumber":"` + block + `","timeStamp":"` + before + `"}}`
		case "txlist":
			if q.Get("address") != internalPayee || q.Get("endblock") != block {
				t.Fatal(q)
			}
			gotSigned = true
			return 200, `{"status":"1","message":"OK","result":[{"from":"0x1111111111111111111111111111111111111111","to":"` + internalPayee + `","blockNumber":"26499731","transactionIndex":"0","timeStamp":"1795700423","hash":"` + fmt.Sprintf("0x%064x", 3) + `","blockHash":"` + fmt.Sprintf("0x%064x", 4) + `","value":"10000000000000000","isError":"0","txreceipt_status":"1"}]}`
		}
		t.Fatal(r.URL)
		return 0, ""
	})
	useInternalTransport(t, httpClient.Transport)
	rows, c := (&EVM{Networks: []evmNetwork{n}}).IncomingTransfers(context.Background(), internalPayee, "native", 1795700424, 3)
	if !gotSigned || !gotInternal || c.Incomplete() || len(rows) != 2 || rows[0].AmountExact != "0.01" || rows[0].EventID != "native" || rows[1].EventID != "trace:14" {
		t.Fatal(rows, c)
	}
}

func TestRiskNativeBaseRetainsTimeForAccountReserve(t *testing.T) {
	n := evmNetwork{Name: "base", Native: "ETH", ChainID: 8453, RPC: "https://rpc.test"}
	var calledPrimary, calledReserve bool
	setPortalFixture(t, func(r *http.Request) (int, string) {
		deadline, ok := r.Context().Deadline()
		if !ok {
			t.Fatal("missing read deadline")
		}
		if r.URL.Host == "rpc.test" {
			calledPrimary = true
			if time.Until(deadline) > 19*time.Second {
				t.Fatal("primary consumed the reserve budget")
			}
			return 503, ""
		}
		switch r.URL.Query().Get("action") {
		case "getblocknobytime":
			return 200, `{"status":"1","message":"OK","result":"100"}`
		case "getblockreward":
			return 200, `{"status":"1","message":"OK","result":{"blockNumber":"100","timeStamp":"110"}}`
		case "txlist":
			calledReserve = true
			return 200, `{"status":"0","message":"No transactions found","result":[]}`
		}
		t.Fatal(r.URL)
		return 0, ""
	})
	rows, c := (&EVM{Networks: []evmNetwork{n}}).IncomingTransfers(context.Background(), internalPayee, "native", 110, 60)
	if !calledPrimary || !calledReserve || len(rows) != 0 || c.Incomplete() || len(c.Failures) != 1 || !c.Failures[0].Recovered {
		t.Fatal(rows, c)
	}
}
