package bridge

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

const (
	hashA = "0x12dff6b69e63cfc9f4b79c0007af44cb738507c0409b5d5685e71feadc3819a2"
	hashB = "0xa7c14f45e7ad1720fc1fe18b09ae30e58370105ab52fde9d6de0883e71e2084c"
	hashC = "0x54dff69ef33e199e6daa702588636efeeb886e6f8916391ab951eb8525f1d92f"
)

// stub - scripted provider for exercising the fan-out without a network
type stub struct {
	base
	tx func(ctx context.Context, hash string) ([]Transfer, error)
}

func (s stub) byTx(ctx context.Context, hash string, _ hashKind) ([]Transfer, error) {
	return s.tx(ctx, hash)
}

func newStub(key string, kinds []hashKind, tx func(context.Context, string) ([]Transfer, error)) stub {
	return stub{base: base{key: key, name: strings.ToUpper(key), url: "https://example.org", tx: kinds}, tx: tx}
}

func transfer(src, dst string) Transfer {
	var t Transfer
	t.Source.Chain, t.Source.TxHash = "polygon", src
	t.Dest.Chain, t.Dest.TxHash = "ethereum", dst
	t.Status = StatusCompleted
	return t
}

func resolveWith(providers []provider, hash string) ([]Transfer, []Attempt) {
	kind := classifyHash(hash)
	return fanOut(context.Background(), providers, func(p provider) (bool, func(context.Context) ([]Transfer, error)) {
		if !p.acceptsTx(kind) {
			return false, nil
		}
		return true, func(c context.Context) ([]Transfer, error) { return p.byTx(c, hash, kind) }
	})
}

func TestFanOutReportsEveryProvider(t *testing.T) {
	evm := []hashKind{hashEVM}
	providers := []provider{
		newStub("hit", evm, func(context.Context, string) ([]Transfer, error) {
			return []Transfer{transfer(hashA, hashB)}, nil
		}),
		newStub("miss", evm, func(context.Context, string) ([]Transfer, error) { return nil, nil }),
		newStub("down", evm, func(context.Context, string) ([]Transfer, error) {
			return nil, errors.New("http 503 from example.org")
		}),
		newStub("other", []hashKind{hashSolana}, func(context.Context, string) ([]Transfer, error) {
			t.Error("a provider must not be called for a hash format it does not accept")
			return nil, nil
		}),
		newStub("broken", evm, func(context.Context, string) ([]Transfer, error) {
			var m map[string]int
			m["boom"] = 1 // decoder bug
			return nil, nil
		}),
		newStub("hollow", evm, func(context.Context, string) ([]Transfer, error) {
			return []Transfer{{Status: StatusCompleted}}, nil // no transaction on either side
		}),
	}
	transfers, attempts := resolveWith(providers, hashA)

	if len(attempts) != len(providers) {
		t.Fatalf("attempts = %d, want one per provider", len(attempts))
	}
	for i, p := range providers {
		if attempts[i].Provider != p.info().Key {
			t.Errorf("attempt %d belongs to %q, order must follow the registry", i, attempts[i].Provider)
		}
	}
	if a := attempts[0]; !a.Found || a.Error != "" || a.Skipped {
		t.Errorf("hit: %+v", a)
	}
	if a := attempts[1]; a.Found || a.Error != "" || a.Skipped {
		t.Errorf("clean miss must carry no error: %+v", a)
	}
	if a := attempts[2]; a.Found || !strings.Contains(a.Error, "503") {
		t.Errorf("failure must be visible: %+v", a)
	}
	if a := attempts[3]; !a.Skipped || a.Found || a.Error != "" {
		t.Errorf("skip: %+v", a)
	}
	if a := attempts[4]; a.Found || a.Error == "" {
		t.Errorf("a decoder panic must surface as an error: %+v", a)
	}
	if a := attempts[5]; a.Found {
		t.Errorf("a transfer without transactions is not a finding: %+v", a)
	}
	if len(transfers) != 1 || transfers[0].Provider != "hit" || transfers[0].ProviderName != "HIT" {
		t.Fatalf("transfers = %+v", transfers)
	}
}

