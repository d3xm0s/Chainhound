package chains

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"math/big"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/d3xm0s/chainhound/internal/quantity"
	"github.com/d3xm0s/chainhound/internal/safe"
)

const ledgerScanOrigin = "https://proxyetherscan.api.live.ledger.com/v2/api/"
const ledgerHistoryProvider = "Ledger / Etherscan"

type ledgerScanReply struct {
	Status  string
	Message string
	Result  json.RawMessage
}

// Ledger Live routes these Etherscan-compatible APIs by EIP-155 chain ID.
func ledgerScanQuery(ctx context.Context, network evmNetwork, params url.Values) (ledgerScanReply, error) {
	var reply ledgerScanReply
	endpoint := ledgerScanOrigin + strconv.FormatUint(network.ChainID, 10) + "?" + params.Encode()
	err := getIndexedJSON(ctx, endpoint, &reply)
	return reply, err
}

// Verify a block in the explorer's index against an independent finalized chain.
// Near the tip the explorer can lag. Only the suffix after this anchor needs a block scan.
func ledgerHistoryAnchor(ctx context.Context, network evmNetwork, head int64) (int64, error) {
	rpc := indexedRPC(ctx, network)
	if err := rpc.checkChain(network.ChainID); err != nil {
		return 0, err
	}
	var lastErr error
	for _, distance := range []int64{0, 256, 4096} {
		height := max(int64(0), head-distance)
		reply, err := ledgerScanQuery(ctx, network, url.Values{"module": {"block"}, "action": {"getblockreward"}, "blockno": {strconv.FormatInt(height, 10)}})
		if err != nil {
			return 0, err
		}
		if reply.Status != "1" || reply.Message != "OK" {
			lastErr = fmt.Errorf("address index has no verified block at %d", height)
			if !strings.EqualFold(reply.Message, "No record found") || height == 0 {
				break
			}
			continue
		}
		var anchor struct{ BlockNumber, TimeStamp string }
		if err := json.Unmarshal(reply.Result, &anchor); err != nil || anchor.BlockNumber != strconv.FormatInt(height, 10) {
			return 0, fmt.Errorf("invalid indexed block %d", height)
		}
		b, err := rpc.block(uint64(height), false)
		if err != nil {
			return 0, err
		}
		ts, err := strconv.ParseInt(b.Timestamp, 0, 64)
		if err != nil || !validIndexedHash(b.Hash) || anchor.TimeStamp != strconv.FormatInt(ts, 10) {
			return 0, fmt.Errorf("address index and RPC disagree on block %d", height)
		}
		return height, nil
	}
	return 0, lastErr
}

type ledgerHistoryRow struct {
	BlockNumber, BlockHash, TimeStamp, TransactionIndex string
	Hash, From, To, Value, IsError                      string
	ReceiptStatus                                       string `json:"txreceipt_status"`
	ContractAddress, TokenDecimal, TokenSymbol          string
	Type, ErrCode                                       string
}

type positionedTransfer struct {
	t                        Transfer
	block, txIndex, logIndex int64
}

func sortedLedgerRows(in []positionedTransfer) []Transfer {
	sort.SliceStable(in, func(i, j int) bool {
		a, b := in[i], in[j]
		if a.block != b.block {
			return a.block > b.block
		}
		if a.txIndex != b.txIndex {
			return a.txIndex > b.txIndex
		}
		return a.logIndex > b.logIndex
	})
	out := make([]Transfer, 0, len(in))
	for _, r := range in {
		out = append(out, r.t)
	}
	return out
}

func ledgerAddressHistory(ctx context.Context, addr string, network evmNetwork, head int64, limit int) ([]Transfer, int64, error) {
	anchor, err := ledgerHistoryAnchor(ctx, network, head)
	if err != nil {
		return nil, 0, err
	}
	out, err := ledgerCombinedSample(ctx, addr, network, anchor, limit)
	rows := sortedLedgerRows(out)
	return rows[:min(len(rows), limit)], anchor, err
}

