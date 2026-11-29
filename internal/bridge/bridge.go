package bridge

import (
	"context"
	"errors"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/d3xm0s/chainhound/internal/chainreg"
	"github.com/d3xm0s/chainhound/internal/evmx"
	"github.com/d3xm0s/chainhound/internal/safe"
)

// Input errors - the only failures Resolve and Wallet report as errors
var (
	ErrInvalidHash    = errors.New("bridge: input is not a transaction hash")
	ErrInvalidAddress = errors.New("bridge: input is not a wallet address")
)

const (
	defaultWalletLimit = 50
	maxWalletLimit     = 200
)

// Providers - static list of supported bridge indexers
func Providers() []ProviderInfo {
	out := make([]ProviderInfo, 0, len(registry))
	for _, p := range registry {
		out = append(out, p.info())
	}
	return out
}

// Resolve - ask every provider that understands the hash and return both sides of the movement
// the hash may belong to the source or to the destination transaction
func Resolve(ctx context.Context, txHash string) (*Result, error) {
	hash := strings.TrimSpace(txHash)
	kind := classifyHash(hash)
	if kind == hashInvalid {
		return nil, ErrInvalidHash
	}
	transfers, attempts := fanOut(ctx, registry, func(p provider) (bool, func(context.Context) ([]Transfer, error)) {
		if !p.acceptsTx(kind) {
			return false, nil
		}
		return true, func(c context.Context) ([]Transfer, error) {
			ts, err := p.byTx(c, hash, kind)
			if p.hashBound() {
				ts = carrying(ts, hash)
			}
			return ts, err
		}
	})
	transfers = dedupe(transfers)
	markLocalSteps(transfers)
	sort.SliceStable(transfers, func(i, j int) bool {
		if a, b := crossNetwork(&transfers[i]), crossNetwork(&transfers[j]); a != b {
			return a
		}
		return score(&transfers[i]) > score(&transfers[j])
	})
	return &Result{Query: hash, Kind: "tx", Transfers: transfers, Attempts: attempts}, nil
}

// Wallet - recent cross-chain transfers of an address, newest first
func Wallet(ctx context.Context, address string, limit int) (*Result, error) {
	addr := strings.TrimSpace(address)
	kind := classifyAddr(addr)
	if kind == addrInvalid || kind == addrEVM && !evmx.IsUserAddress(addr) {
		return nil, ErrInvalidAddress
	}
	if limit <= 0 {
		limit = defaultWalletLimit
	}
	if limit > maxWalletLimit {
		limit = maxWalletLimit
	}
	transfers, attempts := fanOut(ctx, registry, func(p provider) (bool, func(context.Context) ([]Transfer, error)) {
		if !p.acceptsWallet(kind) {
			return false, nil
		}
		return true, func(c context.Context) ([]Transfer, error) {
			rows, err := p.byWallet(c, addr, limit)
			return walletMatches(rows, addr, err)
		}
	})
	transfers = dedupe(transfers)
	markLocalSteps(transfers)
	sort.SliceStable(transfers, func(i, j int) bool { return moment(&transfers[i]) > moment(&transfers[j]) })
	if len(transfers) > limit {
		transfers = transfers[:limit]
	}
	return &Result{Query: addr, Kind: "wallet", Transfers: transfers, Attempts: attempts}, nil
}

// Wallet search endpoints sometimes include unrelated rows or omit the parties.
// Keep verifiable transfers and let coverage report an incomplete response.
func walletMatches(rows []Transfer, addr string, err error) ([]Transfer, error) {
	out := rows[:0]
	for _, row := range rows {
		if walletLegMatches(row.Source, addr) || walletLegMatches(row.Dest, addr) || sameAddr(row.additionalRecipient, addr) {
			out = append(out, row)
		}
	}
	if len(out) != len(rows) && err == nil {
		err = errors.New("some transfer records could not be linked to the requested address")
	}
	return out, err
}

