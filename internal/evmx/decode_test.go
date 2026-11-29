package evmx

import (
	"errors"
	"math"
	"math/big"
	"reflect"
	"strings"
	"testing"

	"github.com/d3xm0s/chainhound/internal/netx"
)

func TestUserAddressChecksum(t *testing.T) {
	const bulletin = "0x51E9d833Ecae4E8D9D8Be17300AEE6D3398C135D"
	for _, addr := range []string{
		bulletin, strings.ToLower(bulletin), strings.ToUpper(bulletin),
		"0xC423F8aEDf1753Bc0ab58e455B0b5421CafE949e",
		"0x5aAeb6053F3E94C9b9A09f33669435E7Ef1BeAed",
		"0x0000000000000000000000000000000000000000",
	} {
		if !IsUserAddress(addr) {
			t.Errorf("rejected valid address %q", addr)
		}
	}
	for _, addr := range []string{
		"", bulletin[:41], bulletin + "0", bulletin[:41] + "g",
		strings.Replace(bulletin, "51E", "51e", 1),
	} {
		if IsUserAddress(addr) {
			t.Errorf("accepted invalid address %q", addr)
		}
	}
}

func TestHexHelpers(t *testing.T) {
	if !IsAddress("0x28C6c06298d514Db089934071355E5743bf21d60") || IsAddress("0x28C6") || IsAddress("28C6c06298d514Db089934071355E5743bf21d60aa") || IsAddress("0xZZC6c06298d514Db089934071355E5743bf21d60") {
		t.Errorf("IsAddress misjudges inputs")
	}
	if !IsHash("0x51849cdb068dfe326d82c1ec325ad5b4268d8751e358435cfd80be066102df0b") || IsHash("0x5184") || IsHash("") {
		t.Errorf("IsHash misjudges inputs")
	}
	if v, ok := hexBig("0x"); !ok || v.Sign() != 0 {
		t.Errorf("empty quantity must read as zero")
	}
	if _, ok := hexBig("0xnothex"); ok {
		t.Errorf("garbage must not parse")
	}
	if v, ok := hexUint64("0x1945e2d"); !ok || v != 26500653 {
		t.Errorf("hexUint64 = %d %v", v, ok)
	}
	if _, ok := hexUint64("0x1ffffffffffffffff"); ok {
		t.Errorf("a 65-bit value must not fit uint64")
	}
	if _, ok := hexBytes("0xabc"); ok {
		t.Errorf("odd-length hex must be rejected")
	}
	if a, ok := topicAddress("0x000000000000000000000000A917cda5ac72a44c19187925eb849f4123b0d855"); !ok || a != "0xa917cda5ac72a44c19187925eb849f4123b0d855" {
		t.Errorf("topicAddress = %q %v", a, ok)
	}
	for _, bad := range []string{"", "0x", "0x1234", "0x" + strings.Repeat("g", 64)} {
		if _, ok := topicAddress(bad); ok {
			t.Errorf("topicAddress(%q) must fail", bad)
		}
	}
	if word([]byte{1, 2, 3}, 0) != nil || word(make([]byte, 64), 2) != nil || word(make([]byte, 64), -1) != nil {
		t.Errorf("word must return nil out of range")
	}
	if _, ok := wordInt(append(make([]byte, 27), 1, 0, 0, 0, 0)); ok {
		t.Errorf("wordInt must reject values above 32 bits")
	}
}

func TestUnitsKeepsPrecision(t *testing.T) {
	cases := []struct {
		base     string
		decimals int
		want     float64
	}{
		{"300000000000000000", 18, 0.3},
		{"1", 18, 1e-18},
		{"140000000", 6, 140},
		{"123456789012345678901234567890", 18, 123456789012.34567},
		{"115792089237316195423570985008687907853269984665640564039457584007913129639935", 18, 1.157920892373162e59},
		{"42", 0, 42},
		{"0", 18, 0},
	}
	for _, c := range cases {
		v, _ := new(big.Int).SetString(c.base, 10)
		got := Units(v, c.decimals)
		if math.Abs(got-c.want) > math.Abs(c.want)*1e-12 {
			t.Errorf("Units(%s, %d) = %v, want %v", c.base, c.decimals, got, c.want)
		}
	}
	if Units(nil, 18) != 0 {
		t.Errorf("nil amount must scale to zero")
	}
}

