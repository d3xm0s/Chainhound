package deanon

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"github.com/d3xm0s/chainhound/internal/chains"
	"github.com/d3xm0s/chainhound/internal/osint"
	"github.com/d3xm0s/chainhound/internal/profile"
	"github.com/d3xm0s/chainhound/internal/workprogress"
)

// Flow aggregates one asset and network for a counterparty.
type Flow struct {
	TotalExact   string  `json:"total_exact,omitempty"`
	Counterparty string  `json:"counterparty"`
	Total        float64 `json:"total"`
	Count        int     `json:"count"`
	Asset        string  `json:"asset"`
	AssetID      string  `json:"asset_id,omitempty"`
	Chain        string  `json:"chain"`
	Label        string  `json:"label,omitempty"`
}

// FundingHop - one step back in the funding chain
type FundingHop struct {
	Hop       int     `json:"hop"`
	Address   string  `json:"address"`
	Recipient string  `json:"recipient"`
	TxID      string  `json:"tx_id"`
	EventID   string  `json:"event_id,omitempty"`
	Timestamp int64   `json:"timestamp"`
	Amount    float64 `json:"amount"`
	Asset     string  `json:"asset"`
	AssetID   string  `json:"asset_id,omitempty"`
	Label     string  `json:"label,omitempty"`
	Category  string  `json:"category,omitempty"`
	Chain     string  `json:"chain,omitempty"`
}

// Pivot - generated OSINT search lead
type Pivot struct {
	Name string `json:"name"`
	URL  string `json:"url"`
}

// aggKey - counterparty plus asset aggregation key
type aggKey struct {
	cp    string
	chain string
	asset string
}

// Report contains public address evidence from a bounded sample.
type Report struct {
	Base      *profile.Profile   `json:"base"`
	VolumeIn  map[string]float64 `json:"volume_in"`
	VolumeOut map[string]float64 `json:"volume_out"`
	// VolumeInExact and VolumeOutExact carry the same totals as exact decimals
	// for every asset whose transfers all came with exact units: a float sum
	// drifts, and then what came in no longer equals what went out.
	VolumeInExact   map[string]string `json:"volume_in_exact,omitempty"`
	VolumeOutExact  map[string]string `json:"volume_out_exact,omitempty"`
	TopSources      []Flow            `json:"top_sources"`
	TopDests        []Flow            `json:"top_dests"`
	UnattributedIn  []Flow            `json:"unattributed_in,omitempty"`
	UnattributedOut []Flow            `json:"unattributed_out,omitempty"`
	FundingChain    []FundingHop      `json:"funding_chain"`
	MixerFindings   []string          `json:"mixer_findings"`
	SocialPivots    []Pivot           `json:"social_pivots"`
	Coverage        chains.Coverage   `json:"coverage"`
}

func Build(addr string) (*Report, error) {
	return BuildWithProgress(context.Background(), addr, nil)
}

func WorkUnits(adapter chains.Adapter) int { return profile.WorkUnits(adapter) + 3 }

func BuildWithProgress(ctx context.Context, addr string, counter *workprogress.Counter) (*Report, error) {
	if counter == nil {
		adapter := chains.AdapterFor(chains.Detect(addr))
		if adapter == nil {
			return nil, fmt.Errorf("unrecognized address format: %s", addr)
		}
		counter = workprogress.New(ctx, WorkUnits(adapter), nil)
	}
	base, transfers, err := profile.BuildWithProgress(ctx, addr, counter)
	if err != nil {
		return nil, err
	}
	r := &Report{
		Base:           base,
		VolumeIn:       map[string]float64{},
		VolumeOut:      map[string]float64{},
		VolumeInExact:  map[string]string{},
		VolumeOutExact: map[string]string{},
		Coverage:       base.Coverage,
	}

	if err := counter.Stage("flows"); err != nil {
		return nil, err
	}
	amountCounts := addFlows(r, base.Address, transfers)
	r.MixerFindings = mixerAnalysis(base.Address, transfers, base.Touchpoints, amountCounts)
	if err := counter.Finish("flows", ""); err != nil {
		return nil, err
	}
	if err := counter.Stage("funding"); err != nil {
		return nil, err
	}
	r.FundingChain, err = fundingChain(ctx, base.FirstFundingTransfer, base.Address, 4, &r.Coverage, chains.AdapterFor, counter)
	if err != nil {
		return nil, err
	}
	if err := counter.Finish("funding", ""); err != nil {
		return nil, err
	}
	if err := counter.Stage("pivots"); err != nil {
		return nil, err
	}
	r.SocialPivots = pivots(base.Address, base.ENS, base.Chain)
	return r, counter.Finish("pivots", "")
}

