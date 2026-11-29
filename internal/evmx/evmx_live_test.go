package evmx

import (
	"context"
	"encoding/json"
	"os"
	"testing"
	"time"

	"github.com/d3xm0s/chainhound/internal/chainreg"
)

// live tests talk to public endpoints, run them with CHAINHOUND_LIVE=1
func requireLive(t *testing.T) {
	t.Helper()
	if os.Getenv("CHAINHOUND_LIVE") != "1" {
		t.Skip("set CHAINHOUND_LIVE=1 to run tests against public endpoints")
	}
}

func mustChain(t *testing.T, key string) chainreg.Chain {
	t.Helper()
	ch, ok := chainreg.ByKey(key)
	if !ok {
		t.Fatalf("chain %q is not registered", key)
	}
	return ch
}

// freshTxWithLogs - a transaction with logs from a recent block of the chain
func freshTxWithLogs(t *testing.T, ctx context.Context, ch chainreg.Chain) string {
	t.Helper()
	replies, err := rpc.Batch(ctx, ch, []Call{{Method: "eth_getBlockByNumber", Params: []any{"latest", false}}})
	if err != nil || replies[0].Err != nil || replies[0].Null() {
		t.Fatalf("%s: latest block not available: %v %v", ch.Key, err, replies)
	}
	var block struct {
		Transactions []string `json:"transactions"`
	}
	if err := json.Unmarshal(replies[0].Result, &block); err != nil {
		t.Fatalf("%s: malformed block: %v", ch.Key, err)
	}
	for i, hash := range block.Transactions {
		if i >= 12 {
			break
		}
		rc, err := rpc.Batch(ctx, ch, []Call{{Method: "eth_getTransactionReceipt", Params: []any{hash}}})
		if err != nil || rc[0].Err != nil || rc[0].Null() {
			continue
		}
		var receipt rpcReceipt
		if json.Unmarshal(rc[0].Result, &receipt) != nil || receipt.Status == nil || *receipt.Status != "0x1" {
			continue
		}
		if moves, _ := decodeLogs(receipt.Logs, nil); len(moves) > 0 {
			return hash
		}
	}
	t.Skipf("%s: no transaction with transfer logs in the first entries of the latest block", ch.Key)
	return ""
}

func TestLivePresence(t *testing.T) {
	requireLive(t)
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	defer cancel()
	start := time.Now()
	res := Presence(ctx, "0x28C6c06298d514Db089934071355E5743bf21d60")
	t.Logf("presence over %d chains took %s", len(res), time.Since(start).Round(time.Millisecond))
	if len(res) != len(chainreg.EVM()) {
		t.Fatalf("got %d chains, want %d", len(res), len(chainreg.EVM()))
	}
	active, failed := 0, 0
	for _, p := range res {
		switch {
		case p.Error != "":
			failed++
			t.Logf("  %-10s ERROR %s", p.Chain, p.Error)
		case p.Active:
			active++
			t.Logf("  %-10s native=%.6f %s nonce=%d contract=%v tokens=%d %s", p.Chain, p.Native, p.NativeAsset, p.Nonce, p.IsContract, len(p.Tokens), p.Warning)
		}
		if p.Error != "" && p.Active {
			t.Errorf("%s: a failed chain must not be reported as active", p.Chain)
		}
	}
	if active < 3 {
		t.Errorf("only %d active chains for a major exchange wallet, want at least 3", active)
	}
	if failed > len(res)/3 {
		t.Errorf("%d of %d chains failed", failed, len(res))
	}
	seenInactive := false
	for _, p := range res {
		if !p.Active {
			seenInactive = true
		} else if seenInactive {
			t.Errorf("active chain %s is listed after an inactive one", p.Chain)
		}
	}
}

func TestLiveDecodeAndFind(t *testing.T) {
	requireLive(t)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	eth := mustChain(t, "ethereum")
	hash := freshTxWithLogs(t, ctx, eth)

	start := time.Now()
	tx, err := DecodeTx(ctx, eth, hash)
	if err != nil {
		t.Fatalf("decode %s: %v", hash, err)
	}
	t.Logf("decode took %s: status=%s method=%q fee=%.6f %s transfers=%d notes=%v", time.Since(start).Round(time.Millisecond), tx.Status, tx.Method, tx.Fee, tx.FeeAsset, len(tx.Transfers), tx.Notes)
	if tx.Status != StatusSuccess || tx.Timestamp == 0 || tx.Block == 0 || tx.Fee <= 0 || len(tx.Transfers) == 0 {
		t.Errorf("incomplete decode: %+v", tx)
	}
	for _, tr := range tx.Transfers {
		if tr.From == "" || tr.To == "" || tr.Asset == "" {
			t.Errorf("transfer with empty fields: %+v", tr)
		}
	}

	start = time.Now()
	found, failed := FindTx(ctx, hash)
	t.Logf("find over %d chains took %s, uncertain chains: %v", len(chainreg.EVM()), time.Since(start).Round(time.Millisecond), failed)
	onEth := false
	for _, loc := range found {
		if loc.Chain.Key == "ethereum" {
			onEth = true
		}
	}
	if !onEth {
		t.Errorf("hash %s was not located on ethereum, found on %d chain(s)", hash, len(found))
	}
}

