package evmx

import (
	"context"
	"encoding/json"
	"errors"
	"math/big"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/d3xm0s/chainhound/internal/chainreg"
)

// echoIndex - a node that answers eth_echo(n) with n, so replies can be matched to calls
func echoIndex(c fakeCall) (any, *RPCError) {
	if len(c.Params) == 0 {
		return nil, &RPCError{Code: -32602, Message: "missing param"}
	}
	var n int
	if err := json.Unmarshal(c.Params[0], &n); err != nil {
		return nil, &RPCError{Code: -32602, Message: "bad param"}
	}
	return n, nil
}

func echoCalls(n int) []Call {
	calls := make([]Call, n)
	for i := range calls {
		calls[i] = Call{Method: "eth_echo", Params: []any{i}}
	}
	return calls
}

func checkEcho(t *testing.T, replies []Reply) {
	t.Helper()
	for i, r := range replies {
		var got int
		if r.Err != nil || json.Unmarshal(r.Result, &got) != nil || got != i {
			t.Errorf("reply %d = %s (err %v), want %d", i, r.Result, r.Err, i)
		}
	}
}

func TestBatchMatchesRepliesByID(t *testing.T) {
	net := newFakeNet(echoIndex)
	net.reverse = true
	c := NewClient(net)
	replies, err := c.Batch(context.Background(), unitChain("a.unit.test"), echoCalls(9))
	if err != nil {
		t.Fatal(err)
	}
	checkEcho(t, replies)
	if net.hits("a.unit.test") != 1 {
		t.Errorf("nine calls must travel in one request, got %d", net.hits("a.unit.test"))
	}
}

func TestBatchShrinksAfterRejection(t *testing.T) {
	net := newFakeNet(echoIndex)
	net.maxBatch["a.unit.test"] = 3
	c := NewClient(net)
	ch := unitChain("a.unit.test")
	replies, err := c.Batch(context.Background(), ch, echoCalls(7))
	if err != nil {
		t.Fatal(err)
	}
	checkEcho(t, replies)
	// 7 rejected, then 3 + 3 + 1
	if got := net.sizes["a.unit.test"]; len(got) != 4 || got[0] != 7 || got[1] != 3 || got[2] != 3 || got[3] != 1 {
		t.Errorf("request sizes = %v, want [7 3 3 1]", got)
	}
	// the lesson sticks: no oversized attempt the second time
	if _, err := c.Batch(context.Background(), ch, echoCalls(5)); err != nil {
		t.Fatal(err)
	}
	if got := net.sizes["a.unit.test"][4:]; len(got) != 2 || got[0] != 3 || got[1] != 2 {
		t.Errorf("second run sizes = %v, want [3 2]", got)
	}
}

func TestBatchFallsBackToSingleCalls(t *testing.T) {
	net := newFakeNet(echoIndex)
	net.maxBatch["a.unit.test"] = 1
	c := NewClient(net)
	replies, err := c.Batch(context.Background(), unitChain("a.unit.test"), echoCalls(4))
	if err != nil {
		t.Fatal(err)
	}
	checkEcho(t, replies)
	if got := net.sizes["a.unit.test"]; len(got) != 6 { // 4, 3, then four single calls
		t.Errorf("request sizes = %v, want one batch of 4, one of 3 and four singles", got)
	}
}

func TestBatchFailsOverAndRemembersTheGoodEndpoint(t *testing.T) {
	net := newFakeNet(echoIndex)
	net.status["a.unit.test"] = 500
	c := NewClient(net)
	ch := unitChain("a.unit.test", "b.unit.test")
	replies, err := c.Batch(context.Background(), ch, echoCalls(3))
	if err != nil {
		t.Fatal(err)
	}
	checkEcho(t, replies)
	if net.hits("a.unit.test") != 1 || net.hits("b.unit.test") != 1 {
		t.Errorf("hits a=%d b=%d, want 1 and 1", net.hits("a.unit.test"), net.hits("b.unit.test"))
	}
	if _, err := c.Batch(context.Background(), ch, echoCalls(2)); err != nil {
		t.Fatal(err)
	}
	if net.hits("a.unit.test") != 1 || net.hits("b.unit.test") != 2 {
		t.Errorf("the endpoint that answered must go first next time: a=%d b=%d", net.hits("a.unit.test"), net.hits("b.unit.test"))
	}
}

