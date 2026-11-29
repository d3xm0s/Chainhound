package heuristics

import (
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"

	"github.com/d3xm0s/chainhound/internal/chainreg"
	"github.com/d3xm0s/chainhound/internal/osint"
	"github.com/d3xm0s/chainhound/internal/trace"
)

// Finding - one suspicious pattern detected in the graph
// DetailRU lets the interface switch language without a refetch
type Finding struct {
	Severity string `json:"severity"` // high, medium, low
	Type     string `json:"type"`
	Detail   string `json:"detail"`
	DetailRU string `json:"detail_ru"`
	Chain    string `json:"chain,omitempty"`
	Address  string `json:"address,omitempty"`
}

// Analyze - run every detector against a traced graph
func Analyze(g *trace.Graph, langs ...string) []Finding {
	var out []Finding
	out = append(out, riskExposure(g)...)
	out = append(out, peelChains(g)...)
	out = append(out, equalAmounts(g)...)
	out = append(out, commonFunders(g)...)
	out = append(out, consolidation(g)...)
	out = append(out, terminalExits(g)...)
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Type != out[j].Type {
			return out[i].Type < out[j].Type
		}
		return out[i].Detail < out[j].Detail
	})
	return out
}

// mkFinding - build a finding with both language variants
func mkFinding(sev, typ, en, ru string) Finding {
	return Finding{Severity: sev, Type: typ, Detail: en, DetailRU: ru}
}

// scopedLabel uses the network-specific evidence, including for older graphs.
func scopedLabel(n *trace.Node, chain string) osint.Label {
	if chain == "" || chain == "evm" {
		return osint.Label{}
	}
	fact, ok := n.Attributions[chain]
	if !ok {
		fact, ok = osint.GraphAttributionOnChain(n.Address, chain)
	}
	if ok {
		category := fact.RiskCategory
		if category == "" {
			category = fact.Kind
		}
		return osint.Label{Name: fact.Name, Category: category}
	}
	// Known legacy entries can only be used on their published network.
	if label, known := osint.LookupOnChain(n.Address, chain); known {
		return label
	}
	if n.Chain == chain && len(n.Attributions) == 0 {
		if _, published := osint.Lookup(n.Address); !published {
			return osint.Label{Name: n.Label, Category: n.Category}
		}
	}
	return osint.Label{}
}

func riskExposure(g *trace.Graph) []Finding {
	var out []Finding
	for _, n := range g.Nodes {
		networks := map[string]bool{n.Chain: true}
		for network := range n.Attributions {
			networks[network] = true
		}
		for _, v := range n.Volumes {
			networks[v.Chain] = true
		}
		for network := range networks {
			label := scopedLabel(n, network)
			switch label.Category {
			case "mixer", "sanctioned", "exploit":
			default:
				continue
			}
			name := chainreg.Name(network)
			en := fmt.Sprintf("Address %s on %s is labeled %s (depth %d).", n.Address, name, label.Name, n.Depth)
			ru := fmt.Sprintf("Адрес %s в сети %s имеет метку %s (глубина %d).", n.Address, name, label.Name, n.Depth)
			if n.Address == g.Root {
				en = fmt.Sprintf("Root address %s on %s is labeled %s.", n.Address, name, label.Name)
				ru = fmt.Sprintf("Корневой адрес %s в сети %s имеет метку %s.", n.Address, name, label.Name)
			}
			f := mkFinding("high", label.Category+"-exposure", en, ru)
			f.Chain, f.Address = network, n.Address
			out = append(out, f)
		}
	}
	return out
}

// transferGroup describes the boundaries within which amounts are comparable.
type transferGroup struct{ chain, asset, assetID string }

func group(e *trace.Edge) transferGroup {
	if e.AssetID != "" {
		return transferGroup{chain: e.Chain, assetID: e.AssetID}
	}
	return transferGroup{chain: e.Chain, asset: e.Asset}
}

// peelChains follows a value pattern within one network and asset.
func peelChains(g *trace.Graph) []Finding {
	type origin struct {
		address string
		transferGroup
	}
	var out []Finding
	adj := map[origin][]*trace.Edge{}
	for _, e := range g.Edges {
		key := origin{e.From, group(e)}
		adj[key] = append(adj[key], e)
	}
	for start := range adj {
		cur := start.address
		seen := map[string]bool{cur: true}
		var path []string
		var previous *trace.Edge
		for len(path) < 8 {
			edges := adj[origin{cur, start.transferGroup}]
			if len(edges) != 2 {
				break
			}
			big, small := edges[0], edges[1]
			if big.Amount < small.Amount {
				big, small = small, big
			}
			if big.Amount <= 0 || small.Amount <= 0 || small.Amount/big.Amount > 0.25 || seen[big.To] ||
				big.Count != 1 || small.Count != 1 || len(big.TxIDs) != 1 || len(small.TxIDs) != 1 ||
				big.TxIDs[0] == "" || big.TxIDs[0] != small.TxIDs[0] || big.FirstSeen <= 0 || big.FirstSeen != small.FirstSeen {
				break
			}
			if previous != nil && (big.FirstSeen <= previous.LastSeen || big.Amount+small.Amount > previous.Amount*(1+1e-12)) {
				break
			}
			seen[big.To] = true
			path = append(path, big.To)
			previous = big
			cur = big.To
		}
		if len(path) >= 3 {
			out = append(out, mkFinding("medium", "peel-chain",
				fmt.Sprintf("possible peel chain of %d hops on %s from %s via %s",
					len(path), start.chain, start.address, strings.Join(path, " -> ")),
				fmt.Sprintf("возможная peel-цепочка на %d шагов в %s от %s через %s",
					len(path), start.chain, start.address, strings.Join(path, " -> "))))
		}
	}
	return out
}

