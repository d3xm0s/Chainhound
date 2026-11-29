package bridge

import (
	"context"
	"encoding/json"
	"net/url"
	"strconv"
	"strings"
	"sync"

	"github.com/d3xm0s/chainhound/internal/safe"
)

const cctpAPI = "https://iris-api.circle.com/v2/messages/"

// cctp - Circle burn-and-mint transfers of USDC, read from the attestation service
// the service is keyed by source domain and burn transaction: a mint hash does not match
type cctp struct{ base }

func newCCTP() *cctp {
	return &cctp{base{
		key: "cctp", name: "Circle CCTP", url: "https://usdc.range.org",
		note: "indexed by the burn transaction, a mint hash alone does not match",
		tx:   []hashKind{hashEVM, hashSolana},
	}}
}

// cctpDomain - Circle domain identifier, source: Circle supported blockchains table
type cctpDomain struct {
	ID    int
	Chain string // registry key or display name
	EVM   bool   // burn transactions are 0x hashes
}

// cctpDomains - ordered by traffic so a hit arrives early
var cctpDomains = []cctpDomain{
	{0, "ethereum", true}, {6, "base", true}, {3, "arbitrum", true}, {5, "solana", false},
	{2, "optimism", true}, {7, "polygon", true}, {1, "avalanche", true}, {19, "hyperevm", true},
	{10, "unichain", true}, {11, "linea", true}, {13, "sonic", true}, {15, "monad", true},
	{16, "sei", true}, {33, "plasma", true}, {14, "World Chain", true}, {32, "cronos", true},
	{21, "Ink", true}, {22, "Plume", true}, {17, "bsc", true}, {18, "XDC", true},
	{12, "Codex", true}, {26, "Arc", true}, {28, "EDGE", true}, {29, "Injective", true},
	{30, "Morph", true}, {31, "Pharos", true}, {37, "X Layer", true},
	{4, "Noble", false}, {8, "Sui", false}, {9, "Aptos", false}, {25, "Starknet", false}, {27, "Stellar", false},
}

func cctpChain(id int64) chainRef {
	for _, d := range cctpDomains {
		if int64(d.ID) != id {
			continue
		}
		if d.Chain == strings.ToLower(d.Chain) {
			return chainByName(d.Chain)
		}
		return chainRef{Key: "cctp:" + strconv.Itoa(d.ID), Name: d.Chain}
	}
	return chainRef{Key: "cctp:" + strconv.FormatInt(id, 10), Name: "CCTP domain " + strconv.FormatInt(id, 10)}
}

// cctpTokens - Circle issued tokens moved by the protocol, source: Circle contract address tables
// both have six decimals on every listed chain, unknown burn tokens stay in base units
var cctpTokens = map[string]string{
	"0xa0b86991c6218b36c1d19d4a2e9eb0ce3606eb48":   "USDC", // ethereum
	"0xaf88d065e77c8cc2239327c5edb3a432268e5831":   "USDC", // arbitrum
	"0xb97ef9ef8734c71904d8002f8b6bc66dd9c48a6e":   "USDC", // avalanche
	"0x833589fcd6edb6e08f4c7c32d4f71b54bda02913":   "USDC", // base
	"0x0b2c639c533813f4aa9d7837caf62653d097ff85":   "USDC", // optimism
	"0x3c499c542cef5e3811e1192ce70d8cc03d5c3359":   "USDC", // polygon
	"0x078d782b760474a361dda0af3839290b0ef57ad6":   "USDC", // unichain
	"0x176211869ca2b568f2a7d4ee941e073a821ee1ff":   "USDC", // linea
	"0x29219dd400f2bf60e5a23d13be72b486d4038894":   "USDC", // sonic
	"0x754704bc059f8c67012fed69bc8a327a5aafb603":   "USDC", // monad
	"0xe15fc38f6d8c56af07bbcbe3baf5708a2bf42392":   "USDC", // sei
	"0xb88339cb7199b77e23db6e890353e22632ba630f":   "USDC", // hyperevm
	"0x79a02482a880bce3f13e09da970dc34db4cd24d1":   "USDC", // world chain
	"0x2d270e6886d130d724215a266106e6832161eaed":   "USDC", // ink
	"0x222365ef19f7947e5484218551b56bb3965aa7af":   "USDC", // plume
	"0xd996633a415985dbd7d6d12f4a4343e31f5037cf":   "USDC", // codex
	"0xfa2958cb79b0491cc627c1557f441ef849ca8eb1":   "USDC", // xdc
	"0x3d7f2c478aafdb65542bcb44bceec05849999d2d":   "USDC", // cronos
	"0x2d661c89d812261039af9764eceaaee884f5f67f":   "USDC", // plasma
	"0xc879c018db60520f4355c26ed1a6d572cdac1815":   "USDC", // pharos
	"0xcfb1186f4e93d60e60a8bdd997427d1f33bc372b":   "USDC", // morph
	"0xa00c59ff5a080d2b954d0c75e46e22a0c371235a":   "USDC", // injective
	"0x98d2919b9a214e6fa5384ac81e6864ba686ad74c":   "USDC", // edge
	"0xb6ceceab302e2e4948951ee7843fc24e92933061":   "USDC", // x layer
	"0x3600000000000000000000000000000000000000":   "USDC", // arc
	"EPjFWdd5AufqSSqeM2qN1xzybapC8G4wEGGkZwyTDt1v": "USDC", // solana
	"0x1abaea1f7c830bd89acc67ec4af516284b1bc33c":   "EURC", // ethereum
	"0xc891eb4cbdeff6e073e859e987815ed1505c2acd":   "EURC", // avalanche
	"0x60a3e35cc302bfa44cb288bc5a4f316fdb1adb42":   "EURC", // base
	"0x1c60ba0a0ed1019e8eb035e6daf4155a5ce2380b":   "EURC", // world chain
	"0xa6de01a2d62c6b5f3525d768f34d276652c554c8":   "EURC", // cronos
	"0x3ee196e78d4d4248b849b8e1c7f44c5457fafd2c":   "EURC", // plasma
	"0xbef5f6d51cb62b58e6a8f77868681825c6fe21c1":   "EURC", // arc
	"HzwqbKZw8HxMN6bF2yFZNrht3c2iXXzpKcFu7uBEDKtr": "EURC", // solana
}