func TestBatchMovesTransientCallErrorsToTheNextEndpoint(t *testing.T) {
	net := newFakeNet(func(c fakeCall) (any, *RPCError) {
		var n int
		_ = json.Unmarshal(c.Params[0], &n)
		switch {
		case c.Host == "a.unit.test" && n == 1:
			return nil, &RPCError{Code: -32005, Message: "rate limit exceeded"}
		case n == 2:
			return nil, &RPCError{Code: 3, Message: "execution reverted"}
		}
		return n, nil
	})
	c := NewClient(net)
	replies, err := c.Batch(context.Background(), unitChain("a.unit.test", "b.unit.test"), echoCalls(3))
	if err != nil {
		t.Fatal(err)
	}
	if replies[0].Err != nil || replies[1].Err != nil {
		t.Errorf("calls 0 and 1 must succeed: %v %v", replies[0].Err, replies[1].Err)
	}
	if replies[2].Err == nil || !strings.Contains(replies[2].Err.Message, "reverted") {
		t.Errorf("a revert is the contract's answer and must be returned as is: %+v", replies[2])
	}
	// b saw only the rate limited call: the revert was not shopped around
	if got := net.sizes["b.unit.test"]; len(got) != 1 || got[0] != 1 {
		t.Errorf("second endpoint request sizes = %v, want [1]", got)
	}
}

func TestBatchReportsWhenNothingAnswers(t *testing.T) {
	net := newFakeNet(echoIndex)
	net.status["a.unit.test"], net.status["b.unit.test"] = 503, 429
	c := NewClient(net)
	_, err := c.Batch(context.Background(), unitChain("a.unit.test", "b.unit.test"), echoCalls(2))
	if err == nil || !strings.Contains(err.Error(), "no rpc endpoint answered") {
		t.Fatalf("err = %v", err)
	}
	if _, err := c.Batch(context.Background(), chainreg.Chain{Key: "bare"}, echoCalls(1)); err == nil {
		t.Errorf("a chain without endpoints must fail loudly")
	}
	if replies, err := c.Batch(context.Background(), unitChain("a.unit.test"), nil); err != nil || replies != nil {
		t.Errorf("an empty batch is a no-op, got %v %v", replies, err)
	}
}

func TestTransientClassification(t *testing.T) {
	yes := []*RPCError{
		{Code: -32005, Message: "limit exceeded"}, {Code: -32000, Message: "Too Many Requests"},
		{Code: -32602, Message: "Archive requests require a personal token"},
		{Code: -32000, Message: "requested height 10 has been pruned"}, {Code: codeNoReply, Message: "no reply"},
		{Code: -32000, Message: "header not found"},
	}
	no := []*RPCError{
		{Code: 3, Message: "execution reverted"}, {Code: -32000, Message: "execution reverted: rate limit exceeded by user"},
		{Code: -32602, Message: "invalid argument 0: hex string has length 3"}, nil,
	}
	for _, e := range yes {
		if !transient(e) {
			t.Errorf("%v must be transient", e)
		}
	}
	for _, e := range no {
		if transient(e) {
			t.Errorf("%v must be final", e)
		}
	}
}

// scriptedAccount - node answers for the presence scan: 1 native unit, nonce 5,
// five USDT on ethereum, bytecode on arbitrum, a delegation on base
func scriptedAccount(c fakeCall) (any, *RPCError) {
	switch c.Method {
	case "eth_getBalance":
		return "0xde0b6b3a7640000", nil
	case "eth_getTransactionCount":
		return "0x5", nil
	case "eth_getCode":
		switch {
		case strings.Contains(c.Host, "arbitrum") || strings.Contains(c.Host, "arb1"):
			return "0x6080604052", nil
		case strings.Contains(c.Host, "base"):
			return "0xef0100" + strings.Repeat("ab", 20), nil
		}
		return "0x", nil
	case "eth_call":
		to, data := paramCall(c)
		if !strings.HasPrefix(data, selBalanceOf) {
			return nil, &RPCError{Code: 3, Message: "execution reverted"}
		}
		if to == "0xdac17f958d2ee523a2206206994597c13d831ec7" && strings.Contains(c.Host, "eth") {
			return uintHex(5_000_000), nil
		}
		return uintHex(0), nil
	}
	return nil, &RPCError{Code: -32601, Message: "method not found"}
}