func TestFanOutHonorsDeadline(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Millisecond)
	defer cancel()
	slow := newStub("slow", []hashKind{hashEVM}, func(c context.Context, _ string) ([]Transfer, error) {
		<-c.Done()
		return nil, c.Err()
	})
	start := time.Now()
	_, attempts := fanOut(ctx, []provider{slow}, func(p provider) (bool, func(context.Context) ([]Transfer, error)) {
		return true, func(c context.Context) ([]Transfer, error) { return p.byTx(c, hashA, hashEVM) }
	})
	if time.Since(start) > 2*time.Second {
		t.Fatal("fan-out ignored the caller deadline")
	}
	if attempts[0].Error != "timed out" {
		t.Errorf("deadline must be reported plainly, got %q", attempts[0].Error)
	}
}

func TestCarrying(t *testing.T) {
	in := []Transfer{transfer(hashA, hashB), transfer(hashC, ""), transfer(hashC, hashA)}
	out := carrying(in, strings.ToUpper(hashA[2:]))
	if len(out) != 2 {
		t.Fatalf("kept %d transfers, want the two that carry the hash", len(out))
	}
	if len(carrying([]Transfer{transfer(hashC, hashB)}, hashA)) != 0 {
		t.Error("a foreign transfer must never be attributed to the queried hash")
	}
}

func TestResolveRejectsMalformedInput(t *testing.T) {
	if _, err := Resolve(context.Background(), "not a hash"); !errors.Is(err, ErrInvalidHash) {
		t.Errorf("Resolve error = %v", err)
	}
	if _, err := Wallet(context.Background(), "???", 10); !errors.Is(err, ErrInvalidAddress) {
		t.Errorf("Wallet error = %v", err)
	}
	if _, err := Wallet(context.Background(), "0x51e9d833Ecae4E8D9D8Be17300AEE6D3398C135D", 1); !errors.Is(err, ErrInvalidAddress) {
		t.Error("wallet search accepted a mistyped checksum")
	}
}

func TestWalletMatchesRequireEvidenceForEveryTransfer(t *testing.T) {
	const wallet = "0x51e9d833ecae4e8d9d8be17300aee6d3398c135d"
	padded := "0x" + strings.Repeat("0", 24) + wallet[2:]
	rows := []Transfer{
		{Source: Leg{Chain: "ethereum", Address: strings.ToUpper(wallet)}},
		{Dest: Leg{Chain: "base", Address: padded}},
		{additionalRecipient: wallet},
		{Dest: Leg{Chain: "aptos", Address: padded}},
		{Source: Leg{Address: wallet[:len(wallet)-1] + "e"}},
		{Dest: Leg{TokenAddr: wallet}},
	}
	matches, err := walletMatches(rows, wallet, nil)
	if err == nil || len(matches) != 3 || matches[0].Source.Address != strings.ToUpper(wallet) ||
		matches[1].Dest.Address != padded || matches[2].additionalRecipient != wallet {
		t.Fatalf("mixed response lost its evidence or coverage: %v %v", matches, err)
	}
	const solana = "9WzDXwBbmkg8ZTbNMqUxvQRAyrZzDsGYdLVL9zYtAWWM"
	if walletLegMatches(Leg{Chain: "solana", Address: strings.ToLower(solana)}, solana) {
		t.Fatal("case changed a base58 wallet identity")
	}
	const bitcoin = "bc1qm34lsc65zpw79lxes69zkqmk6ee3ewf0j77s3h"
	if !walletLegMatches(Leg{Chain: "bitcoin", Address: strings.ToUpper(bitcoin)}, bitcoin) {
		t.Fatal("lost uppercase Bech32 recipient")
	}
	if matches, err := walletMatches(nil, wallet, nil); err != nil || len(matches) != 0 {
		t.Fatalf("empty wallet result: %v %v", matches, err)
	}
}

