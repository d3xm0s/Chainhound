package chains

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
)

type solanaFixtureTransport func(*http.Request) (*http.Response, error)

func (f solanaFixtureTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func solanaFixture(t *testing.T, respond func(solRPCReq) (int, string)) *Solana {
	t.Helper()
	previousClient := httpClient
	t.Cleanup(func() { httpClient = previousClient })
	httpClient = &http.Client{Transport: solanaFixtureTransport(func(r *http.Request) (*http.Response, error) {
		defer r.Body.Close()
		var request solRPCReq
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil || request.ID != 1 {
			t.Fatalf("unexpected RPC request %v: %v", request, err)
		}
		status, fixture := respond(request)
		return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(fixture))}, nil
	})}
	return &Solana{endpoint: "https://rpc.fixture.invalid"}
}

func TestSolanaReadTransfersReportsIndividualFailures(t *testing.T) {
	var sent []string
	adapter := solanaFixture(t, func(request solRPCReq) (int, string) {
		if request.Method == "getSignaturesForAddress" {
			return http.StatusOK, `{"id":1,"result":[
				{"signature":"failed","err":{"InstructionError":[0,"InvalidArgument"]}},
				{"signature":"first","blockTime":100}, {"signature":"first"},
				{"signature":"mismatch"}, {"signature":"null"},
				{"signature":"rpc-error"}, {"signature":"second"}
			]}`
		}
		sig := request.Params[0].(string)
		sent = append(sent, sig)
		if request.Method != "getTransaction" {
			t.Fatalf("unexpected request: %v", request)
		}
		switch sig {
		case "first":
			return http.StatusOK, `{"id":1,"result":{"meta":{},
				"transaction":{"signatures":["first"],"message":{"instructions":[{
					"programId":"11111111111111111111111111111111",
					"parsed":{"type":"transfer","info":{"source":"sender","destination":"subject","lamports":1}}
				}]}}}}`
		case "mismatch":
			return http.StatusOK, `{"id":1,"result":{"meta":{},"transaction":{"signatures":["different"]}}}`
		case "null":
			return http.StatusOK, `{"id":1,"result":null}`
		case "rpc-error":
			return http.StatusOK, `{"id":1,"error":{"code":-32000,"message":"unavailable"}}`
		case "second":
			return http.StatusOK, `{"id":1,"result":{"blockTime":200,
				"meta":{"preBalances":[3000000,0,9000000],"postBalances":[1000000,1000000,10000000]},
				"transaction":{"signatures":["second"],"message":{"instructions":[{
					"programId":"11111111111111111111111111111111",
					"parsed":{"type":"transfer","info":{"source":"sender","destination":"subject","lamports":1000000}}
				}]}}}}`
		default:
			t.Fatalf("unexpected transaction %s", sig)
			return 0, ""
		}
	})

	transfers, coverage := ReadTransfers(adapter, "subject", 10)
	if strings.Join(sent, ",") != "first,mismatch,null,rpc-error,second" {
		t.Fatalf("unexpected calls: %v", sent)
	}
	if len(transfers) != 2 || transfers[0].TxID != "first" || transfers[0].Timestamp != 100 ||
		transfers[0].Amount != 1e-9 || transfers[1].TxID != "second" ||
		transfers[1].Timestamp != 200 || transfers[1].To != "subject" || transfers[1].AssetID != "native" {
		t.Fatalf("got %v, want only the two recorded transfers", transfers)
	}
	if coverage.Attempted != 6 || coverage.Succeeded != 3 || coverage.Failed != 3 || len(coverage.Failures) != 3 {
		t.Fatalf("unexpected source coverage: %+v", coverage)
	}
	for i, want := range []string{"signature does not match", "null result", "unavailable"} {
		if got := coverage.Failures[i].Error; !strings.Contains(got, want) {
			t.Errorf("coverage failure %d is %q, want %q", i, got, want)
		}
	}
	if partial, err := adapter.Transfers("subject", 10); len(partial) != 2 || err == nil {
		t.Fatalf("transfer read returned %v, %v, want two results and a partial-read error", partial, err)
	}
}