func TestPresenceAcrossChains(t *testing.T) {
	net := newFakeNet(scriptedAccount)
	net.status["rpc.monad.xyz"] = 500
	c := NewClient(net)
	res := c.Presence(context.Background(), "0x28C6c06298d514Db089934071355E5743bf21d60")
	if len(res) != len(chainreg.EVM()) {
		t.Fatalf("got %d chains, want %d", len(res), len(chainreg.EVM()))
	}
	byKey := map[string]ChainPresence{}
	for _, p := range res {
		byKey[p.Chain] = p
	}

	eth := byKey["ethereum"]
	if !eth.Active || eth.Native != 1 || eth.Nonce != 5 || eth.IsContract || eth.NativeAsset != "ETH" || eth.Error != "" {
		t.Errorf("ethereum: %+v", eth)
	}
	if len(eth.Tokens) != 1 || eth.Tokens[0].Asset != "USDT" || eth.Tokens[0].Amount != 5 {
		t.Errorf("ethereum tokens: %+v", eth.Tokens)
	}
	if !strings.Contains(eth.ExplorerURL, "0x28c6c06298d514db089934071355e5743bf21d60") {
		t.Errorf("explorer url: %q", eth.ExplorerURL)
	}
	if !byKey["arbitrum"].IsContract || byKey["arbitrum"].Delegate != "" {
		t.Errorf("arbitrum must be a contract: %+v", byKey["arbitrum"])
	}
	if b := byKey["base"]; b.IsContract || b.Delegate != "0x"+strings.Repeat("ab", 20) || !b.Active {
		t.Errorf("base must be a delegated account, not a contract: %+v", b)
	}

	monad := byKey["monad"]
	if monad.Error == "" || monad.Active || monad.Native != 0 {
		t.Errorf("a chain that did not answer must carry an error and stay inactive: %+v", monad)
	}
	if last := res[len(res)-1]; last.Chain != "monad" {
		t.Errorf("the unreadable chain must sort last, got %s", last.Chain)
	}
	if res[0].Chain != "ethereum" {
		t.Errorf("registry order must be kept among active chains, first is %s", res[0].Chain)
	}
	if c.Presence(context.Background(), "not-an-address") != nil {
		t.Errorf("invalid input must yield nil")
	}
}

func TestPresenceFlagsUnreadTokens(t *testing.T) {
	net := newFakeNet(func(c fakeCall) (any, *RPCError) {
		if c.Method == "eth_call" {
			return nil, &RPCError{Code: -32000, Message: "execution aborted (timeout = 5s)"}
		}
		return scriptedAccount(c)
	})
	c := NewClient(net)
	p := c.presenceOn(context.Background(), mustChain(t, "ethereum"), "0x28c6c06298d514db089934071355e5743bf21d60")
	if p.Error != "" || !p.Active || len(p.Tokens) != 0 {
		t.Errorf("account data was readable: %+v", p)
	}
	if !strings.Contains(p.Warning, "USDT") {
		t.Errorf("unread token balances must be named, warning = %q", p.Warning)
	}
}