func TestSanitizeSymbol(t *testing.T) {
	cases := map[string]string{
		"USDT":                      "USDT",
		"USD\u20ae0":                "USDT0",
		"<script>alert(1)</script>": "scriptalert(1)/script",
		"A&B\"C'D`E":                "ABCDE",
		"  spaced   out  ":          "spaced out",
		"tab\tand\nnewline":         "tab and newline",
		"\x1b[31mred\x1b[0m":        "[31mred[0m",
		"evil\u202ereversed":        "evilreversed",
		"zero\u200bwidth":           "zerowidth",
		"":                          "",
		"\x00\x01":                  "",
		strings.Repeat("x", 80):     strings.Repeat("x", 32),
		"\U0001d5f1\U0001d5ff\U0001d5fc\U0001d5fd.vip": "\U0001d5f1\U0001d5ff\U0001d5fc\U0001d5fd.vip",
	}
	for in, want := range cases {
		if got := SanitizeSymbol(in); got != want {
			t.Errorf("SanitizeSymbol(%q) = %q, want %q", in, got, want)
		}
	}
	if n := len([]rune(SanitizeSymbol(strings.Repeat("a b ", 40)))); n > maxSymbolRunes {
		t.Errorf("sanitized symbol has %d runes, cap is %d", n, maxSymbolRunes)
	}
}

func TestDecodeSymbolAndDecimals(t *testing.T) {
	str := func(hexData string) Reply { return Reply{Result: []byte(`"` + hexData + `"`)} }
	bytes32 := "0x4d4b520000000000000000000000000000000000000000000000000000000000" // "MKR"
	cases := []struct {
		name  string
		reply Reply
		want  string
		ok    bool
	}{
		{"dynamic string", str(abiStringHex("USDC")), "USDC", true},
		{"bytes32 symbol", str(bytes32), "MKR", true},
		{"markup stripped", str(abiStringHex("<b>X</b>")), "bX/b", true},
		{"empty data", str("0x"), "", false},
		{"only zeros", str("0x" + strings.Repeat("0", 64)), "", false},
		{"length lies about the payload", str("0x" + strings.Repeat("0", 62) + "20" + strings.Repeat("f", 64)), "", false},
		{"node error", Reply{Err: &RPCError{Code: 3, Message: "execution reverted"}}, "", false},
		{"null", Reply{Result: []byte("null")}, "", false},
		{"not a string", Reply{Result: []byte("42")}, "", false},
	}
	for _, c := range cases {
		got, ok := decodeSymbol(c.reply)
		if got != c.want || ok != c.ok {
			t.Errorf("%s: decodeSymbol = %q %v, want %q %v", c.name, got, ok, c.want, c.ok)
		}
	}
	if d, ok := decodeDecimals(str(uintHex(6))); !ok || d != 6 {
		t.Errorf("decimals = %d %v", d, ok)
	}
	if _, ok := decodeDecimals(str(uintHex(200))); ok {
		t.Errorf("200 decimals must be rejected")
	}
	if _, ok := decodeDecimals(str("0x06")); ok {
		t.Errorf("a short word must be rejected")
	}
	if _, ok := decodeDecimals(Reply{Err: &RPCError{Message: "execution reverted"}}); ok {
		t.Errorf("an error reply must be rejected")
	}
}

const (
	swapSender = "0xa917cda5ac72a44c19187925eb849f4123b0d855"
	swapRouter = "0x00000000e91fc5bad977c0cc4ad60557c06886a2"
	wethMain   = "0xc02aaa39b223fe8d0a0e5c4f27ead9083c756cc2"
)

