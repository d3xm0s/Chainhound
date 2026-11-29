package chains

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
)

func TestLedgerRequiresCompleteAddressPagesAndMatchingBlocks(t *testing.T) {
	const start, end = 41, 45
	first := "0x" + strings.Repeat("a", 64)
	second := "0x" + strings.Repeat("b", 64)
	hash := "0x" + strings.Repeat("1", 64)
	for _, test := range []struct {
		name      string
		wantEnd   int64
		wantCount int
	}{
		{"two pages", end, 2}, {"second page fails", 41, 0},
		{"second receipt fails", 43, 1}, {"duplicate cursor", 43, 1}, {"duplicate transaction", 40, 0},
		{"wrong end hash", 40, 0}, {"missing cursor field", 40, 0},
	} {
		t.Run(test.name, func(t *testing.T) {
			net := evmNetwork{Name: "polygon", Native: "POL", ChainID: 137, RPC: "https://polygon.test"}
			setPortalFixture(t, func(req *http.Request) (int, string) {
				if req.URL.Host != "polygon.test" {
					switch req.URL.Path {
					case "/blockchain/v4/matic/block/45":
						h := hash
						if test.name == "wrong end hash" {
							h = second
						}
						return 200, fmt.Sprintf(`[{"hash":%q,"height":45}]`, h)
					case "/blockchain/v4/matic/address/" + portalTestAddress + "/txs":
						q := req.URL.Query()
						if q.Get("from_height") != "41" || q.Get("to_height") != "45" || q.Get("filtering") != "false" || q.Get("order") != "ascending" {
							t.Fatal(q)
						}
						id, token, height := first, `"next&x=1"`, 42
						if q.Get("token") != "" {
							if q.Get("token") != "next&x=1" {
								t.Fatal(q)
							}
							id, token, height = second, "null", 44
							switch test.name {
							case "second page fails":
								return 502, ""
							case "duplicate transaction":
								id = first
							case "duplicate cursor":
								token = `"next&x=1"`
							}
						}
						if test.name == "missing cursor field" {
							return 200, `{"data":[]}`
						}
						return 200, fmt.Sprintf(`{"token":%s,"data":[{"hash":%q,"block":{"height":%d}}]}`, token, id, height)
					}
					t.Fatalf("unexpected ledger path: %s", req.URL)
				}
				var call struct {
					Method string
					Params []json.RawMessage
				}
				if err := json.NewDecoder(req.Body).Decode(&call); err != nil {
					t.Fatal(err)
				}
				result := ""
				switch call.Method {
				case "eth_chainId":
					result = `"0x89"`
				case "eth_getBlockByNumber":
					result = fmt.Sprintf(`{"hash":%q,"number":%s,"timestamp":"0x123456"}`, hash, call.Params[0])
				case "eth_getTransactionByHash":
					n := 42
					if string(call.Params[0]) == fmt.Sprintf("%q", second) {
						n = 44
					}
					result = fmt.Sprintf(`{"hash":%s,"from":%q,"to":%q,"value":"0x3","blockNumber":"0x%x","blockHash":%q,"transactionIndex":"0x0"}`, call.Params[0], portalTestAddress, portalTestPeer, n, hash)
				case "eth_getTransactionReceipt":
					if test.name == "second receipt fails" && string(call.Params[0]) == fmt.Sprintf("%q", second) {
						return 502, ""
					}
					result = fmt.Sprintf(`{"transactionHash":%s,"blockHash":%q,"status":"0x1","logs":[]}`, call.Params[0], hash)
				default:
					t.Fatal(call.Method)
				}
				return 200, fmt.Sprintf(`{"jsonrpc":"2.0","id":1,"result":%s}`, result)
			})
			rows, last, err := ledgerPage(context.Background(), portalTestAddress, net, start, end)
			if last != test.wantEnd || len(rows) != test.wantCount || (err == nil) != (last == end) {
				t.Fatalf("last=%d events=%d err=%v", last, len(rows), err)
			}
		})
	}
}