// swapNode - serves the recorded swap transaction the way a full node would
func swapNode(t *testing.T, traces bool) func(c fakeCall) (any, *RPCError) {
	var fx swapFixture
	loadFixture(t, "eth_swap_tx.json", &fx)
	var tx, receipt any
	raw, _ := json.Marshal(fx.Transaction)
	_ = json.Unmarshal(raw, &tx)
	raw, _ = json.Marshal(fx.Receipt)
	_ = json.Unmarshal(raw, &receipt)
	var trace any
	loadFixture(t, "eth_swap_calltrace.json", &trace)
	hash := strings.ToLower(fx.Transaction.Hash)

	return func(c fakeCall) (any, *RPCError) {
		switch c.Method {
		case "eth_getTransactionByHash":
			if strings.ToLower(paramString(c, 0)) == hash {
				return tx, nil
			}
			return nil, nil
		case "eth_getTransactionReceipt":
			if strings.ToLower(paramString(c, 0)) == hash {
				return receipt, nil
			}
			return nil, nil
		case "eth_getBlockByNumber":
			return map[string]any{"number": paramString(c, 0), "timestamp": "0x6b0861fb"}, nil
		case "debug_traceTransaction":
			if traces {
				return trace, nil
			}
			return nil, &RPCError{Code: -32601, Message: "the method debug_traceTransaction does not exist/is not available"}
		case "trace_transaction":
			return nil, &RPCError{Code: -32601, Message: "the method trace_transaction does not exist/is not available"}
		case "eth_call":
			_, data := paramCall(c)
			switch data {
			case selSymbol:
				return abiStringHex("PEPE<img src=x>"), nil
			case selDecimals:
				return uintHex(9), nil
			}
		}
		return nil, &RPCError{Code: -32601, Message: "method not found"}
	}
}

func TestDecodeRecordedSwap(t *testing.T) {
	net := newFakeNet(swapNode(t, true))
	c := NewClient(net)
	ch := unitChain("a.unit.test")
	ch.Key = "unit-swap"
	// vouch for the wrapped asset the way the registry does for real chains
	trackedIndex[ch.Key] = map[string]Asset{wethMain: {Symbol: "WETH", Address: wethMain, Decimals: 18, Wrapped: true}}
	defer delete(trackedIndex, ch.Key)

	const hash = "0x51849cdb068dfe326d82c1ec325ad5b4268d8751e358435cfd80be066102df0b"
	tx, err := c.DecodeTx(context.Background(), ch, strings.ToUpper(hash[:2])+hash[2:])
	if err != nil {
		t.Fatal(err)
	}
	if tx.Hash != hash || tx.Chain != ch.Key || tx.Status != StatusSuccess || tx.Block != 26500653 || tx.Timestamp == 0 {
		t.Errorf("header fields: %+v", tx)
	}
	if tx.From != swapSender || tx.To != swapRouter || tx.Selector != "0x1dcd4dad" || tx.Method != "" || tx.Nonce != 0x79 {
		t.Errorf("call fields: from=%s to=%s selector=%s method=%q nonce=%d", tx.From, tx.To, tx.Selector, tx.Method, tx.Nonce)
	}
	if tx.Value != 0.3 || tx.FeeAsset != "ETH" {
		t.Errorf("value=%v fee asset=%s", tx.Value, tx.FeeAsset)
	}
	wantFee := Units(new(big.Int).Mul(big.NewInt(0x3643d), big.NewInt(0x38847063e)), 18)
	if tx.Fee != wantFee || tx.Fee <= 0 {
		t.Errorf("fee = %v, want %v", tx.Fee, wantFee)
	}

	kinds := map[string]int{}
	for _, tr := range tx.Transfers {
		kinds[tr.Kind]++
		if strings.ContainsAny(tr.Asset, "<>") {
			t.Errorf("unsanitized symbol reached the output: %q", tr.Asset)
		}
	}
	if kinds[KindNative] != 1 || kinds[KindInternal] != 3 || kinds[KindToken] != 3 || len(tx.Transfers) != 7 {
		t.Fatalf("movement kinds = %v, want 1 native, 3 internal, 3 token", kinds)
	}
	if first := tx.Transfers[0]; first.Kind != KindNative || first.From != swapSender || first.To != swapRouter || first.Amount != 0.3 {
		t.Errorf("native movement: %+v", first)
	}
	wrap := tx.Transfers[4]
	if wrap.Asset != "WETH" || wrap.From != wethMain || wrap.To != swapRouter || wrap.Amount != 0.297029702970297029 {
		t.Errorf("wrap movement: %+v", wrap)
	}
	unknown := tx.Transfers[6]
	if unknown.Asset != "PEPEimg src=x" || unknown.AssetAddr != "0xc2e886422182d778fb05495ea22399e3aa2e2ec3" || unknown.Amount <= 0 || unknown.AmountRaw != "" {
		t.Errorf("token read from its contract: %+v", unknown)
	}
	if len(tx.Notes) != 0 {
		t.Errorf("a complete decode needs no notes, got %v", tx.Notes)
	}

	// a mined transaction is immutable: the second decode costs no request
	before := net.total()
	again, err := c.DecodeTx(context.Background(), ch, hash)
	if err != nil || len(again.Transfers) != 7 {
		t.Fatalf("cached decode: %v %+v", err, again)
	}
	if net.total() != before {
		t.Errorf("cached decode made %d request(s)", net.total()-before)
	}
	again.Transfers[0].Amount = 99 // callers own their copy
	if third, _ := c.DecodeTx(context.Background(), ch, hash); third.Transfers[0].Amount != 0.3 {
		t.Errorf("the cache was mutated through a returned value")
	}
}

