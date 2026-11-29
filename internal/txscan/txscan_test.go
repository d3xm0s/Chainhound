package txscan

import (
	"context"
	"math"
	"math/big"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func fixture(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatalf("fixture %s: %v", name, err)
	}
	return b
}

func near(a, b float64) bool { return math.Abs(a-b) <= 1e-9*math.Max(1, math.Abs(b)) }

func hasNote(tx *Tx, part string) bool {
	for _, n := range tx.Notes {
		if strings.Contains(n, part) {
			return true
		}
	}
	return false
}

func TestMakePlan(t *testing.T) {
	hex64 := strings.Repeat("ab", 32)
	cases := []struct {
		name, hash, hint string
		evm              int
		other            []string
		fail             bool
	}{
		{name: "evm prefixed", hash: "0x" + hex64, evm: -1},
		{name: "bare hex asks every family", hash: hex64, evm: -1, other: hexFamily},
		{name: "solana signature", hash: strings.Repeat("5", 88), other: []string{"solana"}},
		{name: "ton base64", hash: "NpLjWwLWPFj8Cts+8W2zKfuC4BLWGr6HhgKdA5h1aCM=", other: []string{"ton"}},
		{name: "ton base64url without padding", hash: "NpLjWwLWPFj8Cts-8W2zKfuC4BLWGr6HhgKdA5h1aCM", other: []string{"ton"}},
		{name: "hint by alias", hash: hex64, hint: "btc", other: []string{"bitcoin"}},
		{name: "hint picks one evm chain", hash: "0x" + hex64, hint: "Base", evm: 1},
		{name: "hint outside the format", hash: "0x" + hex64, hint: "bitcoin", fail: true},
		{name: "unknown hint", hash: hex64, hint: "nochain", fail: true},
		{name: "garbage", hash: "hello", fail: true},
		{name: "short hex", hash: hex64[:62], fail: true},
	}
	for _, c := range cases {
		p, err := makePlan(c.hash, c.hint)
		if c.fail {
			if err == nil {
				t.Errorf("%s: expected an error", c.name)
			}
			continue
		}
		if err != nil {
			t.Errorf("%s: %v", c.name, err)
			continue
		}
		if c.evm == -1 && len(p.evm) < 10 {
			t.Errorf("%s: expected every EVM chain, got %d", c.name, len(p.evm))
		}
		if c.evm >= 0 && len(p.evm) != c.evm {
			t.Errorf("%s: evm chains = %d, want %d", c.name, len(p.evm), c.evm)
		}
		if len(p.evm) > 0 && (!strings.HasPrefix(p.evmHash, "0x") || len(p.evmHash) != 66) {
			t.Errorf("%s: evm hash %q", c.name, p.evmHash)
		}
		if strings.Join(p.other, ",") != strings.Join(c.other, ",") {
			t.Errorf("%s: other = %v, want %v", c.name, p.other, c.other)
		}
	}
}

func TestInspectRejectsBadInput(t *testing.T) {
	if _, err := Inspect(context.Background(), "not-a-hash", ""); err == nil {
		t.Fatal("expected an error for an unrecognized format")
	}
}

func TestEveryPlannedChainHasDecoder(t *testing.T) {
	for _, k := range append([]string{"solana"}, hexFamily...) {
		if decoders[k] == nil {
			t.Errorf("no decoder for %s", k)
		}
	}
}

func TestParseBitcoinSingleSpender(t *testing.T) {
	tx, err := parseEsplora("bitcoin", fixture(t, "bitcoin_tx.json"))
	if err != nil {
		t.Fatal(err)
	}
	if tx.Status != StatusSuccess || tx.Block != 977697 || tx.Timestamp != 1795711794 {
		t.Errorf("header: %+v", tx)
	}
	if tx.From != "bc1qp4fqm5euk4r64ygp8df23fkf859wp4yr43z0lg" || !near(tx.Fee, 0.00023024) || tx.FeeAsset != "BTC" {
		t.Errorf("from/fee: %q %v %s", tx.From, tx.Fee, tx.FeeAsset)
	}
	if len(tx.Movements) != 2 || !near(tx.Movements[0].Amount, 0.004967) || tx.Movements[0].From != tx.From ||
		tx.Movements[1].To != "bc1q4vv7hk7ttmxvqygzxxsxft6q7p8n0fd69zax53" {
		t.Errorf("movements: %+v", tx.Movements)
	}
}

