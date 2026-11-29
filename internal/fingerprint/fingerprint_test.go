package fingerprint

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/d3xm0s/chainhound/internal/chains"
)

func TestBuildKeepsDatedSampleAndReportsUnavailableTransaction(t *testing.T) {
	const wallet = "So11111111111111111111111111111111111111112"
	const sender = "11111111111111111111111111111111"
	rpc := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var call struct {
			Method string
			Params []json.RawMessage
		}
		if err := json.NewDecoder(r.Body).Decode(&call); err != nil {
			t.Errorf("invalid JSON-RPC request: %v", err)
			http.Error(w, "invalid request", http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch call.Method {
		case "getSignaturesForAddress":
			io.WriteString(w, `{"id":1,"result":[{"signature":"first","blockTime":1700000000},{"signature":"missing"}]}`)
		case "getTransaction":
			var signature string
			if len(call.Params) == 0 || json.Unmarshal(call.Params[0], &signature) != nil || signature != "first" && signature != "missing" {
				t.Errorf("unexpected transaction request %s", call.Params)
				http.Error(w, "invalid signature", http.StatusBadRequest)
				return
			}
			if signature == "missing" {
				http.Error(w, "unavailable", http.StatusServiceUnavailable)
				return
			}
			fmt.Fprintf(w, `{"id":1,"result":{"meta":{},"transaction":{"signatures":["first"],"message":{"instructions":[
				{"programId":"11111111111111111111111111111111","parsed":{"type":"transfer","info":{"source":%q,"destination":%q,"lamports":546}}}
			]}}}}`, sender, wallet)
		default:
			t.Errorf("unexpected RPC method %s", call.Method)
			http.Error(w, "unknown method", http.StatusBadRequest)
		}
	}))
	t.Cleanup(rpc.Close)
	t.Setenv("CHAINHOUND_SOLANA_RPC", rpc.URL)
	print, err := Build(wallet)
	if err != nil || print == nil || print.DatedTxCount != 1 || print.Coverage.Succeeded != 2 || print.Coverage.Failed != 1 {
		t.Fatalf("expected a fingerprint with partial history, got %+v, %v", print, err)
	}
	if got := print.DatedTransactions[0]; got.TxID != "first" || got.Timestamp != 1700000000 {
		t.Fatalf("wrong dated transaction %+v", got)
	}
}

func TestCompareReportsInsufficientHistory(t *testing.T) {
	complete := buildPrint("wallet", "bitcoin", sampleTransfers("bitcoin", "BTC", 1))
	sparseTransfers := sampleTransfers("bitcoin", "BTC", 1)[:9]
	undatedTransfers := sampleTransfers("bitcoin", "BTC", 1)
	for i := range undatedTransfers {
		undatedTransfers[i].Timestamp = 0
	}
	singleDayTransfers := sampleTransfers("bitcoin", "BTC", 1)
	for i := range singleDayTransfers {
		singleDayTransfers[i].Timestamp = singleDayTransfers[0].Timestamp
	}

	for name, transfers := range map[string][]chains.Transfer{
		"empty":      nil,
		"sparse":     sparseTransfers,
		"undated":    undatedTransfers,
		"single-day": singleDayTransfers,
	} {
		t.Run(name, func(t *testing.T) {
			print := buildPrint("wallet", "bitcoin", transfers)
			cmp := Compare(complete, print)
			if cmp.Similarity != nil || !strings.Contains(cmp.Verdict, "insufficient history") || print.EntityClass != "unknown" {
				t.Fatalf("expected insufficient history, got %+v and class %q", cmp, print.EntityClass)
			}
			payload, err := json.Marshal(cmp)
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(string(payload), `"similarity":null`) {
				t.Errorf("comparison should encode missing score as null, got %s", payload)
			}
			if (len(transfers) == 0 || name == "undated") && print.PeakHourUTC != nil {
				t.Error("undated fingerprint should not claim a peak hour")
			}
		})
	}
}

func TestCompareIgnoresAmountsAcrossAssets(t *testing.T) {
	btc := buildPrint("wallet", "bitcoin", sampleTransfers("bitcoin", "BTC", 0.0001))
	sol := buildPrint("wallet", "solana", sampleTransfers("solana", "SOL", 100000))
	cmp := Compare(btc, sol)
	if cmp.Similarity == nil || *cmp.Similarity != 100 || cmp.Verdict != "high behavioral similarity" {
		t.Fatalf("expected matching patterns across assets, got %+v", cmp)
	}
}

func TestBuildPrintScopesTransactionsAndPreservesPeerCase(t *testing.T) {
	bitcoin := sampleTransfers("bitcoin", "BTC", 1)[0]
	repeated := bitcoin
	repeated.To = "Peer"
	solana := bitcoin
	solana.Chain = "solana"
	solana.Asset = "SOL"
	unrelated := bitcoin
	unrelated.TxID = "unrelated"
	unrelated.From = "other"

	p := buildPrint("wallet", "bitcoin", []chains.Transfer{bitcoin, repeated, solana, unrelated})
	if p.TxCount != 2 || p.DatedTxCount != 2 || p.UniquePeers != 3 || p.MaxPerDay != 2 {
		t.Fatalf("expected two dated network transactions with three peers, got %+v", p)
	}
	if p.AvgAmount != nil {
		t.Errorf("mixed assets should not have a combined average, got %v", *p.AvgAmount)
	}
}

