package risk

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"strings"
	"time"

	"github.com/d3xm0s/chainhound/internal/chains"
	"github.com/d3xm0s/chainhound/internal/osint"
	"github.com/d3xm0s/chainhound/internal/walk"
)

// categoryWeight - how strongly each attribution class poisons the score
var categoryWeight = map[string]float64{
	"sanctioned": 1.0,
	"exploit":    0.85,
	"mixer":      0.6,
}

// Exposure - one illicit source or destination touching the subject
type Exposure struct {
	AmountExact string   `json:"amount_exact,omitempty"`
	Address     string   `json:"address"`
	Label       string   `json:"label"`
	Category    string   `json:"category"`
	Direction   string   `json:"direction"` // in - funds from, out - funds to
	Hop         int      `json:"hop"`
	Amount      float64  `json:"amount"`
	Asset       string   `json:"asset"`
	AssetID     string   `json:"asset_id,omitempty"`
	Chain       string   `json:"chain,omitempty"`
	Weight      float64  `json:"weight"`
	TxIDs       []string `json:"tx_ids,omitempty"`
}

// Report - full exposure analysis for one address
type Report struct {
	Address    string             `json:"address"`
	Score      int                `json:"score"` // 0-100
	Level      string             `json:"level"`
	LevelRU    string             `json:"level_ru"`
	Categories map[string]float64 `json:"categories"`
	Exposures  []Exposure         `json:"exposures"`
	Sources    int                `json:"sources_scanned"`
	Generated  int64              `json:"generated"`
	Coverage   chains.Coverage    `json:"coverage"`
	Basis      string             `json:"basis"`
	// NotFollowed lists funding sources whose own funders were not examined:
	// attributed shared services by design, the rest for lack of an answer or of time.
	NotFollowed []Held `json:"not_followed,omitempty"`
}

// HasScore reports whether the available evidence supports a numerical result.
func (r Report) HasScore() bool {
	return r.Level != "INSUFFICIENT HISTORY" && (r.Level != "INCOMPLETE" || r.Score > 0)
}

func (r Report) MarshalJSON() ([]byte, error) {
	type fields Report
	var score *int
	if r.HasScore() {
		score = &r.Score
	}
	return json.Marshal(struct {
		fields
		Score *int `json:"score"`
	}{fields(r), score})
}

// Score - walk inbound funds hop by hop and weigh every illicit touchpoint
// direct contact hits hardest, each extra hop halves the weight
func Score(addr string, depth int) (*Report, error) {
	return ScoreWithProgress(context.Background(), addr, depth, nil)
}

// Progress counts unique history scopes in the discovered queue; later hops can add work.
type Progress struct {
	Finished  bool   `json:"finished,omitempty"`
	Stage     string `json:"stage"`
	Total     int    `json:"total"`
	Failed    int    `json:"failed"`
	Hop       int    `json:"hop"`
	Network   string `json:"network"`
	Address   string `json:"address"`
	Completed int    `json:"completed"`
}

func ScoreWithProgress(ctx context.Context, addr string, depth int, notify func(Progress) error) (*Report, error) {
	return ScorePaced(ctx, addr, depth, Pace{}, notify)
}

// ScorePaced - ScoreWithProgress under an explicit time policy. When the time
// budget ends first, what was read by then is scored and the report says so.
func ScorePaced(ctx context.Context, addr string, depth int, pace Pace, notify func(Progress) error) (*Report, error) {
	pace.labels = walk.PublicLabels()
	return scorePaced(ctx, addr, depth, pace, chains.AdapterFor, notify)
}

func score(ctx context.Context, addr string, depth int, adapterFor func(string) chains.Adapter, notify func(Progress) error) (*Report, error) {
	return scorePaced(ctx, addr, depth, Pace{}, adapterFor, notify)
}

