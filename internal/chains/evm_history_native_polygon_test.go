package chains

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"testing"
)

func TestPolygonNativeHistoryRequiresBothEmptyDirectionFilters(t *testing.T) {
	for _, tc := range []string{"empty", "outgoing", "incoming", "rejected", "null result", "uncalibrated recipient", "wrong receipt", "mixed page"} {
		t.Run(tc, func(t *testing.T) {
			n := evmNetwork{Name: "polygon", ChainID: 137, Native: "POL", RPC: "https://rpc.test"}
			hash := func(n int) string { return fmt.Sprintf("0x%064x", n) }
			control := evmRPCLog{Address: polygonNativeSystem, Topics: []string{polygonNativeTransfer, portalAddressTopic(polygonNativeSystem), portalAddressTopic(portalTestContract), portalAddressTopic(portalTestPeer)}, Data: fmt.Sprintf("0x%064x%s", 1, strings.Repeat("0", 256)), BlockNumber: "0x3", BlockHash: hash(3), TxHash: hash(3000), LogIndex: "0x"}
			queries := 0
			setPortalFixture(t, func(req *http.Request) (int, string) {
				encode := func(v any) string {
					data, err := json.Marshal(v)
					if err != nil {
						t.Fatal(err)
					}
					return string(data)
				}
				if req.Method == http.MethodGet {
					q := req.URL.Query()
					switch q.Get("action") {
					case "getblockreward":
						return 200, fmt.Sprintf(`{"status":"1","message":"OK","result":{"blockNumber":%q,"timeStamp":"1000"}}`, q.Get("blockno"))
					case "txlist":
						top, _ := strconv.Atoi(q.Get("endblock"))
						size := 500
						if top == 2 {
							size = 1
						}
						rows := make([]ledgerHistoryRow, 0, size)
						for i := 0; i < size; i++ {
							rows = append(rows, ledgerHistoryRow{BlockNumber: strconv.Itoa(top - i), BlockHash: hash(top - i), Hash: hash(top - i + 1001), TimeStamp: "1000", TransactionIndex: "0", From: portalTestPeer, To: portalTestAddress, IsError: "0", Value: "0"})
						}
						if top == 2 || tc == "mixed page" {
							rows[0].Value = "17"
						}
						return 200, `{"status":"1","message":"OK","result":` + encode(rows) + "}"
					case "getLogs":
						queries++
						if q.Get("address") != polygonNativeSystem || q.Get("topic0") != polygonNativeTransfer || q.Get("offset") != "1" || q.Get("page") != "1" {
							t.Fatalf("wrong predicate: %v", q)
						}
						yes := `{"status":"1","message":"OK","result":` + encode([]evmRPCLog{control}) + "}"
						empty := `{"status":"0","message":"No records found","result":[]}`
						if q.Get("fromBlock") == "0" {
							return 200, yes
						}
						pos := 2
						if q.Get("topic3") != "" {
							pos = 3
						}
						if q.Get(fmt.Sprintf("topic0_%d_opr", pos)) != "and" || q.Get("fromBlock") != "3" {
							t.Fatal(q)
						}
						topic := q.Get(fmt.Sprintf("topic%d", pos))
						if q.Get("toBlock") == "3" && topic == control.Topics[pos] {
							if tc == "uncalibrated recipient" && pos == 3 {
								return 200, empty
							}
							return 200, yes
						}
						if topic != portalAddressTopic(portalTestAddress) || q.Get("toBlock") != "1000" {
							t.Fatal(q)
						}
						if tc == "outgoing" && pos == 2 || tc == "incoming" && pos == 3 {
							return 200, yes
						}
						if tc == "rejected" {
							return 200, `{"status":"0","message":"NOTOK","result":[]}`
						}
						if tc == "null result" {
							return 200, `{"status":"0","message":"No records found","result":null}`
						}
						return 200, empty
					default:
						t.Fatal(q)
					}
				}
				var request struct {
					Method string
					Params []any
				}
				if err := json.NewDecoder(req.Body).Decode(&request); err != nil {
					t.Fatal(err)
				}
				var result any
				switch request.Method {
				case "eth_chainId":
					result = "0x89"
				case "eth_getBlockByNumber":
					b, e := strconv.ParseInt(request.Params[0].(string), 0, 32)
					if e != nil {
						t.Fatal(e)
					}
					result = map[string]string{"number": fmt.Sprintf("0x%x", b), "hash": hash(int(b)), "timestamp": "0x3e8"}
				case "eth_getTransactionReceipt":
					log := control
					log.LogIndex = "0x0"
					if tc == "wrong receipt" {
						log.LogIndex = "0x1"
					}
					result = evmRPCReceipt{Hash: control.TxHash, BlockHash: control.BlockHash, Status: "0x1", Logs: []evmRPCLog{log}}
				default:
					t.Fatal(request.Method)
				}
				return 200, `{"id":1,"result":` + encode(result) + "}"
			})
			read := func(high int64) EVMHistoryPage {
				page, err := readPolygonHistoryPage(context.Background(), n, portalTestAddress, "native", "txlist", "scope", 1000, hash(1000), ledgerHistoryPosition{high: high})
				if err != nil {
					t.Fatal(err)
				}
				return page
			}
			page := read(1000)
			p, err := historyPosition(page.Next, "scope", 1000, 500)
			expected := int64(501)
			if tc == "empty" {
				expected = 2
			}
			if err != nil || p.high != expected || page.Done {
				t.Fatalf("incorrect frontier %+v %+v %v", p, page, err)
			}
			if tc == "mixed page" && (queries != 0 || len(page.Transfers) != 1) {
				t.Fatalf("lost mixed page %+v queries=%d", page, queries)
			}
			if tc == "empty" {
				if queries != 5 {
					t.Fatalf("uncalibrated empty page: %d queries", queries)
				}
				early := read(p.high)
				if !early.Done || len(early.Transfers) != 1 || early.Transfers[0].AmountExact != "0.000000000000000017" {
					t.Fatalf("lost native transfer before log floor: %+v", early)
				}
			}
		})
	}
}