func addFlows(r *Report, addr string, transfers []chains.Transfer) map[string]int {
	if r.VolumeInExact == nil {
		r.VolumeInExact = map[string]string{}
	}
	if r.VolumeOutExact == nil {
		r.VolumeOutExact = map[string]string{}
	}
	inAgg := map[aggKey]*Flow{}
	outAgg := map[aggKey]*Flow{}
	unknownIn := map[aggKey]*Flow{}
	unknownOut := map[aggKey]*Flow{}
	amountCounts := map[string]int{}
	for _, t := range transfers {
		from, to := chains.CanonicalAddress(t.From), chains.CanonicalAddress(t.To)
		if from == to || (from != addr && to != addr) {
			continue
		}
		cp, volumes, exactVolumes, flows := to, r.VolumeOut, r.VolumeOutExact, outAgg
		if to == addr {
			cp, volumes, exactVolumes, flows = from, r.VolumeIn, r.VolumeInExact, inAgg
		}
		if cp == "" {
			flows = unknownOut
			if to == addr {
				flows = unknownIn
			}
		}
		asset := t.AssetID
		if asset == "" || asset == "native" {
			asset = t.Asset
		}
		k := aggKey{cp: cp, chain: t.Chain, asset: asset}
		qualifiedAsset := t.Chain + "/" + asset
		exactTotal, counted := exactVolumes[qualifiedAsset]
		if !counted {
			exactTotal = "0"
		}
		volumes[qualifiedAsset], exactVolumes[qualifiedAsset] = t.AddAmount(volumes[qualifiedAsset], exactTotal)
		f, ok := flows[k]
		if !ok {
			f = &Flow{TotalExact: "0", Counterparty: cp, Asset: t.Asset, AssetID: t.AssetID, Chain: t.Chain}
			flows[k] = f
		}
		f.Total, f.TotalExact = t.AddAmount(f.Total, f.TotalExact)
		f.Count++
		if cp != "" && t.Amount >= 0.0001 {
			amountCounts[fmt.Sprintf("%.6f %s", t.Amount, qualifiedAsset)]++
		}
	}
	for _, exact := range []map[string]string{r.VolumeInExact, r.VolumeOutExact} {
		for asset, total := range exact {
			if total == "" { // one transfer without exact units makes the whole total approximate
				delete(exact, asset)
			}
		}
	}
	r.TopSources = topFlows(inAgg, 8)
	r.TopDests = topFlows(outAgg, 8)
	r.UnattributedIn = topFlows(unknownIn, len(unknownIn))
	r.UnattributedOut = topFlows(unknownOut, len(unknownOut))

	return amountCounts
}

// mixerAnalysis describes labeled interactions and repeated transfer values.
func mixerAnalysis(addr string, transfers []chains.Transfer, tps []profile.Touchpoint, amountCounts map[string]int) []string {
	var out []string
	seen := map[string]bool{}

	// known mixer contracts - denomination reveals the exact pool
	for _, tp := range tps {
		if tp.Category != "mixer" || seen[tp.Address] {
			continue
		}
		seen[tp.Address] = true
		var inbound, outbound bool
		for _, t := range transfers {
			if sameFold(t.To, tp.Address) && sameFold(t.From, addr) {
				outbound = true
			}
			if sameFold(t.From, tp.Address) && sameFold(t.To, addr) {
				inbound = true
			}
		}
		if outbound {
			out = append(out, "sample includes transfers to "+tp.Name+" (mixer label)")
		}
		if inbound {
			out = append(out, "sample includes transfers from "+tp.Name+" (mixer label)")
		}
	}

	for k, c := range amountCounts {
		if c >= 5 {
			out = append(out, fmt.Sprintf("%d transfers share the rounded amount %s in the sample", c, k))
		}
	}
	return out
}

