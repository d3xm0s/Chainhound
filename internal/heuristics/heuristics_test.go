package heuristics

import (
	"fmt"
	"github.com/d3xm0s/chainhound/internal/osint"
	"strings"
	"testing"

	"github.com/d3xm0s/chainhound/internal/trace"
)

func TestEqualAmountsRequiresIndividuallyObservedDistinctTransfers(t *testing.T) {
	g := &trace.Graph{}
	for i := 0; i < 4; i++ {
		g.Edges = append(g.Edges, &trace.Edge{
			From: "sender", To: fmt.Sprintf("recipient-%d", i), Chain: "ethereum", Asset: "ETH",
			Count: 1, TxIDs: []string{fmt.Sprintf("tx-%d", i)}, Amount: 1e-10 * float64(i+1),
		})
	}
	if got := equalAmounts(g); len(got) != 0 {
		t.Fatalf("distinct sub-satoshi-sized quantities rounded into a finding: %+v", got)
	}
	for _, edge := range g.Edges {
		edge.Amount = 1
	}
	if got := equalAmounts(g); len(got) != 1 || got[0].Severity != "low" {
		t.Fatalf("expected one descriptive observation, got %+v", got)
	}
	g.Edges[0].Count = 2
	if got := equalAmounts(g); len(got) != 0 {
		t.Fatalf("aggregated totals must not count as individual events, got %+v", got)
	}
}

func TestPeelRequiresSharedTransactionAndIncreasingTimestamps(t *testing.T) {
	g := &trace.Graph{}
	for i := 0; i < 3; i++ {
		from, to := fmt.Sprintf("address-%d", i), fmt.Sprintf("address-%d", i+1)
		txID, timestamp := fmt.Sprintf("tx-%d", i), int64(i+1)
		g.Edges = append(g.Edges,
			&trace.Edge{From: from, To: to, Chain: "bitcoin", AssetID: "native", Count: 1, Amount: float64(100 - 10*i), FirstSeen: timestamp, LastSeen: timestamp, TxIDs: []string{txID}},
			&trace.Edge{From: from, To: fmt.Sprintf("other-%d", i), Chain: "bitcoin", AssetID: "native", Count: 1, Amount: 5, FirstSeen: timestamp, LastSeen: timestamp, TxIDs: []string{txID}},
		)
	}
	if got := peelChains(g); len(got) != 1 {
		t.Fatalf("expected an observed three-transaction split shape, got %+v", got)
	}
	g.Edges[3].TxIDs[0] = "unrelated"
	if got := peelChains(g); len(got) != 0 {
		t.Fatalf("unrelated events do not support a shared split transaction, got %+v", got)
	}
	g.Edges[3].TxIDs[0] = g.Edges[2].TxIDs[0]
	g.Edges[4].FirstSeen, g.Edges[5].FirstSeen = 1, 1
	if got := peelChains(g); len(got) != 0 {
		t.Fatalf("backwards timestamps do not support the pattern, got %+v", got)
	}
}

func TestExchangeRecipientMustBeTerminalOnObservedNetwork(t *testing.T) {
	g := &trace.Graph{
		Root:  "sender",
		Nodes: map[string]*trace.Node{"exchange": {Address: "exchange", Chain: "ethereum", Label: "label", Category: "exchange"}},
		Edges: []*trace.Edge{{From: "sender", To: "exchange", Chain: "ethereum"}, {From: "exchange", To: "third", Chain: "ethereum"}},
	}
	if got := terminalExits(g); len(got) != 0 {
		t.Fatalf("exchange with sampled outgoing activity is not terminal, got %+v", got)
	}
	g.Edges[1].Chain = "base"
	if got := terminalExits(g); len(got) != 1 || got[0].Severity != "low" {
		t.Fatalf("expected one observed terminal recipient on Ethereum, got %+v", got)
	}
}

func TestRiskExposureNeedsSpecificNetworkAndMatchingFindingType(t *testing.T) {
	const lazarus = "0x098b716b8aaf21512996dc57eb0615e2383e2f96"
	const pool = "0x12d66f87a04a9e220743712ce6d9bb1b5616b8fc"
	mixed := []trace.Volume{{Chain: "base"}, {Chain: "ethereum"}}
	risk, _ := osint.GraphAttributionOnChain(lazarus, "ethereum")
	g := &trace.Graph{Root: lazarus, Nodes: map[string]*trace.Node{
		lazarus:    {Address: lazarus, Chain: "evm", Volumes: mixed, Attributions: map[string]osint.GraphAttribution{"ethereum": risk}},
		pool:       {Address: pool, Chain: "evm", Volumes: mixed, Depth: 1},
		"reported": {Address: "reported", Chain: "ethereum", Category: "exploit", Label: "Incident report", Depth: 1},
	}}
	findings := Analyze(g)
	expected := map[string]string{lazarus: "sanctioned-exposure", pool: "mixer-exposure", "reported": "exploit-exposure"}
	if len(findings) != len(expected) {
		t.Fatalf("wrong number of findings: %+v", findings)
	}
	for _, f := range findings {
		if expected[f.Address] != f.Type || f.Chain != "ethereum" || !strings.Contains(f.Detail, f.Address) || !strings.Contains(f.DetailRU, f.Address) {
			t.Errorf("unexpected network, type or text: %+v", f)
		}
		delete(expected, f.Address)
	}
	// Old aggregate labels on a Base-only view must not revive Ethereum risk.
	g.Nodes = map[string]*trace.Node{pool: {Address: pool, Chain: "base", Category: "mixer", Label: "Old label"}}
	if got := Analyze(g); len(got) != 0 {
		t.Errorf("risk leaked onto Base: %+v", got)
	}
}

func TestScopedExchangeExitInMixedGraph(t *testing.T) {
	const exchange = "0x28c6c06298d514db089934071355e5743bf21d60"
	g := &trace.Graph{Nodes: map[string]*trace.Node{exchange: {Address: exchange, Chain: "evm"}},
		Edges: []*trace.Edge{{From: "a", To: exchange, Chain: "base"}, {From: "a", To: exchange, Chain: "ethereum"}}}
	got := terminalExits(g)
	if len(got) != 1 || got[0].Chain != "ethereum" || got[0].Address != exchange {
		t.Errorf("unexpected exchange findings: %+v", got)
	}
}
