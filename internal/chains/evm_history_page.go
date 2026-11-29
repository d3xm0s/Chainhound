package chains

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/d3xm0s/chainhound/internal/chainreg"
)

// ERC-20 account rows require a second lookup to identify their receipt log.
// Native rows carry the transaction identity and status in the account response.
func historyPageSize(action string) int {
	if action == "txlistinternal" {
		return 6 // each distinct transaction needs its complete trace
	}
	if action == "txlist" {
		return 500
	}
	return 50
}

// EVMHistoryPage describes one verified slice of a single feed at a fixed finalized block.
type EVMHistoryPage struct {
	Head        uint64     `json:"head"`
	Provider    string     `json:"provider"`
	Transfers   []Transfer `json:"transfers"`
	Next        string     `json:"next_cursor,omitempty"`
	Done        bool       `json:"done"`
	OldestBlock uint64     `json:"oldest_block"`
	RowsRead    int        `json:"rows_read"`
}

type ledgerHistoryPosition struct {
	high      int64
	page      int // explorer page within one dense block
	skip      int
	blockHash string // canonical block being resumed directly from Polygon RPC
	nextTx    int    // inclusive transaction index in that block, descending
}

func (p ledgerHistoryPosition) encode(scope string) string {
	raw := fmt.Sprintf("%s/%d/%d/%d", scope, p.high, p.page, p.skip)
	if p.blockHash != "" {
		raw = fmt.Sprintf("%s/%d/tx/%s/%d", scope, p.high, p.blockHash, p.nextTx)
	}
	return base64.RawURLEncoding.EncodeToString([]byte(raw))
}

func historyScope(chain, addr, feed string, head uint64) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(fmt.Sprintf("%s/%s/%s/%d", chain, addr, feed, head))))[:24]
}

func historyPosition(cursor, scope string, head int64, size int) (ledgerHistoryPosition, error) {
	if cursor == "" {
		return ledgerHistoryPosition{high: head}, nil
	}
	var p ledgerHistoryPosition
	raw, err := base64.RawURLEncoding.DecodeString(cursor)
	if err != nil || len(raw) > 150 {
		return p, fmt.Errorf("invalid history cursor")
	}
	fields := strings.Split(string(raw), "/")
	if (len(fields) != 4 && len(fields) != 5) || fields[0] != scope {
		return p, fmt.Errorf("history cursor belongs to a different scope")
	}
	var e1, e2, e3 error
	p.high, e1 = strconv.ParseInt(fields[1], 10, 64)
	if e1 != nil || p.high < 0 || p.high > head {
		return p, fmt.Errorf("invalid history cursor height")
	}
	if len(fields) == 5 {
		p.blockHash = fields[3]
		p.nextTx, e2 = strconv.Atoi(fields[4])
		if fields[2] != "tx" || !validIndexedHash(p.blockHash) || e2 != nil || p.nextTx < 0 || p.encode(scope) != cursor {
			return p, fmt.Errorf("invalid history block position")
		}
		return p, nil
	}
	p.page, e2 = strconv.Atoi(fields[2])
	p.skip, e3 = strconv.Atoi(fields[3])
	if e2 != nil || e3 != nil || p.page < 0 || p.page > 10000/size || p.skip < 0 || p.skip >= size || (p.page == 0 && p.skip != 0) || p.encode(scope) != cursor {
		return p, fmt.Errorf("invalid history cursor position")
	}
	return p, nil
}

