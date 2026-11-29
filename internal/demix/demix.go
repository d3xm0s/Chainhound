package demix

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/d3xm0s/chainhound/internal/chains"
	"github.com/d3xm0s/chainhound/internal/netx"
)

// pools - Tornado Cash fixed-denomination ETH contracts on mainnet
type ethPool struct {
	Address string
	Wei     string
	Name    string
}

var pools = []ethPool{
	{"0x12d66f87a04a9e220743712ce6d9bb1b5616b8fc", "100000000000000000", "Tornado 0.1 ETH"},
	{"0x47ce0c6ed5b0ce3d3a51fdb1c52dc66a7c3c2936", "1000000000000000000", "Tornado 1 ETH"},
	{"0x910cbd523d972eb0a6f4cae4618ad62622b39dbf", "10000000000000000000", "Tornado 10 ETH"},
	{"0xa160cdab225685da1d56aa342ad8841c3b53f291", "100000000000000000000", "Tornado 100 ETH"},
}

const (
	host            = "https://eth.blockscout.com"
	depositSelector = "0xb214faa5"
	withdrawalEvent = "0xe9e508bad6d4c3227e881ca19068f099da81b5164dd6d62b2eaf1e8bc6c34931"
	depositEvent    = "0xa945e51eec50ab98c161376f0db4cf2aeba3ec92755fe2fcd388bdbbb80ff196"
)

var client = &http.Client{Timeout: 25 * time.Second, Transport: netx.Transport(nil)}

// Candidate is an observed depositor ranked by a timing heuristic.
type Candidate struct {
	Address      string  `json:"address"`
	Deposited    int64   `json:"deposited"`
	DeltaH       float64 `json:"delta_hours"`
	TimingWeight float64 `json:"timing_weight"`
}

// Withdrawal - funds leaving a mixer pool into the subject
type Withdrawal struct {
	AmountExact          string      `json:"amount_exact"`
	Block                int64       `json:"block,omitempty"`
	TxID                 string      `json:"tx_id"`
	Pool                 string      `json:"pool"`
	PoolName             string      `json:"pool_name"`
	Amount               float64     `json:"amount"`
	Timestamp            int64       `json:"timestamp"`
	AnonSet              int         `json:"anonymity_set"`
	Candidates           []Candidate `json:"candidates"`
	CandidatesIncomplete bool        `json:"candidates_incomplete,omitempty"`
}

// Deposit - the subject feeding a mixer pool himself
type Deposit struct {
	AmountExact string  `json:"amount_exact"`
	TxID        string  `json:"tx_id"`
	Pool        string  `json:"pool"`
	PoolName    string  `json:"pool_name"`
	Amount      float64 `json:"amount"`
	Timestamp   int64   `json:"timestamp"`
}

// Progress counts successfully decoded provider pages across each stage.
type Progress struct {
	Finished             bool   `json:"finished,omitempty"`
	Completed            int    `json:"completed"`
	Total                int    `json:"total"`
	Failed               int    `json:"failed"`
	CompletedWithdrawals int    `json:"completed_withdrawals"`
	FailedWithdrawals    int    `json:"failed_withdrawals"`
	Stage                string `json:"stage"`
	Pages                int    `json:"pages"`
	Withdrawal           int    `json:"withdrawal,omitempty"`
	TotalWithdrawals     int    `json:"total_withdrawals"`
}

// Report contains observed pool activity and heuristic candidate rankings.
type Report struct {
	Complete      bool          `json:"complete"`
	SubjectIsPool bool          `json:"subject_is_pool,omitempty"`
	Pool          *PoolSnapshot `json:"pool,omitempty"`
	Address       string        `json:"address"`
	Withdrawals   []Withdrawal  `json:"withdrawals"`
	Deposits      []Deposit     `json:"deposits"`
	Note          string        `json:"note"`
	NoteRU        string        `json:"note_ru"`
	Warnings      []string      `json:"warnings,omitempty"`
}

type bsAddr struct {
	Hash string `json:"hash"`
}

type bsTx struct {
	Hash     string `json:"hash"`
	From     bsAddr `json:"from"`
	To       bsAddr `json:"to"`
	Value    string `json:"value"`
	Ts       string `json:"timestamp"`
	Status   string `json:"status"`
	RawInput string `json:"raw_input"`
}

type bsTxPage struct {
	Items []bsTx                 `json:"items"`
	Next  map[string]interface{} `json:"next_page_params"`
}

type bsInternalTx struct {
	Block   int64  `json:"block_number"`
	TxID    string `json:"transaction_hash"`
	From    bsAddr `json:"from"`
	To      bsAddr `json:"to"`
	Value   string `json:"value"`
	Ts      string `json:"timestamp"`
	Success bool   `json:"success"`
}

