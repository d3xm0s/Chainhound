package chains

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
)

type firstTraceFrame struct {
	Type, Error, TransactionHash, BlockHash string
	TraceAddress                            []int
	Action                                  struct{ From, To, CallType, Value, Address, RefundAddress, Balance string }
	Result                                  struct{ Address string }
}

// Receipts establish the parent execution status. Child value moves require
// their own trace, including ancestors, since a contract can catch a revert.
func firstInternal(ctx context.Context, n evmNetwork, addr string, row ledgerHistoryRow, e *FirstActivityEvent) (*FirstActivityEvent, error) {
	if row.IsError == "1" {
		return nil, nil
	}
	if row.IsError != "0" || row.ErrCode != "" {
		return nil, errors.New("missing internal execution status")
	}
	// A node that serves the receipt can still lack historical execution
	// state. Fail over between trace providers independently of the parent RPC.
	drpcHosts := map[string]string{"ethereum": "eth", "base": "base", "optimism": "optimism", "arbitrum": "arbitrum", "bsc": "bsc", "polygon": "polygon"}
	providers := []string{"https://" + drpcHosts[n.Name] + ".drpc.org"}
	if n.Name == "base" {
		providers = append(providers, "https://base-mainnet.gateway.tatum.io")
	}
	var err error
	for _, endpoint := range providers {
		probe, stop := context.WithTimeout(ctx, 6*time.Second)
		rpc := &evmRPC{ctx: probe, endpoint: endpoint}
		var frames []firstTraceFrame
		readErr := rpc.checkChain(n.ChainID)
		if readErr == nil {
			readErr = rpc.call("trace_transaction", []any{row.Hash}, &frames)
		}
		stop()
		if readErr == nil {
			var first *FirstActivityEvent
			first, readErr = firstTraceIncoming(frames, addr, e, row)
			if readErr == nil {
				if first != nil {
					first.Verification = providerHost(endpoint) + " / trace_transaction"
				}
				return first, nil
			}
		}
		err = errors.Join(err, fmt.Errorf("%s: %w", providerHost(endpoint), readErr))
		if ctx.Err() != nil {
			break
		}
	}
	// Blockscout supplies canonical trace indexes for the existing ETH archive.
	if n.Host != "" {
		h := newInternalAddressHistory(addr, n)
		check := readInternalTxCheck(ctx, row.Hash, addr, n, &h.coverage)
		if check != nil && check.blockNumber == e.Block && check.position.String() == row.TransactionIndex && !check.reverted {
			var first *FirstActivityEvent
			for _, f := range check.frames {
				if CanonicalAddress(f.To.Hash) != addr && CanonicalAddress(f.CreatedContract.Hash) != addr {
					continue
				}
				move, bad := f.transfer(addr, n)
				if bad {
					return nil, errors.New("invalid internal transaction frame")
				}
				if move.TxID != "" && move.Timestamp == e.Timestamp {
					first = &FirstActivityEvent{Transfer: move, Block: e.Block, TxIndex: e.TxIndex, Kind: "internal", Status: "success"}
				}
			}
			if first != nil {
				return first, nil
			}
		}
	}
	if n.Name == "arbitrum" {
		move, ledgerErr := arbitrumTraceFunding(ctx, addr, row, e)
		if ledgerErr == nil {
			return move, nil
		}
		err = errors.Join(err, ledgerErr)
	}
	if err == nil {
		err = errors.New("missing verified transaction trace")
	}
	return nil, fmt.Errorf("%w: %w", errFirstTrace, err)
}

var errFirstTrace = errors.New("no verified execution trace")

func firstTraceIncoming(frames []firstTraceFrame, addr string, parent *FirstActivityEvent, row ledgerHistoryRow) (*FirstActivityEvent, error) {
	slices.SortFunc(frames, func(a, b firstTraceFrame) int { return slices.Compare(a.TraceAddress, b.TraceAddress) })
	if len(frames) == 0 || frames[0].TraceAddress == nil || len(frames[0].TraceAddress) != 0 {
		return nil, errors.New("missing trace root")
	}
	reverted := map[string]bool{}
	var first *FirstActivityEvent
	matched := false
	for i, f := range frames {
		if f.TraceAddress == nil || !strings.EqualFold(f.TransactionHash, parent.TxID) || !validIndexedHash(f.BlockHash) ||
			!strings.EqualFold(f.BlockHash, parent.blockHash) {
			return nil, errors.New("invalid transaction trace identity")
		}
		if i == 0 {
			reverted[""] = f.Error != ""
			continue
		}
		path := ""
		parentPath := ""
		for _, v := range f.TraceAddress {
			if v < 0 {
				return nil, errors.New("invalid trace position")
			}
			parentPath = path
			path += "/" + strconv.Itoa(v)
		}
		failed, ok := reverted[parentPath]
		if !ok {
			return nil, errors.New("missing parent trace")
		}
		if _, dup := reverted[path]; dup {
			return nil, errors.New("duplicate trace position")
		}
		reverted[path] = failed || f.Error != ""
		from, to, raw := f.Action.From, f.Action.To, f.Action.Value
		switch strings.ToLower(f.Type) {
		case "call":
			if strings.ToLower(f.Action.CallType) != "call" {
				continue
			}
		case "create", "create2":
			to = f.Result.Address
		case "suicide", "selfdestruct":
			from, to, raw = f.Action.Address, f.Action.RefundAddress, f.Action.Balance
		default:
			continue
		}
		from, to = CanonicalAddress(from), CanonicalAddress(to)
		if to != addr || from == addr {
			continue
		}
		v, ok := parseFirstQuantity(raw)
		if !ok || !reEVM.MatchString(from) {
			return nil, errors.New("invalid internal transfer amount or source")
		}
		if v.Sign() == 0 {
			continue
		}
		if from == CanonicalAddress(row.From) && v.String() == row.Value {
			matched = true
		}
		if reverted[path] || first != nil {
			continue
		}
		move := parent.Transfer
		move.From, move.To, move.AmountExact = from, to, decimalUnits(v.String(), 18)
		move.Amount, _ = strconv.ParseFloat(move.AmountExact, 64)
		// A full preorder trace includes the root at index zero (Blockscout convention).
		move.EventID = fmt.Sprintf("trace:%d", i)
		first = &FirstActivityEvent{Transfer: move, Kind: "internal", Status: "success", Block: parent.Block, TxIndex: parent.TxIndex}
	}
	if !matched {
		return nil, errors.New("account entry has no matching internal frame")
	}
	return first, nil
}