// ReadEVMHistoryPage reads earlier native or ERC-20 activity, ending at genesis.
// A failed page retains the snapshot head and can be retried with its input cursor.
func ReadEVMHistoryPage(ctx context.Context, chain, address, feed, cursor string, head uint64) (EVMHistoryPage, error) {
	out := EVMHistoryPage{Head: head, Provider: ledgerHistoryProvider}
	addr := CanonicalAddress(address)
	action := map[string]string{"native": "txlist", "erc20": "tokentx"}[feed]
	if action == "" || !reEVM.MatchString(addr) || len(cursor) > 200 {
		return out, fmt.Errorf("invalid history feed, address or cursor")
	}
	var network evmNetwork
	for _, n := range NewEVM().Networks {
		if n.Name == chain {
			network = n
			break
		}
	}
	if network.ChainID == 0 {
		return out, fmt.Errorf("unsupported history network %q", chain)
	}
	if cursor != "" && head == 0 {
		return out, fmt.Errorf("history cursor requires its snapshot head")
	}
	reg, _ := chainreg.ByKey(chain)
	endpoints := historyRPCEndpoints(network.RPC, network.HistoryRPC, reg.RPC)
	if len(endpoints) == 0 {
		return out, fmt.Errorf("missing finalized RPC for %s", chain)
	}
	ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	var rows []ledgerHistoryRow
	var next *ledgerHistoryPosition
	var lastErr error
	var snapshotHash string
	for _, endpoint := range endpoints {
		if err := ctx.Err(); err != nil {
			return out, err
		}
		// Pin finality, anchor lookup, and receipt verification to the same
		// chain-checked endpoint. A retry keeps the first snapshot height.
		network.RPC, network.HistoryRPC = endpoint, endpoint
		probe, stop := context.WithTimeout(ctx, 6*time.Second)
		finalized, headHash, err := finalizedRPCHead(probe, network)
		stop()
		if err != nil {
			lastErr = err
			continue
		}
		if out.Head == 0 {
			out.Head = uint64(finalized)
		} else if out.Head > uint64(finalized) {
			lastErr = fmt.Errorf("block %d exceeds finalized head %d", out.Head, finalized)
			continue
		}
		if uint64(finalized) > out.Head {
			probe, stop = context.WithTimeout(ctx, 5*time.Second)
			block, err := indexedRPC(probe, network).block(out.Head, false)
			stop()
			if err != nil {
				lastErr = err
				continue
			}
			headHash = block.Hash
		}
		if !validIndexedHash(headHash) || (snapshotHash != "" && !strings.EqualFold(headHash, snapshotHash)) {
			lastErr = fmt.Errorf("RPC disagrees on snapshot block %d", out.Head)
			continue
		}
		snapshotHash = headHash
		scope := historyScope(chain, addr, feed, out.Head)
		p, err := historyPosition(cursor, scope, int64(out.Head), historyPageSize(action))
		if err != nil {
			return out, err
		}
		if chain == "polygon" && p.page == 0 {
			page, err := readPolygonHistoryPage(ctx, network, addr, feed, action, scope, out.Head, snapshotHash, p)
			if err == nil {
				return page, nil
			}
			lastErr = err
			continue
		}
		if p.blockHash != "" {
			return out, fmt.Errorf("invalid history block cursor for %s", chain)
		}
		probe, stop = context.WithTimeout(ctx, 8*time.Second)
		anchor, err := ledgerHistoryAnchor(probe, network, p.high)
		stop()
		if err != nil {
			lastErr = err
			continue
		}
		if anchor != p.high {
			if p.page != 0 || !network.Portal {
				return out, fmt.Errorf("address index has only verified block %d of requested %d", anchor, p.high)
			}
			events, provider, err := verifiedHistorySuffix(ctx, network, addr, feed, anchor+1, p.high)
			if err != nil {
				lastErr = fmt.Errorf("could not verify blocks %d-%d: %w", anchor+1, p.high, err)
				continue
			}
			out.Provider = provider
			out.RowsRead = len(events)
			out.Transfers = sortedLedgerRows(events)
			out.Next = (ledgerHistoryPosition{high: anchor}).encode(scope)
			out.OldestBlock = uint64(anchor)
			return out, nil
		}
		if rows == nil {
			rows, next, err = fullLedgerRows(ctx, network, addr, action, p)
			if err != nil {
				return out, err
			}
		}
		transfers, _, err := verifiedLedgerTransfers(ctx, rows, addr, network, action)
		if err != nil {
			lastErr = err
			continue
		}
		return ledgerTransferPage(out.Head, scope, transfers, len(rows), next), nil
	}
	return out, lastErr
}

func ledgerTransferPage(head uint64, scope string, transfers []Transfer, count int, next *ledgerHistoryPosition) EVMHistoryPage {
	out := EVMHistoryPage{Head: head, Provider: ledgerHistoryProvider, Transfers: transfers, RowsRead: count, Done: next == nil}
	if next != nil {
		out.Next, out.OldestBlock = next.encode(scope), uint64(next.high)
	}
	return out
}