type bsInternalPage struct {
	Items []bsInternalTx         `json:"items"`
	Next  map[string]interface{} `json:"next_page_params"`
}

type receiptLog struct {
	Address bsAddr   `json:"address"`
	Topics  []string `json:"topics"`
	Data    string   `json:"data"`
}

type bsLogPage struct {
	Items []receiptLog           `json:"items"`
	Next  map[string]interface{} `json:"next_page_params"`
}

// Build summarizes the subject's observed Tornado Cash activity.
func Build(addr string) (*Report, error) {
	return BuildWithProgress(context.Background(), addr, nil)
}

func BuildWithProgress(ctx context.Context, addr string, progress func(Progress) error) (*Report, error) {
	addr = chains.UserAddressOnNetwork(addr, "ethereum")
	if addr == "" {
		return nil, fmt.Errorf("demix requires a valid Ethereum address")
	}
	if pool := poolOf(addr); pool != nil {
		state := Progress{Stage: "pool", Total: 2}
		emit := func() error {
			if err := ctx.Err(); err != nil {
				return err
			}
			if progress != nil {
				return progress(state)
			}
			return nil
		}
		if err := emit(); err != nil {
			return nil, err
		}
		var callbackErr error
		rep, err := poolReport(ctx, pool, func() error {
			state.Completed++
			callbackErr = emit()
			return callbackErr
		})
		if callbackErr != nil {
			return nil, callbackErr
		}
		if err != nil {
			state.Failed++
		} else {
			state.Completed++
		}
		state.Finished = true
		if streamErr := emit(); streamErr != nil {
			return nil, streamErr
		}
		return rep, err
	}
	fetch := func(u string, dest any) (string, error) { return getPageContext(ctx, u, dest) }
	return buildWithReader(ctx, addr, fetch, progress)
}

type pageReader func(string, any) (string, error)

func buildWithReader(ctx context.Context, addr string, fetch pageReader, progress func(Progress) error) (*Report, error) {
	subject := chains.CanonicalAddress(addr)
	if chains.Detect(subject) != "evm" {
		return nil, fmt.Errorf("demix supports ethereum mainnet addresses only")
	}
	rep := &Report{
		Address:     subject,
		Withdrawals: []Withdrawal{},
		Deposits:    []Deposit{},
		Note:        "Timing weights rank observed senders of deposits to the pool or its router and proxy in the preceding 45 days. Each weight describes timing only. The pool hides which deposit was spent.",
		NoteRU:      "Рейтинг по времени учитывает отправителей депозитов в пул, его роутер и прокси за 45 дней до вывода. Вес показывает близость по времени. Какой депозит был потрачен, пул скрывает.",
	}

	state := Progress{Total: 3}
	var progressErr error
	emit := func() error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if progress != nil && progressErr == nil {
			progressErr = progress(state)
		}
		return progressErr
	}
	settle := func(err error) {
		if err == nil {
			state.Completed++
		} else {
			state.Failed++
		}
	}
	read := func(u string, v any) (string, error) {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		if progressErr != nil {
			return "", progressErr
		}
		next, err := fetch(u, v)
		if err == nil {
			state.Pages++
			err = emit()
		}
		return next, err
	}
	state.Stage = "withdrawals"
	if err := emit(); err != nil {
		return nil, err
	}
	withdrawals, withdrawalPages, withdrawalErr := findWithdrawals(subject, read)
	settle(withdrawalErr)
	state.Stage = "deposits"
	if err := emit(); err != nil {
		return nil, err
	}
	deposits, depositPages, depositErr := findOwnDeposits(subject, read)
	settle(depositErr)
	state.Finished = withdrawalPages == 0 && depositPages == 0
	if err := emit(); err != nil {
		return nil, err
	}
	if withdrawalPages == 0 && depositPages == 0 {
		return nil, fmt.Errorf("Ethereum history unavailable (withdrawals: %v, deposits: %v)", withdrawalErr, depositErr)
	}
	rep.Deposits = append(rep.Deposits, deposits...)
	if withdrawalErr != nil {
		rep.Warnings = append(rep.Warnings, fmt.Sprintf("Withdrawal history: %v", withdrawalErr))
	}
	if depositErr != nil {
		rep.Warnings = append(rep.Warnings, fmt.Sprintf("Deposit history: %v", depositErr))
	}
	state.Stage = "candidates"
	state.TotalWithdrawals = len(withdrawals)
	rep.Withdrawals = append(rep.Withdrawals, withdrawals...)
	if err := emit(); err != nil {
		return nil, err
	}
	for _, window := range depositWindows(rep.Withdrawals) {
		records, err := poolDeposits(poolOf(window.pool), window.start, window.end, window.block, read)
		if err != nil {
			rep.Warnings = append(rep.Warnings, fmt.Sprintf("Candidates for %s: %v", window.pool, err))
		}
		for _, idx := range window.withdrawals {
			w := &rep.Withdrawals[idx]
			w.CandidatesIncomplete = err != nil
			candidates := candidatesBefore(records, w.Timestamp)
			w.AnonSet = len(candidates)
			w.Candidates = rankCandidates(candidates)
			if err == nil {
				state.CompletedWithdrawals++
			} else {
				state.FailedWithdrawals++
			}
		}
		state.Withdrawal += len(window.withdrawals)
		if err := emit(); err != nil {
			return nil, err
		}
	}
	for i, w := range rep.Withdrawals {
		if w.Timestamp <= 0 {
			rep.Withdrawals[i].CandidatesIncomplete = true
			rep.Warnings = append(rep.Warnings, fmt.Sprintf("Withdrawal %s has no usable timestamp.", w.TxID))
			state.Withdrawal++
			state.FailedWithdrawals++
		}
	}
	if state.FailedWithdrawals > 0 || withdrawalErr != nil {
		state.Failed++
	} else {
		state.Completed++
	}
	state.Finished = true
	if err := emit(); err != nil {
		return nil, err
	}
	rep.Complete = len(rep.Warnings) == 0
	return rep, nil
}