func walletLegMatches(leg Leg, addr string) bool {
	if sameAddr(leg.Address, addr) {
		return true
	}
	// Some EVM bridge records encode a 20-byte party in a 32-byte field.
	chain, known := chainreg.ByKey(leg.Chain)
	if known && chain.Family == chainreg.FamilyEVM && evmx.IsAddress(addr) {
		word := strings.TrimPrefix(strings.ToLower(leg.Address), "0x")
		return len(word) == 64 && word == strings.Repeat("0", 24)+strings.ToLower(addr[2:])
	}
	if known && (chain.Key == "bitcoin" || chain.Key == "litecoin") {
		a := strings.ToLower(addr)
		return (strings.HasPrefix(a, "bc1") || strings.HasPrefix(a, "ltc1")) &&
			(addr == a || addr == strings.ToUpper(a)) &&
			(leg.Address == a || leg.Address == strings.ToUpper(a))
	}
	return false
}

// carrying - keep only transfers that have the queried hash on one of their sides
// indexers with fuzzy search or placeholder rows must never attribute a foreign transfer
func carrying(ts []Transfer, hash string) []Transfer {
	out := ts[:0]
	for _, t := range ts {
		if sameHash(t.Source.TxHash, hash) || sameHash(t.Dest.TxHash, hash) {
			out = append(out, t)
		}
	}
	return out
}

// planFunc - decides whether a provider takes part and what it runs
type planFunc func(p provider) (accepted bool, call func(context.Context) ([]Transfer, error))

// fanOut - run the planned calls concurrently, results keep the provider order
func fanOut(ctx context.Context, providers []provider, plan planFunc) ([]Transfer, []Attempt) {
	if ctx == nil {
		ctx = context.Background()
	}
	type outcome struct {
		attempt   Attempt
		transfers []Transfer
	}
	results := make([]outcome, len(providers))
	var wg sync.WaitGroup
	for i, p := range providers {
		inf := p.info()
		results[i].attempt = Attempt{Provider: inf.Key, Name: inf.Name}
		accepted, call := plan(p)
		if !accepted {
			results[i].attempt.Skipped = true
			continue
		}
		wg.Add(1)
		go func(i int, inf ProviderInfo, call func(context.Context) ([]Transfer, error)) {
			defer wg.Done()
			defer safe.Recover(func(error) { results[i].attempt.Error = describe(errDecode) })
			ts, ms, err := guarded(ctx, call)
			a := &results[i].attempt
			a.Millis = ms
			if err != nil {
				a.Error = describe(err)
			}
			for k := range ts {
				finalize(&ts[k], inf)
			}
			ts = dropEmpty(ts)
			a.Found = len(ts) > 0
			if !a.Found && err == nil {
				a.Note = inf.Note
			}
			results[i].transfers = ts
		}(i, inf, call)
	}
	wg.Wait()

	transfers := []Transfer{}
	attempts := make([]Attempt, 0, len(results))
	for _, r := range results {
		attempts = append(attempts, r.attempt)
		transfers = append(transfers, r.transfers...)
	}
	return transfers, attempts
}

// errDecode - a provider answered with a document the decoder could not walk
var errDecode = errors.New("unexpected response shape")

// guarded - run one provider call under its own deadline, a decoder panic becomes an error
func guarded(ctx context.Context, call func(context.Context) ([]Transfer, error)) (ts []Transfer, ms int64, err error) {
	start := time.Now()
	pctx, cancel := context.WithTimeout(ctx, providerTimeout)
	defer cancel()
	defer func() { ms = time.Since(start).Milliseconds() }()
	defer safe.Recover(func(error) { ts, err = nil, errDecode })
	ts, err = call(pctx)
	return ts, 0, err
}

// describe - short reason of a failed attempt, safe to show in the interface
func describe(err error) string {
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return "timed out"
	case errors.Is(err, context.Canceled):
		return "canceled"
	}
	return cleanNote(err.Error())
}