func TestDedupePrefersRicherRecord(t *testing.T) {
	thin := transfer(hashA, "")
	thin.Provider = "rail"
	thin.Source.Address = "0x1111111111111111111111111111111111111111"
	thin.Source.Timestamp = 100

	rich := transfer(strings.ToUpper(hashA), hashB)
	rich.Provider = "aggregator"
	rich.Dest.Address = "0x2222222222222222222222222222222222222222"
	rich.Source.Amount, rich.Source.Token = 5, "USDC"

	out := dedupe([]Transfer{thin, rich})
	if len(out) != 1 {
		t.Fatalf("one movement reported twice must collapse, got %d", len(out))
	}
	got := out[0]
	if got.Provider != "aggregator" || len(got.AlsoSeen) != 1 || got.AlsoSeen[0] != "rail" {
		t.Errorf("winner %q also seen %v", got.Provider, got.AlsoSeen)
	}
	if got.Source.Address != thin.Source.Address || got.Source.Timestamp != 100 {
		t.Errorf("details known only to the other provider must be inherited: %+v", got.Source)
	}
}

func TestDedupeKeepsDistinctMovements(t *testing.T) {
	a := transfer(hashA, hashB)
	a.Provider = "one"
	b := transfer(hashA, hashC) // same source transaction, different destination
	b.Provider = "two"
	c := transfer(hashA, hashB) // same provider reporting a second transfer of the transaction
	c.Provider = "one"
	d := transfer(hashA, "")
	d.Provider = "three"
	d.Dest.Chain = "base" // unknown destination transaction on another chain
	if out := dedupe([]Transfer{a, b, c, d}); len(out) != 4 {
		t.Errorf("distinct movements must survive, got %d of 4", len(out))
	}
	for _, mutate := range []func(*Transfer){
		func(t *Transfer) { t.Source.Chain = "base" },
		func(t *Transfer) { t.Dest.Chain = "base" },
		func(t *Transfer) { t.Dest.Chain = "evm:1672" },
		func(t *Transfer) { t.Dest.Address = "recipient2" },
		func(t *Transfer) { t.Dest.TokenAddr = "asset2" },
	} {
		a.Dest.Address, a.Dest.TokenAddr = "recipient1", "asset1"
		b = a
		b.Provider = "two"
		mutate(&b)
		if len(dedupe([]Transfer{a, b})) != 2 {
			t.Errorf("merged conflicting payouts: %+v %+v", a, b)
		}
	}
	b = a
	b.Provider = "two"
	if got := dedupe([]Transfer{a, b, b}); len(got) != 2 {
		t.Errorf("two records from a single provider collapsed: %+v", got)
	}
}

func TestFinalize(t *testing.T) {
	tr := Transfer{Status: "weird", Protocol: "<b>Stargate</b>", ExplorerURL: "javascript:alert(1)"}
	tr.Source = Leg{Chain: "eth", TxHash: hashA, Address: "0x144c5fb302dbAa789FC59bbeC301169EaA56c5FC", Token: "US<DC>", Amount: -4, AmountRaw: "1e9"}
	tr.Dest = Leg{Chain: "evm:4663", ChainName: "Robinhood", TxHash: "bad hash", TxURL: "http://plain.example/tx"}
	finalize(&tr, ProviderInfo{Key: "k", Name: "K"})

	if tr.Status != StatusUnknown || tr.Protocol != "bStargate/b" || tr.ExplorerURL != "" {
		t.Errorf("transfer fields not normalized: %+v", tr)
	}
	s := tr.Source
	if s.Chain != "ethereum" || s.ChainName != "Ethereum" || s.Token != "USDC" || s.Amount != 0 || s.AmountRaw != "" {
		t.Errorf("source leg: %+v", s)
	}
	if s.TxURL != "https://etherscan.io/tx/"+hashA || !strings.HasPrefix(s.AddrURL, "https://etherscan.io/address/") {
		t.Errorf("registry links missing: %q %q", s.TxURL, s.AddrURL)
	}
	d := tr.Dest
	if d.Chain != "evm:4663" || d.ChainName != "Robinhood" || d.TxHash != "" || d.TxURL != "" {
		t.Errorf("destination leg: %+v", d)
	}
}

func TestProvidersAreWellFormed(t *testing.T) {
	seen := map[string]bool{}
	for _, p := range Providers() {
		if p.Key == "" || p.Name == "" || !strings.HasPrefix(p.URL, "https://") {
			t.Errorf("incomplete provider: %+v", p)
		}
		if seen[p.Key] {
			t.Errorf("duplicate provider key %q", p.Key)
		}
		seen[p.Key] = true
		if !p.ByTx {
			t.Errorf("%s resolves nothing", p.Key)
		}
	}
	if len(seen) < 10 {
		t.Errorf("registry lists only %d providers", len(seen))
	}
}