func ledgerHistoryPageRows(ctx context.Context, network evmNetwork, addr, action string, lo, hi int64, size, page int) ([]ledgerHistoryRow, error) {
	q := url.Values{"module": {"account"}, "action": {action}, "address": {addr}, "sort": {"desc"}, "startblock": {strconv.FormatInt(lo, 10)}, "endblock": {strconv.FormatInt(hi, 10)}, "offset": {strconv.Itoa(size)}, "page": {strconv.Itoa(page)}}
	reply, err := ledgerScanQuery(ctx, network, q)
	if err != nil {
		return nil, err
	}
	var rows []ledgerHistoryRow
	if err := json.Unmarshal(reply.Result, &rows); err != nil || rows == nil || len(rows) > size {
		return nil, fmt.Errorf("%s returned an invalid address page", action)
	}
	if !(reply.Status == "1" && reply.Message == "OK") && !(reply.Status == "0" && strings.EqualFold(reply.Message, "No transactions found") && len(rows) == 0) {
		return nil, fmt.Errorf("%s index rejected the request", action)
	}
	oldest := hi
	for _, row := range rows {
		h, e := strconv.ParseInt(row.BlockNumber, 10, 64)
		// Internal rows omit the block hash. Their transfers are matched against
		// the independently verified parent transaction and full trace.
		validBlock := validIndexedHash(row.BlockHash) || (action == "txlistinternal" && row.BlockHash == "")
		if e != nil || h < lo || h > oldest || !validBlock || !validIndexedHash(row.Hash) {
			return nil, fmt.Errorf("invalid %s transaction order or block identity", action)
		}
		oldest = h
	}
	return rows, nil
}

type ledgerWindow struct {
	action string
	rows   []ledgerHistoryRow
	cutoff int64 // oldest block on a full provider page, or -1 if exhausted
	err    error
}

// The native index repeats full calldata on every account row. Large batches
// can exceed the capped JSON reader. Retry the same window with fewer rows.
func ledgerFirstPage(ctx context.Context, n evmNetwork, addr, action string, top int64, size int) ([]ledgerHistoryRow, int, error) {
	for {
		rows, err := ledgerHistoryPageRows(ctx, n, addr, action, 0, top, size, 1)
		if !errors.Is(err, io.ErrUnexpectedEOF) || size == 1 {
			return rows, size, err
		}
		size = max(1, size/2)
	}
}

// A sample ranks native and token movements together. Once both feeds cover
// the newest N movements, older contract calls cannot change the result.
func ledgerCombinedSample(ctx context.Context, addr string, n evmNetwork, high int64, limit int) ([]positionedTransfer, error) {
	rpc := indexedRPC(ctx, n)
	seen := map[string]bool{}
	var out []positionedTransfer
	collect := func(action string, rows []ledgerHistoryRow, low int64) error {
		for _, row := range rows {
			h, _ := strconv.ParseInt(row.BlockNumber, 10, 64)
			if h < low {
				break
			}
			event, ok, err := row.transfer(addr, n, action, h, rpc, seen)
			if err != nil {
				return err
			}
			if ok {
				out = append(out, event)
			}
		}
		return nil
	}
	for high >= 0 {
		results := make(chan ledgerWindow, 2)
		for _, action := range []string{"txlist", "tokentx"} {
			go func(action string, top int64) {
				defer safe.Recover(func(f error) { results <- ledgerWindow{action, nil, -1, f} })
				size := min(100, max(25, limit))
				rows, size, err := ledgerFirstPage(ctx, n, addr, action, top, size)
				cutoff := int64(-1)
				if len(rows) == size {
					cutoff, _ = strconv.ParseInt(rows[size-1].BlockNumber, 10, 64)
				}
				results <- ledgerWindow{action, rows, cutoff, err}
			}(action, high)
		}
		windows := []ledgerWindow{<-results, <-results}
		low := max(windows[0].cutoff, windows[1].cutoff)
		var fetchErr error
		for _, w := range windows {
			if w.err != nil {
				fetchErr = errors.Join(fetchErr, w.err)
				continue
			}
			if err := collect(w.action, w.rows, low+1); err != nil {
				fetchErr = errors.Join(fetchErr, err)
			}
		}
		if fetchErr != nil {
			return out, fetchErr
		}
		if low < 0 || len(out) >= limit {
			return out, nil
		}
		for _, w := range windows {
			if w.cutoff == low {
				if err := ledgerExactBlock(ctx, n, addr, w.action, low, rpc, collect); err != nil {
					return out, err
				}
				continue
			}
			// The other feed's page extends past this block, so it already
			// contains all rows at this boundary.
			for i, row := range w.rows {
				block, _ := strconv.ParseInt(row.BlockNumber, 10, 64)
				if block == low {
					if err := collect(w.action, w.rows[i:], low); err != nil {
						return out, err
					}
					break
				}
			}
		}
		if len(out) >= limit {
			return out, nil
		}
		high = low - 1
	}
	return out, nil
}