func readPolygonHistoryPage(ctx context.Context, n evmNetwork, addr, feed, action, scope string, head uint64, headHash string, p ledgerHistoryPosition) (EVMHistoryPage, error) {
	readBlocks := func(from ledgerHistoryPosition, low int64) (EVMHistoryPage, error) {
		return polygonSuffixPage(ctx, n, addr, feed, scope, head, headHash, from, low)
	}
	// An explorer catching up between requests must not replay a half-read block.
	if p.blockHash != "" {
		return readBlocks(p, p.high)
	}
	probe, stop := context.WithTimeout(ctx, 6*time.Second)
	anchor, err := ledgerHistoryAnchor(probe, n, p.high)
	stop()
	if err != nil {
		return readBlocks(p, p.high)
	}
	if anchor < p.high {
		return readBlocks(p, anchor+1)
	}
	read, cancel := context.WithTimeout(ctx, 10*time.Second)
	rows, next, err := fullLedgerRows(read, n, addr, action, p)
	cancel()
	if err != nil {
		return readBlocks(p, p.high)
	}
	if next != nil && next.page > 0 {
		// A single block fills an explorer page. Scan it by canonical transaction
		// position so both feeds can resume even if the explorer becomes unavailable.
		p = ledgerHistoryPosition{high: next.high}
		return readBlocks(p, p.high)
	}
	read, cancel = context.WithTimeout(ctx, 12*time.Second)
	transfers, completeRows, err := verifiedLedgerTransfers(read, rows, addr, n, action)
	cancel()
	if err == nil {
		if feed == "native" && next != nil && len(transfers) == 0 {
			if floor, ok := polygonEmptyNativeFloor(ctx, n, addr, p.high, rows); ok && floor <= next.high {
				next = nil
				if floor > 0 {
					next = &ledgerHistoryPosition{high: floor - 1}
				}
			}
		}
		return ledgerTransferPage(head, scope, transfers, len(rows), next), nil
	}
	// Discard only the unfinished block. Newer complete blocks, including
	// empty calls, can already be committed and never need to be fetched again.
	height, _ := strconv.ParseInt(rows[completeRows].BlockNumber, 10, 64)
	if height < p.high {
		return ledgerTransferPage(head, scope, transfers, completeRows, &ledgerHistoryPosition{high: height}), nil
	}
	return readBlocks(p, p.high)
}

// Descend over the unindexed tip. A response commits only a contiguous prefix
// in display order, including verified transactions that had no matching event.
func polygonSuffixPage(ctx context.Context, n evmNetwork, addr, feed, scope string, head uint64, headHash string, p ledgerHistoryPosition, low int64) (EVMHistoryPage, error) {
	out := EVMHistoryPage{Head: head, Provider: "Polygon RPC"}
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	rpc := indexedRPC(ctx, n)
	start := p.high
	for height := start; height >= low && start-height < 8; height-- {
		hash := ""
		var remaining *int
		if height == start && p.blockHash != "" {
			hash, remaining = p.blockHash, &p.nextTx
		}
		if uint64(height) == head {
			if hash != "" && !strings.EqualFold(hash, headHash) {
				return out, fmt.Errorf("RPC disagrees with saved Polygon block %d", height)
			}
			hash = headHash
		}
		events, nextTx, blockHash, err := readPolygonHistoryBlock(ctx, rpc, n, addr, feed, height, hash, remaining)
		if err != nil && blockHash == "" {
			if height == start {
				return out, fmt.Errorf("could not verify Polygon block %d: %w", height, err)
			}
			// The next cursor already points at this unread block.
			break
		}
		out.Transfers = append(out.Transfers, events...)
		out.RowsRead += len(events)
		out.OldestBlock = uint64(height)
		if nextTx >= 0 {
			out.Next = (ledgerHistoryPosition{high: height, blockHash: blockHash, nextTx: nextTx}).encode(scope)
			break
		}
		if height == 0 {
			out.Done = true
			out.Next = ""
			break
		}
		out.Next = (ledgerHistoryPosition{high: height - 1}).encode(scope)
	}
	return out, nil
}

func verifiedLedgerTransfers(ctx context.Context, rows []ledgerHistoryRow, addr string, n evmNetwork, action string) ([]Transfer, int, error) {
	rpc := indexedRPC(ctx, n)
	seen := map[string]bool{}
	var events []positionedTransfer
	var blockStart, eventStart int
	for i, row := range rows {
		if i > 0 && rows[i-1].BlockNumber != row.BlockNumber {
			blockStart, eventStart = i, len(events)
		}
		height, _ := strconv.ParseInt(row.BlockNumber, 10, 64) // validated by ledgerHistoryPageRows
		// The receipt and its log-index fallback share a deadline per row so
		// a stalled read leaves time for another endpoint within the page budget.
		readCtx, cancel := context.WithTimeout(ctx, 6*time.Second)
		rpc.ctx = readCtx
		event, found, err := row.transfer(addr, n, action, height, rpc, seen)
		cancel()
		if err != nil {
			return sortedLedgerRows(events[:eventStart]), blockStart, err
		}
		if found {
			events = append(events, event)
		}
	}
	return sortedLedgerRows(events), len(rows), nil
}