func TestParseLitecoinMarksChange(t *testing.T) {
	tx, err := parseEsplora("litecoin", fixture(t, "litecoin_tx.json"))
	if err != nil {
		t.Fatal(err)
	}
	// two inputs of one address are still one spender
	if tx.From != "MRfSrhKpXUGFxFay6XHHqxhnvik38CpfEw" || !hasNote(tx, "change returned") {
		t.Errorf("from %q notes %v", tx.From, tx.Notes)
	}
	if len(tx.Movements) != 2 || !near(tx.Movements[0].Amount, 0.806) {
		t.Errorf("movements: %+v", tx.Movements)
	}
}

func TestParseBitcoinCashSeveralSpenders(t *testing.T) {
	tx, err := parseHaskoin("bitcoin-cash", fixture(t, "bitcoincash_tx.json"))
	if err != nil {
		t.Fatal(err)
	}
	if tx.From != "" {
		t.Errorf("several spenders must not be reduced to one sender, got %q", tx.From)
	}
	if !hasNote(tx, "spent jointly by 3 addresses") {
		t.Errorf("notes: %v", tx.Notes)
	}
	for _, m := range tx.Movements {
		if m.From != "" {
			t.Errorf("movement attributed to a single spender: %+v", m)
		}
	}
	if len(tx.Movements) != 2 || !near(tx.Movements[1].Amount, 3.0965) || !near(tx.Fee, 0.00000519) || tx.Block != 979089 {
		t.Errorf("movements %+v fee %v block %d", tx.Movements, tx.Fee, tx.Block)
	}
}

func TestParseDogecoinSourcesAgree(t *testing.T) {
	a, err := parseBlockcypher("dogecoin", fixture(t, "dogecoin_blockcypher.json"))
	if err != nil {
		t.Fatal(err)
	}
	b, err := parse3xpl("dogecoin", "dogecoin-main", fixture(t, "dogecoin_3xpl.json"))
	if err != nil || b == nil {
		t.Fatalf("3xpl: %v %v", b, err)
	}
	for _, tx := range []*Tx{a, b} {
		if tx.Hash != "b424005597b5e8400691740898fbd518c4aa3b32c233f5dd05636207b137e716" || tx.Status != StatusSuccess ||
			tx.Block != 6473867 || tx.Timestamp != 1795711793 || !near(tx.Fee, 1) ||
			tx.From != "D9Sj9gniY8vxZPjLrvG4zoevtjatbtav2a" || len(tx.Movements) != 2 {
			t.Fatalf("header: %+v", tx)
		}
		if !near(tx.Movements[1].Amount, 112.414882) || tx.Movements[1].To != "DTM26pwbqJor4cw66LJHn76V46bKF7A3Tj" {
			t.Errorf("movements: %+v", tx.Movements)
		}
	}
}

func TestParse3xplUnknownHashIsMiss(t *testing.T) {
	body := []byte(`{"data":{"transaction":{"block":null,"transaction":"00","time":null},"events":{"dogecoin-main":[]}}}`)
	tx, err := parse3xpl("dogecoin", "dogecoin-main", body)
	if tx != nil || err != nil {
		t.Fatalf("want a clean miss, got %+v %v", tx, err)
	}
}

func TestBuildUTXOCoinbaseAndPending(t *testing.T) {
	tx := buildUTXO("bitcoin", utxoTx{Hash: "AA", Coinbase: true, Confirmed: true,
		Outputs: []utxoLeg{{Addr: "bc1qminer", Value: 312500000}, {Value: 0, Data: true}}})
	if tx.Method != "coinbase" || tx.From != "" || len(tx.Movements) != 1 || tx.To != "bc1qminer" || !hasNote(tx, "OP_RETURN") {
		t.Errorf("coinbase: %+v", tx)
	}
	tx = buildUTXO("bitcoin", utxoTx{Hash: "bb", Inputs: []utxoLeg{{Addr: "a", Value: 5}}, Outputs: []utxoLeg{{Addr: "b", Value: 4}}})
	if tx.Status != StatusPending || !hasNote(tx, "unconfirmed") {
		t.Errorf("pending: %+v", tx)
	}
}

