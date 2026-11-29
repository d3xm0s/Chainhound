package chains

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"reflect"
	"testing"
)

func TestHyperSyncWithoutLocalTokenDoesNotSendARequest(t *testing.T) {
	t.Setenv("ENVIO_API_TOKEN", "")
	setPortalFixture(t, func(*http.Request) (int, string) {
		t.Fatal("made a HyperSync request without a local token")
		return 0, ""
	})
	net := evmNetwork{Name: "base", ChainID: 8453, Native: "ETH"}
	rows, last, err := reservePage(context.Background(), portalTestAddress, net, 10, 14)
	if err == nil || len(rows) != 0 || last != 9 {
		t.Fatalf("expected no indexed progress without a token: last=%d err=%v", last, err)
	}
}

func TestHyperSyncPageReturnsProvenPrefix(t *testing.T) {
	t.Setenv("ENVIO_API_TOKEN", "fixture-token")
	net := evmNetwork{Name: "base", ChainID: 8453, Native: "ETH"}
	setPortalFixture(t, func(req *http.Request) (int, string) {
		if req.URL.String() != "https://8453.hypersync.xyz/query" || req.Header.Get("Authorization") != "Bearer fixture-token" {
			t.Fatalf("incorrect reserve endpoint or bearer header")
		}
		var query struct {
			From         int64 `json:"from_block"`
			To           int64 `json:"to_block"`
			Transactions []map[string][]string
			Logs         []map[string][][]string
		}
		if err := json.NewDecoder(req.Body).Decode(&query); err != nil {
			t.Fatal(err)
		}
		pad := portalAddressTopic(portalTestAddress)
		wantLogs := []map[string][][]string{{"topics": {{portalTransferTopic}, {pad}}}, {"topics": {{portalTransferTopic}, {}, {pad}}}}
		if query.From != 10 || query.To != 15 || !reflect.DeepEqual(query.Logs, wantLogs) ||
			!reflect.DeepEqual(query.Transactions, []map[string][]string{{"from": {portalTestAddress}}, {"to": {portalTestAddress}}}) {
			t.Fatalf("incorrect HyperSync range or filters: %+v", query)
		}
		return 200, fmt.Sprintf(`{"data":[{"transactions":[
			{"hash":"good","from":%q,"to":%q,"status":1,"value":"0x111","block_number":11,"transaction_index":1},
			{"hash":"reverted","from":%q,"to":%q,"status":0,"value":"0x1","block_number":11,"transaction_index":0}
		],"logs":[
			{"transaction_hash":"good","block_number":11,"transaction_index":1,"log_index":0,"address":%q,"data":"0x%064x","topic0":%q,"topic1":%q,"topic2":%q,"topic3":null},
			{"transaction_hash":"good","block_number":11,"transaction_index":1,"log_index":1,"address":%q,"data":"0x","topic0":%q,"topic1":%q,"topic2":%q,"topic3":"0x01"}
		]},{"blocks":[{"number":11,"timestamp":"0x778"}]}],"next_block":12,"archive_height":1000}`,
			portalTestAddress, portalTestPeer, portalTestPeer, portalTestAddress,
			portalTestContract, int64(9007199254740993), portalTransferTopic, pad, portalAddressTopic(portalTestPeer),
			portalTestContract, portalTransferTopic, pad, portalAddressTopic(portalTestPeer))
	})
	events, last, err := reservePage(context.Background(), portalTestAddress, net, 10, 14)
	if err != nil || last != 11 || len(events) != 2 {
		t.Fatalf("events = %+v, last %d, err %v", events, last, err)
	}
	if events[0].transfer.TxID != "good" || events[0].transfer.Timestamp != 0x778 || events[0].value.Int64() != 0x111 ||
		events[1].transfer.EventID != "log:0" || events[1].value.String() != "9007199254740993" {
		t.Fatalf("unexpected transfer or event identities: %+v", events)
	}
}

func TestHyperSyncPageNeverCommitsUnprovenRange(t *testing.T) {
	t.Setenv("ENVIO_API_TOKEN", "fixture-token")
	for _, c := range []struct {
		name   string
		status int
		body   string
		ok     bool
	}{
		{"empty proven range", 200, `{"next_block":15,"archive_height":14,"data":[]}`, true},
		{"missing tables", 200, `{"next_block":15,"archive_height":14}`, false},
		{"stale index", 200, `{"next_block":15,"archive_height":13,"data":[]}`, false},
		{"no progress", 200, `{"next_block":10,"archive_height":1000,"data":[]}`, false},
		{"out of range", 200, `{"next_block":16,"archive_height":1000,"data":[]}`, false},
		{"missing block header", 200, `{"next_block":15,"archive_height":20,"data":[{"transactions":[{"block_number":13}]}]}`, false},
		{"truncated body", 200, `{"next_block":15,"archive_height":20,"data":[`, false},
		{"refused token", 401, `{"error":"invalid token"}`, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			setPortalFixture(t, func(*http.Request) (int, string) { return c.status, c.body })
			events, last, err := reservePage(context.Background(), portalTestAddress, evmNetwork{Name: "polygon", ChainID: 137}, 10, 14)
			if (err == nil) != c.ok || last != 14 && c.ok || last != 9 && !c.ok || len(events) != 0 {
				t.Fatalf("last %d, events %+v, err %v", last, events, err)
			}
		})
	}
}