type swapFixture struct {
	Transaction rpcTx      `json:"transaction"`
	Receipt     rpcReceipt `json:"receipt"`
}

func TestDecodeLogsRecordedSwap(t *testing.T) {
	var fx swapFixture
	loadFixture(t, "eth_swap_tx.json", &fx)
	moves, skipped := decodeLogs(fx.Receipt.Logs, func(c string) bool { return c == wethMain })
	if skipped != 0 {
		t.Errorf("skipped = %d, want 0", skipped)
	}
	if len(moves) != 3 {
		t.Fatalf("got %d movements, want wrap + two transfers: %+v", len(moves), moves)
	}
	wrap := moves[0]
	if !wrap.wrap || wrap.from != wethMain || wrap.to != swapRouter || wrap.token != wethMain {
		t.Errorf("wrap movement is wrong: %+v", wrap)
	}
	if want, _ := new(big.Int).SetString("297029702970297029", 10); wrap.value.Cmp(want) != 0 {
		t.Errorf("wrap amount = %s, want %s", wrap.value, want)
	}
	for _, m := range moves[1:] {
		if m.kind != KindToken || m.wrap || !IsAddress(m.from) || !IsAddress(m.to) || m.value.Sign() <= 0 {
			t.Errorf("transfer movement is wrong: %+v", m)
		}
	}
	// without a vouched wrapped asset the Deposit log stays untouched
	plain, _ := decodeLogs(fx.Receipt.Logs, nil)
	if len(plain) != 2 {
		t.Errorf("got %d movements without wrap detection, want 2", len(plain))
	}
}

func TestDecodeLogsShapes(t *testing.T) {
	topicAddr := func(a string) string { return "0x" + strings.Repeat("0", 24) + a[2:] }
	alice, bob := "0x1111111111111111111111111111111111111111", "0x2222222222222222222222222222222222222222"
	token := "0x3333333333333333333333333333333333333333"
	word := func(n int) string { return uintHex(n)[2:] }

	logs := []rpcLog{
		// ERC-721: token id as fourth topic, no data
		{Address: token, Topics: []string{topicTransfer, topicAddr(alice), topicAddr(bob), uintHex(7777)}, Data: "0x"},
		// ERC-1155 single: id 5, value 3
		{Address: token, Topics: []string{topicTransferSingle, topicAddr(alice), topicAddr(alice), topicAddr(bob)}, Data: "0x" + word(5) + word(3)},
		// ERC-1155 batch: ids [1,2], values [10,20]
		{Address: token, Topics: []string{topicTransferBatch, topicAddr(alice), topicAddr(alice), topicAddr(bob)},
			Data: "0x" + word(64) + word(160) + word(2) + word(1) + word(2) + word(2) + word(10) + word(20)},
		// ERC-20 with truncated data: reported, not guessed
		{Address: token, Topics: []string{topicTransfer, topicAddr(alice), topicAddr(bob)}, Data: "0x1234"},
		// legacy layout with everything in data: reported, not guessed
		{Address: token, Topics: []string{topicTransfer}, Data: "0x" + word(1) + word(2) + word(3)},
		// batch whose arrays disagree in length
		{Address: token, Topics: []string{topicTransferBatch, topicAddr(alice), topicAddr(alice), topicAddr(bob)},
			Data: "0x" + word(64) + word(128) + word(1) + word(1) + word(2) + word(10) + word(20)},
		// unrelated event and an anonymous log
		{Address: token, Topics: []string{"0x" + strings.Repeat("ab", 32)}, Data: "0x"},
		{Address: token, Topics: nil, Data: "0x"},
	}
	moves, skipped := decodeLogs(logs, nil)
	if skipped != 3 {
		t.Errorf("skipped = %d, want 3", skipped)
	}
	if len(moves) != 4 {
		t.Fatalf("got %d movements, want 4: %+v", len(moves), moves)
	}
	if m := moves[0]; m.kind != KindNFT || m.tokenID.Int64() != 7777 || m.value != nil || m.from != alice || m.to != bob {
		t.Errorf("ERC-721 movement is wrong: %+v", m)
	}
	if m := moves[1]; m.kind != KindNFT || m.tokenID.Int64() != 5 || m.value.Int64() != 3 {
		t.Errorf("ERC-1155 single movement is wrong: %+v", m)
	}
	if a, b := moves[2], moves[3]; a.tokenID.Int64() != 1 || a.value.Int64() != 10 || b.tokenID.Int64() != 2 || b.value.Int64() != 20 {
		t.Errorf("ERC-1155 batch movements are wrong: %+v %+v", a, b)
	}
}