func readPages[T any](u string, fetch pageReader, read func(T) bool) (int, error) {
	pages := 0
	seen := map[string]bool{}
	for u != "" {
		if seen[u] {
			return pages, fmt.Errorf("page %d: provider repeated its pagination cursor", pages+1)
		}
		seen[u] = true
		var data T
		next, err := fetch(u, &data)
		if err != nil {
			return pages, fmt.Errorf("page %d: %w", pages+1, err)
		}
		pages++
		if !read(data) {
			return pages, nil
		}
		u = next
	}
	return pages, nil
}

// findWithdrawals - internal transactions where a pool pays the subject
func findWithdrawals(subject string, fetch pageReader) ([]Withdrawal, int, error) {
	var out []Withdrawal
	seen := map[string]bool{}
	var proofErr error
	u := host + "/api/v2/addresses/" + subject + "/internal-transactions?filter=to"
	pages, err := readPages(u, fetch, func(p bsInternalPage) bool {
		for _, it := range p.Items {
			if !it.Success || it.TxID == "" || strings.ToLower(it.To.Hash) != subject {
				continue
			}
			pool := poolOf(it.From.Hash)
			if pool == nil {
				continue
			}
			val, parseErr := strconv.ParseFloat(it.Value, 64)
			if parseErr != nil || val <= 0 {
				continue
			}
			key := strings.ToLower(it.TxID) + pool.Address
			if seen[key] {
				continue
			}
			seen[key] = true
			payouts, eventErr := withdrawalPayouts(pool, subject, it.TxID, fetch)
			for _, payout := range payouts {
				amount, _ := strconv.ParseFloat(payout, 64)
				out = append(out, Withdrawal{AmountExact: payout, Block: it.Block, TxID: it.TxID, Pool: pool.Address, PoolName: pool.Name, Amount: amount, Timestamp: parseTS(it.Ts)})
			}
			if eventErr != nil {
				proofErr = errors.Join(proofErr, fmt.Errorf("withdrawal event %s: %w", it.TxID, eventErr))
			}
		}
		return true
	})
	return out, pages, errors.Join(err, proofErr)
}

// The pool may also pay a relayer. The event identifies the payout recipient and fee.
func withdrawalPayouts(pool *ethPool, subject, txID string, fetch pageReader) ([]string, error) {
	denomination, _ := new(big.Int).SetString(pool.Wei, 10)
	var amounts []string
	spent := map[string]bool{}
	u := host + "/api/v2/transactions/" + url.PathEscape(txID) + "/logs"
	_, err := readPages(u, fetch, func(p bsLogPage) bool {
		for _, log := range p.Items {
			if !strings.EqualFold(log.Address.Hash, pool.Address) || len(log.Topics) == 0 || log.Topics[0] != withdrawalEvent ||
				len(log.Data) != 194 || !strings.HasPrefix(log.Data, "0x"+strings.Repeat("0", 24)) || !strings.EqualFold("0x"+log.Data[26:66], subject) {
				continue
			}
			fee, ok := new(big.Int).SetString(log.Data[130:], 16)
			if !ok || fee.Sign() < 0 || fee.Cmp(denomination) > 0 {
				continue
			}
			// A fallback receipt replays every log, including earlier explorer pages.
			// A successful withdrawal consumes its nullifier only once in this pool.
			nullifier := strings.ToLower(log.Data[66:130])
			if spent[nullifier] {
				continue
			}
			spent[nullifier] = true
			net := new(big.Int).Sub(denomination, fee)
			amounts = append(amounts, ethString(net))
		}
		return true
	})
	return amounts, err
}

