package fingerprint

import (
	"context"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/d3xm0s/chainhound/internal/chains"
	"github.com/d3xm0s/chainhound/internal/workprogress"
)

// DatedTransaction identifies one transaction included in a UTC hour of the sample.
type DatedTransaction struct {
	Chain     string            `json:"chain"`
	TxID      string            `json:"tx_id"`
	Timestamp int64             `json:"timestamp"` // Unix seconds
	Transfers []chains.Transfer `json:"transfers"`
}

// Print - behavioral fingerprint of a wallet, comparable across addresses
type Print struct {
	Address           string             `json:"address"`
	Chain             string             `json:"chain"`
	TxCount           int                `json:"tx_count"`
	UniquePeers       int                `json:"unique_peers"`
	InOutRatio        float64            `json:"in_out_ratio"`
	AvgAmount         *float64           `json:"avg_amount"`
	MaxPerDay         int                `json:"max_per_day"`
	ActiveDays        int                `json:"active_days"`
	DatedTxCount      int                `json:"dated_tx_count"`
	DatedTransactions []DatedTransaction `json:"dated_transactions"`
	PeakHourUTC       *int               `json:"peak_hour_utc"`
	EntityClass       string             `json:"entity_class"`
	Hours             [24]int            `json:"hours"`
	Days              [7]int             `json:"days"`
	Coverage          chains.Coverage    `json:"coverage"`
}

// Comparison - similarity verdict between two fingerprints
type Comparison struct {
	A          *Print   `json:"a"`
	B          *Print   `json:"b"`
	Similarity *float64 `json:"similarity"` // 0-100, nil for insufficient history
	Verdict    string   `json:"verdict"`
	VerdictRU  string   `json:"verdict_ru"`
}

// Build - extract the behavioral signature from public transfer history
func Build(addr string) (*Print, error) {
	return BuildWithProgress(context.Background(), addr, nil)
}

func WorkUnits(adapter chains.Adapter) int { return chains.TransferReadCount(adapter) + 1 }

func BuildWithProgress(ctx context.Context, addr string, counter *workprogress.Counter) (*Print, error) {
	typed := strings.TrimSpace(addr)
	addr = chains.UserAddress(addr)
	chain := chains.Detect(addr)
	if chain == "" {
		return nil, fmt.Errorf("unrecognized address format: %s", typed)
	}
	adapter := chains.AdapterFor(chain)
	if adapter == nil {
		return nil, fmt.Errorf("no adapter for chain: %s", chain)
	}
	if counter == nil {
		counter = workprogress.New(ctx, WorkUnits(adapter), nil)
	}
	if err := counter.Stage("transfers"); err != nil {
		return nil, err
	}
	transfers, coverage, err := chains.ReadTransfersProgress(ctx, adapter, addr, 100, counter.Finish)
	if err != nil {
		return nil, err
	}
	if coverage.Succeeded == 0 {
		if len(coverage.Failures) > 0 {
			return nil, fmt.Errorf("transfer history unavailable: %s", coverage.Failures[0].Error)
		}
		return nil, fmt.Errorf("transfer history unavailable")
	}
	if err := counter.Stage("fingerprint"); err != nil {
		return nil, err
	}
	print := buildPrint(addr, chain, transfers)
	print.Coverage = coverage
	return print, counter.Finish("fingerprint", "")
}

