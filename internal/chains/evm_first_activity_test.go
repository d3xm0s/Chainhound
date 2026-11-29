package chains

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"strings"
	"sync"
	"testing"
)

func TestFirstActivityLive(t *testing.T) {
	addr := CanonicalAddress(os.Getenv("CHAINHOUND_FIRST_LIVE"))
	if addr == "" {
		t.Skip("set CHAINHOUND_FIRST_LIVE to a public EVM address to test external sources")
	}
	if !reEVM.MatchString(addr) {
		t.Fatal("CHAINHOUND_FIRST_LIVE expects a valid EVM address")
	}
	var wg sync.WaitGroup
	for _, n := range NewEVM().Networks {
		wg.Add(1)
		go func(chain string) {
			defer wg.Done()
			data, err := ReadEVMFirstActivity(context.Background(), chain, addr)
			if err != nil {
				t.Error(err)
				return
			}
			if data.Head == 0 || data.Incoming.State == "unavailable" || data.Outgoing.State == "unavailable" {
				t.Errorf("%s: no verified range: %+v", chain, data)
			}
			for _, s := range []FirstActivitySearch{data.Incoming, data.Outgoing} {
				if s.State == "found" && (s.Event == nil || s.Event.Timestamp <= 0 || s.Event.Chain != chain || !validIndexedHash(s.Event.TxID) || s.Event.Block > data.Head) {
					t.Errorf("%s: inconsistent first occurrence: %+v", chain, s)
				}
			}
			out, err := json.Marshal(data)
			if err != nil {
				t.Error(err)
				return
			}
			t.Log(string(out))
		}(n.Name)
	}
	wg.Wait()
}

func TestFirstActivityEnvelopeIncludesFailedZeroValueCallsButNotSystemDeposits(t *testing.T) {
	addr, peer := "0x"+strings.Repeat("1", 40), "0x"+strings.Repeat("2", 40)
	hash, blockHash := fmt.Sprintf("0x%064x", 31), fmt.Sprintf("0x%064x", 66)
	row := ledgerHistoryRow{BlockNumber: "7", TransactionIndex: "2", Hash: hash, BlockHash: blockHash, TimeStamp: "1700000000", From: addr, To: peer, Value: "0"}
	for _, tc := range []struct {
		name, kind, status, target, signature string
		creation, skip, fail                  bool
	}{
		{"failed", "0x2", "0x0", peer, "0x1", false, false, false},
		{"delegation", "0x4", "0x1", addr, "0x1", false, false, false},
		{"creation", "0x2", "0x1", "", "0x1", true, false, false},
		{"deposit", "0x7e", "0x1", peer, "0x0", false, true, false},
		{"missing signature", "0x2", "0x1", peer, "0x0", false, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := row
			r.To = tc.target
			setPortalFixture(t, func(req *http.Request) (int, string) {
				var q struct{ Method string }
				if err := json.NewDecoder(req.Body).Decode(&q); err != nil {
					t.Fatal(err)
				}
				var result map[string]string
				switch q.Method {
				case "eth_getTransactionByHash":
					result = map[string]string{"hash": hash, "blockHash": blockHash, "blockNumber": "0x7", "transactionIndex": "0x2", "from": addr, "to": tc.target, "type": tc.kind, "r": tc.signature, "s": tc.signature, "value": "0x0"}
				case "eth_getBlockByNumber":
					result = map[string]string{"hash": blockHash, "number": "0x7", "timestamp": "0x6553f100"}
				case "eth_getTransactionReceipt":
					result = map[string]string{"blockHash": blockHash, "transactionHash": hash, "status": tc.status, "contractAddress": peer}
				default:
					t.Fatalf("unexpected RPC %s", q.Method)
				}
				b, _ := json.Marshal(result)
				return 200, fmt.Sprintf(`{"id":1,"result":%s}`, b)
			})
			n := evmNetwork{Name: "base", ChainID: 8453, Native: "ETH", RPC: "http://rpc.test"}
			got, err := firstEnvelope(indexedRPC(context.Background(), n), n, r, 7, 2, 1700000000)
			if tc.fail {
				if err == nil {
					t.Fatal("missing failure")
				}
				return
			}
			if err != nil || (got == nil) != tc.skip {
				t.Fatalf("got %+v, err %v", got, err)
			}
			if got != nil && (got.TxID != hash || got.AmountExact != "0" || got.EventID != "" || got.ContractCreation != tc.creation || tc.status == "0x0" && got.Status != "failed") {
				t.Fatalf("%+v", got)
			}
			if tc.creation && (got.To != "" || got.CreatedContract != peer) {
				t.Fatalf("invented target or missing created address: %+v", got)
			}
		})
	}
}

