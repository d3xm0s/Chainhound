// Chainhound - multi-chain investigation engine
// Author: d3xm0s <null0x1sec@proton.me>

package heuristics

import (
	"fmt"
	"strings"

	"github.com/d3xm0s/chainhound/internal/trace"
)

// Finding - one suspicious pattern detected in the graph
// DetailRU lets the interface switch language without a refetch
type Finding struct {
	Severity string `json:"severity"` // high, medium, low
	Type     string `json:"type"`
	Detail   string `json:"detail"`
	DetailRU string `json:"detail_ru"`
}

// Analyze - run every detector against a traced graph
func Analyze(g *trace.Graph, langs ...string) []Finding {
	var out []Finding
	out = append(out, mixerExposure(g)...)
	out = append(out, peelChains(g)...)
	out = append(out, equalAmounts(g)...)
	out = append(out, commonFunders(g)...)
	out = append(out, consolidation(g)...)
	out = append(out, terminalExits(g)...)
	return out
}

// mkFinding - build a finding with both language variants
func mkFinding(sev, typ, en, ru string) Finding {
	return Finding{Severity: sev, Type: typ, Detail: en, DetailRU: ru}
}

// mixerExposure - direct or one-hop interaction with mixers and sanctioned entities
func mixerExposure(g *trace.Graph) []Finding {
	var out []Finding
	for _, n := range g.Nodes {
		if n.Category == "mixer" || n.Category == "sanctioned" || n.Category == "exploit" {
			en := fmt.Sprintf("graph touches %s [%s] at depth %d", n.Address, n.Label, n.Depth)
			ru := fmt.Sprintf("граф касается %s [%s] на глубине %d", n.Address, n.Label, n.Depth)
			if n.Address == g.Root {
				en = fmt.Sprintf("root address is attributed: %s [%s]", n.Label, n.Category)
				ru = fmt.Sprintf("корневой адрес атрибутирован: %s [%s]", n.Label, n.Category)
			}
			out = append(out, mkFinding("high", "mixer-exposure", en, ru))
		}
	}
	return out
}

// peelChains - chain of hops where most value keeps moving to a fresh address
// classic laundering pattern: peel a small amount, move the rest forward
func peelChains(g *trace.Graph) []Finding {
	var out []Finding
	adj := map[string][]*trace.Edge{}
	for _, e := range g.Edges {
		adj[e.From] = append(adj[e.From], e)
	}
	for start := range g.Nodes {
		chainLen := 0
		cur := start
		seen := map[string]bool{cur: true}
		var path []string
		for {
			edges := adj[cur]
			if len(edges) != 2 {
				break
			}
			var big, small *trace.Edge
			if edges[0].Amount >= edges[1].Amount {
				big, small = edges[0], edges[1]
			} else {
				big, small = edges[1], edges[0]
			}
			if big.Amount == 0 || small.Amount/big.Amount > 0.25 {
				break
			}
			if seen[big.To] {
				break
			}
			seen[big.To] = true
			path = append(path, big.To)
			chainLen++
			cur = big.To
			if chainLen >= 8 {
				break
			}
		}
		if chainLen >= 3 {
			out = append(out, mkFinding("medium", "peel-chain",
				fmt.Sprintf("peel chain of %d hops from %s via %s",
					chainLen, start, strings.Join(path, " -> ")),
				fmt.Sprintf("peel-цепочка на %d шагов от %s через %s",
					chainLen, start, strings.Join(path, " -> "))))
		}
	}
	return out
}

// equalAmounts - many identical outputs, signature of mixing or smurfing
func equalAmounts(g *trace.Graph) []Finding {
	var out []Finding
	counts := map[string]int{}
	for _, e := range g.Edges {
		key := fmt.Sprintf("%.8f %s", e.Amount, e.Asset)
		counts[key]++
	}
	for k, c := range counts {
		if c >= 4 {
			out = append(out, mkFinding("medium", "equal-amounts",
				fmt.Sprintf("%d flows of identical size (%s) - possible mixing or structured smurfing", c, k),
				fmt.Sprintf("%d потоков одинакового размера (%s) - возможен миксинг или структурированный смерфинг", c, k)))
		}
	}
	return out
}

// commonFunders - graph nodes funded by the same source, links wallets to one entity
func commonFunders(g *trace.Graph) []Finding {
	var out []Finding
	funded := map[string][]string{}
	for _, e := range g.Edges {
		funded[e.From] = append(funded[e.From], e.To)
	}
	for funder, targets := range funded {
		if len(targets) >= 3 {
			out = append(out, mkFinding("low", "common-funder",
				fmt.Sprintf("%s funds %d graph addresses - likely one controlling entity", funder, len(targets)),
				fmt.Sprintf("%s финансирует %d адресов графа - вероятно одна контролирующая сущность", funder, len(targets))))
		}
	}
	return out
}

// consolidation - many inflows into one node, typical pre-cashout collection point
func consolidation(g *trace.Graph) []Finding {
	var out []Finding
	in := map[string]int{}
	for _, e := range g.Edges {
		in[e.To]++
	}
	for addr, c := range in {
		if c >= 5 {
			out = append(out, mkFinding("medium", "consolidation",
				fmt.Sprintf("%s collects from %d sources - possible consolidation point", addr, c),
				fmt.Sprintf("%s собирает средства из %d источников - возможная точка консолидации", addr, c)))
		}
	}
	return out
}

// terminalExits - flows ending at labeled exchanges, the cashout points for subpoenas
func terminalExits(g *trace.Graph) []Finding {
	var out []Finding
	reported := map[string]bool{}
	for _, e := range g.Edges {
		n, ok := g.Nodes[e.To]
		if !ok || n.Category != "exchange" || reported[e.To] || e.To == g.Root {
			continue
		}
		reported[e.To] = true
		out = append(out, mkFinding("high", "exchange-exit",
			fmt.Sprintf("funds reach %s (%s) - deposit address, exchange can identify the account", n.Label, e.To),
			fmt.Sprintf("средства доходят до %s (%s) - депозитный адрес, биржа может идентифицировать аккаунт", n.Label, e.To)))
	}
	return out
}