func TestDecodeWithoutTracesSaysSo(t *testing.T) {
	c := NewClient(newFakeNet(swapNode(t, false)))
	ch := unitChain("a.unit.test")
	ch.Key = "unit-notrace"
	tx, err := c.DecodeTx(context.Background(), ch, "0x51849cdb068dfe326d82c1ec325ad5b4268d8751e358435cfd80be066102df0b")
	if err != nil {
		t.Fatal(err)
	}
	for _, tr := range tx.Transfers {
		if tr.Kind == KindInternal {
			t.Errorf("no trace source, yet an internal movement appeared: %+v", tr)
		}
	}
	found := false
	for _, n := range tx.Notes {
		found = found || n == noteNoTraces
	}
	if !found {
		t.Errorf("missing internal transfers must be stated, notes = %v", tx.Notes)
	}
}

func TestDecodePendingFailedAndMissing(t *testing.T) {
	const hash = "0x" + "ab" + "00000000000000000000000000000000000000000000000000000000000000"
	mined, failed := "0x10", "0x0"
	base := map[string]any{"hash": hash, "from": swapSender, "to": swapRouter, "value": "0xde0b6b3a7640000", "input": "0xa9059cbb", "gas": "0x5208", "gasPrice": "0x1", "nonce": "0x1"}

	pending := newFakeNet(func(c fakeCall) (any, *RPCError) {
		if c.Method == "eth_getTransactionByHash" {
			return base, nil
		}
		return nil, nil
	})
	tx, err := NewClient(pending).DecodeTx(context.Background(), unitChain("a.unit.test"), hash)
	if err != nil || tx.Status != StatusPending || len(tx.Transfers) != 0 || tx.Method != "transfer" || len(tx.Notes) != 1 {
		t.Errorf("pending: %v %+v", err, tx)
	}

	reverted := newFakeNet(func(c fakeCall) (any, *RPCError) {
		switch c.Method {
		case "eth_getTransactionByHash":
			m := map[string]any{"blockNumber": mined, "blockTimestamp": "0x64"}
			for k, v := range base {
				m[k] = v
			}
			return m, nil
		case "eth_getTransactionReceipt":
			return map[string]any{"transactionHash": hash, "blockNumber": mined, "status": failed, "gasUsed": "0x5208", "effectiveGasPrice": "0x3b9aca00", "logs": []any{}}, nil
		}
		return nil, nil
	})
	ch := unitChain("a.unit.test")
	ch.Key = "unit-reverted"
	tx, err = NewClient(reverted).DecodeTx(context.Background(), ch, hash)
	if err != nil || tx.Status != StatusFailed || len(tx.Transfers) != 0 || tx.Fee != 0.000021 || tx.Timestamp != 100 {
		t.Errorf("reverted: %v %+v", err, tx)
	}

	noReceipt := newFakeNet(func(c fakeCall) (any, *RPCError) {
		if c.Method == "eth_getTransactionByHash" {
			m := map[string]any{"blockNumber": mined}
			for k, v := range base {
				m[k] = v
			}
			return m, nil
		}
		return nil, nil
	})
	ch.Key = "unit-noreceipt"
	tx, err = NewClient(noReceipt).DecodeTx(context.Background(), ch, hash)
	if err != nil || tx.Status != StatusUnknown || len(tx.Transfers) != 0 || len(tx.Notes) != 2 {
		t.Errorf("mined without a reachable receipt: %v %+v", err, tx)
	}

	empty := newFakeNet(func(c fakeCall) (any, *RPCError) { return nil, nil })
	if _, err := NewClient(empty).DecodeTx(context.Background(), unitChain("a.unit.test"), hash); !errors.Is(err, ErrNotFound) {
		t.Errorf("unknown hash: err = %v, want ErrNotFound", err)
	}
	if _, err := NewClient(empty).DecodeTx(context.Background(), unitChain("a.unit.test"), "0x1234"); err == nil || errors.Is(err, ErrNotFound) {
		t.Errorf("malformed hash must be rejected as input, err = %v", err)
	}
}

