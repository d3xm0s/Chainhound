package chains

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/d3xm0s/chainhound/internal/chainreg"
)

// ethereumRiskIncoming reads the newest verified incoming internal ETH moves at
// or below head and strictly before the transfer being investigated.
func ethereumRiskIncoming(ctx context.Context, addr string, head, before int64, limit int) ([]Transfer, Coverage) {
	network := evmNetwork{Name: "ethereum", Host: "https://eth.blockscout.com", ChainID: 1, Native: "ETH"}
	h := newInternalAddressHistory(addr, network)
	if !reEVM.MatchString(h.addr) || head < 0 || head == math.MaxInt64 || before <= 0 || limit <= 0 {
		h.coverage.record(h.addr, network.Name, "Blockscout", ethereumInternalSource, errors.New("invalid incoming internal history bounds"))
		return nil, h.coverage
	}
	ctx, cancel := context.WithTimeout(ctx, ethereumInternalTimeout)
	defer cancel()
	primary, stop := context.WithTimeout(ctx, 18*time.Second)
	rows, coverage := blockscoutRiskIncoming(primary, h, head, before, limit)
	stop()
	if !coverage.Incomplete() || ctx.Err() != nil {
		return rows, coverage
	}
	reg, ok := chainreg.ByKey(network.Name)
	if !ok || len(reg.RPC) == 0 {
		return rows, coverage
	}
	network.RPC = reg.RPC[0]
	reserve, err := ledgerRiskInternal(ctx, network, h.addr, head, before, limit)
	if err == nil {
		seen := make(map[string]bool, len(reserve))
		for _, r := range reserve {
			seen[r.TxID+"/"+r.EventID] = true
		}
		for _, r := range rows {
			// A full reserve sample omits transfers older than its last result.
			if len(reserve) == limit && r.Timestamp <= reserve[len(reserve)-1].Timestamp {
				continue
			}
			if !seen[r.TxID+"/"+r.EventID] {
				err = errors.New("internal transfer indexes disagree on the incoming history")
				break
			}
		}
	}
	var fallback Coverage
	fallback.record(h.addr, network.Name, ledgerHistoryProvider, "incoming internal ETH index", err)
	coverage.mergeFallback(fallback, "Blockscout")
	if err != nil {
		return rows, coverage
	}
	coverage.recoverFailures(h.addr, network.Name, ethereumInternalSource)
	coverage.Limits = nil // all primary limits here belong to this exact bounded feed
	return reserve, coverage
}

func blockscoutRiskIncoming(ctx context.Context, h *internalAddressHistory, head, before int64, limit int) ([]Transfer, Coverage) {
	network := h.network
	pager := newInternalPager(network.Host + "/api/v2/addresses/" + h.addr + "/internal-transactions")
	pager.filter = "to"
	c := internalCursor{BlockNumber: json.Number(strconv.FormatInt(head+1, 10)), TransactionIndex: "0", Index: "0"}
	pager.seek(c)
	var result []Transfer
	for pager.endpoint != "" {
		start := len(h.moves)
		page, err := h.read(ctx, pager, 0)
		blocks := make(map[string]int64)
		for _, f := range page.Items {
			if n, err := f.BlockNumber.Int64(); err == nil && n > 0 {
				blocks[strings.ToLower(f.Hash)] = n
			}
		}
		var invalidBlock bool
		for _, move := range h.moves[start:] {
			if move.To != h.addr || move.Timestamp >= before {
				continue
			}
			n, ok := blocks[move.TxID]
			if !ok || n > head {
				invalidBlock = true
				continue
			}
			result = append(result, move)
		}
		if invalidBlock {
			h.coverage.Limits = append(h.coverage.Limits, h.scope("Could not verify the block of an incoming internal transfer"))
		}
		if page.Next != nil && (!page.Next.valid() || !page.Next.before(c)) {
			h.coverage.Limits = append(h.coverage.Limits, h.scope("Invalid continuation for incoming internal transfers"))
			pager.endpoint = ""
		}
		if len(result) >= limit {
			if len(result) > limit || page.Next != nil {
				h.coverage.Samples = append(h.coverage.Samples, h.scope(fmt.Sprintf("Requested the latest %d incoming internal ETH transfers before the cutoff", limit)))
			}
			return result[:limit], h.coverage
		}
		if err != nil || page.Next == nil {
			break
		}
		c = *page.Next
	}
	return result, h.coverage
}