// old transactions prove the failover: the first registered endpoint of these
// chains is pruned and answers null or refuses the receipt
func TestLiveOldTransactions(t *testing.T) {
	requireLive(t)
	cases := map[string]string{
		"ethereum": "0x6b052b65f6945f9fa48068255c56ad4c45eb90ab2884655ad4af9601ea46a2a8",
		"bsc":      "0xabc6a38caa959f1800d31fc24b9758006938b2abdb566a39dad4735d050df429",
		"base":     "0xf8d52eaf0a3e49432b8112079658327a4fd924bb42d7f4e751bdbf7fd4da831f",
		"arbitrum": "0x1e294cf9f00a2cbfd00ebbcf1e80e9f3cd23d6c35f38dec1306408a66e357a60",
		"optimism": "0xb9a02c6f685636cbd06be47c8a62c0935ae568b9d70ddbae4bb7b1e4a208854e",
	}
	for key, hash := range cases {
		key, hash := key, hash
		t.Run(key, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
			defer cancel()
			tx, err := DecodeTx(ctx, mustChain(t, key), hash)
			if err != nil {
				t.Fatalf("decode: %v", err)
			}
			t.Logf("status=%s block=%d ts=%d fee=%.8f transfers=%d notes=%v", tx.Status, tx.Block, tx.Timestamp, tx.Fee, len(tx.Transfers), tx.Notes)
			if tx.Status != StatusSuccess && tx.Status != StatusFailed {
				t.Errorf("status %q: the receipt was not reached through failover", tx.Status)
			}
			if tx.Timestamp == 0 {
				t.Errorf("no block timestamp")
			}
		})
	}
}

// native value moved by contract code comes from the chain's Blockscout index
func TestLiveInternalTransfers(t *testing.T) {
	requireLive(t)
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	defer cancel()
	const hash = "0x51849cdb068dfe326d82c1ec325ad5b4268d8751e358435cfd80be066102df0b"
	tx, err := DecodeTx(ctx, mustChain(t, "ethereum"), hash)
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	kinds := map[string]int{}
	for _, tr := range tx.Transfers {
		kinds[tr.Kind]++
	}
	t.Logf("method=%q selector=%s fee=%.6f kinds=%v notes=%v", tx.Method, tx.Selector, tx.Fee, kinds, tx.Notes)
	if kinds[KindNative] != 1 || kinds[KindInternal] == 0 || kinds[KindToken] == 0 {
		t.Errorf("want one native, some internal and some token movements, got %v", kinds)
	}
}

// every tracked asset must still answer with the decimals the table claims
func TestLiveTrackedAssets(t *testing.T) {
	requireLive(t)
	for _, ch := range chainreg.EVM() {
		ch := ch
		assets := TrackedAssets(ch.Key)
		if len(assets) == 0 {
			t.Errorf("%s: no tracked assets", ch.Key)
			continue
		}
		t.Run(ch.Key, func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
			defer cancel()
			calls := make([]Call, 0, len(assets)*2)
			for _, a := range assets {
				calls = append(calls,
					Call{Method: "eth_call", Params: []any{map[string]string{"to": a.Address, "data": selSymbol}, "latest"}},
					Call{Method: "eth_call", Params: []any{map[string]string{"to": a.Address, "data": selDecimals}, "latest"}},
				)
			}
			replies, err := rpc.Batch(ctx, ch, calls)
			if err != nil {
				t.Fatalf("rpc: %v", err)
			}
			for i, a := range assets {
				sym, okS := decodeSymbol(replies[i*2])
				dec, okD := decodeDecimals(replies[i*2+1])
				if !okS || !okD {
					t.Errorf("%s %s: contract did not answer (symbol ok=%v decimals ok=%v, errs %v %v)", a.Symbol, a.Address, okS, okD, replies[i*2].Err, replies[i*2+1].Err)
					continue
				}
				if dec != a.Decimals {
					t.Errorf("%s %s: decimals on chain %d, table %d", a.Symbol, a.Address, dec, a.Decimals)
				}
				if sym != a.Symbol {
					t.Logf("%s: on-chain symbol %q is displayed as %q", a.Address, sym, a.Symbol)
				}
			}
		})
	}
}
