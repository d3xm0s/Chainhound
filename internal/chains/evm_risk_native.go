package chains

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/d3xm0s/chainhound/internal/quantity"
	"github.com/d3xm0s/chainhound/internal/safe"
)

type riskNativeCandidate struct {
	tx    Transfer
	block int64
	hash  string // containing block hash
	index int64
}

func riskNativeProvider(n evmNetwork) string {
	if n.Name == "base" {
		return "Blockbook"
	}
	return ledgerHistoryProvider
}

// riskNativeIncoming resolves direct, nonzero incoming transfers before the
// cutoff. The caller reads Ethereum's internal transfers through its own feed.
func riskNativeIncoming(ctx context.Context, n evmNetwork, addr string, head, before int64, limit int) ([]Transfer, error) {
	return readRiskNativeIncoming(ctx, n, addr, head, before, limit, n.Name == "base")
}

func riskLedgerNativeIncoming(ctx context.Context, n evmNetwork, addr string, head, before int64, limit int) ([]Transfer, error) {
	return readRiskNativeIncoming(ctx, n, addr, head, before, limit, false)
}

func readRiskNativeIncoming(ctx context.Context, n evmNetwork, addr string, head, before int64, limit int, useBlockbook bool) ([]Transfer, error) {
	if !reEVM.MatchString(addr) || head < 0 || before <= 0 || limit < 1 {
		return nil, fmt.Errorf("invalid incoming native history request")
	}
	rpc := indexedRPC(ctx, n)
	if err := rpc.checkChain(n.ChainID); err != nil {
		return nil, err
	}
	anchor, err := rpc.block(uint64(head), false)
	if err != nil {
		return nil, err
	}
	ts, err := strconv.ParseInt(anchor.Timestamp, 0, 64)
	if err != nil || ts < before {
		return nil, fmt.Errorf("incoming snapshot predates the requested cutoff")
	}
	var candidates []riskNativeCandidate
	if useBlockbook {
		candidates, err = blockbookRiskCandidates(ctx, n, addr, head, before, limit, anchor.Hash)
	} else {
		candidates, err = ledgerRiskCandidates(ctx, n, addr, head, before, limit)
	}
	if err != nil {
		return nil, err
	}
	// Ledger supplies canonical positions. Only the newest requested rows
	// need independent receipts after the full boundary block is accounted for.
	if !useBlockbook && len(candidates) > limit {
		sortRiskNative(candidates)
		candidates = candidates[:limit]
	}
	// Each independent worker has its own RPC state. Confirm the successful
	// receipt and its canonical transaction position before exposing the page.
	ctx, stop := context.WithCancel(ctx)
	defer stop()
	var wg sync.WaitGroup
	jobs := make(chan int)
	var firstErr error
	var once sync.Once
	for worker := 0; worker < min(4, len(candidates)); worker++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer safe.Recover(func(f error) { once.Do(func() { firstErr = f; stop() }) })
			node := indexedRPC(ctx, n)
			for i := range jobs {
				c := &candidates[i]
				var rc struct{ TransactionHash, BlockHash, Status, TransactionIndex string }
				e := node.call("eth_getTransactionReceipt", []any{c.tx.TxID}, &rc)
				if e != nil && ctx.Err() == nil {
					// Some Arbitrum RPC nodes cannot decode earlier Nitro receipt
					// formats. The explorer exposes the standard archived RPC result.
					q := url.Values{"module": {"proxy"}, "action": {"eth_getTransactionReceipt"}, "txhash": {c.tx.TxID}}
					reply, archiveErr := ledgerScanQuery(ctx, n, q)
					if archiveErr == nil {
						archiveErr = json.Unmarshal(reply.Result, &rc)
					}
					if archiveErr == nil && rc.TransactionHash != "" {
						e = nil
					} else {
						e = fmt.Errorf("could not recover receipt %s: %w", c.tx.TxID, e)
					}
				}
				idx, indexErr := strconv.ParseInt(rc.TransactionIndex, 0, 32)
				if e == nil && (rc.TransactionHash != c.tx.TxID || rc.BlockHash != c.hash || rc.Status != "0x1" || indexErr != nil || idx < 0 || (c.index >= 0 && c.index != idx)) {
					e = fmt.Errorf("unverified incoming native receipt for %s", c.tx.TxID)
				}
				if e != nil {
					once.Do(func() { firstErr = e; stop() })
					return
				}
				c.index = idx
			}
		}()
	}
send:
	for i := range candidates {
		select {
		case jobs <- i:
		case <-ctx.Done():
			break send
		}
	}
	close(jobs)
	wg.Wait()
	if firstErr != nil {
		return nil, firstErr
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	sortRiskNative(candidates)
	out := make([]Transfer, 0, min(limit, len(candidates)))
	for _, c := range candidates[:min(limit, len(candidates))] {
		out = append(out, c.tx)
	}
	return out, nil
}