func TestParseSolanaTokenTransferUsesOwners(t *testing.T) {
	sig := "4cvcbEWp1pAaVpYVUKCE95cX9Bry48c8rvZXmboJpEYAAvVi7D3bQgNA1fFuQwd5fqHaJ9XHq9JRZphcBeW9H32m"
	tx, err := parseSolana(sig, fixture(t, "solana_tx.json"))
	if err != nil {
		t.Fatal(err)
	}
	if tx.Status != StatusSuccess || tx.Block != 473980764 || tx.FeePayer != tx.From || !near(tx.Fee, 0.000005333) ||
		tx.From != "9WzDXwBbmkg8ZTbNMqUxvQRAyrZzDsGYdLVL9zYtAWWM" {
		t.Errorf("header: %+v", tx)
	}
	if len(tx.Movements) != 1 {
		t.Fatalf("movements: %+v", tx.Movements)
	}
	m := tx.Movements[0]
	if m.Kind != KindToken || m.From != "9WzDXwBbmkg8ZTbNMqUxvQRAyrZzDsGYdLVL9zYtAWWM" ||
		m.To != "8DfHuYFv7VQ6wgcGtVDN2vtFn5ezF52hHNtPWYcqm8hU" ||
		m.AssetAddr != "LAYER4xPpTCb3QL8S9u41EAhAX7mhBn8Q6xMTwY2Yzc" || !near(m.Amount, 50583688.412) {
		t.Errorf("movement: %+v", m)
	}
}

func TestParseSolanaFailedMovesNothing(t *testing.T) {
	body := []byte(`{"blockTime":1,"slot":2,"meta":{"err":{"InstructionError":[0,"Custom"]},"fee":5000,"preBalances":[10],"postBalances":[5]},
		"transaction":{"message":{"accountKeys":[{"pubkey":"payer","signer":true}],
		"instructions":[{"program":"system","parsed":{"type":"transfer","info":{"source":"payer","destination":"x","lamports":3}}}]},"signatures":["s"]}}`)
	tx, err := parseSolana("s", body)
	if err != nil {
		t.Fatal(err)
	}
	if tx.Status != StatusFailed || len(tx.Movements) != 0 || !near(tx.Fee, 0.000005) {
		t.Errorf("failed tx: %+v", tx)
	}
}

func TestParseSolanaNativeAndBalanceFallback(t *testing.T) {
	body := []byte(`{"blockTime":1,"slot":2,"meta":{"err":null,"fee":5000,"preBalances":[1000000000,0],"postBalances":[499995000,500000000]},
		"transaction":{"message":{"accountKeys":[{"pubkey":"payer","signer":true},{"pubkey":"dest"}],
		"instructions":[{"program":"spl-memo","parsed":"note"},{"program":"system","parsed":{"type":"transfer","info":{"source":"payer","destination":"dest","lamports":500000000}}}]},"signatures":["s"]}}`)
	tx, err := parseSolana("s", body)
	if err != nil {
		t.Fatal(err)
	}
	if len(tx.Movements) != 1 || tx.Movements[0].Kind != KindNative || !near(tx.Movements[0].Amount, 0.5) {
		t.Fatalf("parsed transfer: %+v", tx.Movements)
	}

	// the same change without a parsed instruction is recovered from balances, the fee is not a transfer
	body = []byte(`{"blockTime":1,"slot":2,"meta":{"err":null,"fee":5000,"preBalances":[1000000000,0],"postBalances":[499995000,500000000]},
		"transaction":{"message":{"accountKeys":[{"pubkey":"payer","signer":true},{"pubkey":"dest"}],"instructions":[]},"signatures":["s"]}}`)
	tx, err = parseSolana("s", body)
	if err != nil {
		t.Fatal(err)
	}
	if len(tx.Movements) != 1 || tx.Movements[0].From != "payer" || tx.Movements[0].To != "dest" ||
		!near(tx.Movements[0].Amount, 0.5) || !hasNote(tx, "net balance changes") {
		t.Errorf("fallback: %+v notes %v", tx.Movements, tx.Notes)
	}
}