func TestRejectsMismatchedRPCObjects(t *testing.T) {
	const hash = "0x51849cdb068dfe326d82c1ec325ad5b4268d8751e358435cfd80be066102df0b"
	ch := unitChain("a.unit.test")
	ch.Key = "unit-wrong-objects"
	bad := NewClient(newFakeNet(func(c fakeCall) (any, *RPCError) {
		return map[string]any{"hash": "0xdead"}, nil
	}))
	if tx, err := bad.DecodeTx(context.Background(), ch, hash); tx != nil || err == nil || errors.Is(err, ErrNotFound) {
		t.Fatalf("wrong transaction: %+v, %v", tx, err)
	}
	node := swapNode(t, true)
	bad = NewClient(newFakeNet(func(c fakeCall) (any, *RPCError) {
		switch c.Method {
		case "eth_getTransactionByHash":
			obj, err := node(c)
			delete(obj.(map[string]any), "blockTimestamp")
			return obj, err
		case "eth_getTransactionReceipt":
			obj, err := node(c)
			obj.(map[string]any)["transactionHash"] = "0xdead"
			return obj, err
		case "eth_getBlockByNumber":
			return map[string]any{"number": "0x1", "timestamp": "0x2"}, nil
		}
		return node(c)
	}))
	tx, err := bad.DecodeTx(context.Background(), ch, hash)
	if err != nil || tx.Status != StatusUnknown || tx.Timestamp != 0 || len(tx.Transfers) != 0 {
		t.Fatalf("wrong receipt or timestamp: %+v, %v", tx, err)
	}
}

func TestLocateTellsMissFromUncertainty(t *testing.T) {
	const hash = "0x" + "cd" + "00000000000000000000000000000000000000000000000000000000000000"
	tx := map[string]any{"hash": hash, "blockNumber": "0x1"}
	null := func(c fakeCall) (any, *RPCError) { return nil, nil }

	// every endpoint answered null: a clean miss
	c := NewClient(newFakeNet(null))
	if loc, err := c.locate(context.Background(), unitChain("a.unit.test", "b.unit.test"), hash); loc != nil || err != nil {
		t.Errorf("clean miss: %v %v", loc, err)
	}

	// a pruned endpoint says no while the other one is down: nothing is known
	net := newFakeNet(null)
	net.status["full.unit.test"] = 502
	c = NewClient(net)
	if loc, err := c.locate(context.Background(), unitChain("x.publicnode.com", "full.unit.test"), hash); loc != nil || err == nil {
		t.Errorf("pruned no + silent endpoint must be reported as uncertain: %v %v", loc, err)
	}

	// a full-history endpoint says no: that settles it even if another one is down
	net = newFakeNet(null)
	net.status["x.publicnode.com"] = 403
	c = NewClient(net)
	if loc, err := c.locate(context.Background(), unitChain("x.publicnode.com", "full.unit.test"), hash); loc != nil || err != nil {
		t.Errorf("authoritative miss: %v %v", loc, err)
	}

	// nobody answered at all
	net = newFakeNet(null)
	net.status["a.unit.test"], net.status["b.unit.test"] = 500, 500
	c = NewClient(net)
	if loc, err := c.locate(context.Background(), unitChain("a.unit.test", "b.unit.test"), hash); loc != nil || err == nil || !strings.Contains(err.Error(), "no endpoint answered") {
		t.Errorf("total failure: %v %v", loc, err)
	}

	// one positive answer is enough, and that endpoint is asked first afterwards
	net = newFakeNet(func(c fakeCall) (any, *RPCError) {
		if c.Host == "full.unit.test" && c.Method == "eth_getTransactionByHash" {
			return tx, nil
		}
		return nil, nil
	})
	c = NewClient(net)
	ch := unitChain("x.publicnode.com", "full.unit.test")
	loc, err := c.locate(context.Background(), ch, hash)
	if err != nil || loc == nil || loc.Pending || hostOf(loc.endpoint) != "full.unit.test" {
		t.Fatalf("positive answer: %+v %v", loc, err)
	}
	if got := c.endpoints(ch)[0]; hostOf(got) != "full.unit.test" {
		t.Errorf("preferred endpoint = %s", got)
	}

	found, failed := c.FindTx(context.Background(), []chainreg.Chain{ch}, hash)
	if len(found) != 1 || failed != nil {
		t.Errorf("FindTx: %v %v", found, failed)
	}
	if found, failed := c.FindTx(context.Background(), []chainreg.Chain{ch}, "nonsense"); found != nil || failed != nil {
		t.Errorf("FindTx must ignore malformed input: %v %v", found, failed)
	}
}