func TestFirstActivityFundingUsesPrefixCoverageAcrossFeeds(t *testing.T) {
	e := &FirstActivityEvent{Block: 10, TxIndex: 7}
	found := FirstActivitySearch{State: "found", ToBlock: 10, Event: e}
	empty := FirstActivitySearch{State: "empty", ToBlock: 20}
	for _, tc := range []struct {
		feed  FirstActivitySearch
		state string
	}{
		{FirstActivitySearch{State: "partial", ToBlock: 8, Reason: "gap"}, "partial"},
		{FirstActivitySearch{State: "partial", ToBlock: 11, Reason: "later gap"}, "found"},
		{FirstActivitySearch{State: "unavailable", Reason: "timeout"}, "partial"},
		{empty, "found"},
	} {
		got := earliestFunding(20, empty, tc.feed, found)
		if got.State != tc.state || got.Event != e {
			t.Fatalf("%+v", got)
		}
	}
	if x := earliestFunding(20, empty, empty, empty); x.State != "empty" || x.Event != nil || x.ToBlock != 20 {
		t.Fatal(x)
	}
}

func TestFirstActivityTraceRejectsRevertedAncestorAndValidatesBlock(t *testing.T) {
	addr, peer := "0x"+strings.Repeat("1", 40), "0x"+strings.Repeat("2", 40)
	tx, block := fmt.Sprintf("0x%064x", 1), fmt.Sprintf("0x%064x", 2)
	frame := func(path []int, to, value, failed string) firstTraceFrame {
		f := firstTraceFrame{Type: "call", Error: failed, TransactionHash: tx, BlockHash: block, TraceAddress: path}
		f.Action.CallType = "call"
		f.Action.From = peer
		f.Action.To = to
		f.Action.Value = value
		return f
	}
	e := &FirstActivityEvent{Transfer: Transfer{Chain: "base", TxID: tx, Timestamp: 1000, Asset: "ETH", AssetID: "native"}, blockHash: block, Block: 7, TxIndex: 1}
	frames := []firstTraceFrame{frame([]int{}, peer, "0x0", ""), frame([]int{0}, peer, "0x0", "Reverted"), frame([]int{0, 0}, addr, "0x12", ""), frame([]int{1}, addr, "0xf", "")}
	got, err := firstTraceIncoming(frames, addr, e, ledgerHistoryRow{From: peer, Value: "15"})
	if err != nil || got == nil || got.AmountExact != "0.000000000000000015" || got.EventID != "trace:3" {
		t.Fatalf("%+v %v", got, err)
	}
	frames[1].BlockHash = fmt.Sprintf("0x%064x", 3)
	if _, err := firstTraceIncoming(frames, addr, e, ledgerHistoryRow{From: peer, Value: "15"}); err == nil {
		t.Fatal("accepted changed block")
	}
}

func TestFirstActivityArbitrumMatchesBothSidesOfTraceCredit(t *testing.T) {
	addr, peer := "0x"+strings.Repeat("1", 40), "0x"+strings.Repeat("2", 40)
	hash := fmt.Sprintf("0x%064x", 123)
	const module = arbitrumTraceModule
	payload := fmt.Sprintf(`{"context":{"code":200},"data":{"transaction":{"transaction":"%s","block":7,"time":"2026-11-10T07:51:09Z","events":{"%s":2}},"events":{"%s":[{"sort_key":4,"address":"%s","effect":"-167119241800","currency":"ethereum","failed":false},{"sort_key":5,"address":"%s","effect":"+167119241800","currency":"ethereum","failed":false}]}}}`, hash, module, module, peer, addr)
	parent := &FirstActivityEvent{Transfer: Transfer{TxID: hash, Chain: "arbitrum", Timestamp: 1794297069, Asset: "ETH", AssetID: "native"}, Block: 7, TxIndex: 1}
	r := ledgerHistoryRow{From: peer, Value: "167119241800"}
	var reply firstTraceLedger
	if err := json.Unmarshal([]byte(payload), &reply); err != nil {
		t.Fatal(err)
	}
	got, err := reply.funding(addr, r, parent)
	if err != nil || got == nil || got.AmountExact != "0.0000001671192418" || got.To != addr || got.From != peer || got.EventID != "3xpl:arbitrum-one-trace:5" {
		t.Fatalf("%+v, %v", got, err)
	}
	reply.Data.Events[module][0].Effect = "-10"
	if _, err := reply.funding(addr, r, parent); err == nil {
		t.Fatal("accepted unpaired trace debit")
	}
}

