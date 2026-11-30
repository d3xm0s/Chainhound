package trace

import (
	"context"
	"fmt"
	"math"
	"sort"

	"github.com/d3xm0s/chainhound/internal/chainreg"
	"github.com/d3xm0s/chainhound/internal/chains"
	"github.com/d3xm0s/chainhound/internal/osint"
	"github.com/d3xm0s/chainhound/internal/walk"
)

// isZero - the null address: mint source and burn sink of token standards
func isZero(s string) bool {
	for _, c := range s {
		if c != '0' && c != 'x' && c != 'X' {
			return false
		}
	}
	return len(s) > 0
}

// Options - controls the scope of a trace
type Options struct {
	Network          string  // optional network for the starting address
	Depth            int     // how many hops to follow
	MaxNodes         int     // hard cap on visited addresses
	MinAmount        float64 // ignore dust below this
	TxLimit          int     // transactions pulled per address
	IncludeTransfers bool    // retain observed events for interactive inspection and filtering
	Pace                     // time budget, read deadline, parallel reads and progress observer
}

// Node - an address in the money flow graph
type Node struct {
	Address      string                            `json:"address"`
	Chain        string                            `json:"chain"`
	Depth        int                               `json:"depth"`
	Label        string                            `json:"label,omitempty"`
	Category     string                            `json:"category,omitempty"`
	Attributions map[string]osint.GraphAttribution `json:"attributions,omitempty"`
	Outbound     float64                           `json:"outbound"`
	Inbound      float64                           `json:"inbound"`
	Volumes      []Volume                          `json:"volumes,omitempty"`
	Hold                                           // set when outflows of the node were not traced
}

// Volume tracks one network and asset within a displayed node.
type Volume struct {
	Chain    string  `json:"chain"`
	Asset    string  `json:"asset"`
	AssetID  string  `json:"asset_id,omitempty"`
	Inbound  float64 `json:"inbound"`
	Outbound float64 `json:"outbound"`
}

// Edge - aggregated money flow between two addresses
type Edge struct {
	From        string            `json:"from"`
	To          string            `json:"to"`
	Amount      float64           `json:"amount"`
	AmountExact string            `json:"amount_exact,omitempty"`
	Asset       string            `json:"asset"`
	AssetID     string            `json:"asset_id,omitempty"`
	Chain       string            `json:"chain"`
	Count       int               `json:"count"`
	TxIDs       []string          `json:"tx_ids,omitempty"`
	Transfers   []chains.Transfer `json:"transfers,omitempty"`
	FirstSeen   int64             `json:"first_seen,omitempty"`
	LastSeen    int64             `json:"last_seen,omitempty"`
}

// Graph - the full traced fund flow
type Graph struct {
	Root         string            `json:"root"`
	Nodes        map[string]*Node  `json:"nodes"`
	Edges        []*Edge           `json:"edges"`
	Unattributed []chains.Transfer `json:"unattributed,omitempty"`
	Coverage     chains.Coverage   `json:"coverage"`
}

// Trace follows outflows on the originating network at each hop.
func Trace(start string, opts Options) *Graph {
	return TraceContext(context.Background(), start, opts)
}

// TraceContext stops scheduling provider reads when the caller disconnects.
func TraceContext(ctx context.Context, start string, opts Options) *Graph {
	opts.labels = walk.PublicLabels()
	return trace(ctx, start, opts, chains.AdapterFor)
}

// RootNetwork selects a history adapter compatible with the address format.
// Without a network, EVM roots keep their cross-network discovery behavior.
func RootNetwork(address, network string) (string, bool) {
	if network == "" {
		family := chains.Detect(chains.UserAddress(address))
		return family, family != ""
	}
	if registered, ok := chainreg.ByKey(network); ok {
		network = registered.Key
	}
	if chains.AdapterFor(network) == nil || chains.UserAddressOnNetwork(address, network) == "" {
		return "", false
	}
	return network, true
}