func TestContextCancellationStopsWork(t *testing.T) {
	net := newFakeNet(echoIndex)
	c := NewClient(net)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	start := time.Now()
	if _, err := c.Batch(ctx, unitChain("a.unit.test", "b.unit.test"), echoCalls(2)); err == nil {
		t.Errorf("a cancelled context must fail the batch")
	}
	if time.Since(start) > time.Second {
		t.Errorf("cancellation was not honoured promptly")
	}
}

type staticRPCReply string

func (r staticRPCReply) RoundTrip(*http.Request) (*http.Response, error) {
	return httpReply(http.StatusOK, []byte(r)), nil
}

func TestRPCRejectsUnidentifiedOrAmbiguousAnswers(t *testing.T) {
	for _, tc := range []struct {
		doc   string
		calls int
	}{
		{`{"id":2,"result":null}`, 1}, {`{"id":1}`, 1},
		{`[{"id":1,"result":null},{"id":1,"result":"0x1"},{"id":2,"result":null}]`, 2},
		{`[{"id":1,"result":"0x1","error":{"code":1,"message":"error"}},{"id":2,"result":null}]`, 2},
	} {
		c := NewClient(staticRPCReply(tc.doc))
		r, err := c.BatchOn(context.Background(), "https://node.unit.test", echoCalls(tc.calls))
		if err == nil && (len(r) != tc.calls || r[0].Err == nil) {
			t.Errorf("unattributable RPC reply became usable: %s, %+v", tc.doc, r)
		}
		if tc.calls == 2 && (err != nil || r[1].Err != nil || !r[1].Null()) {
			t.Errorf("independent explicit null was lost: %s, %+v, %v", tc.doc, r, err)
		}
	}
}

func TestMalformedPresenceDoesNotEstablishActivity(t *testing.T) {
	for _, tc := range []struct{ method, value string }{
		{"eth_getBalance", "0x"}, {"eth_getTransactionCount", ""},
		{"eth_getCode", "not bytecode"}, {"eth_getCode", "0xabc"}, {"eth_call", "0x"},
	} {
		net := newFakeNet(func(c fakeCall) (any, *RPCError) {
			if c.Method == tc.method {
				return tc.value, nil
			}
			switch c.Method {
			case "eth_getCode":
				return "0x", nil
			case "eth_call":
				return uintHex(0), nil
			default:
				return "0x0", nil
			}
		})
		p := NewClient(net).presenceOn(context.Background(), mustChain(t, "ethereum"), "0x0000000000000000000000000000000000001234")
		if p.Active || p.IsContract || p.Delegate != "" || (tc.method == "eth_call" && (p.Warning == "" || p.Error != "")) || (tc.method != "eth_call" && p.Error == "") {
			t.Errorf("malformed %s %q: %+v", tc.method, tc.value, p)
		}
	}
}
