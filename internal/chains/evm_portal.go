package chains

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/d3xm0s/chainhound/internal/keys"
)

const portalOrigin = "https://portal.sqd.dev/datasets/"
const portalTransferTopic = "0xddf252ad1be2c89b69c2b068fc378daa952ba7f163c4a11628f55a4df523b3ef"

var portalDatasets = map[string]string{
	"base": "base-mainnet", "polygon": "polygon-mainnet",
	"bsc": "binance-mainnet", "arbitrum": "arbitrum-one",
}

type portalBlock struct {
	Header       struct{ Number, Timestamp int64 }
	Transactions []portalTransaction
	Logs         []portalLog
}

type portalTransaction struct {
	Hash, From, To, Value string
	Status                *int
	TransactionIndex      int
}

type portalLog struct {
	TransactionHash, Address, Data string
	Topics                         []string
	LogIndex, TransactionIndex     int
}

type portalEvent struct {
	transfer   Transfer
	value      *big.Int
	block      int64
	index, log int
}

func portalQuantity(hex string) (*big.Int, bool) {
	if !strings.HasPrefix(hex, "0x") || len(hex) <= 2 || len(hex) > 66 {
		return nil, false
	}
	value, ok := new(big.Int).SetString(hex[2:], 16)
	return value, ok && value.Sign() > 0
}

func (b *portalBlock) events(addr string, network evmNetwork) []portalEvent {
	var events []portalEvent
	for _, tx := range b.Transactions {
		from, to := CanonicalAddress(tx.From), CanonicalAddress(tx.To)
		value, ok := portalQuantity(tx.Value)
		if !ok || tx.Status == nil || *tx.Status != 1 || (from != addr && to != addr) || !reEVM.MatchString(from) || !reEVM.MatchString(to) || tx.Hash == "" {
			continue
		}
		t := Transfer{Chain: network.Name, From: from, To: to, TxID: tx.Hash,
			Asset: network.Native, AssetID: "native", EventID: "native", Timestamp: b.Header.Timestamp}
		events = append(events, portalEvent{t, value, b.Header.Number, tx.TransactionIndex, -1})
	}
	for _, log := range b.Logs {
		// ERC-721 uses the same signature with a fourth topic and an empty data field.
		if len(log.Topics) != 3 || log.Topics[0] != portalTransferTopic || len(log.Data) != 66 ||
			len(log.Topics[1]) != 66 || len(log.Topics[2]) != 66 || !reEVM.MatchString(log.Address) || log.TransactionHash == "" {
			continue
		}
		from, to := "0x"+strings.ToLower(log.Topics[1][26:]), "0x"+strings.ToLower(log.Topics[2][26:])
		value, ok := portalQuantity(log.Data)
		if !ok || (from != addr && to != addr) || !reEVM.MatchString(from) || !reEVM.MatchString(to) ||
			!strings.HasPrefix(log.Topics[1], "0x000000000000000000000000") || !strings.HasPrefix(log.Topics[2], "0x000000000000000000000000") {
			continue
		}
		t := Transfer{Chain: network.Name, From: from, To: to, TxID: log.TransactionHash,
			AssetID: CanonicalAddress(log.Address), EventID: "log:" + strconv.Itoa(log.LogIndex), Timestamp: b.Header.Timestamp}
		events = append(events, portalEvent{t, value, b.Header.Number, log.TransactionIndex, log.LogIndex})
	}
	return events
}

type portalHTTPError int

func (status portalHTTPError) Error() string { return fmt.Sprintf("SQD returned HTTP %d", int(status)) }

