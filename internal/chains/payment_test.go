package chains

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
)

func TestXRPLV1UsesOnlyValidatedDeliveredPayments(t *testing.T) {
	const recipient = "rHb9CJAWyB4rj91VRWn96DkukG4bwdtyTh"
	const sender = "rDsbeomae4FXwgQTJp9Rs64Qg9vDiTCdBv"
	payment := func(hash, result, delivered string, validated bool) string {
		return fmt.Sprintf(`{"validated":%t,"meta":{"TransactionResult":%q,"delivered_amount":%q},
			"tx":{"hash":%q,"TransactionType":"Payment","Account":%q,"Destination":%q,"Amount":"12000000","Flags":131072,"date":100}}`,
			validated, result, delivered, hash, sender, recipient)
	}
	setPaymentTransport(t, func(request *http.Request) (int, string) {
		var input struct {
			Method string
			Params []struct {
				APIVersion int `json:"api_version"`
				Account    string
				Limit      int
			}
		}
		if request.Method != http.MethodPost || request.URL.String() != xrpAPI {
			t.Fatalf("unexpected XRPL request %s %s", request.Method, request.URL)
		}
		if err := json.NewDecoder(request.Body).Decode(&input); err != nil || input.Method != "account_tx" ||
			len(input.Params) != 1 || input.Params[0].APIVersion != 1 || input.Params[0].Account != recipient || input.Params[0].Limit != 5 {
			t.Fatalf("expected XRPL account_tx API v1, got %+v, %v", input, err)
		}
		rows := []string{
			payment("partial", "tesSUCCESS", "1500000", true),
			payment("unvalidated", "tesSUCCESS", "12000000", false),
			payment("failed", "tecPATH_DRY", "12000000", true),
			payment("amount-unavailable", "tesSUCCESS", "unavailable", true),
		}
		return http.StatusOK, `{"result":{"status":"success","transactions":[` + strings.Join(rows, ",") + `]}}`
	})
	rows, coverage := ReadTransfers(&XRP{}, recipient, 5)
	if coverage.Succeeded != 1 || coverage.Failed != 0 || len(rows) != 1 {
		t.Fatalf("expected only the validated partial payment, got %+v with %+v", rows, coverage)
	}
	if got := rows[0]; got.TxID != "partial" || got.From != sender || got.To != recipient || got.Amount != 1.5 ||
		got.Asset != "XRP" || got.AssetID != "native" || got.Timestamp != 946684900 {
		t.Fatalf("expected the amount actually delivered, got %+v", got)
	}
}

func TestTronGridKeepsConfirmedNativeTransfersWhenTRC20IsUnavailable(t *testing.T) {
	const ownerHex = "411111111111111111111111111111111111111111"
	const recipientHex = "412222222222222222222222222222222222222222"
	owner, recipient := tronAddr(ownerHex), tronAddr(recipientHex)
	transaction := func(hash, result string) string {
		return fmt.Sprintf(`{"txID":%q,"ret":[{"contractRet":%q}],"block_timestamp":1700000000123,
			"raw_data":{"contract":[{"type":"TransferContract","parameter":{"value":{"owner_address":%q,"to_address":%q,"amount":7250000}}}]}}`,
			hash, result, ownerHex, recipientHex)
	}
	setPaymentTransport(t, func(request *http.Request) (int, string) {
		endpoint := "/v1/accounts/" + owner + "/transactions"
		query := request.URL.Query()
		if request.Method != http.MethodGet || request.URL.Host != "api.trongrid.io" || query.Get("only_confirmed") != "true" || query.Get("limit") != "7" {
			t.Fatalf("unexpected TronGrid request %s %s", request.Method, request.URL)
		}
		switch request.URL.Path {
		case endpoint:
			return http.StatusOK, `{"data":[` + transaction("confirmed", "SUCCESS") + "," + transaction("failed", "REVERT") + `]}`
		case endpoint + "/trc20":
			return http.StatusForbidden, ""
		default:
			t.Fatalf("unexpected TronGrid path %s", request.URL.Path)
			return 0, ""
		}
	})
	rows, coverage := ReadTransfers(&Tron{}, owner, 7)
	if coverage.Attempted != 2 || coverage.Succeeded != 1 || coverage.Failed != 1 || len(coverage.Failures) != 1 ||
		!strings.Contains(coverage.Failures[0].Source, "TRC20") || !strings.Contains(coverage.Failures[0].Error, "403") {
		t.Fatalf("expected partial TRC20 coverage, got %+v", coverage)
	}
	if len(rows) != 1 || rows[0].TxID != "confirmed" || rows[0].From != owner || rows[0].To != recipient ||
		rows[0].Amount != 7.25 || rows[0].Asset != "TRX" || rows[0].AssetID != "native" || rows[0].Timestamp != 1700000000 {
		t.Fatalf("expected only the successful native transfer, got %+v", rows)
	}
}