// finalize - stamp provider identity and normalize everything a provider returned
func finalize(t *Transfer, inf ProviderInfo) {
	t.Provider, t.ProviderName = inf.Key, inf.Name
	t.Protocol = cleanLabel(t.Protocol)
	t.Note = cleanNote(t.Note)
	t.ExplorerURL = cleanURL(t.ExplorerURL)
	switch t.Status {
	case StatusCompleted, StatusPending, StatusRefunded, StatusFailed:
	default:
		t.Status = StatusUnknown
	}
	finalizeLeg(&t.Source)
	finalizeLeg(&t.Dest)
}

// dropEmpty - a transfer without any transaction reference tells the investigator nothing
func dropEmpty(ts []Transfer) []Transfer {
	out := ts[:0]
	for _, t := range ts {
		if t.Source.TxHash != "" || t.Dest.TxHash != "" {
			out = append(out, t)
		}
	}
	return out
}

// score - how much of the movement a record pins down, the richest duplicate wins
func score(t *Transfer) int {
	s := 0
	if t.Dest.TxHash != "" {
		s += 4
	}
	if t.Dest.Address != "" {
		s += 2
	}
	for _, ok := range []bool{
		t.Source.TxHash != "", t.Source.Address != "",
		t.Source.Amount > 0, t.Dest.Amount > 0,
		t.Source.Token != "", t.Dest.Token != "",
		t.Source.Timestamp > 0, t.Dest.Timestamp > 0,
		t.Status == StatusCompleted,
	} {
		if ok {
			s++
		}
	}
	return s
}

// moment - best known time of a transfer for ordering
func moment(t *Transfer) int64 {
	if t.Source.Timestamp > 0 {
		return t.Source.Timestamp
	}
	return t.Dest.Timestamp
}

// dedupe - collapse records of one movement reported by different providers
// aggregators and the rails they route through index the same transactions
func dedupe(in []Transfer) []Transfer {
	out := make([]Transfer, 0, len(in))
	for _, t := range in {
		merged := false
		for i := range out {
			if !sameMovement(&out[i], &t) {
				continue
			}
			winner, loser := out[i], t
			switch {
			case t.PayoutProof != "" && out[i].PayoutProof == "":
				winner, loser = t, out[i]
			case out[i].PayoutProof != "":
			case routedOver(&out[i], &t):
				winner, loser = t, out[i]
			case routedOver(&t, &out[i]):
			case score(&t) > score(&out[i]):
				winner, loser = t, out[i]
			}
			if winner.Dest.Address != "" && loser.Dest.Address != "" && !sameAddr(winner.Dest.Address, loser.Dest.Address) {
				winner.Note = joinNotes(winner.Note, loser.ProviderName+" names "+loser.Dest.Address+" as the receiver of this delivery")
			}
			fillMissing(&winner.Source, &loser.Source)
			fillMissing(&winner.Dest, &loser.Dest)
			winner.AlsoSeen = mergeSeen(winner, loser)
			out[i] = winner
			merged = true
			break
		}
		if !merged {
			out = append(out, t)
		}
	}
	return out
}

// sameMovement - two providers describing one transfer
// records of a single provider are never merged: one transaction may carry several transfers
func sameMovement(a, b *Transfer) bool {
	if a.Provider == b.Provider || slices.Contains(a.AlsoSeen, b.Provider) || slices.Contains(b.AlsoSeen, a.Provider) {
		return false
	}
	if !sameHash(a.Source.TxHash, b.Source.TxHash) {
		return false
	}
	if conflictingChains(a.Source.Chain, b.Source.Chain) || conflictingChains(a.Dest.Chain, b.Dest.Chain) {
		return false
	}
	if a.Dest.Address != "" && b.Dest.Address != "" && !sameAddr(a.Dest.Address, b.Dest.Address) && !sameDelivery(a, b) {
		return false
	}
	if a.Dest.TokenAddr != "" && b.Dest.TokenAddr != "" && !sameAddr(a.Dest.TokenAddr, b.Dest.TokenAddr) {
		return false
	}
	return a.Dest.TxHash == "" || b.Dest.TxHash == "" || sameHash(a.Dest.TxHash, b.Dest.TxHash)
}