func TestParseTronTRC20(t *testing.T) {
	calls := 0
	tx, err := parseTron(fixture(t, "tron_tx.json"), fixture(t, "tron_info.json"), func(string) tronToken {
		calls++
		return tronToken{}
	})
	if err != nil {
		t.Fatal(err)
	}
	if tx.Status != StatusSuccess || tx.Block != 88345635 || tx.Timestamp != 1795711167 || !near(tx.Fee, 0.345) {
		t.Errorf("header: %+v", tx)
	}
	if tx.From != "TKJ8BcWohvpbxYN4bu4kX1EzqoVaiBq3zK" || tx.To != "TR7NHqjeKQxGTCi8q8ZY4pL8otSzgjLj6t" ||
		tx.Selector != "0xa9059cbb" || tx.Method != "transfer" {
		t.Errorf("call: %q -> %q %s %s", tx.From, tx.To, tx.Selector, tx.Method)
	}
	if len(tx.Movements) != 1 {
		t.Fatalf("movements: %+v", tx.Movements)
	}
	m := tx.Movements[0]
	if m.Kind != KindToken || m.Asset != "USDT" || !near(m.Amount, 140) || m.From != tx.From ||
		m.To != "TR7NHqjeKQxGTCi8q8ZY4pL8otSzgjLj6t" || m.AssetAddr != "TR7NHqjeKQxGTCi8q8ZY4pL8otSzgjLj6t" {
		t.Errorf("movement: %+v", m)
	}
	if calls != 0 {
		t.Errorf("a built-in token must not trigger a lookup, got %d", calls)
	}
}

func TestParseTronStates(t *testing.T) {
	if tx, err := parseTron([]byte(`{}`), []byte(`{}`), nil); tx != nil || err != nil {
		t.Fatalf("empty object is a clean miss, got %+v %v", tx, err)
	}

	native := `{"txID":"AB","ret":[{"contractRet":"SUCCESS"}],"raw_data":{"timestamp":1700000000000,"contract":[{"type":"TransferContract",
		"parameter":{"value":{"owner_address":"41664d03709e1752cfbcd0baf92fd167f726e87ec3","to_address":"41a614f803b6fd780986a42c78ec9c7f77e6ded13c","amount":2500000}}}]}}`
	tx, err := parseTron([]byte(native), []byte(`{}`), nil)
	if err != nil {
		t.Fatal(err)
	}
	if tx.Status != StatusPending || tx.Timestamp != 1700000000 || len(tx.Movements) != 0 {
		t.Errorf("pending native: %+v", tx)
	}

	failed := strings.Replace(native, `"SUCCESS"`, `"OUT_OF_ENERGY"`, 1)
	tx, err = parseTron([]byte(failed), []byte(`{"id":"ab","fee":1000000,"blockNumber":5}`), nil)
	if err != nil {
		t.Fatal(err)
	}
	if tx.Status != StatusFailed || len(tx.Movements) != 0 || !near(tx.Fee, 1) || !hasNote(tx, "OUT_OF_ENERGY") {
		t.Errorf("failed: %+v", tx)
	}

	// unknown token: one lookup, base units when decimals stay unknown, internal value is reported
	contract := `{"txID":"cd","ret":[{"contractRet":"SUCCESS"}],"raw_data":{"contract":[{"type":"TriggerSmartContract",
		"parameter":{"value":{"owner_address":"41664d03709e1752cfbcd0baf92fd167f726e87ec3","contract_address":"41b614f803b6fd780986a42c78ec9c7f77e6ded13c","data":"deadbeef"}}}]}}`
	info := `{"id":"cd","blockNumber":7,"blockTimeStamp":1700000001000,
		"log":[{"address":"b614f803b6fd780986a42c78ec9c7f77e6ded13c","topics":["` + tronTransferTopic + `","000000000000000000000000664d03709e1752cfbcd0baf92fd167f726e87ec3","000000000000000000000000a614f803b6fd780986a42c78ec9c7f77e6ded13c"],"data":"00000000000000000000000000000000000000000000000000000000000003e8"},
		{"address":"b614f803b6fd780986a42c78ec9c7f77e6ded13c","topics":["` + tronTransferTopic + `","000000000000000000000000664d03709e1752cfbcd0baf92fd167f726e87ec3","000000000000000000000000a614f803b6fd780986a42c78ec9c7f77e6ded13c"],"data":"01"}],
		"internal_transactions":[{"caller_address":"41b614f803b6fd780986a42c78ec9c7f77e6ded13c","transferTo_address":"41664d03709e1752cfbcd0baf92fd167f726e87ec3","callValueInfo":[{"callValue":7000000}]},
		{"caller_address":"41b614f803b6fd780986a42c78ec9c7f77e6ded13c","transferTo_address":"41664d03709e1752cfbcd0baf92fd167f726e87ec3","rejected":true,"callValueInfo":[{"callValue":9}]}]}`
	calls := 0
	tx, err = parseTron([]byte(contract), []byte(info), func(string) tronToken {
		calls++
		return tronToken{Symbol: "<b>EVIL</b>"}
	})
	if err != nil {
		t.Fatal(err)
	}
	if calls != 1 || len(tx.Movements) != 3 {
		t.Fatalf("calls %d movements %+v", calls, tx.Movements)
	}
	if tx.Movements[0].Kind != KindInternal || !near(tx.Movements[0].Amount, 7) {
		t.Errorf("internal: %+v", tx.Movements[0])
	}
	if m := tx.Movements[1]; m.Kind != KindToken || m.AmountRaw != "1000" || m.Amount != 0 || strings.ContainsAny(m.Asset, "<>") {
		t.Errorf("unknown token: %+v", m)
	}
	if tx.Selector != "0xdeadbeef" {
		t.Errorf("selector %q", tx.Selector)
	}
}

