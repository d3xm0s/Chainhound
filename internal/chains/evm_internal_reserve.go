package chains

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/d3xm0s/chainhound/internal/chainreg"
)

// A reserve page completes whole blocks or whole transactions in a dense
// block. Its continuation uses the same exclusive position as Blockscout,
// so the next page can use either provider without dropping a sibling frame.
func internalReservePage(ctx context.Context, addr string, n evmNetwork, input internalCursor, primary internalPage, known []Transfer) (EVMHistoryPage, error) {
	result := EVMHistoryPage{Provider: ledgerHistoryProvider}
	reg, ok := chainreg.ByKey(n.Name)
	if !ok || len(reg.RPC) == 0 {
		return result, errors.New("missing Ethereum history RPC")
	}
	n.RPC = reg.RPC[0]
	height, err := input.BlockNumber.Int64()
	if input.BlockNumber == "" {
		height, err = finalizedRPCNumber(ctx, n)
	} else if input.Index == "0" && input.TransactionIndex == "0" && height > 0 {
		height-- // the input excludes every transaction in its block
	}
	if err != nil {
		return result, err
	}
	anchor, err := ledgerHistoryAnchor(ctx, n, height)
	if err != nil {
		return result, err
	}
	if anchor != height {
		return result, fmt.Errorf("internal ETH index reached %d of requested block %d", anchor, height)
	}
	h := newInternalAddressHistory(addr, n)
	var boundary *internalCursor
	for p := (&ledgerHistoryPosition{high: height}); p != nil; {
		rows, next, err := fullLedgerRows(ctx, n, addr, "txlistinternal", *p)
		if err != nil {
			return result, err
		}
		result.RowsRead += len(rows)
		for _, row := range rows {
			pos := internalCursor{BlockNumber: json.Number(row.BlockNumber), TransactionIndex: json.Number(row.TransactionIndex), Index: "0"}
			if !pos.valid() {
				return result, errors.New("invalid transaction position in internal ETH index")
			}
			if input.BlockNumber != "" && !pos.before(input) {
				continue // the entire transaction was committed before this cursor
			}
			moves, err := h.verifyLedgerInternal(ctx, row, 0)
			if err != nil {
				return result, err
			}
			if len(moves) > 0 && h.checked[strings.ToLower(row.Hash)].position != pos.TransactionIndex {
				return result, fmt.Errorf("index disagrees on transaction position in %s", row.Hash)
			}
			for _, move := range moves {
				pos.Index = json.Number(strings.TrimPrefix(move.EventID, "trace:"))
				if input.BlockNumber == "" || pos.before(input) {
					h.add(move)
				}
			}
			result.OldestBlock, _ = strconv.ParseUint(row.BlockNumber, 10, 64)
		}
		if next == nil {
			result.Done = true
			break
		}
		c := internalCursor{BlockNumber: json.Number(strconv.FormatInt(next.high+1, 10)), TransactionIndex: "0", Index: "0"}
		if next.page > 0 {
			if len(rows) == 0 {
				return result, errors.New("missing dense internal history boundary")
			}
			last := rows[len(rows)-1]
			c.BlockNumber, c.TransactionIndex = json.Number(last.BlockNumber), json.Number(last.TransactionIndex)
			var tx struct{ Hash, BlockNumber, TransactionIndex string }
			if err := indexedRPC(ctx, n).call("eth_getTransactionByHash", []any{last.Hash}, &tx); err != nil {
				return result, err
			}
			b, be := strconv.ParseInt(tx.BlockNumber, 0, 64)
			i, ie := strconv.ParseInt(tx.TransactionIndex, 0, 64)
			if !strings.EqualFold(tx.Hash, last.Hash) || be != nil || ie != nil || strconv.FormatInt(b, 10) != last.BlockNumber || strconv.FormatInt(i, 10) != last.TransactionIndex {
				return result, errors.New("invalid dense internal history boundary")
			}
		}
		if input.BlockNumber == "" || c.before(input) {
			boundary = &c
			result.Next = c.encode(addr)
			break
		}
		p = next // skip only newer groups in the input block that were already committed
	}
	result.Transfers = h.moves
	if len(h.checked) > 0 {
		result.Provider += " + Blockscout"
	}
	if err := reconcileInternalPage(known, primary.Items, result.Transfers, boundary); err != nil {
		return result, err
	}
	return result, nil
}

func reconcileInternalPage(known []Transfer, raw []internalFrame, reserve []Transfer, boundary *internalCursor) error {
	verified := make(map[string]Transfer, len(reserve))
	for _, t := range reserve {
		verified[t.TxID+"/"+t.EventID] = t
	}
	positions := make(map[string]internalCursor, len(raw))
	for _, f := range raw {
		positions[strings.ToLower(f.Hash)] = internalCursor{BlockNumber: f.BlockNumber, TransactionIndex: f.TxIndex}
	}
	for _, t := range known {
		pos := positions[t.TxID]
		pos.Index = json.Number(strings.TrimPrefix(t.EventID, "trace:"))
		if boundary != nil && pos.valid() && pos.before(*boundary) {
			continue // the next page still covers this event
		}
		got, ok := verified[t.TxID+"/"+t.EventID]
		if !ok || got.From != t.From || got.To != t.To || got.AmountExact != t.AmountExact || got.Timestamp != t.Timestamp {
			return fmt.Errorf("internal transfer indexes disagree at %s/%s", t.TxID, t.EventID)
		}
	}
	return nil
}
