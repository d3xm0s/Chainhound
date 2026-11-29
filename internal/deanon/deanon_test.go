package deanon

import (
	"testing"

	"github.com/d3xm0s/chainhound/internal/chains"
)

func TestAddFlowsSeparatesNetworkAndTokenContracts(t *testing.T) {
	r := &Report{VolumeIn: map[string]float64{}, VolumeOut: map[string]float64{}}
	addFlows(r, "wallet", []chains.Transfer{
		{Chain: "ethereum", From: "sender", To: "wallet", Asset: "ETH", AssetID: "native", Amount: 1},
		{Chain: "base", From: "sender", To: "wallet", Asset: "ETH", AssetID: "native", Amount: 2},
		{Chain: "ethereum", From: "sender", To: "wallet", Asset: "COIN", AssetID: "contract-a", Amount: 3},
		{Chain: "ethereum", From: "sender", To: "wallet", Asset: "COIN", AssetID: "contract-b", Amount: 4},
		{Chain: "ethereum", From: "sender", To: "wallet", Asset: "COIN", AssetID: "contract-a", Amount: 5},
	})

	for key, want := range map[string]float64{
		"ethereum/ETH": 1, "base/ETH": 2, "ethereum/contract-a": 8, "ethereum/contract-b": 4,
	} {
		if got := r.VolumeIn[key]; got != want {
			t.Errorf("inbound volume for %s = %f, want %f", key, got, want)
		}
	}
	if len(r.TopSources) != 4 || r.TopSources[0].Chain != "ethereum" || r.TopSources[0].AssetID != "contract-a" || r.TopSources[0].Count != 2 {
		t.Fatalf("expected four separate ranked flows, got %+v", r.TopSources)
	}
}

func TestUnattributedOutputsDoNotRankAsACounterparty(t *testing.T) {
	r := &Report{VolumeIn: map[string]float64{}, VolumeOut: map[string]float64{}}
	addFlows(r, "wallet", []chains.Transfer{
		{Chain: "bitcoin", To: "wallet", Asset: "BTC", AssetID: "native", Amount: 1},
		{Chain: "bitcoin", From: "peer", To: "wallet", Asset: "BTC", AssetID: "native", Amount: 2},
	})
	if len(r.TopSources) != 1 || r.TopSources[0].Counterparty != "peer" ||
		len(r.UnattributedIn) != 1 || r.UnattributedIn[0].Total != 1 || r.VolumeIn["bitcoin/BTC"] != 3 {
		t.Fatalf("unexpected flow attribution %+v", r)
	}
}

func TestEarlierInboundRejectsLaterOrDifferentAsset(t *testing.T) {
	outgoing := chains.Transfer{Chain: "ethereum", AssetID: "native", Timestamp: 100}
	history := []chains.Transfer{
		{TxID: "later", Chain: "ethereum", AssetID: "native", From: "later", To: "wallet", Amount: 1, Timestamp: 110},
		{TxID: "same-second", Chain: "ethereum", AssetID: "native", From: "same-second", To: "wallet", Amount: 1, Timestamp: 100},
		{TxID: "wrong-asset", Chain: "ethereum", AssetID: "contract", From: "different", To: "wallet", Amount: 1, Timestamp: 10},
		{TxID: "wrong-chain", Chain: "base", AssetID: "native", From: "different", To: "wallet", Amount: 1, Timestamp: 20},
		{TxID: "eligible", Chain: "ethereum", AssetID: "native", From: "observed", To: "wallet", Amount: 1, Timestamp: 80},
	}
	if got := earlierInbound(history, "wallet", outgoing); got == nil || got.TxID != "eligible" {
		t.Fatalf("unexpected predecessor %+v", got)
	}
	if got := earlierInbound(history[:4], "wallet", outgoing); got != nil {
		t.Fatalf("claimed predecessor without chronological evidence %+v", got)
	}
}

func TestVolumesAddUpWithoutDrift(t *testing.T) {
	r := &Report{VolumeIn: map[string]float64{}, VolumeOut: map[string]float64{}}
	usdt := func(from, to, exact string, amount float64) chains.Transfer {
		return chains.Transfer{Chain: "ethereum", From: from, To: to, Asset: "USDT", AssetID: "0xdac1", Amount: amount, AmountExact: exact}
	}
	addFlows(r, "wallet", []chains.Transfer{
		usdt("a", "wallet", "6149.7348", 6149.7348), usdt("b", "wallet", "4531.01", 4531.01), usdt("c", "wallet", "357.003235", 357.003235),
		usdt("wallet", "x", "4531.01", 4531.01), usdt("wallet", "y", "1181.164072", 1181.164072), usdt("wallet", "z", "5325.573963", 5325.573963),
		// one transfer without exact units makes only its own asset approximate
		{Chain: "ethereum", From: "a", To: "wallet", Asset: "ETH", AssetID: "native", Amount: 0.1, AmountExact: "0.1"},
		{Chain: "ethereum", From: "a", To: "wallet", Asset: "ETH", AssetID: "native", Amount: 0.2},
	})
	if in, out := r.VolumeInExact["ethereum/0xdac1"], r.VolumeOutExact["ethereum/0xdac1"]; in != "11037.748035" || out != "11037.748035" {
		t.Errorf("what came in must equal what went out to the last unit: in %q, out %q", in, out)
	}
	if exact, kept := r.VolumeInExact["ethereum/ETH"]; kept {
		t.Errorf("a total with an inexact part must not claim to be exact: %q", exact)
	}
	if r.VolumeIn["ethereum/ETH"] < 0.29 || r.VolumeIn["ethereum/ETH"] > 0.31 {
		t.Errorf("the approximate total is still reported: %v", r.VolumeIn["ethereum/ETH"])
	}
}