func TestTronAddress(t *testing.T) {
	if got := tronAddress("41a614f803b6fd780986a42c78ec9c7f77e6ded13c"); got != "TR7NHqjeKQxGTCi8q8ZY4pL8otSzgjLj6t" {
		t.Errorf("got %s", got)
	}
	if got := tronAddress("a614f803b6fd780986a42c78ec9c7f77e6ded13c"); got != "TR7NHqjeKQxGTCi8q8ZY4pL8otSzgjLj6t" {
		t.Errorf("without prefix: %s", got)
	}
	if got := tronAddress("zz"); got != "zz" {
		t.Errorf("malformed input must pass through, got %s", got)
	}
}

func TestTronABIString(t *testing.T) {
	dynamic := "0000000000000000000000000000000000000000000000000000000000000020" +
		"0000000000000000000000000000000000000000000000000000000000000004" +
		"5553445400000000000000000000000000000000000000000000000000000000"
	if got := tronABIString(dynamic); got != "USDT" {
		t.Errorf("dynamic: %q", got)
	}
	if got := tronABIString("4d4b520000000000000000000000000000000000000000000000000000000000"); got != "MKR" {
		t.Errorf("bytes32: %q", got)
	}
}

func TestParseXRPPayment(t *testing.T) {
	tx, err := parseXRP(fixture(t, "xrp_tx.json"))
	if err != nil {
		t.Fatal(err)
	}
	if tx.Status != StatusSuccess || tx.Timestamp != 848748390+rippleEpoch || tx.Block != 108517691 || !near(tx.Fee, 0.005) {
		t.Errorf("header: %+v", tx)
	}
	if len(tx.Movements) != 1 || !near(tx.Movements[0].Amount, 14.7) || tx.Movements[0].Kind != KindNative ||
		tx.Movements[0].To != "rEb8TK3gBgk5auZkwc6sHnwrGVJH8DuaLh" || !hasNote(tx, "destination tag 102188317") {
		t.Errorf("movement %+v notes %v", tx.Movements, tx.Notes)
	}
}

func TestParseXRPVariants(t *testing.T) {
	if tx, err := parseXRP([]byte(`{"error":"txnNotFound","status":"error"}`)); tx != nil || err != nil {
		t.Fatalf("clean miss expected, got %+v %v", tx, err)
	}
	if _, err := parseXRP([]byte(`{"error":"slowDown","error_message":"busy"}`)); err == nil {
		t.Fatal("a server error must not look like a miss")
	}

	// partial payment: the delivered amount wins over the requested one
	issued := `{"hash":"aa","Account":"rA","Destination":"rB","TransactionType":"Payment","Fee":"12","validated":true,"date":1,
		"Flags":131072,"Amount":{"currency":"USD","issuer":"rIssuer","value":"1000"},
		"meta":{"TransactionResult":"tesSUCCESS","delivered_amount":{"currency":"524C555344000000000000000000000000000000","issuer":"rIssuer","value":"12.5"}}}`
	tx, err := parseXRP([]byte(issued))
	if err != nil {
		t.Fatal(err)
	}
	if len(tx.Movements) != 1 || tx.Movements[0].Kind != KindToken || tx.Movements[0].Asset != "RLUSD" ||
		!near(tx.Movements[0].Amount, 12.5) || tx.Movements[0].AssetAddr != "rIssuer" {
		t.Errorf("issued: %+v", tx.Movements)
	}

	for _, delivered := range []string{"", `,"delivered_amount":"unavailable"`} {
		raw := `{"hash":"aa","TransactionType":"Payment","Flags":131072,"Amount":"900000000","validated":true,"meta":{"TransactionResult":"tesSUCCESS"` + delivered + `}}`
		tx, err := parseXRP([]byte(raw))
		if err != nil || tx.Status != StatusSuccess || len(tx.Movements) != 0 || !hasNote(tx, "partial payment is unknown") {
			t.Errorf("unknown partial payment: %+v, %v", tx, err)
		}
	}

	failed := `{"hash":"aa","Account":"rA","Destination":"rB","TransactionType":"Payment","Fee":"12","validated":true,"Amount":"5",
		"meta":{"TransactionResult":"tecPATH_DRY"}}`
	tx, _ = parseXRP([]byte(failed))
	if tx.Status != StatusFailed || len(tx.Movements) != 0 {
		t.Errorf("failed: %+v", tx)
	}

	other := `{"hash":"aa","Account":"rA","TransactionType":"OfferCreate","Fee":"12","validated":true,"meta":{"TransactionResult":"tesSUCCESS"}}`
	tx, _ = parseXRP([]byte(other))
	if tx.Status != StatusSuccess || tx.Method != "OfferCreate" || len(tx.Movements) != 0 || !hasNote(tx, "only Payment") {
		t.Errorf("other type: %+v", tx)
	}
}