// Dense airdrops can emit thousands of distinct logs within one block. Read
// all rows at that height before ranking them by canonical receipt log index.
func ledgerExactBlock(ctx context.Context, n evmNetwork, addr, action string, block int64, rpc *evmRPC, collect func(string, []ledgerHistoryRow, int64) error) error {
	const size = 500
	var previous []ledgerHistoryRow
	for page := 1; page <= 10000/size; page++ {
		rows, err := ledgerHistoryPageRows(ctx, n, addr, action, block, block, size, page)
		if err != nil {
			return err
		}
		if len(previous) > 0 && slices.Equal(previous, rows) {
			return fmt.Errorf("%s repeated page in block %d", action, block)
		}
		if page == 1 && len(rows) == size && action == "tokentx" {
			// Seed the receipt cache with one RPC call. Individual receipts
			// remain the fallback when this method is unavailable on a node.
			var receipts []evmRPCReceipt
			if rpc.call("eth_getBlockReceipts", []any{fmt.Sprintf("0x%x", block)}, &receipts) == nil {
				for _, receipt := range receipts {
					if receipt.BlockHash == rows[0].BlockHash && validIndexedHash(receipt.Hash) && receipt.Logs != nil {
						rpc.receipts[receipt.Hash] = receipt
					}
				}
			}
		}
		if err = collect(action, rows, block); err != nil {
			return err
		}
		if len(rows) < size {
			return nil
		}
		previous = rows
	}
	return fmt.Errorf("%s exact block %d exceeds explorer pagination window", action, block)
}

func (r *ledgerHistoryRow) transfer(addr string, network evmNetwork, action string, height int64, rpc *evmRPC, seen map[string]bool) (positionedTransfer, bool, error) {
	var event positionedTransfer
	from, to := CanonicalAddress(r.From), CanonicalAddress(r.To)
	if action == "txlist" && to == "" {
		to = CanonicalAddress(r.ContractAddress)
	}
	if !reEVM.MatchString(from) || (to != "" && !reEVM.MatchString(to)) || (from != addr && to != addr) {
		return event, false, fmt.Errorf("%s returned an unrelated address", action)
	}
	value, ok := quantity.Uint256(r.Value, 10)
	if !ok || value.Sign() < 0 || value.BitLen() > 256 {
		return event, false, fmt.Errorf("invalid indexed amount")
	}
	if value.Sign() == 0 {
		return event, false, nil
	}
	ts, timeErr := strconv.ParseInt(r.TimeStamp, 10, 64)
	ti, idxErr := strconv.ParseInt(r.TransactionIndex, 10, 32)
	if timeErr != nil || ts <= 0 || idxErr != nil || ti < 0 {
		return event, false, fmt.Errorf("invalid indexed timestamp or transaction position")
	}
	t := Transfer{TxID: r.Hash, Chain: network.Name, From: from, To: to, Timestamp: ts, AssetID: "native", Asset: network.Native, EventID: "native"}
	decimals := 18
	logIndex := int64(-1)
	if action == "txlist" {
		if r.IsError == "1" || r.ReceiptStatus == "0" {
			return event, false, nil
		}
		if r.IsError != "0" && r.ReceiptStatus != "1" {
			return event, false, fmt.Errorf("missing native transaction status")
		}
	} else {
		var err error
		if to == "" {
			return event, false, fmt.Errorf("missing ERC-20 recipient")
		}
		decimals, err = strconv.Atoi(r.TokenDecimal)
		t.AssetID = CanonicalAddress(r.ContractAddress)
		if err != nil || decimals < 0 || decimals > 255 || !reEVM.MatchString(t.AssetID) {
			return event, false, fmt.Errorf("invalid indexed token metadata")
		}
		t.Asset = r.TokenSymbol
		if t.Asset == "" {
			t.Asset = "TOKEN"
		}
		// The account index omits logIndex. Anchor repeated transfers to distinct
		// receipt logs even when two events share amount, participants and asset.
		logIndex, err = r.receiptLog(rpc, network, &t, height, value, seen)
		if err != nil {
			return event, false, err
		}
		t.EventID = "log:" + strconv.FormatInt(logIndex, 10)
	}
	if to == "" {
		return event, false, fmt.Errorf("missing recipient of successful indexed transfer")
	}
	key := r.Hash + "|" + t.EventID
	if seen[key] {
		return event, false, fmt.Errorf("duplicate %s event", action)
	}
	seen[key] = true
	t.AmountExact = decimalUnits(r.Value, decimals)
	t.Amount, _ = strconv.ParseFloat(t.AmountExact, 64)
	if math.IsInf(t.Amount, 0) || math.IsNaN(t.Amount) {
		return event, false, fmt.Errorf("invalid indexed token units")
	}
	return positionedTransfer{t, height, ti, logIndex}, true, nil
}