func equalAmounts(g *trace.Graph) []Finding {
	type amountKey struct {
		transferGroup
		sender string
		amount string
	}
	type occurrences struct {
		symbol       string
		recipients   map[string]bool
		transactions map[string]bool
	}
	var out []Finding
	counts := map[amountKey]*occurrences{}
	for _, e := range g.Edges {
		if e.Count != 1 || len(e.TxIDs) != 1 || e.TxIDs[0] == "" || e.From == "" || e.To == "" ||
			e.From == e.To || e.Amount <= 0 || math.IsNaN(e.Amount) || math.IsInf(e.Amount, 0) {
			continue
		}
		amount := e.AmountExact
		if amount == "" {
			amount = strconv.FormatFloat(e.Amount, 'f', -1, 64)
		}
		key := amountKey{group(e), e.From, amount}
		count := counts[key]
		if count == nil {
			count = &occurrences{symbol: e.Asset, recipients: map[string]bool{}, transactions: map[string]bool{}}
			counts[key] = count
		}
		count.recipients[e.To] = true
		count.transactions[e.TxIDs[0]] = true
	}
	for k, c := range counts {
		if len(c.recipients) >= 4 && len(c.transactions) >= 4 {
			out = append(out, mkFinding("low", "equal-amounts",
				fmt.Sprintf("%s sent %s %s to %d sampled recipients across %d transactions on %s",
					k.sender, k.amount, c.symbol, len(c.recipients), len(c.transactions), k.chain),
				fmt.Sprintf("%s отправлял по %s %s %d получателям в %d транзакциях выборки в %s",
					k.sender, k.amount, c.symbol, len(c.recipients), len(c.transactions), k.chain)))
		}
	}
	return out
}

type networkAddress struct{ address, chain string }

func commonFunders(g *trace.Graph) []Finding {
	var out []Finding
	funded := map[networkAddress]map[string]bool{}
	for _, e := range g.Edges {
		key := networkAddress{e.From, e.Chain}
		if funded[key] == nil {
			funded[key] = map[string]bool{}
		}
		funded[key][e.To] = true
	}
	for funder, targets := range funded {
		if len(targets) >= 3 {
			out = append(out, mkFinding("low", "common-funder",
				fmt.Sprintf("%s sends to %d observed addresses on %s", funder.address, len(targets), funder.chain),
				fmt.Sprintf("%s отправлял средства на %d адресов выборки в %s", funder.address, len(targets), funder.chain)))
		}
	}
	return out
}

func consolidation(g *trace.Graph) []Finding {
	var out []Finding
	inbound := map[networkAddress]map[string]bool{}
	for _, e := range g.Edges {
		key := networkAddress{e.To, e.Chain}
		if inbound[key] == nil {
			inbound[key] = map[string]bool{}
		}
		inbound[key][e.From] = true
	}
	for target, sources := range inbound {
		if len(sources) >= 5 {
			out = append(out, mkFinding("medium", "consolidation",
				fmt.Sprintf("%s collects from %d sources on %s - possible consolidation point", target.address, len(sources), target.chain),
				fmt.Sprintf("%s собирает средства из %d источников в %s - возможная точка консолидации", target.address, len(sources), target.chain)))
		}
	}
	return out
}

// terminalExits reports labeled recipients that have no outflow in this graph.
func terminalExits(g *trace.Graph) []Finding {
	var out []Finding
	reported := map[networkAddress]bool{}
	outbound := map[networkAddress]bool{}
	for _, e := range g.Edges {
		outbound[networkAddress{e.From, e.Chain}] = true
	}
	for _, e := range g.Edges {
		key := networkAddress{e.To, e.Chain}
		n, ok := g.Nodes[e.To]
		if !ok || reported[key] || outbound[key] || e.To == g.Root {
			continue
		}
		label := scopedLabel(n, e.Chain)
		if label.Category != "exchange" {
			continue
		}
		reported[key] = true
		finding := mkFinding("low", "exchange-exit",
			fmt.Sprintf("sample ends at address %s with local label %s on %s", e.To, label.Name, e.Chain),
			fmt.Sprintf("в выборке поток заканчивается на адресе %s с локальной меткой %s в %s", e.To, label.Name, e.Chain))
		finding.Address, finding.Chain = e.To, e.Chain
		out = append(out, finding)
	}
	return out
}