func setPaymentTransport(t *testing.T, respond func(*http.Request) (int, string)) {
	t.Helper()
	previous := httpClient
	t.Cleanup(func() { httpClient = previous })
	httpClient = &http.Client{Transport: evmTestTransport(func(request *http.Request) (*http.Response, error) {
		if request.Body != nil {
			defer request.Body.Close()
		}
		status, body := respond(request)
		return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body))}, nil
	})}
}

func TestTONAliasesShareGraphIdentity(t *testing.T) {
	const bounceable = "EQAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAM9c"
	const nonBounceable = "UQAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAJKZ"
	const masterchain = "Ef8zMzMzMzMzMzMzMzMzMzMzMzMzMzMzMzMzMzMzMzMzM0vF"
	for _, address := range []string{bounceable, nonBounceable, "0:" + strings.Repeat("0", 64)} {
		if Detect(address) != "ton" || CanonicalAddress(address) != bounceable {
			t.Errorf("unresolved TON alias %s", address)
		}
	}
	if Detect(masterchain) != "ton" || CanonicalAddress("-1:"+strings.Repeat("3", 64)) != masterchain {
		t.Error("unresolved masterchain address")
	}
	for _, bad := range []string{bounceable[:47] + "A", "0:" + strings.Repeat("g", 64), "kQAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAHTW"} {
		if Detect(bad) == "ton" || CanonicalAddress(bad) != bad {
			t.Errorf("invalid or testnet address treated as a mainnet alias %s", bad)
		}
	}
}

func TestAccountSnapshotsRequireMatchingEvidence(t *testing.T) {
	const tron = "TJRabPrwbZy45sbavfcjinPJC18kjpRTv8"
	const xrp = "rHb9CJAWyB4rj91VRWn96DkukG4bwdtyTh"
	for _, tc := range []struct {
		name, address, json string
		adapter             Adapter
	}{
		{"missing Esplora statistics", "1BoatSLRHtKNngkdXEeobR76b53LETtpyT", `{"address":"1BoatSLRHtKNngkdXEeobR76b53LETtpyT","chain_stats":{},"mempool_stats":{}}`, &BTC{}},
		{"missing Tron account list", tron, `{"success":true}`, &Tron{}},
		{"unrelated Tron account", tron, `{"success":true,"data":[{"address":"TQn9Y2khEsLJW1ChVWFMSMeRDow5KcbLSE","balance":1000000}]}`, &Tron{}},
		{"unrelated XRP account", xrp, `{"result":{"status":"success","account_data":{"Account":"rDsbeomae4FXwgQTJp9Rs64Qg9vDiTCdBv","Balance":"1000000"}}}`, &XRP{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			setPaymentTransport(t, func(*http.Request) (int, string) { return 200, tc.json })
			if info, err := tc.adapter.Info(tc.address); err == nil || info != nil {
				t.Fatalf("unconfirmed account reported: %+v", info)
			}
		})
	}
}