func TestWrapMirroredByMintIsNotCountedTwice(t *testing.T) {
	topicAddr := func(a string) string { return "0x" + strings.Repeat("0", 24) + a[2:] }
	user := "0x1111111111111111111111111111111111111111"
	weth := "0x82af49447d8a07e3bd95bd0d56f35241523fbab1"
	amount := uintHex(1000)
	logs := []rpcLog{
		{Address: weth, Topics: []string{topicTransfer, topicAddr(zeroAddress), topicAddr(user)}, Data: amount},
		{Address: weth, Topics: []string{topicDeposit, topicAddr(user)}, Data: amount},
		{Address: weth, Topics: []string{topicWithdrawal, topicAddr(user)}, Data: uintHex(400)},
	}
	moves, _ := decodeLogs(logs, func(c string) bool { return c == weth })
	if len(moves) != 2 {
		t.Fatalf("got %d movements, want the mint and the unwrap: %+v", len(moves), moves)
	}
	if moves[0].wrap || moves[0].from != zeroAddress {
		t.Errorf("the mint transfer must survive: %+v", moves[0])
	}
	if !moves[1].wrap || moves[1].from != user || moves[1].to != weth || moves[1].value.Int64() != 400 {
		t.Errorf("the unwrap must read user -> contract: %+v", moves[1])
	}
}

// three independent views of the same transaction must agree on what moved
func TestInternalTransfersAgreeAcrossSources(t *testing.T) {
	ch := mustChain(t, "ethereum")
	var root callFrame
	loadFixture(t, "eth_swap_calltrace.json", &root)
	var flat []flatTrace
	loadFixture(t, "eth_swap_flattrace.json", &flat)
	var page bsInternalPage
	loadFixture(t, "eth_swap_indexer.json", &page)

	fromCalls := callTraceMoves(ch, root)
	fromFlat := flatTraceMoves(ch, flat)
	fromIndex := indexerMoves(ch, page.Items, Transfer{}, nil)

	want := []Transfer{
		{Kind: KindInternal, From: swapRouter, To: wethMain, Asset: "ETH", Amount: 0.297029702970297029},
		{Kind: KindInternal, From: swapRouter, To: "0xb0999731f7c2581844658a9d2ced1be0077b7397", Asset: "ETH", Amount: 0.00297029702970297},
		{Kind: KindInternal, From: swapRouter, To: swapSender, Asset: "ETH", Amount: 1e-18},
	}
	for name, got := range map[string][]Transfer{"call trace": fromCalls, "flat trace": fromFlat, "indexer": fromIndex} {
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%s:\n got  %+v\n want %+v", name, got, want)
		}
	}
}