// Some explorers trail finality. Commit the suffix only after every block is
// accounted for by a range index, then resume older address pages at its anchor.
func verifiedHistorySuffix(ctx context.Context, n evmNetwork, addr, feed string, lo, hi int64) ([]positionedTransfer, string, error) {
	var coverage Coverage
	reserves := indexedReserves(n)
	rpc := indexedRPC(ctx, n)
	cache := map[string]portalToken{}
	var providers []string
	var events []positionedTransfer
	for first := lo; first <= hi; {
		rows, last, err := readReservePage(ctx, addr, n, first, hi, &reserves, &coverage)
		if err != nil {
			rows, last, err = portalPage(ctx, portalOrigin+portalDatasets[n.Name], addr, n, first, hi, true)
			if err != nil {
				return nil, "", err
			}
			providers = append(providers, "SQD")
		}
		if last < first || last > hi {
			return nil, "", fmt.Errorf("unexpected completion boundary %d", last)
		}
		for _, event := range rows {
			if (event.transfer.AssetID == "native") != (feed == "native") {
				continue
			}
			t, err := portalTransferAmount(event, rpc, n, addr, cache, &coverage)
			if err != nil {
				return nil, "", err
			}
			events = append(events, positionedTransfer{t, event.block, int64(event.index), int64(event.log)})
		}
		first = last + 1
	}
	for _, fill := range coverage.Backfilled {
		if !slices.Contains(providers, fill.Provider) {
			providers = append(providers, fill.Provider)
		}
	}
	return events, strings.Join(providers, " / "), nil
}

// Normal windows end on a block boundary. Move the upper bound down instead
// of increasing a global page number past the explorer's 10,000-row ceiling.
func fullLedgerRows(ctx context.Context, n evmNetwork, addr, action string, p ledgerHistoryPosition) ([]ledgerHistoryRow, *ledgerHistoryPosition, error) {
	if p.page > 0 {
		return denseLedgerRows(ctx, n, addr, action, p, nil)
	}
	rows, size, err := ledgerFirstPage(ctx, n, addr, action, p.high, historyPageSize(action))
	if err != nil || len(rows) < size {
		return rows, nil, err
	}
	last := rows[len(rows)-1].BlockNumber
	high, _ := strconv.ParseInt(last, 10, 64)
	for i, row := range rows {
		if row.BlockNumber == last {
			if i > 0 {
				return rows[:i], &ledgerHistoryPosition{high: high}, nil
			}
			if size != historyPageSize(action) {
				rows = nil // the single-block continuation uses its original page size
			}
			return denseLedgerRows(ctx, n, addr, action, ledgerHistoryPosition{high: high, page: 1}, rows)
		}
	}
	return nil, nil, fmt.Errorf("invalid history block boundary")
}

// In a busy block an ERC-20 transaction may span two explorer pages. Return
// complete transaction groups so identical logs can be matched to distinct IDs.
func denseLedgerRows(ctx context.Context, n evmNetwork, addr, action string, p ledgerHistoryPosition, rows []ledgerHistoryRow) ([]ledgerHistoryRow, *ledgerHistoryPosition, error) {
	var buffered []ledgerHistoryRow
	size := historyPageSize(action)
	for ; p.page <= 10000/size; p.page++ {
		if rows == nil {
			var err error
			rows, err = ledgerHistoryPageRows(ctx, n, addr, action, p.high, p.high, size, p.page)
			if err != nil {
				return nil, nil, err
			}
		}
		if p.skip > len(rows) || (p.skip != 0 && p.skip == len(rows)) {
			return nil, nil, fmt.Errorf("dense block pagination changed at %d", p.high)
		}
		if len(rows) < size {
			buffered = append(buffered, rows[p.skip:]...)
			if p.high == 0 {
				return buffered, nil, nil
			}
			return buffered, &ledgerHistoryPosition{high: p.high - 1}, nil
		}
		// Stop before the last transaction, which can continue on the next
		// provider page. All earlier groups already have a known boundary.
		cut := len(rows) - 1
		for cut > p.skip && rows[cut-1].Hash == rows[cut].Hash {
			cut--
		}
		if cut > p.skip || (len(buffered) > 0 && buffered[len(buffered)-1].Hash != rows[cut].Hash) {
			buffered = append(buffered, rows[p.skip:cut]...)
			p.skip = cut
			return buffered, &p, nil
		}
		buffered = append(buffered, rows[p.skip:]...)
		p.skip = 0
		rows = nil
	}
	return nil, nil, fmt.Errorf("block %d exceeds the explorer's single-block pagination limit", p.high)
}