func portalRequest(ctx context.Context, endpoint string, payload []byte, canNarrow, failover bool) (*http.Response, error) {
	method := http.MethodGet
	if payload != nil {
		method = http.MethodPost
	}
	for attempt := 0; ; attempt++ {
		req, err := http.NewRequestWithContext(ctx, method, endpoint, bytes.NewReader(payload))
		if err != nil {
			return nil, err
		}
		req.Header.Set("User-Agent", "Chainhound/1.0")
		req.Header.Set("Content-Type", "application/json")
		resp, err := httpClient.Do(req)
		if err != nil {
			return nil, err
		}
		if resp.StatusCode == http.StatusOK {
			return resp, nil
		}
		resp.Body.Close()
		status := resp.StatusCode
		transient := status == http.StatusTooManyRequests || status == http.StatusServiceUnavailable || status == 529
		if !transient {
			return nil, portalHTTPError(status)
		}
		delay := time.Second << attempt
		header := resp.Header.Get("Retry-After")
		if seconds, err := strconv.ParseUint(header, 10, 31); err == nil {
			delay = max(delay, time.Duration(seconds)*time.Second)
		} else if date, err := http.ParseTime(header); err == nil {
			delay = max(delay, time.Until(date))
		}
		if status == 529 && failover {
			return nil, &portalOverload{retryAt: time.Now().Add(delay)}
		}
		if attempt >= 2 {
			return nil, portalHTTPError(status)
		}
		if deadline, ok := ctx.Deadline(); ok && time.Until(deadline) <= delay {
			return nil, fmt.Errorf("SQD returned HTTP %d; retry exceeds query deadline", status)
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(delay):
		}
		// The public portal signals overload with 529 and a Retry-After.
		// Use the next allowed attempt on a smaller range while there is time.
		if status == 529 && canNarrow {
			return nil, portalHTTPError(status)
		}
	}
}

// A response may end before the requested block. Its last header is the cursor.
func portalPage(ctx context.Context, endpoint, addr string, network evmNetwork, start, end int64, failover bool) ([]portalEvent, int64, error) {
	pad := "0x" + strings.Repeat("0", 24) + addr[2:]
	selection := map[string]any{
		"type": "evm", "fromBlock": start, "toBlock": end,
		"transactions": []map[string][]string{{"from": {addr}}, {"to": {addr}}},
		"logs":         []map[string][]string{{"topic0": {portalTransferTopic}, "topic1": {pad}}, {"topic0": {portalTransferTopic}, "topic2": {pad}}},
		"fields": map[string]map[string]bool{
			"block":       {"number": true, "timestamp": true},
			"transaction": {"hash": true, "from": true, "to": true, "value": true, "status": true, "transactionIndex": true},
			"log":         {"transactionHash": true, "logIndex": true, "address": true, "topics": true, "data": true, "transactionIndex": true},
		},
	}
	body, err := json.Marshal(selection)
	if err != nil {
		return nil, start - 1, err
	}
	resp, err := portalRequest(ctx, endpoint+"/finalized-stream", body, end-start+1 > 512, failover)
	if err != nil {
		return nil, start - 1, err
	}
	defer resp.Body.Close()
	scanner := bufio.NewScanner(resp.Body)
	scanner.Buffer(make([]byte, 65536), 8<<20)
	last := start - 1
	var events []portalEvent
	for scanner.Scan() {
		var block portalBlock
		if err := json.Unmarshal(scanner.Bytes(), &block); err != nil {
			return events, last, err
		}
		if block.Header.Number <= last || block.Header.Number > end {
			return events, last, fmt.Errorf("SQD returned a block outside the requested order")
		}
		last = block.Header.Number
		events = append(events, block.events(addr, network)...)
	}
	if err := scanner.Err(); err != nil {
		return events, last, err
	}
	if last < start {
		return nil, last, fmt.Errorf("SQD returned no progress at block %d", start)
	}
	return events, last, nil
}

type portalToken struct {
	symbol   string
	decimals int
	err      error
}

func portalTransferAmount(event portalEvent, rpc *evmRPC, n evmNetwork, addr string, cache map[string]portalToken, coverage *Coverage) (Transfer, error) {
	t := event.transfer
	decimals := 18
	if t.AssetID != "native" {
		meta, ok := cache[t.AssetID]
		if !ok {
			meta.symbol, meta.decimals, meta.err = rpc.indexedTokenMetadata(n, addr, t.AssetID, fmt.Sprintf("0x%x", event.block), coverage)
			if meta.err == nil && (meta.decimals < 0 || meta.decimals > 255) {
				meta.err = fmt.Errorf("invalid token decimals")
			}
			cache[t.AssetID] = meta
		}
		if meta.err != nil {
			return t, meta.err
		}
		t.Asset, decimals = meta.symbol, meta.decimals
		if t.Asset == "" {
			t.Asset = "TOKEN"
		}
	}
	t.AmountExact = decimalUnits(event.value.String(), decimals)
	scale := new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(decimals)), nil)
	t.Amount, _ = new(big.Rat).SetFrac(event.value, scale).Float64()
	return t, nil
}