func (r *ledgerHistoryRow) receiptLog(rpc *evmRPC, network evmNetwork, t *Transfer, height int64, value *big.Int, seen map[string]bool) (int64, error) {
	from, to := "0x"+strings.Repeat("0", 24)+t.From[2:], "0x"+strings.Repeat("0", 24)+t.To[2:]
	rc, err := rpc.receipt(r.Hash, r.BlockHash)
	logs := rc.Logs
	if err != nil {
		// Some public RPCs prune historical receipts. The block log index
		// still provides the same canonical event identity for that transaction.
		query := url.Values{
			"module": {"logs"}, "action": {"getLogs"}, "address": {t.AssetID},
			"fromBlock": {r.BlockNumber}, "toBlock": {r.BlockNumber},
			"topic0": {portalTransferTopic}, "topic1": {from}, "topic2": {to},
			"topic0_1_opr": {"and"}, "topic1_2_opr": {"and"},
			"page": {"1"}, "offset": {"1000"},
		}
		reply, indexErr := ledgerScanQuery(rpc.ctx, network, query)
		if indexErr != nil || reply.Status != "1" || reply.Message != "OK" || json.Unmarshal(reply.Result, &logs) != nil || len(logs) == 0 {
			return 0, fmt.Errorf("could not verify token logs after receipt error: %w", err)
		}
	} else if rc.Status != "0x1" {
		return 0, fmt.Errorf("failed transaction listed as an ERC-20 transfer")
	}
	for _, lg := range logs {
		if lg.Removed || lg.TxHash != r.Hash || lg.BlockHash != r.BlockHash || !strings.EqualFold(lg.Address, t.AssetID) || len(lg.Topics) != 3 || lg.Topics[0] != portalTransferTopic || !strings.EqualFold(lg.Topics[1], from) || !strings.EqualFold(lg.Topics[2], to) {
			continue
		}
		n, err := strconv.ParseInt(lg.BlockNumber, 0, 64)
		// Etherscan represents a zero log index as an empty hex quantity.
		if lg.LogIndex == "0x" {
			lg.LogIndex = "0x0"
		}
		i, idxErr := strconv.ParseInt(lg.LogIndex, 0, 32)
		raw, ok := portalQuantity(lg.Data)
		if err != nil || idxErr != nil || n != height || i < 0 || !ok || raw.Cmp(value) != 0 || len(lg.Data) != 66 {
			continue
		}
		if !seen[r.Hash+"|log:"+strconv.FormatInt(i, 10)] {
			return i, nil
		}
	}
	return 0, fmt.Errorf("address index has no matching ERC-20 receipt log for %s", r.Hash)
}

func mergeLedgerHistory(newer, older []Transfer, limit int) []Transfer {
	if len(older) == 0 {
		return newer
	}
	all := append(append([]Transfer(nil), newer...), older...)
	sort.SliceStable(all, func(i, j int) bool { return all[i].Timestamp > all[j].Timestamp })
	out := all[:0]
	seen := map[string]bool{}
	for _, t := range all {
		k := t.TxID + "|" + t.EventID
		if !seen[k] {
			out = append(out, t)
			seen[k] = true
		}
		if len(out) == limit {
			break
		}
	}
	return out
}
