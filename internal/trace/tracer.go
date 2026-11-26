// Chainhound - multi-chain investigation engine
// Author: d3xm0s <null0x1sec@proton.me>

package trace

import (
	"sort"
	"strings"
	"sync"

	"github.com/d3xm0s/chainhound/internal/chains"
	"github.com/d3xm0s/chainhound/internal/osint"
)

// Options - controls the scope of a trace
type Options struct {
	Depth     int     // how many hops to follow
	MaxNodes  int     // hard cap on visited addresses
	MinAmount float64 // ignore dust below this
	TxLimit   int     // transactions pulled per address
}

// Node - an address in the money flow graph
type Node struct {
	Address  string  `json:"address"`
	Chain    string  `json:"chain"`
	Depth    int     `json:"depth"`
	Label    string  `json:"label,omitempty"`
	Category string  `json:"category,omitempty"`
	Outbound float64 `json:"outbound"`
	Inbound  float64 `json:"inbound"`
}

// Edge - aggregated money flow between two addresses
type Edge struct {
	From   string   `json:"from"`
	To     string   `json:"to"`
	Amount float64  `json:"amount"`
	Asset  string   `json:"asset"`
	Chain  string   `json:"chain"`
	Count  int      `json:"count"`
	TxIDs  []string `json:"tx_ids,omitempty"`
}

// Graph - the full traced fund flow
type Graph struct {
	Root  string           `json:"root"`
	Nodes map[string]*Node `json:"nodes"`
	Edges []*Edge          `json:"edges"`
}

// Trace - BFS over outflows, follows the money hop by hop
func Trace(start string, opts Options) *Graph {
	if opts.Depth <= 0 {
		opts.Depth = 2
	}
	if opts.MaxNodes <= 0 {
		opts.MaxNodes = 60
	}
	if opts.TxLimit <= 0 {
		opts.TxLimit = 25
	}
	g := &Graph{Root: start, Nodes: map[string]*Node{}}
	edgeIndex := map[string]*Edge{}

	type item struct {
		addr  string
		depth int
	}
	queue := []item{{start, 0}}
	visited := map[string]bool{}
	var mu sync.Mutex

	addNode := func(addr, chain string, depth int) *Node {
		key := canonical(addr)
		n, ok := g.Nodes[key]
		if ok {
			return n
		}
		n = &Node{Address: addr, Chain: chain, Depth: depth}
		if l, hit := osint.Lookup(addr); hit {
			n.Label = l.Name
			n.Category = l.Category
		}
		g.Nodes[key] = n
		return n
	}

	addEdge := func(t chains.Transfer) {
		from, to := canonical(t.From), canonical(t.To)
		key := from + "|" + to + "|" + t.Asset
		if e, ok := edgeIndex[key]; ok {
			e.Amount += t.Amount
			e.Count++
			if len(e.TxIDs) < 5 {
				e.TxIDs = append(e.TxIDs, t.TxID)
			}
			return
		}
		e := &Edge{
			From: from, To: to, Amount: t.Amount,
			Asset: t.Asset, Chain: t.Chain, Count: 1,
			TxIDs: []string{t.TxID},
		}
		edgeIndex[key] = e
		g.Edges = append(g.Edges, e)
	}

	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		if visited[cur.addr] || len(visited) >= opts.MaxNodes {
			continue
		}
		visited[cur.addr] = true

		chain := chains.Detect(cur.addr)
		if chain == "" {
			continue
		}
		adapter := chains.AdapterFor(chain)
		if adapter == nil {
			continue
		}
		node := addNode(cur.addr, chain, cur.depth)

		transfers, err := adapter.Transfers(cur.addr, opts.TxLimit)
		if err != nil {
			continue
		}
		for _, t := range transfers {
			// follow outflows only - the direction the money went
			if !sameAddr(t.From, cur.addr) {
				continue
			}
			if t.Amount < opts.MinAmount {
				continue
			}
			mu.Lock()
			addEdge(t)
			node.Outbound += t.Amount
			toNode := addNode(t.To, t.Chain, cur.depth+1)
			toNode.Inbound += t.Amount
			mu.Unlock()
			if cur.depth+1 < opts.Depth && !visited[t.To] {
				queue = append(queue, item{t.To, cur.depth + 1})
			}
		}
		// root also maps inbound flows - who sent money to the subject
		if cur.depth == 0 {
			for _, t := range transfers {
				if !sameAddr(t.To, cur.addr) || t.Amount < opts.MinAmount {
					continue
				}
				mu.Lock()
				addEdge(t)
				node.Inbound += t.Amount
				fromNode := addNode(t.From, t.Chain, cur.depth+1)
				fromNode.Outbound += t.Amount
				mu.Unlock()
			}
			continue
		}
		// record inbound volume for the root picture
		for _, t := range transfers {
			if sameAddr(t.To, cur.addr) {
				mu.Lock()
				node.Inbound += t.Amount
				mu.Unlock()
			}
		}
	}

	sort.Slice(g.Edges, func(i, j int) bool {
		return g.Edges[i].Amount > g.Edges[j].Amount
	})
	return g
}

// sameAddr - case-insensitive only for EVM hex, base58 addresses are case-sensitive
func sameAddr(a, b string) bool {
	if a == b {
		return true
	}
	if strings.HasPrefix(a, "0x") || strings.HasPrefix(b, "0x") {
		return strings.EqualFold(a, b)
	}
	return false
}

// canonical - node key form: lowercase for EVM hex, untouched otherwise
func canonical(addr string) string {
	if strings.HasPrefix(addr, "0x") {
		return strings.ToLower(addr)
	}
	return addr
}
