// Chainhound - multi-chain investigation engine
// Author: d3xm0s <null0x1sec@proton.me>

package deanon

import (
	"fmt"
	"sort"
	"strings"

	"github.com/d3xm0s/chainhound/internal/chains"
	"github.com/d3xm0s/chainhound/internal/osint"
	"github.com/d3xm0s/chainhound/internal/profile"
) // Flow - aggregated money movement with one counterparty
type Flow struct {
	Counterparty string  `json:"counterparty"`
	Total        float64 `json:"total"`
	Count        int     `json:"count"`
	Asset        string  `json:"asset"`
	Label        string  `json:"label,omitempty"`
}

// FundingHop - one step back in the funding chain
type FundingHop struct {
	Hop      int    `json:"hop"`
	Address  string `json:"address"`
	Label    string `json:"label,omitempty"`
	Category string `json:"category,omitempty"`
}

// Pivot - generated OSINT search lead
type Pivot struct {
	Name string `json:"name"`
	URL  string `json:"url"`
}

// aggKey - counterparty plus asset aggregation key
type aggKey struct {
	cp    string
	asset string
}

// Report - the full deanonymization dossier
type Report struct {
	Base          *profile.Profile   `json:"base"`
	VolumeIn      map[string]float64 `json:"volume_in"`
	VolumeOut     map[string]float64 `json:"volume_out"`
	TopSources    []Flow             `json:"top_sources"`
	TopDests      []Flow             `json:"top_dests"`
	FundingChain  []FundingHop       `json:"funding_chain"`
	MixerFindings []string           `json:"mixer_findings"`
	SocialPivots  []Pivot            `json:"social_pivots"`
}

// Build - assemble the complete dossier on the wallet holder
func Build(addr string) (*Report, error) {
	base, err := profile.Build(addr)
	if err != nil {
		return nil, err
	}
	r := &Report{
		Base:      base,
		VolumeIn:  map[string]float64{},
		VolumeOut: map[string]float64{},
	}

	chain := chains.Detect(addr)
	adapter := chains.AdapterFor(chain)
	if adapter == nil {
		return r, nil
	}
	transfers, err := adapter.Transfers(addr, 100)
	if err != nil {
		return r, nil
	}

	// aggregate volumes and counterparties
	inAgg := map[aggKey]*Flow{}
	outAgg := map[aggKey]*Flow{}
	amountCounts := map[string]int{}
	for _, t := range transfers {
		isIn := sameFold(t.To, addr)
		cp := t.To
		if isIn {
			cp = t.From
		}
		k := aggKey{cp, t.Asset}
		if isIn {
			r.VolumeIn[t.Asset] += t.Amount
			f, ok := inAgg[k]
			if !ok {
				f = &Flow{Counterparty: cp, Asset: t.Asset}
				inAgg[k] = f
			}
			f.Total += t.Amount
			f.Count++
		} else {
			r.VolumeOut[t.Asset] += t.Amount
			f, ok := outAgg[k]
			if !ok {
				f = &Flow{Counterparty: cp, Asset: t.Asset}
				outAgg[k] = f
			}
			f.Total += t.Amount
			f.Count++
		}
		if t.Amount >= 0.0001 {
			amountCounts[fmt.Sprintf("%.6f %s", t.Amount, t.Asset)]++
		}
	}
	r.TopSources = topFlows(inAgg, 8)
	r.TopDests = topFlows(outAgg, 8)

	// label counterparties in top flows
	for _, f := range append(append([]Flow{}, r.TopSources...), r.TopDests...) {
		if l, ok := osint.Lookup(f.Counterparty); ok {
			f.Label = l.Name
		}
	}

	// mixer identification
	r.MixerFindings = mixerAnalysis(addr, transfers, base.Touchpoints, amountCounts)

	// walk the funding chain back to a labeled origin
	r.FundingChain = fundingChain(base.FirstFunder, addr, 4)

	// social pivots - where the holder might have leaked himself
	r.SocialPivots = pivots(addr, base.ENS, chain)
	return r, nil
}

// mixerAnalysis - identify exactly which mixer laundered the funds
func mixerAnalysis(addr string, transfers []chains.Transfer, tps []profile.Touchpoint, amountCounts map[string]int) []string {
	var out []string
	seen := map[string]bool{}

	// known mixer contracts - denomination reveals the exact pool
	for _, tp := range tps {
		if tp.Category != "mixer" || seen[tp.Address] {
			continue
		}
		seen[tp.Address] = true
		pool := poolName(tp.Name)
		direction := "through"
		for _, t := range transfers {
			if sameFold(t.To, tp.Address) {
				direction = "deposited into"
			}
			if sameFold(t.From, tp.Address) {
				direction = "withdrew from"
			}
		}
		out = append(out, fmt.Sprintf("funds %s %s (%s) - pool denomination narrows the anonymity set", direction, tp.Name, pool))
	}

	// tornado-style denominations without a label - unlabeled mixer fork
	tornadoDenoms := map[float64]bool{0.1: true, 1: true, 10: true, 100: true, 1000: true}
	for _, t := range transfers {
		if t.Asset == "ETH" && tornadoDenoms[round1(t.Amount)] {
			out = append(out, fmt.Sprintf("exact %.1f ETH flow detected - Tornado-style fixed denomination, possible unlabeled mixer fork", round1(t.Amount)))
			break
		}
	}

	// coinjoin pattern - many identical outputs
	for k, c := range amountCounts {
		if c >= 5 {
			out = append(out, fmt.Sprintf("%d identical flows of %s - CoinJoin/mixing signature (Wasabi, Whirlpool or JoinMarket style)", c, k))
		}
	}
	return out
}