func TestFirstActivityRejectsNonAscendingIndexPage(t *testing.T) {
	row := ledgerHistoryRow{BlockNumber: "2", TransactionIndex: "3", TimeStamp: "1700000000", Hash: fmt.Sprintf("0x%064x", 1), BlockHash: fmt.Sprintf("0x%064x", 2), From: portalTestAddress, To: portalTestAddress, Value: "0"}
	older := row
	older.BlockNumber = "1"
	setPortalFixture(t, func(req *http.Request) (int, string) {
		q := req.URL.Query()
		if q.Get("sort") != "asc" || q.Get("startblock") != "0" || q.Get("endblock") != "20" {
			t.Fatal(q)
		}
		b, _ := json.Marshal([]ledgerHistoryRow{row, older})
		return 200, fmt.Sprintf(`{"status":"1","message":"OK","result":%s}`, b)
	})
	in, out := firstActivityFeed(context.Background(), evmNetwork{Name: "base", ChainID: 8453}, portalTestAddress, "native", 20)
	if in.State != "unavailable" || out.State != "unavailable" || out.Event != nil {
		t.Fatalf("%+v %+v", in, out)
	}
}

func TestFirstActivityBaseTraceFallsBackAfter408(t *testing.T) {
	addr, peer := "0x"+strings.Repeat("1", 40), "0x"+strings.Repeat("2", 40)
	hash, blockHash := fmt.Sprintf("0x%064x", 31), fmt.Sprintf("0x%064x", 66)
	calls := map[string]int{}
	f := firstTraceFrame{Type: "call", TraceAddress: []int{}, TransactionHash: hash, BlockHash: blockHash}
	f.Action.CallType = "call"
	f.Action.From = peer
	f.Action.To = peer
	f.Action.Value = "0x0"
	child := f
	child.TraceAddress = []int{0}
	child.Action.To = addr
	child.Action.Value = "0x11"
	setPortalFixture(t, func(r *http.Request) (int, string) {
		var q struct{ Method string }
		json.NewDecoder(r.Body).Decode(&q)
		key := r.URL.Host + " " + q.Method
		calls[key]++
		if q.Method == "eth_chainId" {
			return 200, `{"id":1,"result":"0x2105"}`
		}
		switch key {
		case "base.drpc.org trace_transaction":
			return 408, "timeout"
		case "base-mainnet.gateway.tatum.io trace_transaction":
			draw, _ := json.Marshal([]firstTraceFrame{f, child})
			return 200, fmt.Sprintf(`{"id":1,"result":%s}`, draw)
		default:
			t.Fatalf("unexpected RPC %s", key)
			return 500, ""
		}
	})
	e := &FirstActivityEvent{Transfer: Transfer{TxID: hash, Chain: "base", Timestamp: 1700000000, AssetID: "native", Asset: "ETH"}, Block: 4, TxIndex: 2, Status: "success", blockHash: blockHash}
	row := ledgerHistoryRow{From: peer, To: addr, Value: "17", IsError: "0", Hash: hash}
	got, err := firstInternal(context.Background(), evmNetwork{ChainID: 8453, Name: "base"}, addr, row, e)
	if err != nil || got == nil || got.EventID != "trace:1" || got.AmountExact != "0.000000000000000017" || !strings.Contains(got.Verification, "tatum.io") {
		t.Fatalf("%+v %v", got, err)
	}
	if len(calls) != 4 {
		t.Fatal(calls)
	}
	for _, n := range calls {
		if n != 1 {
			t.Fatal("duplicated RPC", calls)
		}
	}
}
