package trace

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/d3xm0s/chainhound/internal/chains"
)

type fixtureAdapter struct {
	chain     string
	transfers []chains.Transfer
	err       error
}

func TestTraceGraphAttributionUsesObservedNetworks(t *testing.T) {
	const pool = "0x12d66f87a04a9e220743712ce6d9bb1b5616b8fc"
	const router = "0x1231deb6f5749ef6ce6943a275a1d3e7486f4eae"
	for _, networks := range [][]string{{"base"}, {"ethereum"}, {"base", "ethereum"}} {
		t.Run(strings.Join(networks, "-"), func(t *testing.T) {
			var history []chains.Transfer
			for _, network := range networks {
				history = append(history, chains.Transfer{Chain: network, From: pool, To: router, Asset: "ETH", Amount: 1})
			}
			g := trace(context.Background(), pool, Options{Depth: 1}, func(chain string) chains.Adapter {
				return fixtureAdapter{chain: chain, transfers: history}
			})
			root := g.Nodes[pool]
			if _, ok := root.Attributions["base"]; ok {
				t.Fatal("an Ethereum pool's attributes must not appear on Base")
			}
			if _, ok := root.Attributions["ethereum"]; ok != (networks[len(networks)-1] == "ethereum") {
				t.Fatalf("wrong network evidence for pool: %+v", root)
			}
			if (root.Category == "mixer") != (len(networks) == 1 && networks[0] == "ethereum") {
				t.Fatalf("global risk label must be applicable on every observed network: %+v", root)
			}
			right := g.Nodes[router].Attributions
			if len(right) != len(networks) {
				t.Fatalf("wrong number of router deployments: %+v", right)
			}
			for _, network := range networks {
				if right[network].Kind != "contract" {
					t.Errorf("missing router deployment on %s", network)
				}
			}
		})
	}
}

func (a fixtureAdapter) Chain() string                            { return a.chain }
func (a fixtureAdapter) Info(string) (*chains.AddressInfo, error) { return nil, nil }
func (a fixtureAdapter) Transfers(string, int) ([]chains.Transfer, error) {
	return a.transfers, a.err
}

func TestTraceRestrictedToKnownNetworkAcrossBranches(t *testing.T) {
	const root = "0x1111111111111111111111111111111111111111"
	const left = "0x2222222222222222222222222222222222222222"
	const right = "0x3333333333333333333333333333333333333333"
	const end = "0x4444444444444444444444444444444444444444"
	for _, network := range []string{"ethereum", "base"} {
		t.Run(network, func(t *testing.T) {
			history := []chains.Transfer{
				{Chain: network, From: root, To: left, Asset: "ETH", Amount: 1},
				{Chain: network, From: root, To: right, Asset: "ETH", Amount: 1},
				{Chain: network, From: left, To: end, Asset: "ETH", Amount: 1},
				{Chain: network, From: right, To: end, Asset: "ETH", Amount: 1},
			}
			calls := 0
			g := trace(context.Background(), root, Options{Depth: 2, Network: network}, func(requested string) chains.Adapter {
				if requested != network {
					t.Fatalf("requested adapter %q, want %q", requested, network)
				}
				calls++
				return fixtureAdapter{chain: requested, transfers: history}
			})
			if calls != 3 || len(g.Edges) != 4 || g.Nodes[root].Chain != network || g.Nodes[end].Depth != 2 {
				t.Fatalf("incomplete scoped trace: %d calls, %+v", calls, g)
			}
		})
	}
}

func TestTraceKeepsNetworkAndTokenFlowsSeparate(t *testing.T) {
	const root = "0x1111111111111111111111111111111111111111"
	const other = "0x2222222222222222222222222222222222222222"
	snapshot := []chains.Transfer{
		{Chain: "ethereum", From: root, To: other, Asset: "USDC", AssetID: "contract-a", Amount: 10, TxID: "one", EventID: "log:0"},
		{Chain: "ethereum", From: root, To: other, Asset: "USDC", AssetID: "contract-a", Amount: 10, TxID: "one", EventID: "log:0"},
		{Chain: "ethereum", From: root, To: other, Asset: "USDC", AssetID: "contract-b", Amount: 20, TxID: "one", EventID: "log:1"},
		{Chain: "base", From: root, To: other, Asset: "USDC", AssetID: "contract-a", Amount: 30, TxID: "one", EventID: "log:0"},
	}
	calls := map[string]int{}
	graph := trace(context.Background(), root, Options{Depth: 2}, func(chain string) chains.Adapter {
		calls[chain]++
		switch chain {
		case "evm":
			return fixtureAdapter{chain: chain, transfers: snapshot}
		case "base":
			return fixtureAdapter{chain: chain, err: errors.New("provider unavailable")}
		default:
			return fixtureAdapter{chain: chain}
		}
	})
	if len(graph.Edges) != 3 || graph.Edges[0].Amount != 30 || graph.Edges[1].Amount != 20 || graph.Edges[2].Amount != 10 {
		t.Fatalf("unexpected edges: %+v", graph.Edges)
	}
	if n := graph.Nodes[root]; n.Outbound != 0 || len(n.Volumes) != 3 {
		t.Fatalf("unexpected root volumes: %+v", n)
	}
	if calls["evm"] != 1 || calls["ethereum"] != 1 || calls["base"] != 1 {
		t.Fatalf("unexpected network traversal: %+v", calls)
	}
	if graph.Coverage.Attempted != 3 || graph.Coverage.Succeeded != 2 || graph.Coverage.Failed != 1 {
		t.Fatalf("unexpected coverage: %+v", graph.Coverage)
	}
}