// fundingChain reports ordered inbound observations for the same network and asset.
func fundingChain(ctx context.Context, first *chains.Transfer, root string, maxHops int, coverage *chains.Coverage, adapterFor func(string) chains.Adapter, counter *workprogress.Counter) ([]FundingHop, error) {
	if first == nil {
		return nil, nil
	}
	var out []FundingHop
	transfer := *first
	seen := map[string]bool{chains.CanonicalAddress(root): true}
	for hop := 1; hop <= maxHops; hop++ {
		cur := chains.CanonicalAddress(transfer.From)
		if seen[cur] || cur == "" || isZero(cur) {
			break
		}
		if err := counter.FundingHop(hop, transfer.Chain); err != nil {
			return nil, err
		}
		seen[cur] = true
		h := FundingHop{
			Hop: hop, Address: cur, Chain: transfer.Chain, Recipient: transfer.To,
			TxID: transfer.TxID, EventID: transfer.EventID, Timestamp: transfer.Timestamp, Amount: transfer.Amount,
			Asset: transfer.Asset, AssetID: transfer.AssetID,
		}
		if l, ok := osint.LookupOnChain(cur, transfer.Chain); ok {
			h.Label = l.Name
			h.Category = l.Category
			out = append(out, h)
			break
		}
		out = append(out, h)
		if hop == maxHops {
			break
		}
		adapter := adapterFor(transfer.Chain)
		if adapter == nil {
			break
		}
		transfers, readCoverage, err := chains.ReadTransfersProgress(ctx, adapter, cur, 50, nil)
		if err != nil {
			return nil, err
		}
		coverage.Merge(readCoverage)
		next := earlierInbound(transfers, cur, transfer)
		if next == nil {
			if readCoverage.Succeeded > 0 {
				coverage.Limits = append(coverage.Limits, chains.ReadLimit{
					Address: cur, Chain: transfer.Chain, Source: "sampled funding hops",
					Detail: "no strictly earlier inbound transfer of the same asset in the retrieved sample",
				})
			}
			break
		}
		transfer = *next
	}
	return out, nil
}

func earlierInbound(transfers []chains.Transfer, addr string, outgoing chains.Transfer) *chains.Transfer {
	asset := outgoing.AssetID
	if asset == "" {
		asset = outgoing.Asset
	}
	var earliest *chains.Transfer
	for _, t := range transfers {
		inboundAsset := t.AssetID
		if inboundAsset == "" {
			inboundAsset = t.Asset
		}
		if !sameFold(t.To, addr) || sameFold(t.From, addr) || t.Timestamp <= 0 || t.Timestamp >= outgoing.Timestamp ||
			t.From == "" || isZero(t.From) || t.TxID == "" || t.Amount <= 0 ||
			t.Chain != outgoing.Chain || asset == "" || inboundAsset != asset {
			continue
		}
		if earliest == nil || t.Timestamp < earliest.Timestamp {
			selected := t
			earliest = &selected
		}
	}
	return earliest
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
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		switch {
		case a.Count != b.Count:
			return a.Count > b.Count
		case a.Chain != b.Chain:
			return a.Chain < b.Chain
		case a.Asset != b.Asset:
			return a.Asset < b.Asset
		case a.AssetID != b.AssetID:
			return a.AssetID < b.AssetID
		case a.Total != b.Total:
			return a.Total > b.Total
		}
		return a.Counterparty < b.Counterparty
	})
	if len(out) > n {
		out = out[:n]
	}
	// reattach labels
	for i := range out {
		if l, ok := osint.LookupOnChain(out[i].Counterparty, out[i].Chain); ok {
			out[i].Label = l.Name
		}
	}
	return out
}

func sameFold(a, b string) bool {
	return chains.CanonicalAddress(a) == chains.CanonicalAddress(b)
}