// findOwnDeposits - direct transactions where the subject feeds a pool
func findOwnDeposits(subject string, fetch pageReader) ([]Deposit, int, error) {
	var out []Deposit
	var proofErr error
	seen := map[string]bool{}
	u := host + "/api/v2/addresses/" + subject + "/transactions?filter=from"
	pages, err := readPages(u, fetch, func(p bsTxPage) bool {
		for _, it := range p.Items {
			if strings.ToLower(it.From.Hash) != subject || seen[it.Hash] {
				continue
			}
			pool := depositPool(it)
			if pool == nil {
				if target := routedDeposit(it); target != nil {
					matched, eventErr := verifyDeposit(target, it, fetch)
					if eventErr != nil {
						proofErr = errors.Join(proofErr, fmt.Errorf("deposit event %s: %w", it.Hash, eventErr))
					}
					if matched {
						pool = target
					}
				}
			}
			if pool == nil {
				continue
			}
			seen[it.Hash] = true
			wei, _ := new(big.Int).SetString(pool.Wei, 10)
			exact := ethString(wei)
			val, _ := strconv.ParseFloat(exact, 64)
			out = append(out, Deposit{AmountExact: exact,
				TxID:      it.Hash,
				Pool:      pool.Address,
				PoolName:  pool.Name,
				Amount:    val,
				Timestamp: parseTS(it.Ts),
			})
		}
		return true
	})
	return out, pages, errors.Join(err, proofErr)
}

// The deployed Classic router and proxy call the pool synchronously. A successful
// deposit call on either contract reverts if the underlying pool rejects it.
var depositRouters = []string{
	"0xd90e2f925da726b50c4ed8d0fb90ad053324f31b",
	"0x722122df12d4e14e13ac3b6895a86e84145b6967",
}

const candidateWindow = 45 * 86400

type depositWindow struct {
	pool              string
	start, end, block int64
	withdrawals       []int
}

// Overlapping lookbacks on the same pool share one set of provider reads.
func depositWindows(rows []Withdrawal) []depositWindow {
	var order []int
	for i, w := range rows {
		if w.Timestamp > 0 {
			order = append(order, i)
		}
	}
	sort.SliceStable(order, func(i, j int) bool {
		a, b := rows[order[i]], rows[order[j]]
		if a.Pool == b.Pool {
			return a.Timestamp > b.Timestamp
		}
		return a.Pool < b.Pool
	})
	var windows []depositWindow
	for _, i := range order {
		w := rows[i]
		if len(windows) == 0 || windows[len(windows)-1].pool != w.Pool || w.Timestamp < windows[len(windows)-1].start {
			windows = append(windows, depositWindow{pool: w.Pool, end: w.Timestamp, block: w.Block})
		}
		span := &windows[len(windows)-1]
		span.start = w.Timestamp - candidateWindow
		span.withdrawals = append(span.withdrawals, i)
	}
	return windows
}

// Query the historical end block directly, then stop at the lower timestamp.
func poolDeposits(pool *ethPool, start, before, block int64, fetch pageReader) (map[string]Candidate, error) {
	records := map[string]Candidate{}
	var readErr error
	for _, address := range append([]string{pool.Address}, depositRouters...) {
		u := host + "/api/v2/addresses/" + address + "/transactions?filter=to"
		if block > 0 {
			u = accountCursor(address, "txlist", "to", block, 1)
		}
		_, err := readPages(u, fetch, func(p bsTxPage) bool {
			var oldest int64
			for _, it := range p.Items {
				ts := parseTS(it.Ts)
				if ts == 0 {
					readErr = errors.New("a history row has no usable timestamp")
					continue
				}
				if oldest == 0 || ts < oldest {
					oldest = ts
				}
				if ts >= before || ts < start || !strings.EqualFold(it.To.Hash, address) {
					continue
				}
				if address == pool.Address {
					if depositPool(it) != pool {
						continue
					}
				} else if routedDeposit(it) != pool {
					continue
				}
				sender := strings.ToLower(it.From.Hash)
				if sender != "" && it.Hash != "" {
					records[it.Hash] = Candidate{Address: sender, Deposited: ts}
				}
			}
			return oldest == 0 || oldest >= start
		})
		if err != nil {
			readErr = errors.Join(readErr, err)
		}
	}
	return records, readErr
}

