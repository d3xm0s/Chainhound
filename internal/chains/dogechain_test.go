package chains

import (
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
)

func TestDogecoinUsesDogechainWhenBlockCypherIsUnavailable(t *testing.T) {
	const address = "D7AePPu2uPwSbTHSD1qGfnmrApZ7jHesyV"
	const recipient = "DCZchvsx6YU5f12tRNG7Q3zhpf5wLJiLND"
	const hash = "faf56f15832cf71131dffd544f3d4ab74364bae793e5545d04d38701cce0917e"
	previous := httpClient
	t.Cleanup(func() { httpClient = previous })
	httpClient = &http.Client{Transport: utxoTestTransport(func(req *http.Request) (*http.Response, error) {
		status, body := http.StatusOK, ""
		switch {
		case req.URL.Host == "api.blockcypher.com":
			status = http.StatusServiceUnavailable
		case req.URL.Host == "dogechain.com" && req.URL.Path == "/api/v3/address/"+address:
			if req.URL.Query().Get("page") != "1" {
				t.Fatalf("unexpected history page %s", req.URL)
			}
			body = fmt.Sprintf(`{"status":"success","data":{"address":%q,"page":1,
				"summary":{"confirmed_balance":"0.01000000","unconfirmed_balance":"0.00000000","txs_total":1},
				"transactions":[{"hash":%q}]}}`, address, hash)
		case req.URL.Host == "dogechain.com" && req.URL.Path == "/api/v3/tx/"+hash:
			body = fmt.Sprintf(`{"status":"success","data":{"transaction":{"hash":%q,"time":1795712160,
				"inputs_n":1,"outputs_n":2,"inputs":[{"address":%q}],
				"outputs":[{"index":1,"value":"5479.32000000","address":%q},{"index":0,"value":"0.01000000","address":%q}]
			}}}`, hash, address, recipient, address)
		default:
			t.Fatalf("unexpected request %s", req.URL)
		}
		return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body))}, nil
	})}

	adapter := AdapterFor("dogecoin")
	balance, err := adapter.Info(address)
	if err != nil || balance.Balance != .01 || balance.TxCount != 1 {
		t.Fatalf("unexpected fallback balance: %v, %v", balance, err)
	}
	rows, coverage := ReadTransfers(adapter, address, 25)
	if len(rows) != 1 || rows[0].TxID != hash || rows[0].From != address || rows[0].To != recipient ||
		rows[0].Amount != 5479.32 || rows[0].EventID != "vout:1" || rows[0].Timestamp != 1795712160 {
		t.Fatalf("fallback failed to preserve the observed flow: %+v", rows)
	}
	if coverage.Attempted != 3 || coverage.Succeeded != 2 || coverage.Failed != 1 ||
		coverage.Failures[0].Source != "BlockCypher address history" {
		t.Fatalf("primary failure and fallback success missing from coverage: %+v", coverage)
	}
}

func TestDogechainStopsDetailReadsWhenRateLimited(t *testing.T) {
	const address = "D7AePPu2uPwSbTHSD1qGfnmrApZ7jHesyV"
	first, second := strings.Repeat("a", 64), strings.Repeat("b", 64)
	previous := httpClient
	t.Cleanup(func() { httpClient = previous })
	httpClient = &http.Client{Transport: utxoTestTransport(func(req *http.Request) (*http.Response, error) {
		status, body := http.StatusTooManyRequests, ""
		switch req.URL.Path {
		case "/api/v3/address/" + address:
			status = http.StatusOK
			body = fmt.Sprintf(`{"status":"success","data":{"address":%q,"page":1,"summary":{"txs_total":2},"transactions":[{"hash":%q},{"hash":%q}]}}`, address, first, second)
		case "/api/v3/tx/" + first:
		default:
			t.Fatalf("continued reading after the rate limit: %s", req.URL)
		}
		return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body))}, nil
	})}
	provider := dogechainProvider{baseURL: dogechainOrigin}
	rows, c := provider.readTransfers(address, 2)
	if len(rows) != 0 || c.Attempted != 2 || c.Succeeded != 1 || c.Failed != 1 ||
		!strings.Contains(c.Failures[0].Error, "HTTP 429") {
		t.Fatalf("unexpected rate-limit results: %v, %+v", rows, c)
	}
}

func TestDogechainConvertsAmountsWithoutRounding(t *testing.T) {
	units, err := dogechainUnits("5479.32000000")
	if err != nil || units != 547932000000 {
		t.Fatalf("output amount %d, %v", units, err)
	}
	units, err = dogechainUnits("-0.00000001")
	if err != nil || units != -1 {
		t.Fatalf("signed balance amount %d, %v", units, err)
	}
	for _, amount := range []string{"0.000000001", "+0.01", "NaN", "5."} {
		if _, err := dogechainUnits(amount); err == nil {
			t.Errorf("accepted malformed amount %s", amount)
		}
	}
}