func TestScoreOrdersByCompleteness(t *testing.T) {
	full := transfer(hashA, hashB)
	full.Dest.Address = "x"
	half := transfer(hashA, "")
	if score(&full) <= score(&half) {
		t.Error("a record with the destination transaction must outrank one without")
	}
}

// a bridge names the beneficiary, an aggregator names the contract that took
// delivery: one payout must stay one record, told by the bridge's own index
func TestDedupeMergesOneDeliverySeenFromTwoLayers(t *testing.T) {
	const user, handler, asset = "0x68b83cf6Aae36dDf29ce2E319ab9DFD6c1cF5EFf", "0x0f7ae28de1c8532170ad4ee566b5801485c13a0e", "0x82aF49447D8a07e3bd95BD0d56f35241523fBab1"
	rail := transfer(hashA, hashB)
	rail.Provider, rail.ProviderName = "across", "Across"
	rail.Dest.Address, rail.Dest.TokenAddr, rail.Dest.AmountRaw = user, asset, "19526931947203332"

	agg := transfer(hashA, hashB)
	agg.Provider, agg.ProviderName, agg.Protocol = "socket", "SocketScan", "across"
	agg.Dest.Address, agg.Dest.TokenAddr, agg.Dest.AmountRaw = handler, strings.ToLower(asset), "19526931947203332"
	agg.Source.Timestamp, agg.Dest.Timestamp, agg.Source.Amount, agg.Dest.Amount = 5, 6, 1, 1 // richer on paper

	for _, in := range [][]Transfer{{rail, agg}, {agg, rail}} {
		out := dedupe(in)
		if len(out) != 1 {
			t.Fatalf("one delivery listed %d times", len(out))
		}
		got := out[0]
		if got.Provider != "across" || !sameAddr(got.Dest.Address, user) {
			t.Errorf("winner %q with receiver %q, want the rail and the beneficiary", got.Provider, got.Dest.Address)
		}
		if len(got.AlsoSeen) != 1 || got.AlsoSeen[0] != "socket" {
			t.Errorf("also seen %v", got.AlsoSeen)
		}
		if !strings.Contains(got.Note, handler) || !strings.Contains(got.Note, "SocketScan") {
			t.Errorf("the other receiver must stay visible in the note: %q", got.Note)
		}
	}

	// a different amount, asset or transaction is a different payout
	for _, mutate := range []func(*Transfer){
		func(t *Transfer) { t.Dest.AmountRaw = "19526931947203331" },
		func(t *Transfer) { t.Dest.AmountRaw = "" },
		func(t *Transfer) { t.Dest.TokenAddr = "0x1111111111111111111111111111111111111111" },
		func(t *Transfer) { t.Dest.TxHash = hashC },
	} {
		other := agg
		mutate(&other)
		if len(dedupe([]Transfer{rail, other})) != 2 {
			t.Errorf("distinct payouts to different receivers were merged: %+v", other.Dest)
		}
	}
}

func TestLocalStepIsMarked(t *testing.T) {
	swap := transfer(hashA, hashA)
	swap.Source.Chain, swap.Dest.Chain = "bsc", "bsc"
	move := transfer(hashA, hashB)
	move.Source.Chain, move.Dest.Chain = "bsc", "arbitrum"
	unknown := transfer(hashA, hashB)
	unknown.Source.Chain, unknown.Dest.Chain = "bsc", ""
	ts := []Transfer{swap, move, unknown}
	markLocalSteps(ts)
	if ts[0].Note != localStepNote || crossNetwork(&ts[0]) {
		t.Errorf("a step inside one network must say so: %q", ts[0].Note)
	}
	if ts[1].Note != "" || ts[2].Note != "" || !crossNetwork(&ts[1]) || !crossNetwork(&ts[2]) {
		t.Errorf("only records with both sides on one known network are marked: %q %q", ts[1].Note, ts[2].Note)
	}
}