func TestRevertedFramesMoveNothing(t *testing.T) {
	ch := mustChain(t, "ethereum")
	a, b, c := "0x1111111111111111111111111111111111111111", "0x2222222222222222222222222222222222222222", "0x3333333333333333333333333333333333333333"
	root := callFrame{Type: "CALL", From: a, To: b, Value: "0x10", Calls: []callFrame{
		{Type: "CALL", From: b, To: c, Value: "0x5", Error: "execution reverted", Calls: []callFrame{
			{Type: "CALL", From: c, To: a, Value: "0x5"},
		}},
		{Type: "DELEGATECALL", From: b, To: c, Value: "0x10", Calls: []callFrame{
			{Type: "CALL", From: b, To: a, Value: "0x3"},
		}},
		{Type: "STATICCALL", From: b, To: c, Value: "0x0"},
		{Type: "CREATE", From: b, To: c, Value: "0x2"},
		{Type: "CALL", From: b, To: "", Value: "0x9"},
	}}
	got := callTraceMoves(ch, root)
	if len(got) != 2 || got[0].To != a || got[0].Amount != 3e-18 || got[1].To != c || got[1].Amount != 2e-18 {
		t.Errorf("call trace: %+v", got)
	}

	flat := []flatTrace{{Type: "call"}, {Type: "call", TraceAddress: []int{0}, Error: "Reverted"}, {Type: "call", TraceAddress: []int{0, 0}}, {Type: "call", TraceAddress: []int{1}}, {Type: "suicide", TraceAddress: []int{2}}}
	flat[0].Action.CallType, flat[0].Action.From, flat[0].Action.To, flat[0].Action.Value = "call", a, b, "0x10"
	flat[1].Action.CallType, flat[1].Action.From, flat[1].Action.To, flat[1].Action.Value = "call", b, c, "0x5"
	flat[2].Action.CallType, flat[2].Action.From, flat[2].Action.To, flat[2].Action.Value = "call", c, a, "0x5"
	flat[3].Action.CallType, flat[3].Action.From, flat[3].Action.To, flat[3].Action.Value = "call", b, a, "0x3"
	flat[4].Action.Address, flat[4].Action.RefundAddress, flat[4].Action.Balance = c, a, "0x7"
	gotFlat := flatTraceMoves(ch, flat)
	if len(gotFlat) != 2 || gotFlat[0].Amount != 3e-18 || gotFlat[1].From != c || gotFlat[1].To != a || gotFlat[1].Amount != 7e-18 {
		t.Errorf("flat trace: %+v", gotFlat)
	}
}

func TestClassifyTraceError(t *testing.T) {
	cases := []struct {
		err  error
		want traceState
	}{
		{errNoTrace, tracePruned},
		{&RPCError{Code: -32601, Message: "the method debug_traceTransaction does not exist/is not available"}, traceUnsupported},
		{&RPCError{Code: -32002, Message: "the resource trace_transaction is not available."}, traceUnsupported},
		{&RPCError{Code: -32000, Message: "transaction not found"}, tracePruned},
		{&RPCError{Code: -32000, Message: "missing trie node"}, tracePruned},
		{&RPCError{Code: -32000, Message: "execution timeout"}, traceFailed},
		{&netx.StatusError{Code: 403, Host: "node"}, traceUnsupported},
		{&netx.StatusError{Code: 401, Host: "node"}, traceUnsupported},
		{&netx.StatusError{Code: 400, Host: "node", Body: `{"error":{"message":"method is not available","code":-32601}}`}, traceUnsupported},
		{&netx.StatusError{Code: 400, Host: "node", Body: "Too many requests"}, traceFailed},
		{&netx.StatusError{Code: 500, Host: "node"}, traceFailed},
		{&netx.StatusError{Code: 429, Host: "node"}, traceFailed},
		{errors.New("context deadline exceeded"), traceFailed},
	}
	for _, c := range cases {
		if got := classifyTraceError(c.err); got != c.want {
			t.Errorf("classifyTraceError(%v) = %d, want %d", c.err, got, c.want)
		}
	}
}