func TestTracePreservesAmountsWithoutInventingSourceEdges(t *testing.T) {
	const root = "0x1111111111111111111111111111111111111111"
	const known = "0x2222222222222222222222222222222222222222"
	const recipient = "0x3333333333333333333333333333333333333333"
	history := []chains.Transfer{
		{Chain: "ethereum", To: root, Asset: "ETH", AssetID: "native", Amount: 3, TxID: "unknown-source", EventID: "vout:0"},
		{Chain: "ethereum", From: known, To: root, Asset: "ETH", AssetID: "native", Amount: 1, AmountExact: "1.000000000000000001", TxID: "one", EventID: "native", Timestamp: 10},
		{Chain: "ethereum", From: known, To: root, Asset: "ETH", AssetID: "native", Amount: 2, AmountExact: "2.000000000000000001", TxID: "two", EventID: "native", Timestamp: 20},
		{Chain: "ethereum", From: root, To: recipient, Asset: "ETH", AssetID: "native", Amount: 1, AmountExact: "1", TxID: "three", EventID: "native"},
		{Chain: "ethereum", From: root, To: recipient, Asset: "ETH", AssetID: "native", Amount: 1, TxID: "four", EventID: "native"},
		{Chain: "ethereum", From: root, To: root, Asset: "ETH", AssetID: "native", Amount: 2, TxID: "self", EventID: "native"},
	}
	graph := trace(context.Background(), root, Options{Depth: 2, MaxNodes: 1}, func(chain string) chains.Adapter {
		return fixtureAdapter{chain: chain, transfers: history}
	})
	if len(graph.Edges) != 2 || len(graph.Unattributed) != 1 || graph.Nodes[""] != nil ||
		graph.Nodes[root].Inbound != 6 || graph.Nodes[root].Outbound != 2 || len(graph.Coverage.Limits) != 1 {
		t.Fatalf("unexpected graph %+v with root %+v", graph, graph.Nodes[root])
	}
	if g := graph.Edges[0]; g.AmountExact != "3.000000000000000002" || g.FirstSeen != 10 || g.LastSeen != 20 {
		t.Fatalf("expected exact accumulated amount and dates, got %+v", g)
	}
	if g := graph.Edges[1]; g.AmountExact != "" {
		t.Fatalf("cannot claim exact total of incomplete components, got %+v", g)
	}
}

func TestTraceInspectorRetainsEveryDistinctEventBeyondHashPreview(t *testing.T) {
	const root = "0x1111111111111111111111111111111111111111"
	const peer = "0xab11111111111111111111111111111111111111"
	var rows []chains.Transfer
	for _, id := range []string{"log:1", "log:2", "log:3", "log:4", "log:5", "log:6", "log:7"} {
		rows = append(rows, chains.Transfer{Chain: "ethereum", From: root, To: "0x" + strings.ToUpper(peer[2:]),
			TxID: "shared-hash", EventID: id, Amount: 1, AmountExact: "1.000000000000000001", Asset: "USDC",
			AssetID: "token", Timestamp: int64(len(rows))})
	}
	rows = append(rows, rows[0])
	adapter := func(string) chains.Adapter { return fixtureAdapter{chain: "ethereum", transfers: rows} }
	g := trace(context.Background(), root, Options{Depth: 1, IncludeTransfers: true}, adapter)
	if len(g.Edges) != 1 {
		t.Fatalf("unexpected edge count: %d", len(g.Edges))
	}
	e := g.Edges[0]
	if len(e.Transfers) != 7 || e.Count != 7 || len(e.TxIDs) != 5 || e.AmountExact != "7.000000000000000007" {
		t.Fatalf("inconsistent inspector events and aggregate: %+v", e)
	}
	for i, event := range e.Transfers {
		want := rows[i]
		want.To = peer
		if event != want {
			t.Fatalf("transfer %d: %+v, want %+v", i, event, want)
		}
	}
	if edges := trace(context.Background(), root, Options{Depth: 1}, adapter).Edges; len(edges[0].Transfers) != 0 {
		t.Fatalf("compact trace unexpectedly retained events")
	}
}

func TestGraphRejectsInvalidPeerAndUnexpectedNetwork(t *testing.T) {
	const root = "0x1111111111111111111111111111111111111111"
	const peer = "0x2222222222222222222222222222222222222222"
	const unrelated = "0x3333333333333333333333333333333333333333"
	adapter := fixtureAdapter{chain: "ethereum", transfers: []chains.Transfer{
		{Chain: "ethereum", From: root, To: "bad peer", Amount: 1},
		{Chain: "base", From: root, To: unrelated, Amount: 1},
		{Chain: "ethereum", From: root, To: peer, Amount: 1},
	}}
	graph := trace(context.Background(), root, Options{Network: "ethereum", Depth: 1}, func(string) chains.Adapter { return adapter })
	if len(graph.Nodes) != 2 || len(graph.Edges) != 1 || graph.Edges[0].To != peer ||
		graph.Nodes[root] == nil || !graph.Coverage.Incomplete() {
		t.Fatalf("invalid graph for mixed provider evidence: %+v", graph)
	}
}