func readPortalTransfers(ctx context.Context, addr string, network evmNetwork, limit int) ([]Transfer, Coverage) {
	return indexedTransfers(ctx, addr, network, limit, indexedReserves(network))
}

type indexReader struct {
	name string
	page func(context.Context, string, evmNetwork, int64, int64) ([]portalEvent, int64, error)
}

func indexedReserves(n evmNetwork) []indexReader {
	if !n.Portal || portalDatasets[n.Name] == "" {
		return nil
	}
	var sources []indexReader
	if keys.EnvioToken() != "" {
		sources = append(sources, indexReader{"HyperSync", reservePage})
	}
	if n.Name == "bsc" || n.Name == "polygon" {
		sources = append(sources, indexReader{"Ledger", ledgerPage})
	}
	if n.Name == "bsc" {
		sources = append(sources, indexReader{"BNBScan", bnbScanPage})
	}
	if n.Name == "polygon" || n.Name == "arbitrum" {
		sources = append(sources, indexReader{"3xpl", threeXplPage})
	}
	sources = append(sources, indexReader{"Blockbook", blockbookPage})
	if n.Name == "base" {
		sources = append(sources, indexReader{"3xpl", threeXplPage})
	}
	return sources
}

type portalOverload struct{ retryAt time.Time }

func (*portalOverload) Error() string { return portalHTTPError(529).Error() }
func (*portalOverload) Unwrap() error { return portalHTTPError(529) }

func readReservePage(ctx context.Context, addr string, network evmNetwork, from, to int64, sources *[]indexReader, coverage *Coverage) ([]portalEvent, int64, error) {
	for len(*sources) > 0 {
		src := (*sources)[0]
		rows, last, err := src.page(ctx, addr, network, from, to)
		if last > to || (err == nil && last < from) {
			err = fmt.Errorf("%s returned an invalid block cursor", src.name)
			last = from - 1
		}
		var reads Coverage
		if err != nil {
			reads.record(addr, network.Name, src.name, src.name, err)
			*sources = (*sources)[1:]
		}
		// Ledger may have confirmed a strict prefix before a later page failed.
		// The next reader resumes at the first unconfirmed block.
		if last >= from && (err == nil || last < to) {
			reads.record(addr, network.Name, src.name, src.name, nil)
			coverage.mergeFallback(reads, "SQD")
			coverage.backfill(addr, network.Name, src.name, uint64(from), uint64(last))
			return rows, last, nil
		}
		coverage.mergeFallback(reads, "SQD")
	}
	return nil, from - 1, fmt.Errorf("no reserve index could verify blocks %d-%d", from, to)
}

func finalizedRPCNumber(ctx context.Context, network evmNetwork) (int64, error) {
	head, _, err := finalizedRPCHead(ctx, network)
	return head, err
}

func finalizedRPCHead(ctx context.Context, network evmNetwork) (int64, string, error) {
	rpc := &evmRPC{ctx: ctx, endpoint: network.RPC}
	if err := rpc.checkChain(network.ChainID); err != nil {
		return 0, "", err
	}
	var head struct{ Number, Hash string }
	if err := rpc.call("eth_getBlockByNumber", []any{"finalized", false}, &head); err != nil {
		return 0, "", err
	}
	n, err := strconv.ParseInt(head.Number, 0, 64)
	if err != nil || n < 0 || !validIndexedHash(head.Hash) {
		return 0, "", fmt.Errorf("invalid RPC finalized head")
	}
	return n, head.Hash, nil
}