func TestParseTONSourcesAgree(t *testing.T) {
	hash, _ := tonHashHex("NpLjWwLWPFj8Cts+8W2zKfuC4BLWGr6HhgKdA5h1aCM=")
	a, err := parseTonCenter(fixture(t, "ton_center.json"), hash, false)
	if err != nil || a == nil {
		t.Fatalf("toncenter: %v %v", a, err)
	}
	b, err := parseTonAPI(fixture(t, "ton_api.json"))
	if err != nil || b == nil {
		t.Fatalf("tonapi: %v %v", b, err)
	}
	for _, tx := range []*Tx{a, b} {
		if tx.Hash != "3692e35b02d63c58fc0adb3ef16db329fb82e012d61abe8786029d0398756823" || tx.Status != StatusSuccess ||
			tx.Timestamp != 1795698138 || !near(tx.Fee, 0.000007024) {
			t.Fatalf("header: %+v", tx)
		}
		if tx.From != "EQDKHRmoK_BT0grW5HWcJOYxMzBNi5XVCw7IVNs-IfyAZOWb" || tx.To != "EQCD39VS5jcptHL8vMjEXrzGaRcCVYto7HUn4bpAOg8xqB2N" {
			t.Errorf("parties: %q -> %q", tx.From, tx.To)
		}
		if len(tx.Movements) != 1 || !near(tx.Movements[0].Amount, 0.1) || tx.Movements[0].To != tx.To {
			t.Errorf("movements: %+v", tx.Movements)
		}
	}
	if tx, err := parseTonCenter([]byte(`{"transactions":[]}`), hash, false); tx != nil || err != nil {
		t.Fatalf("empty list is a clean miss, got %+v %v", tx, err)
	}
}

func TestBuildTONWalletSendAndFailure(t *testing.T) {
	v := tonView{HashHex: "aa", Account: "0:" + strings.Repeat("11", 32), In: &tonMsg{},
		Out: []tonMsg{{Dest: "0:" + strings.Repeat("22", 32), Value: flexIntOf(2500000000)}, {Value: flexIntOf(1)}}}
	tx := buildTON(v)
	if tx.From != tonFriendly(v.Account) || len(tx.Movements) != 1 || !near(tx.Movements[0].Amount, 2.5) || tx.To != tx.Movements[0].To {
		t.Errorf("wallet send: %+v", tx)
	}
	v.Failed = true
	if tx = buildTON(v); tx.Status != StatusFailed {
		t.Errorf("status: %s", tx.Status)
	}
}

func TestTONHelpers(t *testing.T) {
	want := "3692e35b02d63c58fc0adb3ef16db329fb82e012d61abe8786029d0398756823"
	for _, in := range []string{"NpLjWwLWPFj8Cts+8W2zKfuC4BLWGr6HhgKdA5h1aCM=", "NpLjWwLWPFj8Cts-8W2zKfuC4BLWGr6HhgKdA5h1aCM", strings.ToUpper(want)} {
		if got, ok := tonHashHex(in); !ok || got != want {
			t.Errorf("tonHashHex(%q) = %q %v", in, got, ok)
		}
	}
	if _, ok := tonHashHex("AAAA"); ok {
		t.Error("a short value is not a hash")
	}
	if got := tonFriendly("-1:" + strings.Repeat("3", 64)); got != "Ef8zMzMzMzMzMzMzMzMzMzMzMzMzMzMzMzMzMzMzMzMzM0vF" {
		t.Errorf("masterchain address: %s", got)
	}
	if got := tonFriendly("garbage"); got != "garbage" {
		t.Errorf("malformed input must pass through, got %s", got)
	}
}