// Ledger's traceId can be identical for two payouts in one transaction. Use
// the address index to find candidates and identify each movement in the full
// transaction trace, where both reverted ancestors and trace indexes are known.
func ledgerRiskInternal(ctx context.Context, n evmNetwork, addr string, head, before int64, limit int) ([]Transfer, error) {
	anchor, err := ledgerHistoryAnchor(ctx, n, head)
	if err != nil {
		return nil, err
	}
	if anchor != head {
		return nil, fmt.Errorf("internal ETH index reached block %d of %d", anchor, head)
	}
	h := newInternalAddressHistory(addr, n)
	for p := (&ledgerHistoryPosition{high: head}); p != nil; {
		rows, next, err := fullLedgerRows(ctx, n, addr, "txlistinternal", *p)
		if err != nil {
			return nil, err
		}
		for _, r := range rows {
			moves, err := h.verifyLedgerInternal(ctx, r, before)
			if err != nil {
				return nil, err
			}
			for _, move := range moves {
				h.add(move)
			}
			if len(h.moves) >= limit {
				return h.moves[:limit], nil
			}
		}
		p = next
	}
	return h.moves, nil
}

// A positive cutoff selects incoming movements strictly before that timestamp.
// A zero cutoff verifies both directions for the full-history feed.
func (h *internalAddressHistory) verifyLedgerInternal(ctx context.Context, r ledgerHistoryRow, before int64) ([]Transfer, error) {
	from, to := CanonicalAddress(r.From), CanonicalAddress(r.To)
	if to == "" && (r.Type == "create" || r.Type == "create2") {
		to = CanonicalAddress(r.ContractAddress)
	}
	amount := decimalUnits(r.Value, 18)
	if !reEVM.MatchString(from) || !reEVM.MatchString(to) || (from != h.addr && to != h.addr) ||
		(r.IsError != "0" && r.IsError != "1") || (r.IsError == "0" && r.ErrCode != "") || amount == "" {
		return nil, fmt.Errorf("invalid indexed internal transfer in %s", r.Hash)
	}
	if r.IsError == "1" || from == to || (before > 0 && to != h.addr) || amount == "0" {
		return nil, nil
	}
	ts, err := strconv.ParseInt(r.TimeStamp, 10, 64)
	if err != nil || ts <= 0 {
		return nil, fmt.Errorf("missing internal transfer timestamp in %s", r.Hash)
	}
	if before > 0 && ts >= before {
		return nil, nil
	}
	hash := strings.ToLower(r.Hash)
	check, ok := h.checked[hash]
	if !ok {
		check = readInternalTxCheck(ctx, hash, h.addr, h.network, &h.coverage)
		h.checked[hash] = check
	}
	height, _ := strconv.ParseInt(r.BlockNumber, 10, 64) // checked in ledgerHistoryPageRows
	if check == nil || check.blockNumber <= 0 || check.blockNumber != height {
		return nil, fmt.Errorf("could not verify the block of indexed internal ETH transfer %s", hash)
	}
	want := internalFrame{Hash: hash, Type: r.Type, From: internalAddress{from}, To: internalAddress{to}, Value: r.Value}
	moves, resolved := check.resolve(want, h.addr, h.network)
	if !resolved {
		return nil, fmt.Errorf("could not verify indexed internal ETH transfer in %s", hash)
	}
	for _, move := range moves {
		if move.Timestamp != ts {
			return nil, fmt.Errorf("internal transfer indexes disagree on the timestamp of %s", hash)
		}
	}
	return moves, nil
}
