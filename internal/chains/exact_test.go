package chains

import (
	"net/http"
	"testing"
)

func TestExactAmount(t *testing.T) {
	for _, tc := range []struct {
		raw      string
		decimals int
		amount   float64
		exact    string
		ok       bool
	}{
		{"5780000", 6, 5.78, "5.78", true}, // divided by ten six times a float gives 5.779999999999999
		{"1", 18, 1e-18, "0.000000000000000001", true},
		{"1000000000", 9, 1, "1", true},
		{"903000093454", 9, 903.000093454, "903.000093454", true},
		{"0", 6, 0, "0", true},
		{"12", 0, 12, "12", true},
		{"-5", 6, 0, "", false},
		{"1.5", 6, 0, "", false},
		{"", 6, 0, "", false},
		{"abc", 6, 0, "", false},
		{"1", 300, 0, "", false},
	} {
		amount, exact, ok := exactAmount(tc.raw, tc.decimals)
		if amount != tc.amount || exact != tc.exact || ok != tc.ok {
			t.Errorf("exactAmount(%q, %d) = %v, %q, %v, want %v, %q, %v", tc.raw, tc.decimals, amount, exact, ok, tc.amount, tc.exact, tc.ok)
		}
	}
}

// answering - a network where every source sends the same document
func answering(t *testing.T, document string) {
	t.Helper()
	net := &fuzzNet{}
	body := []byte(document)
	net.body.Store(&body)
	previous := httpClient
	httpClient = &http.Client{Transport: net}
	t.Cleanup(func() { httpClient = previous })
}

func TestTronTokenAmountsAreExact(t *testing.T) {
	const subject = "TV6MuMXfmLbBqPZvBHdwFsDnQeVfnmiuSi"
	answering(t, `{"success":true,"data":[
		{"transaction_id":"7c6ac5bd259dcb06d589c1c8e3d3862a86fcc66cd37926ef43df8412462cecf0","token_info":{"symbol":"USDT","decimals":6,"address":"TR7NHqjeKQxGTCi8q8ZY4pL8otSzgjLj6t"},
		 "from":"TRAbBfo2TzMJUg5vkL3y4mr8VsFrcvk5Fi","to":"`+subject+`","value":"5780000","block_timestamp":1795400718000},
		{"transaction_id":"e869f24be60c6844a863b5d5802511f9e59476bae2d8fbc376c37a01c49b8ace","token_info":{"symbol":"USDT","decimals":6,"address":"TR7NHqjeKQxGTCi8q8ZY4pL8otSzgjLj6t"},
		 "from":"TRAbBfo2TzMJUg5vkL3y4mr8VsFrcvk5Fi","to":"`+subject+`","value":"5510000","block_timestamp":1795376318000}]}`)
	transfers, coverage := ReadTransfers(&Tron{}, subject, 10)
	if len(transfers) != 2 || coverage.Failed != 0 {
		t.Fatalf("transfers %+v, coverage %+v", transfers, coverage)
	}
	if transfers[0].Amount != 5.78 || transfers[0].AmountExact != "5.78" || transfers[1].AmountExact != "5.51" {
		t.Errorf("amounts must be the exact decimals of the ledger: %v %q, %v %q",
			transfers[0].Amount, transfers[0].AmountExact, transfers[1].Amount, transfers[1].AmountExact)
	}
	// two payments add up without drift
	total, exact := 0.0, "0"
	for _, tr := range transfers {
		total, exact = tr.AddAmount(total, exact)
	}
	if exact != "11.29" || total != 11.29 {
		t.Errorf("sum of 5.78 and 5.51 = %v (%q)", total, exact)
	}
}

func TestTONAmountsAreExact(t *testing.T) {
	const subject = "EQCD39VS5jcptHL8vMjEXrzGaRcCVYto7HUn4bpAOg8xqB2N"
	answering(t, `{"ok":true,"result":[
		{"utime":1795900000,"transaction_id":{"hash":"aa"},"in_msg":{"source":"EQDINqOeN4sTTrwjFCTrjQ8z6gUhPV1NDq2bDpP5V6Bpu3uN","destination":"`+subject+`","value":"903000093454"},"out_msgs":[]},
		{"utime":1795900100,"transaction_id":{"hash":"bb"},"in_msg":{"source":"EQDINqOeN4sTTrwjFCTrjQ8z6gUhPV1NDq2bDpP5V6Bpu3uN","destination":"`+subject+`","value":"1"},
		 "out_msgs":[{"source":"`+subject+`","destination":"EQDINqOeN4sTTrwjFCTrjQ8z6gUhPV1NDq2bDpP5V6Bpu3uN","value":"100000000"},{"source":"`+subject+`","destination":"x","value":"0"},{"value":"junk"}]}]}`)
	transfers, err := (&TON{}).Transfers(subject, 10)
	if err != nil || len(transfers) != 3 {
		t.Fatalf("%+v, %v", transfers, err)
	}
	want := []string{"903.000093454", "0.000000001", "0.1"}
	for i, tr := range transfers {
		if tr.AmountExact != want[i] {
			t.Errorf("transfer %d: %v %q, want %q", i, tr.Amount, tr.AmountExact, want[i])
		}
	}
}

func TestXRPExactAmounts(t *testing.T) {
	for _, tc := range []struct {
		delivered any
		want      string
	}{
		{"20904650", "20.90465"},
		{"1", "0.000001"},
		{map[string]any{"value": "1.50", "currency": "USD", "issuer": "r"}, "1.5"},
		{map[string]any{"value": "100", "currency": "USD"}, "100"},
		{map[string]any{"value": "1e-7", "currency": "USD"}, ""}, // scientific notation is left to the float
		{map[string]any{"currency": "USD"}, ""},
		{"junk", ""},
		{nil, ""},
	} {
		if got := xrpExact(tc.delivered); got != tc.want {
			t.Errorf("xrpExact(%v) = %q, want %q", tc.delivered, got, tc.want)
		}
	}
}