func buildPrint(addr, chain string, transfers []chains.Transfer) *Print {
	type networkItem struct {
		chain string
		id    string
	}

	p := &Print{Address: addr, Chain: chain, DatedTransactions: []DatedTransaction{}}
	peers := map[networkItem]bool{}
	transactions := map[networkItem][]chains.Transfer{}
	type eventKey struct {
		tx networkItem
		id string
	}
	seenEvents := map[eventKey]bool{}
	dated := map[networkItem]bool{}
	perDay := map[string]int{}
	var in, out int
	var amountSum float64
	var amountCount int
	var amountAsset networkItem
	mixedAmounts := false
	address := chains.CanonicalAddress(addr)

	for _, tr := range transfers {
		from, to := chains.CanonicalAddress(tr.From), chains.CanonicalAddress(tr.To)
		if tr.TxID == "" || (from != address && to != address) {
			continue
		}
		tx := networkItem{tr.Chain, tr.TxID}
		// An event index distinguishes identical payments within one transaction.
		// When the source has no index, preserve each observed movement.
		event := eventKey{tx, tr.EventID}
		if tr.EventID == "" || !seenEvents[event] {
			tr.From, tr.To = from, to
			transactions[tx] = append(transactions[tx], tr)
			if tr.EventID != "" {
				seenEvents[event] = true
			}
		}
		if tr.Timestamp > 0 && !dated[tx] {
			dated[tx] = true
			p.DatedTransactions = append(p.DatedTransactions, DatedTransaction{
				Chain: tr.Chain, TxID: tr.TxID, Timestamp: tr.Timestamp,
			})
			tm := time.Unix(tr.Timestamp, 0).UTC()
			p.Hours[tm.Hour()]++
			p.Days[int(tm.Weekday())]++
			perDay[tm.Format("2006-01-02")]++
		}
		if from == to {
			continue
		}
		if to == address {
			in++
			if from != "" {
				peers[networkItem{tr.Chain, from}] = true
			}
		} else {
			out++
			if to != "" {
				peers[networkItem{tr.Chain, to}] = true
			}
		}
		asset := networkItem{tr.Chain, tr.AssetID}
		if asset.id == "" {
			asset.id = tr.Asset
		}
		if amountCount == 0 {
			amountAsset = asset
		}
		mixedAmounts = mixedAmounts || asset != amountAsset || asset.id == ""
		amountSum += tr.Amount
		amountCount++
	}

	for i := range p.DatedTransactions {
		tx := &p.DatedTransactions[i]
		tx.Transfers = transactions[networkItem{tx.Chain, tx.TxID}]
		for j := range tx.Transfers {
			if tx.Transfers[j].Timestamp <= 0 {
				tx.Transfers[j].Timestamp = tx.Timestamp
			}
		}
	}
	p.TxCount = len(transactions)
	p.DatedTxCount = len(p.DatedTransactions)
	p.UniquePeers = len(peers)
	p.ActiveDays = len(perDay)
	if amountCount > 0 && !mixedAmounts && !math.IsNaN(amountSum) && !math.IsInf(amountSum, 0) {
		mean := amountSum / float64(amountCount)
		p.AvgAmount = &mean
	}
	if out > 0 {
		p.InOutRatio = float64(in) / float64(out)
	} else if in > 0 {
		p.InOutRatio = float64(in)
	}
	for _, c := range perDay {
		if c > p.MaxPerDay {
			p.MaxPerDay = c
		}
	}
	peak, peakN := 0, 0
	for h, c := range p.Hours {
		if c > peakN {
			peak, peakN = h, c
		}
	}
	if peakN > 0 {
		p.PeakHourUTC = &peak
	}
	p.EntityClass = classify(p, in, out)
	return p
}

// hasActivitySample applies a minimum history threshold for the descriptive comparison.
func hasActivitySample(p *Print) bool {
	return p.DatedTxCount >= 10 && p.ActiveDays >= 3
}

// classify describes the sampled activity.
func classify(p *Print, in, out int) string {
	activeHours := 0
	for _, c := range p.Hours {
		if c > 0 {
			activeHours++
		}
	}
	switch {
	case !hasActivitySample(p):
		return "unknown"
	case activeHours >= 20:
		return "distributed activity"
	case in > 0 && out == 0:
		return "collector"
	case out > 0 && in == 0:
		return "distributor"
	case in == 0 && out == 0:
		return "self activity"
	}
	return "mixed activity"
}

// Compare scores similarity between the observed activity patterns.
func Compare(a, b *Print) *Comparison {
	// The comparison displays aggregate statistics. Keep the standalone drill-down in its original print.
	left, right := *a, *b
	left.DatedTransactions, right.DatedTransactions = nil, nil
	c := &Comparison{A: &left, B: &right}
	if !hasActivitySample(a) || !hasActivitySample(b) {
		c.Verdict = "insufficient history: need 10 dated transactions across 3 active days per address"
		c.VerdictRU = "недостаточно данных: нужно 10 транзакций с датой за 3 активных дня по каждому адресу"
		return c
	}

	hours := cosine(a.Hours[:], b.Hours[:])
	days := cosine(a.Days[:], b.Days[:])
	numeric := avgCloseness([]float64{
		a.InOutRatio, b.InOutRatio,
		float64(a.MaxPerDay), float64(b.MaxPerDay),
		float64(a.ActiveDays), float64(b.ActiveDays),
		float64(a.UniquePeers), float64(b.UniquePeers),
	})
	sim := math.Round((0.5*hours + 0.15*days + 0.35*numeric) * 100)
	c.Similarity = &sim
	switch {
	case sim >= 72:
		c.Verdict = "high behavioral similarity"
		c.VerdictRU = "высокое сходство активности"
	case sim >= 45:
		c.Verdict = "similar behavior pattern"
		c.VerdictRU = "похожий поведенческий паттерн"
	default:
		c.Verdict = "low behavioral similarity"
		c.VerdictRU = "низкое сходство активности"
	}
	return c
}

// cosine - similarity between two activity histograms
func cosine(a, b []int) float64 {
	var dot, na, nb float64
	for i := range a {
		dot += float64(a[i] * b[i])
		na += float64(a[i] * a[i])
		nb += float64(b[i] * b[i])
	}
	if na == 0 || nb == 0 {
		return 0
	}
	return dot / (math.Sqrt(na) * math.Sqrt(nb))
}

// avgCloseness - pairwise feature closeness, 1 means identical
// values come in pairs: a1,b1,a2,b2...
func avgCloseness(v []float64) float64 {
	sum, n := 0.0, 0
	for i := 0; i+1 < len(v); i += 2 {
		a, b := v[i], v[i+1]
		denom := math.Abs(a) + math.Abs(b)
		if denom == 0 {
			sum += 1
		} else {
			sum += 1 - math.Abs(a-b)/denom
		}
		n++
	}
	if n == 0 {
		return 0
	}
	return sum / float64(n)
}