func TestSolanaStopsReadWindowOnRateLimit(t *testing.T) {
	calls := 0
	adapter := solanaFixture(t, func(request solRPCReq) (int, string) {
		calls++
		if request.Method == "getSignaturesForAddress" {
			return http.StatusOK, `{"id":1,"result":[{"signature":"first"},{"signature":"second"},{"signature":"third"}]}`
		}
		return http.StatusTooManyRequests, ""
	})
	transfers, coverage := ReadTransfers(adapter, "subject", 5)
	if calls != 2 || len(transfers) != 0 || coverage.Succeeded != 1 || coverage.Failed != 3 ||
		!strings.Contains(coverage.Failures[1].Error, "not fetched") {
		t.Fatalf("calls=%d, transfers=%v, coverage=%+v", calls, transfers, coverage)
	}
}

func TestSolanaParsesSPLTransferInstructionsWithoutGuessingOwners(t *testing.T) {
	const fixture = `{"blockTime":100,"meta":{"err":null,
		"preTokenBalances":[{"accountIndex":0,"owner":"subject","mint":"sampleMint","uiTokenAmount":{"amount":"900000","decimals":6}},
			{"accountIndex":1,"owner":"recipient","mint":"sampleMint","uiTokenAmount":{"amount":"0","decimals":6}}],
		"innerInstructions":[{"index":0,"instructions":[{
			"programId":"TokenkegQfeZyiNwAJbNbGKPFXCWuBvf9Ss623VQ5DA",
			"parsed":{"type":"transfer","info":{"source":"sourceAccount","destination":"destinationAccount","authority":"delegate","amount":"50000"}}
		},{
			"programId":"TokenzQdBNbLqP5VEhdkAS6EPFLC1PHnBqCXEpPxuEb",
			"parsed":{"type":"transferChecked","info":{"source":"sourceAccount","destination":"destinationAccount","authority":"delegate","mint":"sampleMint","tokenAmount":{"amount":"100000","decimals":6}}}
		}]}]},
		"transaction":{"signatures":["sig"],"message":{"accountKeys":[{"pubkey":"sourceAccount"},{"pubkey":"destinationAccount"}],
			"instructions":[{"programId":"unrelated","parsed":{"type":"transfer","info":{"source":"subject","destination":"recipient","lamports":100}}}]}}}`
	var tx solTransaction
	if err := json.Unmarshal([]byte(fixture), &tx); err != nil {
		t.Fatal(err)
	}
	rows := solTransfersFromTx("subject", "sig", &tx)
	if len(rows) != 2 || rows[0].Amount != .05 || rows[1].Amount != .1 || rows[0].To != "recipient" ||
		rows[0].From != "subject" || rows[0].EventID != "instruction:0:inner:0" ||
		rows[1].EventID != "instruction:0:inner:1" || rows[1].AssetID != "sampleMint" {
		t.Fatalf("incorrect decoded SPL flows: %v", rows)
	}
	if rows := solTransfersFromTx("delegate", "sig", &tx); len(rows) != 0 {
		t.Fatalf("delegate or unrelated instruction was represented as a transfer: %v", rows)
	}
	if rows := solTransfersFromTx("destinationAccount", "sig", &tx); len(rows) != 2 || rows[0].To != "destinationAccount" {
		t.Fatalf("token account trace lost the directly named recipient: %v", rows)
	}
}

func TestSolanaMissingBalanceIsUnknown(t *testing.T) {
	s := solanaFixture(t, func(request solRPCReq) (int, string) {
		if request.Method != "getBalance" {
			t.Fatal("unexpected read after missing balance")
		}
		return 200, `{"id":1,"result":{}}`
	})
	if info, err := s.Info("11111111111111111111111111111111"); err == nil || info != nil {
		t.Fatalf("missing value returned a balance: %+v", info)
	}
}