func indexedTransfers(ctx context.Context, addr string, network evmNetwork, limit int, reserves []indexReader) ([]Transfer, Coverage) {
	var coverage Coverage
	initialReserves := reserves
	addr = CanonicalAddress(addr)
	fail := func(err error) { coverage.record(addr, network.Name, "SQD", "SQD", err) }
	if !reEVM.MatchString(addr) {
		fail(fmt.Errorf("invalid EVM address"))
		return nil, coverage
	}
	lookback := int64(1048576)
	if raw := os.Getenv("CHAINHOUND_EVM_LOOKBACK_BLOCKS"); raw != "" {
		n, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || n < 0 {
			fail(fmt.Errorf("invalid CHAINHOUND_EVM_LOOKBACK_BLOCKS"))
			return nil, coverage
		}
		lookback = n
	}
	if limit <= 0 {
		limit = 25
	}
	requestCtx := ctx
	ctx, cancel := context.WithTimeout(requestCtx, 45*time.Second)
	defer cancel()
	endpoint := portalOrigin + portalDatasets[network.Name]
	useReserve := false
	var busy *portalOverload
	resp, err := portalRequest(ctx, endpoint+"/finalized-head", nil, false, len(reserves) > 0)
	var head struct {
		Number *int64
		Hash   string
	}
	if err == nil {
		err = json.NewDecoder(io.LimitReader(resp.Body, 1<<16)).Decode(&head)
		resp.Body.Close()
		if err != nil || head.Number == nil || *head.Number < 0 || head.Hash == "" {
			err = fmt.Errorf("invalid SQD finalized head")
		}
	}
	if err != nil {
		fail(err)
		overloaded := errors.As(err, &busy)
		if !network.LedgerIndex && (!overloaded || len(reserves) == 0) {
			return nil, coverage
		}
		height, headErr := finalizedRPCNumber(ctx, network)
		var reads Coverage
		reads.record(addr, network.Name, providerHost(network.RPC), "rpc-finalized-head", headErr)
		coverage.mergeFallback(reads, "SQD")
		if headErr != nil {
			return nil, coverage
		}
		head.Number = &height
		useReserve = len(reserves) > 0
	}
	minBlock := int64(0)
	if lookback > 0 && *head.Number >= lookback {
		minBlock = *head.Number - lookback + 1
	}
	var history []Transfer
	indexComplete := false
	explicit := os.Getenv("CHAINHOUND_EVM_LOOKBACK_BLOCKS")
	if network.LedgerIndex && (explicit == "" || lookback == 0) {
		historyCtx, stop := context.WithTimeout(ctx, 18*time.Second)
		var anchor int64
		history, anchor, err = ledgerAddressHistory(historyCtx, addr, network, *head.Number, limit)
		stop()
		coverage.record(addr, network.Name, ledgerHistoryProvider, ledgerHistoryProvider, err)
		if err == nil {
			indexComplete = true
			minBlock = anchor + 1
		}
	}
	rpc := &evmRPC{ctx: ctx, endpoint: network.RPC}
	var out []Transfer
	cache := map[string]portalToken{}
	end, width := *head.Number, int64(48)
	oldest := end + 1
	maxWidth := int64(262144)
	var reserveCtx context.Context
windows:
	for end >= minBlock && len(out) < limit {
		start := max(minBlock, end-width+1)
		var window []portalEvent
		sawSQD := false
		cursor := start
		pageEnd := end
		for cursor <= end {
			var rows []portalEvent
			var last int64
			var err error
			if !useReserve {
				rows, last, err = portalPage(ctx, endpoint, addr, network, cursor, pageEnd, len(reserves) > 0)
				if errors.As(err, &busy) && len(reserves) > 0 {
					fail(err)
					useReserve = true
				}
			}
			if useReserve {
				// Reserve readers have an independent deadline when SQD has used its budget.
				if reserveCtx == nil {
					var stop context.CancelFunc
					reserveCtx, stop = context.WithTimeout(requestCtx, 60*time.Second)
					defer stop()
					rpc.ctx = reserveCtx
				}
				rows, last, err = readReservePage(reserveCtx, addr, network, cursor, pageEnd, &reserves, &coverage)
				if err != nil {
					// If all reserves are unavailable, let SQD retry at its advertised time.
					// Keep any indexed prefix and never reissue a committed block.
					if busy == nil {
						break
					}
					delay := time.Until(busy.retryAt)
					if deadline, ok := ctx.Deadline(); ok && time.Until(deadline) <= delay {
						break
					}
					if delay > 0 {
						select {
						case <-ctx.Done():
							break
						case <-time.After(delay):
						}
					}
					if ctx.Err() != nil {
						break
					}
					useReserve = false
					busy = nil
					rpc.ctx = ctx
					continue
				}
			} else if last >= cursor {
				sawSQD = true
			}
			// A broken stream can still contain complete, ordered block records.
			if last >= cursor {
				window = append(window, rows...)
				cursor = last + 1
			}
			if err != nil {
				if err == portalHTTPError(529) && pageEnd-cursor+1 > 512 {
					maxWidth = max(int64(512), (pageEnd-cursor+1)/8)
					if cursor == start {
						// No pages committed yet. Search the newest subrange first.
						width = maxWidth
						continue windows
					}
					pageEnd = cursor + maxWidth - 1
					continue
				}
				fail(err)
				break
			}
			if cursor > pageEnd {
				pageEnd = min(end, cursor+maxWidth-1)
			}
		}
		if sawSQD {
			coverage.record(addr, network.Name, "SQD", "SQD finalized transfers", nil)
		}
		sort.SliceStable(window, func(i, j int) bool {
			a, b := window[i], window[j]
			if a.block != b.block {
				return a.block > b.block
			}
			if a.index != b.index {
				return a.index > b.index
			}
			return a.log > b.log
		})
		for _, event := range window {
			t, err := portalTransferAmount(event, rpc, network, addr, cache, &coverage)
			if err != nil {
				continue
			}
			out = append(out, t)
			if len(out) == limit {
				break
			}
		}
		if cursor <= end {
			coverage.Limits = append(coverage.Limits, ReadLimit{Address: addr, Chain: network.Name, Source: "SQD",
				Detail: fmt.Sprintf("partial history: finalized blocks %d-%d were not read", cursor, end),
				Unread: &BlockRange{From: uint64(cursor), To: uint64(end)}})
			if minBlock < start {
				coverage.Limits = append(coverage.Limits, ReadLimit{Address: addr, Chain: network.Name, Source: "SQD",
					Detail: fmt.Sprintf("blocks %d-%d were not queried before the read stopped", minBlock, start-1), Unread: &BlockRange{From: uint64(minBlock), To: uint64(start - 1)}})
			}
			return mergeLedgerHistory(out, history, limit), coverage
		}
		oldest = start
		end = start - 1
		width = min(width*8, maxWidth)
		// Address indexes can cover the older part of a sparse address in one query.
		// BNBScan has a sliding retention window, so keep the gradual expansion there.
		if useReserve && len(reserves) > 0 && reserves[0].name != "BNBScan" && len(window) == 0 {
			width = min(int64(1048576), end-minBlock+1)
		}
	}
	if len(out) < limit && oldest > 0 && !indexComplete {
		source := "SQD"
		if len(coverage.Backfilled) > 0 {
			source = "indexed-history"
		}
		coverage.Limits = append(coverage.Limits, ReadLimit{Address: addr, Chain: network.Name, Source: source,
			Detail: fmt.Sprintf("finalized blocks %d-%d searched; earlier history outside lookback", oldest, *head.Number)})
	}
	// A contiguous range from the tip may independently satisfy the requested
	// sample even if the address index failed. Partial index rows cannot prove it.
	rangeComplete := len(out) >= limit || oldest == 0
	out = mergeLedgerHistory(out, history, limit)
	if (indexComplete || rangeComplete) && len(coverage.Limits) == 0 {
		coverage.recoverFailures(addr, network.Name, "SQD", ledgerHistoryProvider)
		for _, src := range initialReserves {
			coverage.recoverFailures(addr, network.Name, src.name)
		}
	}
	if indexComplete && len(out) == limit {
		coverage.Samples = append(coverage.Samples, ReadLimit{Address: addr, Chain: network.Name, Source: ledgerHistoryProvider,
			Detail: fmt.Sprintf("Requested the latest %d native and ERC-20 transfers", limit)})
	}
	return out, coverage
}

// Supplement only the gap left by SQD. The RPC samples have smaller bounds
// and token scope, so both the original gap and the RPC limits stay visible.
func portalTransfersWithFallback(ctx context.Context, addr string, network evmNetwork, limit int) ([]Transfer, Coverage) {
	rows, coverage := readPortalTransfers(ctx, addr, network, limit)
	for _, scope := range coverage.Limits {
		if scope.Unread != nil {
			more, reads := readRPCTransferRange(ctx, addr, network, limit, scope.Unread.From, scope.Unread.To)
			coverage.mergeFallback(reads, "SQD")
			return append(rows, more...), coverage
		}
	}
	if coverage.Succeeded == 0 {
		more, reads := readRPCTransfers(ctx, addr, network, limit, true, true)
		coverage.mergeFallback(reads, "SQD")
		return append(rows, more...), coverage
	}
	return rows, coverage
}
