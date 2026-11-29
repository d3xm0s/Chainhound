package chains

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestBlockbookIncomingRateLimit(t *testing.T) {
	for _, tc := range []struct {
		name   string
		budget time.Duration
		want   int
	}{{"retry within budget", 5 * time.Second, 2}, {"preserve fallback time", time.Second, 1}} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			setPortalFixture(t, func(*http.Request) (int, string) {
				calls++
				if calls == 1 {
					return http.StatusTooManyRequests, ""
				}
				return http.StatusOK, `{"page":1}`
			})
			ctx, stop := context.WithTimeout(context.Background(), tc.budget)
			defer stop()
			var response struct{ Page int }
			err := blockbookIncomingJSON(ctx, "https://blockbook.test", &response)
			if calls != tc.want || (tc.want == 2 && (err != nil || response.Page != 1)) || (tc.want == 1 && err == nil) {
				t.Fatal(calls, response, err)
			}
		})
	}
}

func TestRiskNativeCrossesAccountWindowsAndVerifiesOnlyEarlierReceipts(t *testing.T) {
	n := evmNetwork{Name: "bsc", ChainID: 56, Native: "BNB", RPC: "https://rpc.test"}
	hash := func(i int) string { return fmt.Sprintf("0x%064x", i) }
	const head = 3000
	var rows []ledgerHistoryRow
	for i := 0; i < 2010; i++ {
		h := head - i
		from, to, val := portalTestAddress, portalTestPeer, "0"
		if i >= 2000 {
			from, to, val = to, from, "1000000000000000000"
		}
		rows = append(rows, ledgerHistoryRow{Hash: hash(h), BlockHash: hash(h + 10000), BlockNumber: strconv.Itoa(h), TimeStamp: strconv.Itoa(h), TransactionIndex: "1", From: from, To: to, Value: val, IsError: "0"})
	}
	setPortalFixture(t, func(req *http.Request) (int, string) {
		if req.Method == "GET" {
			q := req.URL.Query()
			hi, _ := strconv.Atoi(q.Get("endblock"))
			p, _ := strconv.Atoi(q.Get("page"))
			size, _ := strconv.Atoi(q.Get("offset"))
			if q.Get("sort") != "desc" || q.Get("address") != portalTestAddress || q.Get("startblock") != "0" {
				t.Fatal(q)
			}
			var raw []ledgerHistoryRow
			for _, row := range rows {
				b, _ := strconv.Atoi(row.BlockNumber)
				if b <= hi {
					raw = append(raw, row)
				}
			}
			start := min(len(raw), (p-1)*size)
			b, _ := json.Marshal(append([]ledgerHistoryRow{}, raw[start:min(len(raw), start+size)]...))
			return 200, fmt.Sprintf(`{"status":"1","message":"OK","result":%s}`, b)
		}
		var call struct {
			Method string
			Params []json.RawMessage
		}
		if err := json.NewDecoder(req.Body).Decode(&call); err != nil {
			t.Fatal(err)
		}
		var result any
		switch call.Method {
		case "eth_chainId":
			result = "0x38"
		case "eth_getBlockByNumber":
			result = map[string]string{"number": "0xbb8", "hash": hash(head + 10000), "timestamp": "0xbb8"}
		case "eth_getTransactionReceipt":
			var id string
			_ = json.Unmarshal(call.Params[0], &id)
			var h int
			for _, x := range []int{1000, 999, 998} {
				if id == hash(x) {
					h = x
				}
			}
			if h == 0 {
				t.Fatal("verified an outgoing or unnecessary receipt", id)
			}
			result = map[string]string{"transactionHash": id, "blockHash": hash(h + 10000), "status": "0x1", "transactionIndex": "0x1"}
		default:
			t.Fatal(call.Method)
		}
		b, _ := json.Marshal(result)
		return 200, fmt.Sprintf(`{"jsonrpc":"2.0","id":1,"result":%s}`, b)
	})
	got, e := riskNativeIncoming(context.Background(), n, portalTestAddress, head, head, 3)
	if e != nil || len(got) != 3 || got[0].TxID != hash(1000) || got[2].TxID != hash(998) {
		t.Fatal(got, e)
	}
}

func TestRiskNativeSideFilterRejectsMismatchedReceipt(t *testing.T) {
	n := evmNetwork{Name: "base", ChainID: 8453, Native: "ETH", RPC: "https://rpc.test"}
	headHash := "0x" + strings.Repeat("a", 64)
	otherHash := "0x" + strings.Repeat("b", 64)
	tx := "0x" + strings.Repeat("c", 64)
	for _, status := range []string{"0x0", "0x1"} {
		t.Run(status, func(t *testing.T) {
			setPortalFixture(t, func(req *http.Request) (int, string) {
				if req.URL.Host != "rpc.test" {
					if strings.Contains(req.URL.Path, "block-index") {
						return 200, fmt.Sprintf(`{"blockHash":%q}`, headHash)
					}
					q := req.URL.Query()
					if q.Get("filter") != "outputs" || q.Get("to") != "42" || q.Get("from") != "0" || q.Get("details") != "txslight" {
						t.Fatal(q)
					}
					page := fmt.Sprintf(`{"page":1,"totalPages":1,"itemsOnPage":64,"address":%q,"txs":50222,"transactions":[{"txid":%q,"blockHash":%q,"blockHeight":40,"blockTime":99,"vin":[{"addresses":[%q]}],"vout":[{"addresses":[%q],"value":"1000000000000000000"}],"ethereumSpecific":{"status":1}}]}`, portalTestAddress, tx, otherHash, portalTestPeer, portalTestAddress)
					return 200, page
				}
				var call struct{ Method string }
				if e := json.NewDecoder(req.Body).Decode(&call); e != nil {
					t.Fatal(e)
				}
				result := `"0x2105"`
				switch call.Method {
				case "eth_getBlockByNumber":
					result = fmt.Sprintf(`{"number":"0x2a","timestamp":"0x64","hash":%q}`, headHash)
				case "eth_getTransactionReceipt":
					result = fmt.Sprintf(`{"transactionHash":%q,"blockHash":%q,"transactionIndex":"0x5","status":%q}`, tx, otherHash, status)
				}
				return 200, fmt.Sprintf(`{"id":1,"result":%s}`, result)
			})
			rows, err := riskNativeIncoming(context.Background(), n, portalTestAddress, 42, 100, 60)
			if status == "0x0" && (err == nil || len(rows) > 0) {
				t.Fatal(rows, err)
			}
			if status == "0x1" && (err != nil || len(rows) != 1 || rows[0].AmountExact != "1") {
				t.Fatal(rows, err)
			}
		})
	}
}