func candidatesBefore(records map[string]Candidate, before int64) []Candidate {
	latest := map[string]int64{}
	for _, d := range records {
		if d.Deposited < before && d.Deposited >= before-candidateWindow && d.Deposited > latest[d.Address] {
			latest[d.Address] = d.Deposited
		}
	}
	var out []Candidate
	for addr, ts := range latest {
		out = append(out, Candidate{Address: addr, Deposited: ts, DeltaH: float64(before-ts) / 3600})
	}
	return out
}

// rankCandidates assigns a relative timing weight within the observed sample.
func rankCandidates(deps []Candidate) []Candidate {
	if len(deps) == 0 {
		return nil
	}
	total := 0.0
	for i := range deps {
		deps[i].TimingWeight = 1 / (deps[i].DeltaH + 2)
		total += deps[i].TimingWeight
	}
	for i := range deps {
		deps[i].TimingWeight /= total
	}
	sort.Slice(deps, func(i, j int) bool {
		if deps[i].TimingWeight == deps[j].TimingWeight {
			return deps[i].Address < deps[j].Address
		}
		return deps[i].TimingWeight > deps[j].TimingWeight
	})
	if len(deps) > 12 {
		deps = deps[:12]
	}
	return deps
}

// poolOf - match an address against the known pool contracts
func poolOf(addr string) *ethPool {
	lower := strings.ToLower(addr)
	for i := range pools {
		if pools[i].Address == lower {
			return &pools[i]
		}
	}
	return nil
}

func depositPool(tx bsTx) *ethPool {
	pool := poolOf(tx.To.Hash)
	if pool == nil || tx.Hash == "" || tx.Value != pool.Wei || tx.Status != "ok" || !strings.HasPrefix(tx.RawInput, depositSelector) {
		return nil
	}
	return pool
}

// Router and proxy deposits carry the pool and commitment as their first two arguments.
func routedDeposit(tx bsTx) *ethPool {
	if tx.Status != "ok" || tx.Hash == "" || len(tx.RawInput) < 138 || !strings.HasPrefix(tx.RawInput, "0x13d98d13"+strings.Repeat("0", 24)) {
		return nil
	}
	pool := poolOf("0x" + tx.RawInput[34:74])
	if pool == nil || tx.Value != pool.Wei {
		return nil
	}
	return pool
}

func verifyDeposit(pool *ethPool, tx bsTx, fetch pageReader) (bool, error) {
	matched := false
	commitment := "0x" + tx.RawInput[74:138]
	u := host + "/api/v2/transactions/" + url.PathEscape(tx.Hash) + "/logs"
	_, err := readPages(u, fetch, func(p bsLogPage) bool {
		for _, l := range p.Items {
			if strings.EqualFold(l.Address.Hash, pool.Address) && len(l.Topics) >= 2 && l.Topics[0] == depositEvent && strings.EqualFold(l.Topics[1], commitment) {
				matched = true
				return false
			}
		}
		return true
	})
	return matched, err
}

// getBlockscoutPage reads one explorer page and preserves its pagination cursor.
func getBlockscoutPage(ctx context.Context, u string, v any) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", "chainhound/1.1")
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("blockscout returned %d", resp.StatusCode)
	}
	decoder := json.NewDecoder(io.LimitReader(resp.Body, 32<<20))
	decoder.UseNumber()
	if err := decoder.Decode(v); err != nil {
		return "", err
	}
	var next map[string]interface{}
	switch p := v.(type) {
	case *bsTxPage:
		if p.Items == nil {
			return "", fmt.Errorf("Blockscout page missing items")
		}
		next = p.Next
	case *bsInternalPage:
		if p.Items == nil {
			return "", fmt.Errorf("Blockscout page missing items")
		}
		next = p.Next
	case *bsLogPage:
		if p.Items == nil {
			return "", fmt.Errorf("Blockscout page missing logs")
		}
		next = p.Next
	}
	if len(next) == 0 {
		return "", nil
	}
	q := url.Values{}
	pageURL := req.URL
	if filter := pageURL.Query().Get("filter"); filter != "" {
		q.Set("filter", filter)
	}
	for k, val := range next {
		q.Set(k, fmt.Sprintf("%v", val))
	}
	pageURL.RawQuery = q.Encode()
	return pageURL.String(), nil
}

func parseTS(s string) int64 {
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		return 0
	}
	return t.Unix()
}