func TestStatusAndFee(t *testing.T) {
	one, zero := "0x1", "0x0"
	var notes []string
	if statusOf(rpcTx{}, &rpcReceipt{Status: &one}, &notes) != StatusSuccess || statusOf(rpcTx{}, &rpcReceipt{Status: &zero}, &notes) != StatusFailed || len(notes) != 0 {
		t.Errorf("explicit status codes are misread")
	}
	// before Byzantium: a plain transfer succeeded, a call that burned its whole gas limit failed
	if got := statusOf(rpcTx{Input: "0x", Gas: "0x5208"}, &rpcReceipt{GasUsed: "0x5208"}, &notes); got != StatusSuccess {
		t.Errorf("plain pre-Byzantium transfer = %s", got)
	}
	if got := statusOf(rpcTx{Input: "0xa9059cbb", Gas: "0x15f90"}, &rpcReceipt{GasUsed: "0x15f90"}, &notes); got != StatusFailed {
		t.Errorf("pre-Byzantium call that burned its limit = %s", got)
	}
	if got := statusOf(rpcTx{Input: "0xa9059cbb", Gas: "0x15f90"}, &rpcReceipt{GasUsed: "0x9000"}, &notes); got != StatusSuccess {
		t.Errorf("pre-Byzantium call with gas left = %s", got)
	}
	if len(notes) != 3 || notes[0] != noteStatusAssumed {
		t.Errorf("inferred statuses must carry the note, got %v", notes)
	}

	// gasUsed * effectiveGasPrice + l1Fee
	fee := feeOf(rpcTx{GasPrice: "0x1"}, &rpcReceipt{GasUsed: "0x5208", EffectiveGasPrice: "0x3b9aca00", L1Fee: "0x2540be400"})
	if want := big.NewInt(21000*1_000_000_000 + 10_000_000_000); fee.Cmp(want) != 0 {
		t.Errorf("fee = %s, want %s", fee, want)
	}
	// receipts without an effective price fall back to the transaction gas price
	fee = feeOf(rpcTx{GasPrice: "0x2"}, &rpcReceipt{GasUsed: "0xa"})
	if fee.Int64() != 20 {
		t.Errorf("fallback fee = %s, want 20", fee)
	}
}

func TestWrapMirrorsPreserveTransferDirectionAndAmount(t *testing.T) {
	amount := big.NewInt(42)
	deposit := rawMove{kind: KindToken, token: wethMain, from: wethMain, to: swapRouter, value: amount, wrap: true}
	withdrawal := rawMove{kind: KindToken, token: wethMain, from: swapRouter, to: wethMain, value: amount, wrap: true}
	mint := rawMove{kind: KindToken, token: wethMain, from: zeroAddress, to: swapRouter, value: amount}
	burn := rawMove{kind: KindToken, token: wethMain, from: swapRouter, to: zeroAddress, value: amount}
	different := deposit
	different.value = big.NewInt(43)
	out := dropMirroredWraps([]rawMove{deposit, withdrawal, different, burn, mint})
	if len(out) != 3 || out[0] != different || out[1] != burn || out[2] != mint {
		t.Fatalf("wrong evidence retained: %+v", out)
	}
}

func TestFlatTraceRevertsAreIndependentOfProviderOrder(t *testing.T) {
	eth := mustChain(t, "ethereum")
	payment := flatTrace{Type: "call", TraceAddress: []int{2}}
	payment.Action.From, payment.Action.To = "0x1111111111111111111111111111111111111111", "0x2222222222222222222222222222222222222222"
	payment.Action.Value, payment.Action.CallType = "0x1", "call"
	child := payment
	child.TraceAddress = []int{1, 0, 1}
	failed := flatTrace{Error: "reverted", TraceAddress: []int{1}}
	nested := flatTrace{Error: "reverted", TraceAddress: []int{1, 0}}
	frames := []flatTrace{payment, child, nested, failed}
	if got := flatTraceMoves(eth, frames); len(got) != 1 {
		t.Fatalf("unexpected successful moves: %d", len(got))
	}
	if got := flatTraceMoves(eth, append(frames, flatTrace{Error: "reverted"})); len(got) != 0 {
		t.Fatal("reverted root retained value transfers")
	}
}
