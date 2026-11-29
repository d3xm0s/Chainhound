package chains

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
)

func TestUTXOProjectsOnlySupportedRelationships(t *testing.T) {
	transaction := utxoTransaction{id: "tx", inputs: []string{"sender", "other"},
		outputs: []utxoOutput{{"sender", 1000}, {"recipient", 2000}, {"recipient", 2000}}}
	transfers, ambiguous := projectUTXO("litecoin", "LTC", "sender", transaction)
	if !ambiguous || len(transfers) != 0 {
		t.Fatalf("multi-source spend returned %+v, %t", transfers, ambiguous)
	}
	transfers, ambiguous = projectUTXO("litecoin", "LTC", "recipient", transaction)
	if !ambiguous || len(transfers) != 2 || transfers[0].From != "" || transfers[1].From != "" {
		t.Fatalf("multi-source outputs returned %+v, %t", transfers, ambiguous)
	}
	if transfers[0].EventID != "vout:1" || transfers[1].EventID != "vout:2" {
		t.Fatalf("repeated recipient outputs lost vout identity: %+v", transfers)
	}
	transaction.inputs[1] = "sender"
	transfers, ambiguous = projectUTXO("litecoin", "LTC", "sender", transaction)
	if ambiguous || len(transfers) != 2 || transfers[0].To != "recipient" || transfers[0].Amount != 0.00002 {
		t.Fatalf("single-source split with self-change returned %+v, %t", transfers, ambiguous)
	}
	transaction.truncatedInputs = true
	transfers, ambiguous = projectUTXO("litecoin", "LTC", "recipient", transaction)
	if !ambiguous || len(transfers) != 2 || transfers[0].From != "" {
		t.Fatalf("truncated inputs returned %+v, %t", transfers, ambiguous)
	}
}

type utxoTestTransport func(*http.Request) (*http.Response, error)

func (f utxoTestTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestBlockCypherUsesDocumentedPagination(t *testing.T) {
	const address = "MRJPe8GoV4xQC144CiFGxYSrcptbk6ePFv"
	const sender = "LgNzSZu4SUBaXaZvx3k8as6WFzwAr7aLeA"
	previous := httpClient
	t.Cleanup(func() { httpClient = previous })
	reads := 0
	httpClient = &http.Client{Transport: utxoTestTransport(func(request *http.Request) (*http.Response, error) {
		endpoint := "/v1/ltc/main/addrs/" + address
		if request.URL.Path == endpoint+"/balance" {
			balance := fmt.Sprintf(`{"address":%q,"final_balance":58000000,"final_n_tx":51}`, address)
			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(balance))}, nil
		}
		if request.URL.Path != endpoint+"/full" {
			t.Fatalf("unexpected endpoint %s", request.URL)
		}
		reads++
		query := request.URL.Query()
		wantLimit, wantBefore, firstHeight, numRows := "50", "", 100, 50
		if reads == 2 {
			wantLimit, wantBefore, firstHeight, numRows = "1", "51", 50, 1
		}
		if query.Get("limit") != wantLimit || query.Get("before") != wantBefore || query.Get("txlimit") != "100" {
			t.Fatalf("unexpected history query %s", query.Encode())
		}
		var rows []blockCypherTx
		for i := 0; i < numRows; i++ {
			height := firstHeight - i
			rows = append(rows, blockCypherTx{Hash: fmt.Sprint(height), Height: height, InputCount: 1, OutputCount: 1,
				Inputs:  []blockCypherTransactionRow{{Addresses: []string{sender}, PrevHash: "prev"}},
				Outputs: []blockCypherTransactionRow{{Addresses: []string{address}, Value: 58_000_000}}})
		}
		body, err := json.Marshal(blockCypherAddress{Address: address, Transactions: rows})
		if err != nil {
			t.Fatal(err)
		}
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(string(body)))}, nil
	})}
	adapter := AdapterFor("litecoin")
	info, err := adapter.Info(address)
	if err != nil || info.Balance != 0.58 || info.TxCount != 51 {
		t.Fatalf("balance returned %+v, %v", info, err)
	}
	transfers, coverage := ReadTransfers(adapter, address, 51)
	if reads != 2 || coverage.Succeeded != 2 || coverage.Failed != 0 || len(transfers) != 51 {
		t.Fatalf("history returned %d transfers, %+v after %d reads", len(transfers), coverage, reads)
	}
	if last := transfers[50]; last.TxID != "50" || last.From != sender || last.To != address || last.Amount != 0.58 {
		t.Fatalf("wrong second-page transaction: %+v", last)
	}
}

func TestHaskoinHandlesCashAddressAliasAndLookupFailure(t *testing.T) {
	const suffix = "qp3wjpa3tjlj042z2wv7hahsldgwhwy0rq9sywjpyy"
	const address = "bitcoincash:" + suffix
	const sender = "bitcoincash:qq0tsf7h36shzcvuty3y362wa7xh4w0pvuvzsfd4ht"
	previous := httpClient
	t.Cleanup(func() { httpClient = previous })
	status := http.StatusOK
	httpClient = &http.Client{Transport: utxoTestTransport(func(request *http.Request) (*http.Response, error) {
		endpoint := "/haskoin-store/bch/address/" + address
		var body string
		switch request.URL.Path {
		case endpoint + "/balance":
			body = fmt.Sprintf(`{"address":%q,"confirmed":18473,"unconfirmed":0,"txs":1}`, address)
		case endpoint + "/transactions/full":
			body = fmt.Sprintf(`[{"txid":"tx1","time":1795692792,"inputs":[{"address":%q}],"outputs":[{"address":%q,"value":18473},{"address":%q,"value":14893}]}]`, sender, suffix, sender)
		default:
			t.Fatalf("unexpected endpoint %s", request.URL)
		}
		return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body))}, nil
	})}
	adapter := AdapterFor("bitcoin-cash")
	info, err := adapter.Info(suffix)
	if err != nil || info.Address != address || info.Balance != 0.00018473 {
		t.Fatalf("balance returned %+v, %v", info, err)
	}
	transfers, coverage := ReadTransfers(adapter, suffix, 25)
	if coverage.Failed != 0 || coverage.Succeeded != 1 || len(transfers) != 1 || transfers[0].From != sender ||
		transfers[0].To != address || transfers[0].Amount != 0.00018473 || transfers[0].EventID != "vout:0" {
		t.Fatalf("unexpected transfer response %+v, coverage %+v", transfers, coverage)
	}
	status = http.StatusForbidden
	if transfers, coverage := ReadTransfers(adapter, suffix, 25); len(transfers) != 0 || coverage.Failed != 1 || coverage.Succeeded != 0 {
		t.Fatalf("403 became success: %+v, %+v", transfers, coverage)
	}
}