func trace(ctx context.Context, start string, opts Options, adapterFor func(string) chains.Adapter) *Graph {
	if opts.Depth <= 0 {
		opts.Depth = 2
	}
	if opts.MaxNodes <= 0 {
		opts.MaxNodes = 60
	}
	if opts.TxLimit <= 0 {
		opts.TxLimit = 25
	}
	start = chains.UserAddressOnNetwork(start, opts.Network)
	rootChain, valid := RootNetwork(start, opts.Network)
	graph := &Graph{Root: start, Nodes: map[string]*Node{}}
	if !valid {
		return graph
	}

	type wallet struct{ address, network string }
	type visit struct {
		wallet
		depth int
	}
	type edgeKey struct{ from, to, network, asset string }
	type eventKey struct{ network, tx, event string }

	queue := []visit{{wallet{start, rootChain}, 0}}
	visited := map[wallet]bool{}
	edges := map[edgeKey]*Edge{}
	events := map[eventKey]bool{}
	type observedTransfer struct {
		edgeKey
		tx     string
		amount float64
	}
	rootInbound := map[observedTransfer]int{}
	enqueued := map[wallet]bool{{start, rootChain}: true}
	addNode := func(address, network string, depth int) {
		if node, ok := graph.Nodes[address]; ok {
			if chains.Detect(address) == "evm" && node.Chain != network {
				node.Chain = "evm"
			}
			if depth < node.Depth {
				node.Depth = depth
			}
			return
		}
		node := &Node{Address: address, Chain: network, Depth: depth}
		graph.Nodes[address] = node
	}

	pool := newAdapters(adapterFor)
	adapterFor = pool.peek // a support check must not cost a second adapter
	reads := newReads(ctx, opts.Pace, opts.TxLimit, pool.lease)
	// hop - unread addresses queued at one depth, in queue order
	hop := func(depth int) []target {
		var pending []target
		for _, next := range queue {
			if next.depth != depth {
				break
			}
			if !visited[next.wallet] && adapterFor(next.network) != nil {
				pending = append(pending, target{next.address, next.network})
			}
		}
		return pending
	}

	for len(queue) > 0 && len(visited) < opts.MaxNodes {
		cur := queue[0]
		queue = queue[1:]
		if visited[cur.wallet] {
			continue
		}
		adapter := adapterFor(cur.network)
		if adapter == nil {
			continue
		}
		transfers, coverage, held := reads.take(target{cur.address, cur.network}, cur.depth, opts.MaxNodes-len(visited), hop(cur.depth))
		if held {
			continue // a shared service, or the time budget ran out before this read
		}
		visited[cur.wallet] = true
		addNode(cur.address, cur.network, cur.depth)
		graph.Coverage.Merge(coverage)

		rejected := 0
		for _, transfer := range transfers {
			from, to := chains.CanonicalAddress(transfer.From), chains.CanonicalAddress(transfer.To)
			// the zero address is the mint/burn marker of token standards, not a
			// party - liquidity events live in history, the graph shows real flows
			if to == "" || from == to || (from == "" && to != start) || transfer.Amount <= 0 ||
				math.IsNaN(transfer.Amount) || math.IsInf(transfer.Amount, 0) || transfer.Amount < opts.MinAmount ||
				isZero(from) || isZero(to) {
				continue
			}
			outgoing := from == cur.address
			if !outgoing && (cur.depth != 0 || to != cur.address) {
				continue
			}
			net, known := chainreg.ByKey(transfer.Chain)
			if !known || (cur.network != net.Key && !(cur.network == chainreg.FamilyEVM && net.Family == chainreg.FamilyEVM)) {
				rejected++
				continue
			}
			validTo := chains.UserAddressOnNetwork(to, net.Key)
			validFrom := chains.UserAddressOnNetwork(from, net.Key)
			if validTo == "" || (from != "" && validFrom == "") {
				rejected++
				continue
			}
			from, to, transfer.Chain = validFrom, validTo, net.Key
			if transfer.EventID != "" && transfer.TxID != "" {
				event := eventKey{transfer.Chain, transfer.TxID, transfer.EventID}
				if events[event] {
					continue
				}
				events[event] = true
			}
			if from == "" {
				transfer.To = to
				graph.Unattributed = append(graph.Unattributed, transfer)
				continue
			}
			other := from
			if outgoing {
				other = to
			}
			addNode(other, transfer.Chain, cur.depth+1)
			asset := transfer.AssetID
			if asset == "" {
				asset = transfer.Asset
			}
			key := edgeKey{from, to, transfer.Chain, asset}
			if to == start && transfer.EventID == "" && transfer.TxID != "" {
				observation := observedTransfer{key, transfer.TxID, transfer.Amount}
				if cur.depth == 0 {
					rootInbound[observation]++
				} else if rootInbound[observation] > 0 {
					rootInbound[observation]--
					continue
				}
			}
			edge := edges[key]
			if edge == nil {
				edge = &Edge{AmountExact: "0", From: from, To: to, Chain: transfer.Chain, Asset: transfer.Asset, AssetID: transfer.AssetID}
				edges[key] = edge
				graph.Edges = append(graph.Edges, edge)
			}
			edge.Amount, edge.AmountExact = transfer.AddAmount(edge.Amount, edge.AmountExact)
			edge.Count++
			if opts.IncludeTransfers {
				transfer.From, transfer.To = from, to
				edge.Transfers = append(edge.Transfers, transfer)
			}
			if transfer.Timestamp > 0 {
				if edge.FirstSeen == 0 || transfer.Timestamp < edge.FirstSeen {
					edge.FirstSeen = transfer.Timestamp
				}
				if transfer.Timestamp > edge.LastSeen {
					edge.LastSeen = transfer.Timestamp
				}
			}
			if len(edge.TxIDs) < 5 && transfer.TxID != "" {
				edge.TxIDs = append(edge.TxIDs, transfer.TxID)
			}
			next := wallet{to, transfer.Chain}
			if outgoing && to != start && cur.depth+1 < opts.Depth && !enqueued[next] {
				enqueued[next] = true
				queue = append(queue, visit{next, cur.depth + 1})
			}
		}
		if rejected > 0 {
			graph.Coverage.Limits = append(graph.Coverage.Limits, chains.ReadLimit{
				Address: cur.address, Chain: cur.network, Source: "transfers",
				Detail: fmt.Sprintf("%d transfer rows had an invalid address or a mismatched network", rejected),
			})
		}
	}
	reads.finish(graph, start, rootChain)
	if len(queue) > 0 {
		graph.Coverage.Limits = append(graph.Coverage.Limits, chains.ReadLimit{
			Address: start, Chain: rootChain, Source: "trace node limit",
			Detail: fmt.Sprintf("%d queued address-network history reads remain outside the %d-node budget", len(queue), opts.MaxNodes),
		})
	}

	sort.SliceStable(graph.Edges, func(i, j int) bool {
		return graph.Edges[i].Amount > graph.Edges[j].Amount
	})
	type volumeKey struct{ address, network, asset string }
	volumes := map[volumeKey]*Volume{}
	addVolume := func(address string, edge *Edge, inbound bool) {
		asset := edge.AssetID
		if asset == "" {
			asset = edge.Asset
		}
		key := volumeKey{address, edge.Chain, asset}
		volume := volumes[key]
		if volume == nil {
			volume = &Volume{Chain: edge.Chain, Asset: edge.Asset, AssetID: edge.AssetID}
			volumes[key] = volume
		}
		if inbound {
			volume.Inbound += edge.Amount
		} else {
			volume.Outbound += edge.Amount
		}
	}
	for _, edge := range graph.Edges {
		addVolume(edge.From, edge, false)
		addVolume(edge.To, edge, true)
	}
	for _, transfer := range graph.Unattributed {
		addVolume(start, &Edge{Chain: transfer.Chain, Asset: transfer.Asset, AssetID: transfer.AssetID, Amount: transfer.Amount}, true)
	}
	for key, volume := range volumes {
		graph.Nodes[key.address].Volumes = append(graph.Nodes[key.address].Volumes, *volume)
	}
	for _, node := range graph.Nodes {
		var common osint.Label
		networks := make(map[string]bool)
		observeNetwork := func(network string) {
			if network == "" || network == "evm" || networks[network] {
				return
			}
			label, _ := osint.LookupOnChain(node.Address, network)
			if len(networks) == 0 {
				common = label
			} else if common != label {
				common = osint.Label{}
			}
			networks[network] = true
			if attribution, ok := osint.GraphAttributionOnChain(node.Address, network); ok {
				if node.Attributions == nil {
					node.Attributions = make(map[string]osint.GraphAttribution)
				}
				node.Attributions[network] = attribution
			}
		}
		observeNetwork(node.Chain)
		for _, volume := range node.Volumes {
			observeNetwork(volume.Chain)
		}
		node.Label, node.Category = common.Name, common.Category
		sort.Slice(node.Volumes, func(i, j int) bool {
			a, b := node.Volumes[i], node.Volumes[j]
			if a.Chain != b.Chain {
				return a.Chain < b.Chain
			}
			if a.Asset != b.Asset {
				return a.Asset < b.Asset
			}
			return a.AssetID < b.AssetID
		})
		if len(node.Volumes) == 1 {
			node.Inbound = node.Volumes[0].Inbound
			node.Outbound = node.Volumes[0].Outbound
		}
	}
	return graph
}