const cctpDecimals = 6

func cctpToken(addr string) (string, bool) {
	if has0x(addr) {
		addr = strings.ToLower(addr)
	}
	sym, ok := cctpTokens[addr]
	return sym, ok
}

type cctpMessage struct {
	CCTPVersion flexInt `json:"cctpVersion"`
	Status      string  `json:"status"`
	Decoded     *struct {
		SourceDomain      flexInt `json:"sourceDomain"`
		DestinationDomain flexInt `json:"destinationDomain"`
		Body              *struct {
			BurnToken     string     `json:"burnToken"`
			MintRecipient string     `json:"mintRecipient"`
			Amount        flexString `json:"amount"`
			MessageSender string     `json:"messageSender"`
			FeeExecuted   flexString `json:"feeExecuted"`
		} `json:"decodedMessageBody"`
	} `json:"decodedMessage"`
	DestinationMintTxHash string `json:"destinationMintTxHash"`
}

type cctpResponse struct {
	Messages     []cctpMessage `json:"messages"`
	SourceTxHash string        `json:"sourceTxHash"`
}

// byTx - the source domain is unknown from a bare hash, every plausible domain is asked
// requests are paced by the client, the first hit cancels the rest
func (c *cctp) byTx(ctx context.Context, hash string, k hashKind) ([]Transfer, error) {
	var domains []cctpDomain
	for _, d := range cctpDomains {
		if (k == hashEVM && d.EVM) || (k == hashSolana && d.Chain == "solana") {
			domains = append(domains, d)
		}
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	var (
		mu       sync.Mutex
		found    []Transfer
		failures int
		lastErr  error
		wg       sync.WaitGroup
	)
	for _, d := range domains {
		wg.Add(1)
		go func(d cctpDomain) {
			defer wg.Done()
			defer safe.Recover(func(error) {
				mu.Lock()
				failures++
				lastErr = errDecode
				mu.Unlock()
			})
			u := cctpAPI + strconv.Itoa(d.ID) + "?transactionHash=" + url.QueryEscape(hash)
			body, err := fetch(ctx, u)
			if err != nil {
				if absent(err) || ctx.Err() != nil {
					return
				}
				mu.Lock()
				failures++
				lastErr = err
				mu.Unlock()
				return
			}
			ts, err := parseCCTP(body, hash)
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				failures++
				lastErr = err
				return
			}
			if len(ts) > 0 && found == nil {
				found = ts
				cancel()
			}
		}(d)
	}
	wg.Wait()
	if found != nil {
		return found, nil
	}
	// a miss is trustworthy only when every domain answered
	if failures > 0 {
		return nil, lastErr
	}
	return nil, nil
}

// parseCCTP - decode attestation service messages of one burn transaction
func parseCCTP(body []byte, queried string) ([]Transfer, error) {
	var r cctpResponse
	if err := json.Unmarshal(body, &r); err != nil {
		return nil, err
	}
	srcHash := firstNonEmpty(r.SourceTxHash, queried)
	out := make([]Transfer, 0, len(r.Messages))
	for i := range r.Messages {
		m := &r.Messages[i]
		if m.Decoded == nil || m.Decoded.Body == nil {
			continue
		}
		b := m.Decoded.Body
		var t Transfer
		t.Source.setChain(cctpChain(int64(m.Decoded.SourceDomain)))
		t.Dest.setChain(cctpChain(int64(m.Decoded.DestinationDomain)))
		t.Source.TxHash = srcHash
		t.Source.Address = b.MessageSender
		t.Source.TokenAddr = b.BurnToken
		t.Source.AmountRaw = string(b.Amount)
		t.Dest.TxHash = m.DestinationMintTxHash
		t.Dest.Address = b.MintRecipient
		t.Dest.AmountRaw = subRaw(string(b.Amount), firstNonEmpty(string(b.FeeExecuted), "0"))
		if sym, ok := cctpToken(b.BurnToken); ok {
			t.Source.Token, t.Dest.Token = sym, sym
			t.Source.Amount = scale(t.Source.AmountRaw, cctpDecimals)
			t.Dest.Amount = scale(t.Dest.AmountRaw, cctpDecimals)
		}
		t.Protocol = "CCTP v" + strconv.FormatInt(int64(m.CCTPVersion), 10)
		switch {
		case m.DestinationMintTxHash != "":
			t.Status = StatusCompleted
		case strings.EqualFold(m.Status, "complete"):
			t.Status = StatusPending
			t.Note = "attested by Circle, the mint on the destination chain is not observed yet"
		default:
			t.Status = StatusPending
		}
		if t.Dest.family() == "solana" {
			t.Note = strings.TrimSpace(t.Note + " recipient is a Solana token account, its owner is the wallet")
		}
		out = append(out, t)
	}
	return out, nil
}