// Arbitrum retryable refunds can be indexed even when public Nitro nodes no
// longer serve their execution state. Match the index row against the complete
// native trace ledger from an independent index, including its debit and credit.
type firstTraceLedger struct {
	Context struct{ Code int }
	Data    struct {
		Transaction struct {
			Block             int64
			Transaction, Time string
			Events            map[string]int
		}
		Events map[string][]struct {
			SortKey                   *int64 `json:"sort_key"`
			Address, Currency, Effect string
			Failed                    *bool
		}
	}
}

const arbitrumTraceModule = "arbitrum-one-trace"

func arbitrumTraceFunding(ctx context.Context, addr string, row ledgerHistoryRow, parent *FirstActivityEvent) (*FirstActivityEvent, error) {
	var reply firstTraceLedger
	path := fmt.Sprintf("/arbitrum-one/transaction/%s?data=transaction,events&from=%s&limit=%d&page=0", parent.TxID, arbitrumTraceModule, threeXplPageSize)
	if err := threeXplGet(ctx, path, &reply); err != nil {
		return nil, err
	}
	return reply.funding(addr, row, parent)
}

func (reply firstTraceLedger) funding(addr string, row ledgerHistoryRow, parent *FirstActivityEvent) (*FirstActivityEvent, error) {
	const module = arbitrumTraceModule
	tx := reply.Data.Transaction
	events := reply.Data.Events[module]
	stamp, err := time.Parse(time.RFC3339Nano, tx.Time)
	count, hasCount := tx.Events[module]
	if err != nil || stamp.Unix() != parent.Timestamp || reply.Context.Code != 200 || tx.Block != parent.Block || !strings.EqualFold(tx.Transaction, parent.TxID) ||
		!hasCount || count == 0 || len(events) != count || count > threeXplPageSize || count%2 != 0 {
		return nil, errors.New("incomplete or mismatched Arbitrum trace ledger")
	}
	for i := 0; i < count; i += 2 {
		debit, credit := events[i], events[i+1]
		if debit.SortKey == nil || credit.SortKey == nil || *debit.SortKey < 0 || *credit.SortKey != *debit.SortKey+1 ||
			(i > 0 && *debit.SortKey <= *events[i-1].SortKey) || debit.Failed == nil || credit.Failed == nil || *debit.Failed != *credit.Failed ||
			debit.Currency != "ethereum" || credit.Currency != "ethereum" || !strings.HasPrefix(debit.Effect, "-") || !strings.HasPrefix(credit.Effect, "+") || debit.Effect[1:] != credit.Effect[1:] {
			return nil, errors.New("unpaired Arbitrum trace accounting events")
		}
	}
	for i := 0; i < count; i += 2 {
		debit, credit := events[i], events[i+1]
		if *debit.Failed || CanonicalAddress(credit.Address) != addr || CanonicalAddress(debit.Address) != CanonicalAddress(row.From) || credit.Effect[1:] != row.Value {
			continue
		}
		move := parent.Transfer
		move.From, move.To = CanonicalAddress(debit.Address), addr
		move.AmountExact = decimalUnits(row.Value, 18)
		move.Amount, _ = strconv.ParseFloat(move.AmountExact, 64)
		move.EventID = fmt.Sprintf("3xpl:%s:%d", module, *credit.SortKey)
		return &FirstActivityEvent{Transfer: move, Block: parent.Block, TxIndex: parent.TxIndex, Kind: "internal", Status: "success", Verification: "3xpl / arbitrum-one-trace + RPC"}, nil
	}
	return nil, errors.New("index candidate has no matching successful debit and credit")
}