func scorePaced(ctx context.Context, addr string, depth int, pace Pace, adapterFor func(string) chains.Adapter, notify func(Progress) error) (*Report, error) {
	typed := strings.TrimSpace(addr)
	addr = chains.UserAddress(addr)
	rootChain := chains.Detect(addr)
	if rootChain == "" {
		return nil, fmt.Errorf("unrecognized address format: %s", typed)
	}
	if depth <= 0 || depth > 3 {
		depth = 2
	}
	rep := &Report{
		Address:    addr,
		Categories: map[string]float64{},
		Exposures:  []Exposure{},
		Generated:  time.Now().Unix(),
		Basis:      "sampled-transfers",
	}
	// exposures aggregate per counterparty - three deposits to one pool are one touchpoint
	type wallet struct{ address, network string }
	type contact struct {
		wallet
		direction string
	}
	type exposureKey struct {
		contact
		asset string
	}
	rootTransferObserved := false
	exposures := map[exposureKey]*Exposure{}
	contacts := map[contact]Exposure{}
	add := func(cp string, label osint.Label, direction string, hop int, tr chains.Transfer, weight float64) {
		key := contact{wallet{cp, tr.Chain}, direction}
		asset := tr.AssetID
		if asset == "" {
			asset = tr.Asset
		}
		detailKey := exposureKey{key, asset}
		detail := exposures[detailKey]
		if detail == nil {
			detail = &Exposure{AmountExact: "0",
				Address: cp, Label: label.Name, Category: label.Category, Direction: direction,
				Hop: hop, Asset: tr.Asset, AssetID: tr.AssetID, Chain: tr.Chain, Weight: weight,
			}
			exposures[detailKey] = detail
		}
		detail.Amount, detail.AmountExact = tr.AddAmount(detail.Amount, detail.AmountExact)
		if tr.TxID != "" && len(detail.TxIDs) < 5 {
			detail.TxIDs = append(detail.TxIDs, tr.TxID)
		}
		if weight > detail.Weight {
			detail.Weight = weight
		}
		if hop < detail.Hop {
			detail.Hop = hop
		}
		if weight > contacts[key].Weight {
			contacts[key] = *detail
		}
	}

	// A direct local label is reported separately from on-chain observations.
	if l, ok := osint.LookupOnChain(addr, rootChain); ok {
		if w, bad := categoryWeight[l.Category]; bad {
			if notify != nil {
				if err := notify(Progress{Stage: "labels", Finished: true, Network: rootChain, Address: addr, Completed: 1, Total: 1}); err != nil {
					return nil, err
				}
			}
			rep.Categories[l.Category] = 1
			rep.Exposures = append(rep.Exposures, Exposure{
				Address: addr, Label: l.Name, Category: l.Category, Weight: w,
			})
			rep.Score = 100
			rep.Basis = "local-label"
			rep.Level, rep.LevelRU = level(100)
			return rep, nil
		}
	}

	type path struct {
		wallet
		asset string
	}
	type item struct {
		path
		hop    int
		before int64
	}
	type event struct{ network, tx, index, direction string }
	root := path{wallet: wallet{addr, rootChain}}
	queue := []item{{path: root, hop: 1}}
	enqueued := map[path]int64{}
	// A time-bounded sample for one token cannot answer a different path
	// through the same wallet. Broad histories still share the original cache.
	type historyScope struct {
		path
		before int64
	}
	history := map[historyScope][]chains.Transfer{}
	wallets := map[wallet]bool{} // value records whether any read succeeded

	scored := map[event]bool{}
	undated := 0
	const maxSources = 22

	reads := newReads(ctx, pace, notify)
	defer reads.cancel()
	// ask - the history read one queued source needs, false when its network has no adapter
	ask := func(q item) (request, bool) {
		adapter := adapterFor(q.network)
		if adapter == nil {
			return request{}, false
		}
		req := request{scope: scope{Target: walk.Target{Address: q.address, Network: q.network}}, adapter: adapter}
		if _, directed := adapter.(incoming); directed && q.hop > 1 {
			req.asset, req.before, req.scoped = q.asset, q.before, true
		}
		return req, true
	}
	prepared := 0
	for len(queue) > 0 {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if hop := queue[0].hop; hop != prepared {
			// a new hop: attributed services are set aside, the other sources are read side by side
			prepared = hop
			var batch []request
			for _, q := range queue {
				if req, supported := ask(q); supported {
					batch = append(batch, req)
				}
			}
			aside, err := reads.begin(hop, batch, maxSources-len(wallets), func(s walk.Target) bool {
				_, counted := wallets[wallet{s.Address, s.Network}]
				return counted
			})
			if err != nil {
				return nil, err
			}
			kept := queue[:0]
			for _, q := range queue {
				if !aside[walk.Target{Address: q.address, Network: q.network}] {
					kept = append(kept, q)
				}
			}
			queue = kept
			continue
		}
		cur := queue[0]
		queue = queue[1:]
		req, supported := ask(cur)
		if !supported {
			rep.Coverage.Limits = append(rep.Coverage.Limits, chains.ReadLimit{Address: cur.address, Chain: cur.network, Source: "risk ancestry", Detail: "unsupported transfer source"})
			continue
		}
		key := historyScope{path: path{wallet: cur.wallet}}
		if req.scoped {
			key = historyScope{path: cur.path, before: cur.before}
		}
		transfers, cached := history[key]
		if !cached {
			if _, known := wallets[cur.wallet]; !known {
				if len(wallets) >= maxSources {
					rep.Coverage.Limits = append(rep.Coverage.Limits, chains.ReadLimit{
						Address: addr, Chain: rootChain, Source: "risk source limit",
						Detail: fmt.Sprintf("stopped at the %d address-network history read limit", maxSources),
					})
					break
				}
				wallets[cur.wallet] = false
			}
			got, err := reads.take(cur.hop, req)
			if err != nil {
				return nil, err
			}
			if got.held == walk.Budget {
				continue // the time budget ran out before this source was read
			}
			transfers = got.transfers
			coverage := got.coverage
			rep.Coverage.Merge(coverage)
			history[key] = transfers
			if coverage.Succeeded > 0 && !wallets[cur.wallet] {
				wallets[cur.wallet] = true
				rep.Sources++
			}
		}
		decay := 1 / math.Pow(2, float64(cur.hop-1))
		for _, tr := range transfers {
			from, to := chains.CanonicalAddress(tr.From), chains.CanonicalAddress(tr.To)
			if from == "" || from == "0x0000000000000000000000000000000000000000" ||
				to == "" || from == to || tr.Amount <= 0 || math.IsNaN(tr.Amount) || math.IsInf(tr.Amount, 0) {
				continue
			}
			asset := tr.AssetID
			if asset == "" {
				asset = tr.Asset
			}
			if cur.hop > 1 {
				if to != cur.address || tr.Chain != cur.network || asset != cur.asset {
					continue
				}
				if tr.Timestamp <= 0 {
					undated++
					continue
				}
				if tr.Timestamp >= cur.before {
					continue
				}
			}
			var cp, direction string
			weight := decay
			switch {
			case to == cur.address:
				cp, direction = from, "in"
				source := path{wallet: wallet{from, tr.Chain}, asset: asset}
				if cur.hop < depth && from != addr && asset != "" && tr.Chain != "" {
					if tr.Timestamp <= 0 {
						undated++
					} else if tr.Timestamp > enqueued[source] {
						enqueued[source] = tr.Timestamp
						queue = append(queue, item{path: source, hop: cur.hop + 1, before: tr.Timestamp})
					}
				}
			case from == cur.address && cur.hop == 1:
				cp, direction = to, "out"
				weight *= 0.9
			default:
				continue
			}
			if cur.hop == 1 {
				rootTransferObserved = true
			}
			if label, ok := osint.LookupOnChain(cp, tr.Chain); ok {
				if category, ok := categoryWeight[label.Category]; ok {
					if tr.TxID != "" && tr.EventID != "" {
						key := event{tr.Chain, tr.TxID, tr.EventID, direction}
						if scored[key] {
							continue
						}
						scored[key] = true
					}
					add(cp, label, direction, cur.hop, tr, category*weight)
				}
			}
		}
	}
	reads.finish(rep, addr, rootChain)
	if undated > 0 {
		rep.Coverage.Limits = append(rep.Coverage.Limits, chains.ReadLimit{
			Address: addr, Chain: rootChain, Source: "risk ancestry",
			Detail: fmt.Sprintf("%d sampled observations lacked timestamps required to order indirect paths", undated),
		})
	}

	for _, exposure := range exposures {
		rep.Exposures = append(rep.Exposures, *exposure)
	}
	for _, contact := range contacts {
		rep.Categories[contact.Category] += contact.Weight
	}
	total := 0.0
	for _, v := range rep.Categories {
		total += v
	}
	rep.Score = int(math.Round(100 * (1 - math.Exp(-2.5*total))))
	if rep.Score > 100 {
		rep.Score = 100
	}
	rep.Level, rep.LevelRU = level(rep.Score)
	if rep.Coverage.Incomplete() || rep.Coverage.Succeeded == 0 || len(queue) > 0 {
		rep.Level, rep.LevelRU = "INCOMPLETE", "НЕПОЛНЫЕ ДАННЫЕ"
	} else if !rootTransferObserved {
		rep.Level, rep.LevelRU = "INSUFFICIENT HISTORY", "НЕДОСТАТОЧНО ИСТОРИИ"
	}

	sort.Slice(rep.Exposures, func(i, j int) bool {
		a, b := rep.Exposures[i], rep.Exposures[j]
		switch {
		case a.Weight != b.Weight:
			return a.Weight > b.Weight
		case a.Address != b.Address:
			return a.Address < b.Address
		case a.Chain != b.Chain:
			return a.Chain < b.Chain
		case a.Direction != b.Direction:
			return a.Direction < b.Direction
		case a.AssetID != b.AssetID:
			return a.AssetID < b.AssetID
		}
		return a.Asset < b.Asset
	})
	if len(rep.Exposures) > 15 {
		rep.Exposures = rep.Exposures[:15]
	}
	if notify != nil {
		err := notify(Progress{Stage: "finished", Finished: true, Hop: prepared, Address: addr, Network: rootChain,
			Completed: reads.done, Failed: reads.failed, Total: reads.total})
		if err != nil {
			return nil, err
		}
	}
	return rep, nil
}

// level - human verdict bands for the numeric score
func level(score int) (string, string) {
	switch {
	case score >= 80:
		return "CRITICAL", "КРИТИЧЕСКИЙ"
	case score >= 50:
		return "HIGH", "ВЫСОКИЙ"
	case score >= 25:
		return "MEDIUM", "СРЕДНИЙ"
	case score >= 5:
		return "LOW", "НИЗКИЙ"
	}
	return "NO FLAGS", "НЕТ СИГНАЛОВ"
}
