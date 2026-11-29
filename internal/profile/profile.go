package profile

import (
	"context"
	"fmt"
	"math"
	"sort"
	"strings"
	"time"

	"github.com/d3xm0s/chainhound/internal/chains"
	"github.com/d3xm0s/chainhound/internal/intel"
	"github.com/d3xm0s/chainhound/internal/osint"
	"github.com/d3xm0s/chainhound/internal/workprogress"
)

// Signal describes an observation within the sampled data.
type Signal struct {
	Kind       string `json:"kind"`
	Detail     string `json:"detail"`
	DetailRU   string `json:"detail_ru"`
	Confidence string `json:"confidence"` // high, medium, low
}

// Touchpoint - interaction with a known entity
type Touchpoint struct {
	Address  string `json:"address"`
	Name     string `json:"name"`
	Category string `json:"category"`
}

// Profile summarizes sampled public address activity.
type Profile struct {
	Address              string           `json:"address"`
	Chain                string           `json:"chain"`
	Balance              float64          `json:"balance"`
	Asset                string           `json:"asset"`
	TxCount              int              `json:"tx_count"`
	TxCountUnavailable   bool             `json:"tx_count_unavailable,omitempty"`
	FirstSeen            int64            `json:"first_seen"`
	LastSeen             int64            `json:"last_seen"`
	AgeDays              int              `json:"age_days"`
	FirstFunder          string           `json:"first_funder,omitempty"`
	FirstFunderName      string           `json:"first_funder_name,omitempty"`
	FirstFunderChain     string           `json:"first_funder_chain,omitempty"`
	FirstFundingTransfer *chains.Transfer `json:"first_funding_transfer,omitempty"`
	SampledTransfers     int              `json:"sampled_transfers"`
	DatedTransactions    int              `json:"dated_transactions"`
	SampledInbound       int              `json:"sampled_inbound_transfers"`
	SampledOutbound      int              `json:"sampled_outbound_transfers"`
	EntityType           string           `json:"entity_type"`
	TimezoneHint         string           `json:"timezone_hint,omitempty"`
	TimezoneHintRU       string           `json:"timezone_hint_ru,omitempty"`
	ENS                  string           `json:"ens,omitempty"`
	Touchpoints          []Touchpoint     `json:"touchpoints,omitempty"`
	Signals              []Signal         `json:"signals"`
	Coverage             chains.Coverage  `json:"coverage"`
	BalanceError         string           `json:"balance_error,omitempty"`
}

var resolveEthereumName = intel.ResolveEthereumName

// Native symbols support providers that do not yet expose native asset IDs.
var nativeAssets = map[string]bool{
	"ETH": true, "BNB": true, "POL": true, "BTC": true, "SOL": true,
	"TRX": true, "TON": true, "XRP": true, "LTC": true, "DOGE": true, "BCH": true,
}

func Build(addr string) (*Profile, error) {
	p, _, err := BuildWithTransfers(addr)
	return p, err
}

// BuildWithTransfers lets the dossier reuse the exact profile sample.
func BuildWithTransfers(addr string) (*Profile, []chains.Transfer, error) {
	return BuildWithProgress(context.Background(), addr, nil)
}

func WorkUnits(adapter chains.Adapter) int {
	total := chains.BalanceReadCount(adapter) + chains.TransferReadCount(adapter) + 1
	if adapter.Chain() == "evm" {
		total++
	}
	return total
}

func BuildWithProgress(ctx context.Context, addr string, counter *workprogress.Counter) (*Profile, []chains.Transfer, error) {
	typed := strings.TrimSpace(addr)
	addr = chains.UserAddress(addr)
	chain := chains.Detect(addr)
	if chain == "" {
		return nil, nil, fmt.Errorf("unrecognized address format: %s", typed)
	}
	adapter := chains.AdapterFor(chain)
	if adapter == nil {
		return nil, nil, fmt.Errorf("no adapter for chain: %s", chain)
	}
	if counter == nil {
		counter = workprogress.New(ctx, WorkUnits(adapter), nil)
	}
	return buildProfileProgress(ctx, addr, chain, adapter, counter)
}