func TestFlexIntAndHelpers(t *testing.T) {
	var f flexInt
	for in, want := range map[string]string{`12`: "12", `"340282366920938463463374607431768211455"`: "340282366920938463463374607431768211455", `null`: "0", `1.5e3`: "1500"} {
		if err := f.UnmarshalJSON([]byte(in)); err != nil || f.big().String() != want {
			t.Errorf("flexInt(%s) = %s %v", in, f.big(), err)
		}
	}
	if err := f.UnmarshalJSON([]byte(`"abc"`)); err == nil {
		t.Error("text must not parse as a number")
	}
	if got := b58encode([]byte{0, 0, 1}); got != "112" {
		t.Errorf("b58encode leading zeros: %q", got)
	}
	if got := listNote("x", make([]string, maxNoteParties+3)); !strings.HasSuffix(got, "and 3 more") {
		t.Errorf("listNote: %q", got)
	}
}

func TestDropForeign(t *testing.T) {
	res := &Result{Txs: []Tx{{Chain: "bitcoin"}}, Errors: map[string]string{"polygon": "x", "litecoin": "y"}}
	dropForeign(res)
	if _, ok := res.Errors["polygon"]; ok || res.Errors["litecoin"] == "" {
		t.Errorf("errors: %v", res.Errors)
	}
	res = &Result{Errors: map[string]string{"polygon": "x"}}
	dropForeign(res)
	if len(res.Errors) != 1 {
		t.Error("nothing found: every uncertainty stays")
	}
}

func flexIntOf(v int64) flexInt { return flexInt{big.NewInt(v)} }

func TestInspectRejectsDifferentTransaction(t *testing.T) {
	old := decoders["bitcoin"]
	t.Cleanup(func() { decoders["bitcoin"] = old })
	decoders["bitcoin"] = func(context.Context, string) (*Tx, error) {
		return &Tx{Hash: strings.Repeat("c", 64), Chain: "bitcoin"}, nil
	}
	res, err := Inspect(context.Background(), strings.Repeat("b", 64), "bitcoin")
	if err != nil || len(res.Txs) != 0 || res.Errors["bitcoin"] == "" {
		t.Fatalf("unrelated Bitcoin transaction: %+v, %v", res, err)
	}
}

func TestTransactionIdentifiersAndExecutionEvidence(t *testing.T) {
	for _, doc := range []string{`{"transaction":{"signatures":["other"]}}`, `{"transaction":{"signatures":[]}}`} {
		if tx, err := parseSolana("expected", []byte(doc)); tx != nil || err == nil {
			t.Fatalf("unrelated Solana response: %+v, %v", tx, err)
		}
	}
	tx, err := parseSolana("expected", []byte(`{"transaction":{"signatures":["expected"]},"meta":{}}`))
	if err != nil || tx.Status != StatusUnknown || len(tx.Movements) != 0 {
		t.Fatalf("missing execution metadata: %+v, %v", tx, err)
	}
	if tx, err := parseTron([]byte(`{"txID":"ab"}`), []byte(`{"id":"cd","blockNumber":123}`), nil); tx != nil || err == nil {
		t.Fatalf("unrelated TRON receipt: %+v, %v", tx, err)
	}
	body := fixture(t, "ton_center.json")
	message, _ := tonHashHex("C2P4xCtHYq1Pvg/c34VhoO4ic4Enhn3+p7LozCWgthM=")
	tx, err = parseTonCenter(body, message, true)
	if err != nil || tx == nil || tx.Hash == message {
		t.Fatalf("verified TON message lookup: %+v, %v", tx, err)
	}
	for _, byMessage := range []bool{false, true} {
		if tx, err := parseTonCenter(body, strings.Repeat("e", 64), byMessage); tx != nil || err == nil {
			t.Fatalf("TON identity mismatch, byMessage=%v: %+v, %v", byMessage, tx, err)
		}
	}
}