func sortRiskNative(candidates []riskNativeCandidate) {
	sort.SliceStable(candidates, func(i, j int) bool {
		a, b := candidates[i], candidates[j]
		if a.block != b.block {
			return a.block > b.block
		}
		return a.index > b.index
	})
}

// Four fixed pages can be fetched independently. The last block of a full
// batch is always replayed in the next window, beyond the 10,000-result cap.
func ledgerRiskCandidates(ctx context.Context, n evmNetwork, addr string, high, before int64, limit int) ([]riskNativeCandidate, error) {
	const pages = 4
	size := 500
	var out []riskNativeCandidate
	seen := map[string]bool{}
	rpc := indexedRPC(ctx, n)
	collect := func(action string, rows []ledgerHistoryRow, lo int64) error {
		for _, r := range rows {
			block, _ := strconv.ParseInt(r.BlockNumber, 10, 64)
			if block < lo {
				break
			}
			from, to := CanonicalAddress(r.From), CanonicalAddress(r.To)
			if to == "" {
				to = CanonicalAddress(r.ContractAddress)
			}
			if from != addr && to != addr {
				return fmt.Errorf("unrelated transaction in native account index")
			}
			if from == addr || from == riskMint || to != addr {
				continue
			}
			tr, found, err := r.transfer(addr, n, action, block, rpc, seen)
			if err != nil {
				return err
			}
			if found && tr.t.Timestamp < before {
				out = append(out, riskNativeCandidate{tr.t, block, r.BlockHash, tr.txIndex})
			}
		}
		return nil
	}
	for high >= 0 {
		type batchPage struct {
			rows []ledgerHistoryRow
			err  error
		}
		var batch [pages]batchPage
		var wg sync.WaitGroup
		for i := range batch {
			wg.Add(1)
			go func(i int) {
				defer wg.Done()
				defer safe.Recover(func(f error) { batch[i].err = f })
				batch[i].rows, batch[i].err = ledgerHistoryPageRows(ctx, n, addr, "txlist", 0, high, size, i+1)
			}(i)
		}
		wg.Wait()
		var batchRows []ledgerHistoryRow
		exhausted := false
		retry := false
		for _, page := range batch {
			if page.err != nil {
				if errors.Is(page.err, io.ErrUnexpectedEOF) && size > 1 {
					size = max(1, size/2)
					retry = true
					break
				}
				return nil, page.err
			}
			if len(page.rows) > 0 && len(batchRows) > 0 {
				last, _ := strconv.ParseInt(batchRows[len(batchRows)-1].BlockNumber, 10, 64)
				top, _ := strconv.ParseInt(page.rows[0].BlockNumber, 10, 64)
				if top > last {
					return nil, fmt.Errorf("incoming index page order changed")
				}
			}
			batchRows = append(batchRows, page.rows...)
			if len(page.rows) < size {
				exhausted = true
				break
			}
		}
		if retry {
			continue
		}
		low := int64(-1)
		if !exhausted {
			low, _ = strconv.ParseInt(batchRows[len(batchRows)-1].BlockNumber, 10, 64)
		}
		if err := collect("txlist", batchRows, low+1); err != nil {
			return nil, err
		}
		if exhausted || len(out) >= limit {
			return out, nil
		}
		if low == high {
			if err := ledgerExactBlock(ctx, n, addr, "txlist", low, rpc, collect); err != nil {
				return nil, err
			}
			if len(out) >= limit {
				return out, nil
			}
			low--
		}
		high = low
	}
	return out, nil
}

func blockbookRiskCandidates(ctx context.Context, n evmNetwork, addr string, head, before int64, limit int, wantHash string) ([]riskNativeCandidate, error) {
	base := blockbookInstances[n.Name]
	var anchor struct{ BlockHash string }
	if err := blockbookIncomingJSON(ctx, fmt.Sprintf("%s/api/v2/block-index/%d", base, head), &anchor); err != nil {
		return nil, err
	}
	if !validIndexedHash(anchor.BlockHash) || !strings.EqualFold(anchor.BlockHash, wantHash) {
		return nil, fmt.Errorf("Blockbook has not confirmed the requested native history block")
	}
	// A filtered response usually fits in a single page. Some call-heavy
	// addresses still exceed the response-size cap, even with lighter rows.
	for size := 64; ; size /= 2 {
		rows, err := readBlockbookIncoming(ctx, n, base, addr, head, before, limit, size)
		if !errors.Is(err, io.ErrUnexpectedEOF) || size == 1 {
			return rows, err
		}
	}
}