func buildProfileProgress(ctx context.Context, addr, chain string, adapter chains.Adapter, counter *workprogress.Counter) (*Profile, []chains.Transfer, error) {
	p := &Profile{Address: addr, Chain: chain}

	if err := counter.Stage("balance"); err != nil {
		return nil, nil, err
	}
	info, balanceCoverage, err := chains.ReadInfoProgress(ctx, adapter, addr, counter.Finish)
	if observeErr := counter.Err(); observeErr != nil {
		return nil, nil, observeErr
	}
	if err == nil {
		if info.BalanceUnavailable {
			p.BalanceError = "A single native balance is unavailable"
		} else {
			p.Balance, p.Asset = info.Balance, info.Asset
		}
		p.TxCount = info.TxCount
		p.TxCountUnavailable = info.TxCountUnavailable
	} else {
		p.BalanceError = err.Error()
		p.TxCountUnavailable = true
	}

	if err := counter.Stage("transfers"); err != nil {
		return p, nil, err
	}
	transfers, coverage, err := chains.ReadTransfersProgress(ctx, adapter, addr, 100, counter.Finish)
	if err != nil {
		return p, nil, err
	}
	p.Coverage = coverage
	// Balance and identity lookup coverage belongs to the final report.
	// Activity classifications below use the transfer sample's coverage only.
	if chain == "evm" {
		defer func() { p.Coverage.Merge(balanceCoverage) }()
	}
	if coverage.Succeeded == 0 {
		return p, nil, fmt.Errorf("transfer history unavailable for %s", addr)
	}

	if chain == "evm" {
		if err := counter.Stage("ens"); err != nil {
			return p, nil, err
		}
		p.ENS, err = resolveEthereumName(ctx, addr)
		balanceCoverage.RecordRead(addr, "ethereum", "ENS", "primary name", err)
		if err := counter.Finish("ens", "ethereum"); err != nil {
			return p, nil, err
		}
	}
	if err := counter.Stage("analysis"); err != nil {
		return p, nil, err
	}
	type transactionKey struct{ chain, hash string }
	type eventKey struct {
		transactionKey
		event string
	}
	hours := map[int]int{}
	dated := map[transactionKey]bool{}
	events := map[eventKey]bool{}
	var observed []chains.Transfer
	var inflows, outflows int
	for _, t := range transfers {
		t.From, t.To = chains.CanonicalAddress(t.From), chains.CanonicalAddress(t.To)
		if (t.To != addr && t.From != addr) || t.Amount <= 0 || math.IsNaN(t.Amount) || math.IsInf(t.Amount, 0) {
			continue
		}
		key := transactionKey{t.Chain, t.TxID}
		if t.TxID != "" && t.EventID != "" {
			event := eventKey{key, t.EventID}
			if events[event] {
				continue
			}
			events[event] = true
		}
		observed = append(observed, t)
		if t.Timestamp > 0 {
			if p.FirstSeen == 0 || t.Timestamp < p.FirstSeen {
				p.FirstSeen = t.Timestamp
			}
			if t.Timestamp > p.LastSeen {
				p.LastSeen = t.Timestamp
			}
			if t.TxID != "" && !dated[key] {
				dated[key] = true
				hours[time.Unix(t.Timestamp, 0).UTC().Hour()]++
			}
		}

		if t.From == t.To {
			continue
		}
		cp := t.To
		if t.To == addr {
			inflows++
			cp = t.From
		} else {
			outflows++
		}
		// labeled counterparties - leverage points
		if l, ok := osint.LookupOnChain(cp, t.Chain); ok {
			dup := false
			for _, tp := range p.Touchpoints {
				if tp.Address == cp {
					dup = true
					break
				}
			}
			if !dup {
				p.Touchpoints = append(p.Touchpoints, Touchpoint{cp, l.Name, l.Category})
			}
		}
	}

	nativeFirst := int64(0)
	anyFirst := int64(0)
	var nativeFunder, anyFunder chains.Transfer
	for _, t := range observed {
		if t.To != addr || t.From == addr || t.TxID == "" || t.Timestamp <= 0 || t.From == "" || isZeroAddr(t.From) {
			continue
		}
		if anyFirst == 0 || t.Timestamp < anyFirst {
			anyFirst = t.Timestamp
			anyFunder = t
		}
		native := t.AssetID == "native" || (t.AssetID == "" && nativeAssets[t.Asset])
		if native && (nativeFirst == 0 || t.Timestamp < nativeFirst) {
			nativeFirst = t.Timestamp
			nativeFunder = t
		}
	}
	selected := nativeFunder
	if selected.From == "" {
		selected = anyFunder
	}
	p.FirstFunder = selected.From
	p.FirstFunderChain = selected.Chain
	p.SampledTransfers = len(observed)
	p.DatedTransactions = len(dated)
	p.SampledInbound, p.SampledOutbound = inflows, outflows
	if selected.From != "" {
		p.FirstFundingTransfer = &selected
	}
	if p.FirstSeen > 0 {
		p.AgeDays = int(time.Since(time.Unix(p.FirstSeen, 0)).Hours() / 24)
	}
	if p.FirstFunder != "" {
		if l, ok := osint.LookupOnChain(p.FirstFunder, p.FirstFunderChain); ok {
			p.FirstFunderName = l.Name
		}
	}

	switch {
	case len(hours) >= 20:
		p.EntityType = "distributed activity"
	case inflows > 0 && outflows > 0:
		p.EntityType = "mixed activity"
	case inflows > 0 && hasDirectionalEvidence(p):
		p.EntityType = "collector"
	case outflows > 0 && hasDirectionalEvidence(p):
		p.EntityType = "distributor"
	default:
		p.EntityType = "unknown"
	}

	p.TimezoneHint, p.TimezoneHintRU = quietWindow(hours)

	p.Signals = buildSignals(p, inflows, outflows)
	return p, observed, counter.Finish("analysis", "")
}

