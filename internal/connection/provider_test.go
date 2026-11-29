package connection

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/d3xm0s/chainhound/internal/netx"
)

var (
	wallet     = "0x" + strings.Repeat("1", 40)
	peerWallet = "0x" + strings.Repeat("2", 40)
	contract   = "0x" + strings.Repeat("3", 40)
	hash       = "0x" + strings.Repeat("a", 64)
)

func TestDecodeEthereumHistoryEvent(t *testing.T) {
	r := historyRow{From: wallet, To: peerWallet, Hash: hash, TimeStamp: "1700000000", IsError: "0",
		ReceiptStatus: "1", Value: "97848068375700000", Type: "call", TraceID: "0_1"}
	e, ok, err := r.event("internal", wallet, 100)
	if err != nil || !ok || e.AmountExact != "0.0978480683757" || e.TxIndex != -1 || e.EventID != "trace:0_1" {
		t.Fatal(e, ok, err)
	}
	r.CallType = "delegatecall"
	if _, ok, err := r.event("internal", wallet, 100); ok || err != nil {
		t.Fatal(ok, err)
	}
	r.CallType = ""
	r.ReceiptStatus = "0"
	if _, ok, err := r.event("native", wallet, 100); ok || err != nil {
		t.Fatal(ok, err)
	}
	r.ReceiptStatus = "1"
	r.ContractAddress = contract
	r.TokenID = "0"
	r.TokenValue = "2"
	r.LogIndex = "0"
	e, ok, err = r.event("erc1155", wallet, 100)
	if err != nil || !ok || e.TokenID != "0" || e.LogIndex != 0 || e.AssetID != contract || e.AmountExact != "2" {
		t.Fatal(e, ok, err)
	}
	r.LogIndex = ""
	r.TokenID = ""
	r.ReceiptStatus = ""
	r.IsError = ""
	if _, ok, err := r.event("erc721", wallet, 100); ok || err == nil {
		t.Fatal(ok, err)
	}
	if _, ok, err := r.event("native", wallet, 100); ok || err == nil {
		t.Fatal(ok, err)
	}
	r.From = nullAddress
	if _, ok, err := r.event("erc721", peerWallet, 100); ok || err != nil {
		t.Fatal(ok, err)
	}
}

type historyTransport func(*http.Request) (*http.Response, error)

func (f historyTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestProviderReadsAllPagesAndRetainsIncompleteFeeds(t *testing.T) {
	transport := historyTransport(func(r *http.Request) (*http.Response, error) {
		q := r.URL.Query()
		if q.Get("address") != wallet || q.Get("startblock") != "100" || q.Get("endblock") != "200" || q.Get("sort") != "asc" || q.Get("offset") != "1" {
			return nil, fmt.Errorf("invalid range or address")
		}
		result := map[string]any{"status": "1", "message": "OK", "result": []historyRow{}}
		if q.Get("action") == "txlist" && q.Get("page") == "1" {
			result["result"] = []map[string]string{{"from": wallet, "to": peerWallet, "blockNumber": "123", "timeStamp": "1000", "hash": hash, "value": "1234000000000000000", "txreceipt_status": "1", "isError": "0"}}
		}
		if q.Get("action") == "tokennfttx" && q.Get("page") == "1" {
			result["result"] = []map[string]string{{"from": wallet, "to": peerWallet, "blockNumber": "199", "timeStamp": "4000", "hash": hash, "tokenID": "0", "contractAddress": contract, "transactionIndex": "3"}}
		}
		if q.Get("action") == "txlistinternal" {
			result["status"] = "2"
			result["message"] = "incomplete"
		}
		data, err := json.Marshal(result)
		if err != nil {
			return nil, err
		}
		return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(string(data)))}, nil
	})
	p := Provider{http: netx.New(netx.Options{Transport: transport}), pageSize: 1, pageLimit: 3}
	h := p.History(context.Background(), wallet, 100, 200)
	if len(h.Events) != 2 || len(h.Gaps) != 1 || !strings.Contains(h.Gaps[0], "internal") {
		t.Fatalf("%+v", h)
	}
	if h.Events[0].AmountExact != "1.234" || h.Events[1].AssetID != contract || h.Events[1].TokenID != "0" || h.Events[1].LogIndex != -1 || h.Events[1].TxIndex != 3 {
		t.Fatalf("%+v", h.Events)
	}
	p.pageLimit = 1
	truncated := p.readFeed(context.Background(), wallet, 100, 200, feeds[0])
	if len(truncated.Events) != 1 || len(truncated.Gaps) != 1 || !strings.Contains(truncated.Gaps[0], "limit") {
		t.Fatal(truncated)
	}
}