func sampleTransfers(chain, asset string, amount float64) []chains.Transfer {
	start := time.Date(2026, time.January, 1, 12, 0, 0, 0, time.UTC)
	transfers := make([]chains.Transfer, 10)
	for i := range transfers {
		transfers[i] = chains.Transfer{
			TxID:      fmt.Sprintf("tx-%d", i),
			Chain:     chain,
			From:      "wallet",
			To:        "peer",
			Amount:    amount,
			Asset:     asset,
			Timestamp: start.AddDate(0, 0, i%3).Unix(),
		}
	}
	return transfers
}

func TestUndatedTransferCountsTowardsPeerAndAmountMetrics(t *testing.T) {
	rows := []chains.Transfer{
		{Chain: "ethereum", From: "alice", To: "wallet", TxID: "one", AssetID: "native", Amount: 2, Timestamp: 1700000000},
		{Chain: "ethereum", From: "wallet", To: "bob", TxID: "two", AssetID: "native", Amount: 8},
	}
	fp := buildPrint("wallet", "ethereum", rows)
	if fp.TxCount != 2 || fp.DatedTxCount != 1 || fp.ActiveDays != 1 || fp.UniquePeers != 2 || fp.InOutRatio != 1 || fp.AvgAmount == nil || *fp.AvgAmount != 5 {
		t.Fatalf("unexpected fingerprint %+v", fp)
	}
}

func TestHourlyTransactionsMatchHistogram(t *testing.T) {
	midnight := time.Date(2026, 11, 27, 0, 0, 0, 0, time.UTC).Unix()
	rows := []chains.Transfer{
		{Chain: "ethereum", From: "source", To: "wallet", TxID: "shared"},
		{Chain: "ethereum", From: "wallet", To: "peer", TxID: "shared", Timestamp: midnight - 1},
		{Chain: "ethereum", From: "wallet", To: "other", TxID: "shared", Timestamp: midnight},
		{Chain: "base", From: "wallet", To: "wallet", TxID: "shared", Timestamp: midnight},
		{Chain: "ethereum", From: "source", To: "wallet", TxID: "undated"},
		{Chain: "ethereum", From: "source", To: "peer", TxID: "unrelated", Timestamp: midnight},
		{Chain: "ethereum", From: "wallet", To: "peer", Timestamp: midnight},
	}
	fp := buildPrint("wallet", "evm", rows)
	datedIncoming := rows[0]
	datedIncoming.Timestamp = midnight - 1
	want := []DatedTransaction{
		{Chain: "ethereum", TxID: "shared", Timestamp: midnight - 1, Transfers: []chains.Transfer{datedIncoming, rows[1], rows[2]}},
		{Chain: "base", TxID: "shared", Timestamp: midnight, Transfers: []chains.Transfer{rows[3]}},
	}
	if !reflect.DeepEqual(fp.DatedTransactions, want) || fp.DatedTxCount != len(want) || fp.TxCount != 3 {
		t.Fatalf("unexpected transaction sample: %+v", fp)
	}
	var hours [24]int
	for _, row := range fp.DatedTransactions {
		hours[time.Unix(row.Timestamp, 0).UTC().Hour()]++
	}
	if fp.Hours != hours || hours[23] != 1 || hours[0] != 1 {
		t.Fatalf("hour buckets %+v and sample buckets %+v disagree", fp.Hours, hours)
	}
	cmp := Compare(fp, fp)
	if cmp.A.DatedTransactions != nil || cmp.B.DatedTransactions != nil || !reflect.DeepEqual(fp.DatedTransactions, want) {
		t.Fatal("comparison should retain aggregate counts and leave the standalone sample intact")
	}
}

func TestHourlyMovementsUseChainAndEventIdentity(t *testing.T) {
	first := chains.Transfer{Chain: "ethereum", From: "wallet", To: "peer", TxID: "a", EventID: "log:1", Asset: "T", AmountExact: "0.000000000000000001"}
	duplicate := first
	duplicate.Timestamp = 1700000000
	second := duplicate
	second.EventID = "log:2"
	otherChain := duplicate
	otherChain.Chain = "base"
	unindexed := duplicate
	unindexed.EventID = ""
	p := buildPrint("wallet", "evm", []chains.Transfer{first, duplicate, second, otherChain, unindexed, unindexed})
	if p.DatedTxCount != 2 || p.TxCount != 2 {
		t.Fatalf("unexpected transaction counts: %+v", p)
	}
	want := []chains.Transfer{duplicate, second, unindexed, unindexed}
	if !reflect.DeepEqual(p.DatedTransactions[0].Transfers, want) || !reflect.DeepEqual(p.DatedTransactions[1].Transfers, []chains.Transfer{otherChain}) {
		t.Fatalf("unexpected movements: %+v", p.DatedTransactions)
	}
}

func TestFingerprintEncodesEmptyHourlySampleAsArray(t *testing.T) {
	payload, err := json.Marshal(buildPrint("wallet", "evm", nil))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(payload), `"dated_transactions":[]`) {
		t.Fatalf("expected empty array, got %s", payload)
	}
}