// quietWindow describes a UTC histogram without inferring a region.
func quietWindow(hours map[int]int) (string, string) {
	total := 0
	for _, c := range hours {
		total += c
	}
	if total < 8 {
		return "", ""
	}
	bestStart, bestSum := 0, total+1
	for start := 0; start < 24; start++ {
		sum := 0
		for i := 0; i < 6; i++ {
			sum += hours[(start+i)%24]
		}
		if sum < bestSum {
			bestSum, bestStart = sum, start
		}
	}
	end := (bestStart + 6) % 24
	return fmt.Sprintf("%02d:00-%02d:00 UTC (%d of %d dated sample transactions)", bestStart, end, bestSum, total),
		fmt.Sprintf("%02d:00-%02d:00 UTC (%d из %d транзакций выборки с датой)", bestStart, end, bestSum, total)
}

// windowIsPartial - the sample may not reach back to the first transaction of the address
func windowIsPartial(p *Profile) bool {
	if p.Coverage.Incomplete() || p.Coverage.Failed > 0 || len(p.Coverage.Samples) > 0 {
		return true
	}
	return !p.TxCountUnavailable && p.TxCount > p.DatedTransactions
}

func buildSignals(p *Profile, inflows, outflows int) []Signal {
	var s []Signal

	if p.FirstFunder != "" {
		en := "observed funding source in the sampled history: " + p.FirstFunder
		ru := "наблюдаемый источник средств в выборке: " + p.FirstFunder
		confidence := "medium"
		// The earliest inbound transfer of a window is the first funder only
		// when the window reaches back to the first transaction. A sample cut
		// by its size limit, a failed read or a history longer than the sample
		// can all hide an earlier one, and two runs then name different funders.
		if windowIsPartial(p) {
			en = "earliest funding in the fetched window, older history was not read: " + p.FirstFunder
			ru = "самое раннее поступление в загруженной выборке, более старая история не прочитана: " + p.FirstFunder
			confidence = "low"
		}
		if p.FirstFunderName != "" {
			en += " (" + p.FirstFunderName + ")"
			ru += " (" + p.FirstFunderName + ")"
		}
		s = append(s, Signal{"first-funder", en, ru, confidence})
	}

	for _, tp := range p.Touchpoints {
		if tp.Category == "exchange" {
			s = append(s, Signal{
				"exchange-touchpoint",
				"sample includes a transfer involving " + tp.Name + " (exchange label)",
				"в выборке есть перевод с участием " + tp.Name + " (метка биржи)",
				"medium",
			})
		}
		if tp.Category == "mixer" || tp.Category == "sanctioned" || tp.Category == "exploit" {
			s = append(s, Signal{
				"labeled-touchpoint",
				"sample includes a transfer involving " + tp.Name + " [" + tp.Category + "]",
				"в выборке есть перевод с участием " + tp.Name + " [" + tp.Category + "]",
				"medium",
			})
		}
	}

	if p.ENS != "" {
		s = append(s, Signal{
			"ens-record",
			"forward-confirmed primary ENS name: " + p.ENS,
			"имя ENS подтверждено прямой и обратной записями: " + p.ENS,
			"high",
		})
	}

	if p.EntityType == "distributed activity" {
		s = append(s, Signal{
			"activity-hours",
			"sample contains activity in 20 or more distinct UTC hour slots",
			"в выборке есть активность в 20 и более часовых интервалах суток по UTC",
			"medium",
		})
	}
	if p.TimezoneHint != "" {
		s = append(s, Signal{
			"quiet-window",
			"a least-active six-hour window: " + p.TimezoneHint,
			"одно из шестичасовых окон с наименьшей активностью: " + p.TimezoneHintRU,
			"low",
		})
	}

	if inflows > 0 && outflows == 0 && hasDirectionalEvidence(p) {
		s = append(s, Signal{
			"collector",
			"the sampled transfers are exclusively inbound",
			"выборка содержит только входящие переводы",
			"medium",
		})
	}

	sort.SliceStable(s, func(i, j int) bool {
		return rank(s[i].Confidence) < rank(s[j].Confidence)
	})
	return s
}

func hasDirectionalEvidence(p *Profile) bool {
	return p.DatedTransactions >= 8 && !p.Coverage.Incomplete()
}

func rank(conf string) int {
	switch conf {
	case "high":
		return 0
	case "medium":
		return 1
	}
	return 2
}

func isZeroAddr(s string) bool {
	for _, c := range s {
		if c != '0' && c != 'x' && c != 'X' {
			return false
		}
	}
	return len(s) > 0
}