// sameDelivery - both records pin the destination side to one transaction,
// one asset and one exact amount. An aggregator may name the contract that took
// delivery where the bridge names the beneficiary: that is one movement seen
// from two layers, and listing it twice would show two recipients for one payout.
func sameDelivery(a, b *Transfer) bool {
	return sameHash(a.Dest.TxHash, b.Dest.TxHash) &&
		sameAddr(a.Dest.TokenAddr, b.Dest.TokenAddr) &&
		a.Dest.AmountRaw != "" && a.Dest.AmountRaw == b.Dest.AmountRaw
}

// routedOver - record a says its transfer travelled over the rail that record b
// comes from; the rail's own index then knows the movement first-hand
func routedOver(a, b *Transfer) bool {
	return a.Protocol != "" && (strings.EqualFold(a.Protocol, b.Provider) || strings.EqualFold(a.Protocol, b.ProviderName))
}

func joinNotes(a, b string) string {
	if a == "" {
		return cleanNote(b)
	}
	return cleanNote(a + "; " + b)
}

// localStepNote - shown on a record whose two sides sit on one network
const localStepNote = "both sides are on one network: a swap or routing step, not a movement between networks"

// crossNetwork - false only when both sides are known to be on the same network
func crossNetwork(t *Transfer) bool {
	return t.Source.Chain == "" || t.Dest.Chain == "" || t.Source.Chain != t.Dest.Chain
}

// markLocalSteps - aggregators also report the swap that precedes a bridge
// deposit; it is real, but it must not read as funds leaving the network
func markLocalSteps(ts []Transfer) {
	for i := range ts {
		if !crossNetwork(&ts[i]) {
			ts[i].Note = joinNotes(ts[i].Note, localStepNote)
		}
	}
}

// Provider-specific chain names can be aliases. Registry keys and EIP-155
// IDs identify a network even when its explorer is unknown to the registry.
func conflictingChains(a, b string) bool {
	if a == b || a == "" || b == "" {
		return false
	}
	identified := func(k string) bool {
		return strings.HasPrefix(k, "evm:") || (chainRef{Key: k}).known()
	}
	return identified(a) && identified(b)
}

// fillMissing - let the winning record inherit details only the other provider had
func fillMissing(dst, src *Leg) {
	if dst.Chain == "" {
		dst.Chain, dst.ChainName = src.Chain, src.ChainName
	}
	if dst.Chain != src.Chain {
		return
	}
	if dst.TxHash == "" {
		dst.TxHash, dst.TxURL = src.TxHash, src.TxURL
	}
	if dst.Address == "" {
		dst.Address, dst.AddrURL = src.Address, src.AddrURL
	}
	if dst.Token == "" && dst.Amount == 0 && dst.AmountRaw == "" {
		dst.Token, dst.TokenAddr = src.Token, src.TokenAddr
		dst.Amount, dst.AmountRaw, dst.AmountUSD = src.Amount, src.AmountRaw, src.AmountUSD
	}
	if dst.Timestamp == 0 {
		dst.Timestamp = src.Timestamp
	}
}

// mergeSeen - provider keys of the collapsed duplicates, without repeats
func mergeSeen(winner, loser Transfer) []string {
	seen := append([]string{}, winner.AlsoSeen...)
	add := func(key string) {
		if key == "" || key == winner.Provider {
			return
		}
		for _, s := range seen {
			if s == key {
				return
			}
		}
		seen = append(seen, key)
	}
	add(loser.Provider)
	for _, k := range loser.AlsoSeen {
		add(k)
	}
	return seen
}