func blockbookIncomingJSON(ctx context.Context, endpoint string, data any) error {
	err := getIndexedJSON(ctx, endpoint, data)
	var busy *indexHTTPError
	if !errors.As(err, &busy) || busy.status != 429 {
		return err
	}
	wait := max(2*time.Second, busy.retryAfter)
	deadline, bounded := ctx.Deadline()
	if wait > 10*time.Second || (bounded && time.Until(deadline) <= wait) {
		return err
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(wait):
		return getIndexedJSON(ctx, endpoint, data)
	}
}

func readBlockbookIncoming(ctx context.Context, n evmNetwork, base, addr string, head, before int64, limit, size int) ([]riskNativeCandidate, error) {
	params := url.Values{"details": {"txslight"}, "filter": {"outputs"}, "from": {"0"}, "to": {strconv.FormatInt(head, 10)}, "pageSize": {strconv.Itoa(size)}}
	var out []riskNativeCandidate
	seen := map[string]bool{}
	last := head
	stopBelow := int64(-1)
	for page := 1; ; page++ {
		params.Set("page", strconv.Itoa(page))
		var data struct {
			Page, TotalPages, ItemsOnPage int
			Address                       string
			Txs                           *int
			Transactions                  []struct {
				TxID, BlockHash        string
				BlockHeight, BlockTime int64
				Vin, Vout              []struct {
					Addresses []string
					Value     string
				}
				EthereumSpecific struct{ Status *int }
			}
		}
		if err := blockbookIncomingJSON(ctx, base+"/api/v2/address/"+addr+"?"+params.Encode(), &data); err != nil {
			return nil, err
		}
		if CanonicalAddress(data.Address) != addr || data.Page != page || data.ItemsOnPage != size || data.Txs == nil || *data.Txs < 0 || (data.TotalPages < page && data.TotalPages != -1) || len(data.Transactions) > size {
			return nil, fmt.Errorf("invalid Blockbook incoming page %d", page)
		}
		for _, t := range data.Transactions {
			if t.BlockHeight < 0 || t.BlockHeight > last || !validIndexedHash(t.BlockHash) || !validIndexedHash(t.TxID) || seen[t.TxID] || t.BlockTime <= 0 {
				return nil, fmt.Errorf("invalid or repeated Blockbook native transaction")
			}
			if stopBelow >= 0 && t.BlockHeight < stopBelow {
				return out, nil
			}
			last = t.BlockHeight
			seen[t.TxID] = true
			if len(t.Vin) != 1 || len(t.Vin[0].Addresses) != 1 || len(t.Vout) != 1 || t.EthereumSpecific.Status == nil {
				return nil, fmt.Errorf("incomplete native transaction in Blockbook output index")
			}
			from := CanonicalAddress(t.Vin[0].Addresses[0])
			if !reEVM.MatchString(from) {
				return nil, fmt.Errorf("invalid Blockbook transaction sender")
			}
			if *t.EthereumSpecific.Status == 0 || t.BlockTime >= before || from == addr || from == riskMint || t.Vout[0].Value == "0" {
				continue
			}
			if len(t.Vout[0].Addresses) != 1 || !reEVM.MatchString(t.Vout[0].Addresses[0]) {
				return nil, fmt.Errorf("missing destination for a positive Blockbook output")
			}
			if CanonicalAddress(t.Vout[0].Addresses[0]) != addr {
				continue
			}
			if *t.EthereumSpecific.Status != 1 {
				return nil, fmt.Errorf("unconfirmed Blockbook receipt status")
			}
			units, ok := quantity.Uint256(t.Vout[0].Value, 10)
			if !ok || units.Sign() <= 0 || units.BitLen() > 256 {
				return nil, fmt.Errorf("invalid indexed native value")
			}
			exact := decimalUnits(units.String(), 18)
			amount, err := strconv.ParseFloat(exact, 64)
			if err != nil {
				return nil, err
			}
			tr := Transfer{Chain: n.Name, TxID: t.TxID, From: from, To: addr, Asset: n.Native, AssetID: "native", EventID: "native", AmountExact: exact, Amount: amount, Timestamp: t.BlockTime}
			out = append(out, riskNativeCandidate{tr, t.BlockHeight, t.BlockHash, -1})
			if len(out) == limit {
				stopBelow = t.BlockHeight
			}
		}
		if data.TotalPages == page || (data.TotalPages == -1 && len(data.Transactions) < size) {
			return out, nil
		}
		if len(data.Transactions) != size {
			return nil, fmt.Errorf("short intermediate Blockbook incoming page")
		}
	}
}