func poolName(label string) string {
	if strings.Contains(label, "Tornado") {
		return label
	}
	return "unknown pool"
}

func round1(x float64) float64 {
	if x < 0 {
		return -round1(-x)
	}
	return float64(int(x*10+0.5)) / 10
}

// fundingChain - walk back through funders until a labeled entity or depth limit
// the end of this chain is where the holder can be legally identified
func fundingChain(firstFunder, root string, maxHops int) []FundingHop {
	var out []FundingHop
	cur := firstFunder
	seen := map[string]bool{strings.ToLower(root): true}
	for hop := 1; hop <= maxHops && cur != ""; hop++ {
		lk := strings.ToLower(cur)
		if seen[lk] || isZero(cur) {
			break
		}
		seen[lk] = true
		h := FundingHop{Hop: hop, Address: cur}
		if l, ok := osint.Lookup(cur); ok {
			h.Label = l.Name
			h.Category = l.Category
			out = append(out, h)
			break
		}
		out = append(out, h)
		next := firstFunderOf(cur)
		if next == "" {
			break
		}
		cur = next
	}
	return out
}

// firstFunderOf - earliest inbound sender for an address
func firstFunderOf(addr string) string {
	chain := chains.Detect(addr)
	adapter := chains.AdapterFor(chain)
	if adapter == nil {
		return ""
	}
	transfers, err := adapter.Transfers(addr, 50)
	if err != nil {
		return ""
	}
	var earliest int64
	funder := ""
	for _, t := range transfers {
		if !sameFold(t.To, addr) || t.Timestamp == 0 || isZero(t.From) {
			continue
		}
		if earliest == 0 || t.Timestamp < earliest {
			earliest = t.Timestamp
			funder = t.From
		}
	}
	return funder
}

// isZero - zero address, mints have no real sender
func isZero(s string) bool {
	trimmed := strings.TrimPrefix(strings.ToLower(s), "0x")
	for _, c := range trimmed {
		if c != '0' {
			return false
		}
	}
	return len(trimmed) > 0
}

// pivots - OSINT leads verified to open real data without registration walls
func pivots(addr, ens, chain string) []Pivot {
	out := []Pivot{}

	// chainabuse - community scam reports, direct address page
	if ca, ok := chainabuseChain(chain); ok {
		out = append(out, Pivot{"Chainabuse reports", "https://chainabuse.com/address/" + addr + "?chain=" + ca})
	}

	// debank - full portfolio, wallet age, chains - works without signup
	switch chain {
	case "evm", "ethereum", "bsc", "polygon", "arbitrum", "optimism", "base":
		out = append(out, Pivot{"DeBank portfolio", "https://debank.com/profile/" + addr})
	}

	// raw chain records always load
	out = append(out, Pivot{"Block explorer", osint.ExplorerURL(chain, addr)})

	// social footprints via google - direct searches hit login walls
	out = append(out,
		Pivot{"Twitter/X via Google", "https://www.google.com/search?q=site:x.com+%22" + addr + "%22"},
		Pivot{"GitHub via Google", "https://www.google.com/search?q=site:github.com+%22" + addr + "%22"},
		Pivot{"Google search", "https://www.google.com/search?q=%22" + addr + "%22"},
	)
	if ens != "" {
		name := strings.TrimSuffix(ens, ".eth")
		out = append(out,
			Pivot{"ENS name via Google", "https://www.google.com/search?q=%22" + name + "%22"},
		)
	}
	return out
}

// chainabuseChain - chain codes accepted by chainabuse address pages
func chainabuseChain(chain string) (string, bool) {
	switch chain {
	case "bitcoin":
		return "BTC", true
	case "evm", "ethereum":
		return "ETH", true
	case "bsc":
		return "BSC", true
	case "solana":
		return "SOL", true
	case "tron":
		return "TRX", true
	case "bitcoin-cash":
		return "BCH", true
	case "litecoin":
		return "LTC", true
	case "dogecoin":
		return "DOGE", true
	case "xrp":
		return "XRP", true
	case "polygon":
		return "MATIC", true
	case "arbitrum":
		return "ARB", true
	case "optimism":
		return "OP", true
	case "base":
		return "BASE", true
	}
	return "", false
}

func topFlows(agg map[aggKey]*Flow, n int) []Flow {
	out := []Flow{}
	for _, f := range agg {
		out = append(out, *f)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Total > out[j].Total })
	if len(out) > n {
		out = out[:n]
	}
	// reattach labels
	for i := range out {
		if l, ok := osint.Lookup(out[i].Counterparty); ok {
			out[i].Label = l.Name
		}
	}
	return out
}

func sameFold(a, b string) bool {
	if a == b {
		return true
	}
	if len(a) == len(b) && strings.HasPrefix(a, "0x") {
		return strings.EqualFold(a, b)
	}
	return false
}
