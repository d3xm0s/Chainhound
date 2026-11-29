package risk

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/d3xm0s/chainhound/internal/chains"
)

type emptyProvider struct{ err error }

func (a emptyProvider) Chain() string                                    { return "bitcoin" }
func (a emptyProvider) Info(string) (*chains.AddressInfo, error)         { return nil, a.err }
func (a emptyProvider) Transfers(string, int) ([]chains.Transfer, error) { return nil, a.err }

func TestScoreDistinguishesUnavailableProviderFromEmptySample(t *testing.T) {
	const address = "bc1qm34lsc65zpw79lxes69zkqmk6ee3ewf0j77s3h"
	for _, tc := range []struct {
		name  string
		err   error
		level string
	}{
		{"unavailable provider", errors.New("provider unavailable"), "INCOMPLETE"},
		{"successful empty sample", nil, "INSUFFICIENT HISTORY"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, err := score(context.Background(), address, 2, func(string) chains.Adapter { return emptyProvider{tc.err} }, nil)
			if err != nil {
				t.Fatal(err)
			}
			raw, err := json.Marshal(r)
			var fields map[string]any
			if err != nil || json.Unmarshal(raw, &fields) != nil || fields["score"] != nil || r.HasScore() {
				t.Fatalf("numeric score without evidence: %s", raw)
			}
			if r.Level != tc.level || r.Coverage.Attempted != 1 {
				t.Fatalf("unexpected report: %+v", r)
			}
		})
	}
}

type walletHistory map[string][]chains.Transfer

func (h walletHistory) Chain() string                            { return "ethereum" }
func (h walletHistory) Info(string) (*chains.AddressInfo, error) { return nil, nil }
func (h walletHistory) Transfers(address string, _ int) ([]chains.Transfer, error) {
	return h[address], nil
}

func TestRiskRequiresEarlierSameAssetAndNetworkAtIndirectHops(t *testing.T) {
	const root = "0x1111111111111111111111111111111111111111"
	const peer = "0x2222222222222222222222222222222222222222"
	const knownMixer = "0x12d66f87a04a9e220743712ce6d9bb1b5616b8fc"
	base := chains.Transfer{Chain: "ethereum", AssetID: "native", Asset: "ETH", From: knownMixer, To: peer, Timestamp: 50, Amount: 2, TxID: "earlier", EventID: "native"}
	later, wrongAsset, wrongChain := base, base, base
	later.Timestamp, later.TxID = 110, "later"
	wrongAsset.AssetID, wrongAsset.TxID = "token-contract", "wrong-asset"
	wrongChain.Chain, wrongChain.TxID = "base", "wrong-chain"
	h := walletHistory{
		root: {{Chain: "ethereum", AssetID: "native", Asset: "ETH", From: peer, To: root, Timestamp: 100, Amount: 1}},
		peer: {base, base, later, wrongAsset, wrongChain},
	}
	r, err := score(context.Background(), root, 2, func(string) chains.Adapter { return h }, nil)
	if err != nil || r.Score != 53 || r.Sources != 2 || len(r.Exposures) != 1 || r.Exposures[0].Amount != 2 ||
		r.Exposures[0].Hop != 2 || len(r.Exposures[0].TxIDs) != 1 || r.Exposures[0].TxIDs[0] != "earlier" {
		t.Fatalf("unexpected chronology-aware risk report %+v, %v", r, err)
	}
	h[peer] = []chains.Transfer{later, wrongAsset, wrongChain}
	r, err = score(context.Background(), root, 2, func(string) chains.Adapter { return h }, nil)
	if err != nil || r.Score != 0 || len(r.Exposures) != 0 {
		t.Fatalf("unrelated contacts contributed to risk %+v, %v", r, err)
	}
}

func TestProgressStopsBeforeReadingAnotherAddress(t *testing.T) {
	const root = "0x1111111111111111111111111111111111111111"
	const peer = "0x2222222222222222222222222222222222222222"
	history := walletHistory{root: {{From: peer, To: root, Amount: 1, AssetID: "native", Chain: "ethereum", Timestamp: 100}}}
	var stages []Progress
	_, err := score(context.Background(), root, 2, func(string) chains.Adapter { return history }, func(p Progress) error {
		if p.Stage == "reading" {
			stages = append(stages, p)
		}
		if p.Hop == 2 {
			return context.Canceled
		}
		return nil
	})
	if !errors.Is(err, context.Canceled) || len(stages) != 2 ||
		stages[0].Completed != 0 || stages[0].Address != root || stages[1].Completed != 1 || stages[1].Address != peer {
		t.Fatalf("stages %+v, err %v", stages, err)
	}
}
