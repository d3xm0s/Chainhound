package chains

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/d3xm0s/chainhound/internal/chainreg"
)

const riskTopicSource = "incoming ERC-20 Transfer logs"
const riskAccountSource = "incoming indexed account transactions"
const riskNativeSource = "incoming native transactions"

var errRiskLogWindow = errors.New("incoming log page reached its bound")

// IncomingTransfers reads the earlier side of a risk path. Generic adapters
// keep their original sample; EVM paths can query the receiver and asset directly.
func (e *EVM) IncomingTransfers(ctx context.Context, address, asset string, before int64, limit int) ([]Transfer, Coverage) {
	addr := CanonicalAddress(address)
	if len(e.Networks) != 1 || before <= 0 || limit <= 0 || (asset != "native" && !reEVM.MatchString(asset)) {
		rows, coverage, _ := e.transfersProgress(ctx, addr, limit, nil)
		return rows, coverage
	}
	n := e.Networks[0]
	var coverage Coverage
	if !reEVM.MatchString(addr) {
		coverage.record(addr, n.Name, ledgerHistoryProvider, "risk ancestry", errors.New("invalid EVM receiver address"))
		return nil, coverage
	}
	if asset != "native" {
		asset = CanonicalAddress(asset)
	}
	if n.RPC == "" {
		if reg, ok := chainreg.ByKey(n.Name); ok && len(reg.RPC) > 0 {
			n.RPC = reg.RPC[0]
			if len(reg.RPC) > 1 {
				n.HistoryRPC = reg.RPC[1]
			}
		}
	}
	timeout := 45 * time.Second
	if n.Name == "base" && asset == "native" {
		// Outgoing-heavy wallets can have hundreds of thousands of account rows
		// and just a few incoming transfers spread over their entire lifetime.
		timeout = 3 * time.Minute
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	head, err := riskHistoryBound(ctx, n, before)
	coverage.record(addr, n.Name, ledgerHistoryProvider, "risk cutoff block", err)
	if err != nil {
		if asset == "native" && ctx.Err() == nil {
			rows, previous, _ := e.transfersProgress(ctx, addr, limit, nil)
			coverage.Merge(previous)
			return rows, coverage
		}
		return nil, coverage
	}
	var rows []Transfer
	if asset != "native" {
		probe, stop := context.WithTimeout(ctx, 10*time.Second)
		rows, err = riskTokenLogs(probe, n, addr, asset, head, before, limit)
		stop()
		logErr := err
		if errors.Is(logErr, errRiskLogWindow) {
			logErr = nil // a full ascending page is usable, but not the newest sample
		}
		coverage.record(addr, n.Name, ledgerHistoryProvider, riskTopicSource, logErr)
		if err == nil {
			return rows, coverage
		}
	}

	directNative := asset == "native" && (n.Name == "base" || n.Name == "bsc" || n.Name == "arbitrum")
	if directNative {
		primary := ctx
		if n.Name == "base" {
			// Leave time for the descending account index when an output-filtered
			// Blockbook page is slow or the receiver has heavy contract traffic.
			var stop context.CancelFunc
			primary, stop = context.WithTimeout(ctx, 18*time.Second)
			defer stop()
		}
		rows, err = riskNativeIncoming(primary, n, addr, head, before, limit)
		coverage.record(addr, n.Name, riskNativeProvider(n), riskNativeSource, err)
	}
	if !directNative || (err != nil && ctx.Err() == nil) {
		rows, err = riskIndexedIncoming(ctx, n, addr, asset, head, before, limit)
		coverage.record(addr, n.Name, ledgerHistoryProvider, riskAccountSource, err)
		if err == nil {
			coverage.recoverFailures(addr, n.Name, riskTopicSource, riskNativeSource)
		}
	}
	if directNative && n.Name == "base" && err != nil && ctx.Err() == nil {
		reserve, readErr := riskLedgerNativeIncoming(ctx, n, addr, head, before, limit)
		coverage.record(addr, n.Name, ledgerHistoryProvider, "incoming native account history", readErr)
		if readErr == nil {
			rows = reserve
			coverage.recoverFailures(addr, n.Name, riskAccountSource, riskNativeSource)
		} else {
			rows = mergeLedgerHistory(rows, reserve, limit)
		}
		err = readErr
	}
	if asset == "native" && n.Name == "ethereum" {
		internal, reads := ethereumRiskIncoming(ctx, addr, head, before, limit)
		coverage.Merge(reads)
		rows = mergeLedgerHistory(rows, internal, limit)
	}
	if err != nil && asset == "native" && ctx.Err() == nil {
		// A recent general sample may yield evidence, but cannot prove an older gap.
		other, reads, _ := e.transfersProgress(ctx, addr, limit, nil)
		coverage.Merge(reads)
		for _, tr := range other {
			if tr.AssetID == "native" && tr.To == addr && tr.From != addr && tr.Timestamp > 0 && tr.Timestamp < before {
				rows = append(rows, tr)
			}
		}
		rows = mergeLedgerHistory(nil, rows, limit)
	}
	if len(rows) >= limit {
		coverage.Samples = append(coverage.Samples, ReadLimit{Address: addr, Chain: n.Name, Source: "risk ancestry",
			Detail: fmt.Sprintf("Requested the latest %d incoming transfers of %s before timestamp %d", limit, asset, before)})
	}
	return rows, coverage
}

// A verified block at or just after the path timestamp includes every eligible
// earlier block, even on chains where several blocks share the same second.
func riskHistoryBound(ctx context.Context, n evmNetwork, before int64) (int64, error) {
	query := url.Values{"module": {"block"}, "action": {"getblocknobytime"}, "timestamp": {strconv.FormatInt(before, 10)}, "closest": {"after"}}
	reply, err := ledgerScanQuery(ctx, n, query)
	if err != nil {
		return 0, err
	}
	var number string
	if reply.Status != "1" || reply.Message != "OK" || json.Unmarshal(reply.Result, &number) != nil {
		return 0, fmt.Errorf("index cannot resolve the cutoff timestamp %d", before)
	}
	height, err := strconv.ParseInt(number, 10, 64)
	if err != nil || height < 0 {
		return 0, fmt.Errorf("invalid cutoff block %q", number)
	}
	reply, err = ledgerScanQuery(ctx, n, url.Values{"module": {"block"}, "action": {"getblockreward"}, "blockno": {number}})
	if err != nil {
		return 0, err
	}
	var block struct{ BlockNumber, TimeStamp string }
	if reply.Status != "1" || reply.Message != "OK" || json.Unmarshal(reply.Result, &block) != nil || block.BlockNumber != number {
		return 0, fmt.Errorf("address index cannot confirm cutoff block %d", height)
	}
	ts, err := strconv.ParseInt(block.TimeStamp, 10, 64)
	if err != nil || ts < before {
		return 0, fmt.Errorf("index has not reached the requested timestamp %d at block %d", before, height)
	}
	return height, nil
}

type indexedRiskLog struct {
	evmRPCLog
	TimeStamp string
}

// A standard indexed log carries its identity directly. A full first page may
// be oldest-first: switch to the descending account index instead of truncating it.
func riskTokenLogs(ctx context.Context, n evmNetwork, addr, asset string, head, before int64, limit int) ([]Transfer, error) {
	toTopic := "0x" + strings.Repeat("0", 24) + addr[2:]
	q := url.Values{"module": {"logs"}, "action": {"getLogs"}, "address": {asset}, "fromBlock": {"0"}, "toBlock": {strconv.FormatInt(head, 10)},
		"topic0": {evmTransferTopic}, "topic2": {toTopic}, "topic0_2_opr": {"and"}, "page": {"1"}, "offset": {strconv.Itoa(limit + 1)}}
	reply, err := ledgerScanQuery(ctx, n, q)
	if err != nil {
		return nil, err
	}
	var logs []indexedRiskLog
	if json.Unmarshal(reply.Result, &logs) != nil || logs == nil {
		return nil, fmt.Errorf("invalid address-specific Transfer log response")
	}
	if reply.Status == "0" && strings.EqualFold(reply.Message, "No records found") && len(logs) == 0 {
		return nil, nil
	}
	if reply.Status != "1" || reply.Message != "OK" {
		return nil, fmt.Errorf("Transfer log index rejected the request")
	}
	if len(logs) > limit {
		return nil, errRiskLogWindow
	}
	rpc := indexedRPC(ctx, n)
	type token struct {
		symbol string
		scale  int
	}
	meta := map[string]token{}
	observed := map[string]bool{}
	var rows []Transfer
	for _, lg := range logs {
		if lg.Removed || !validIndexedHash(lg.BlockHash) || !validIndexedHash(lg.TxHash) || len(lg.Topics) != 3 || lg.Topics[0] != evmTransferTopic ||
			!strings.EqualFold(lg.Topics[2], toTopic) || !strings.EqualFold(lg.Address, asset) || len(lg.Topics[1]) != 66 || !strings.HasPrefix(lg.Topics[1], "0x"+strings.Repeat("0", 24)) {
			return nil, fmt.Errorf("indexed log does not match the requested contract and receiver")
		}
		from := CanonicalAddress("0x" + lg.Topics[1][26:])
		b, berr := strconv.ParseInt(lg.BlockNumber, 0, 64)
		ts, terr := strconv.ParseInt(lg.TimeStamp, 0, 64)
		rawIndex := lg.LogIndex
		if rawIndex == "0x" {
			rawIndex = "0x0"
		}
		i, ierr := strconv.ParseUint(rawIndex, 0, 32)
		v, ok := portalQuantity(lg.Data)
		if !reEVM.MatchString(from) || berr != nil || b < 0 || b > head || terr != nil || ts <= 0 || ierr != nil || !ok || len(lg.Data) != 66 {
			return nil, fmt.Errorf("invalid indexed ERC-20 log position or amount")
		}
		event := "log:" + strconv.FormatUint(i, 10)
		key := lg.TxHash + "/" + event
		if observed[key] {
			return nil, fmt.Errorf("duplicate indexed ERC-20 log")
		}
		observed[key] = true
		if v.Sign() == 0 || from == addr || from == riskMint || ts >= before {
			continue
		}
		m, ok := meta[lg.BlockNumber]
		if !ok {
			m.symbol, m.scale, err = rpc.tokenMetadata(asset, lg.BlockNumber)
			if err != nil {
				m.symbol, m.scale, err = indexedRiskToken(ctx, n, addr, asset, from, lg, b, v.String())
				if err != nil {
					return nil, err
				}
			}
			meta[lg.BlockNumber] = m
		}
		exact := decimalUnits(v.String(), m.scale)
		amount, err := strconv.ParseFloat(exact, 64)
		if err != nil {
			return nil, err
		}
		rows = append(rows, Transfer{Chain: n.Name, From: from, To: addr, TxID: lg.TxHash, EventID: event, AssetID: asset, Asset: m.symbol, Amount: amount, AmountExact: exact, Timestamp: ts})
	}
	sort.SliceStable(rows, func(i, j int) bool { return rows[i].Timestamp > rows[j].Timestamp })
	return rows, nil
}

const riskMint = "0x0000000000000000000000000000000000000000"

func riskIndexedIncoming(ctx context.Context, n evmNetwork, addr, asset string, head, before int64, limit int) ([]Transfer, error) {
	action := "txlist"
	q := url.Values{"module": {"account"}, "address": {addr}, "startblock": {"0"}, "endblock": {strconv.FormatInt(head, 10)}, "sort": {"desc"}, "offset": {"100"}}
	if asset != "native" {
		action = "tokentx"
		q.Set("contractaddress", asset)
	}
	q.Set("action", action)
	seen := map[string]bool{}
	rpc := indexedRPC(ctx, n)
	var rows []Transfer
	var prev []ledgerHistoryRow
	upper := head
	for p := 1; p <= 12; p++ {
		q.Set("page", strconv.Itoa(p))
		reply, err := ledgerScanQuery(ctx, n, q)
		if err != nil {
			return rows, err
		}
		var entries []ledgerHistoryRow
		if json.Unmarshal(reply.Result, &entries) != nil || entries == nil || len(entries) > 100 {
			return rows, fmt.Errorf("invalid %s address page", action)
		}
		if reply.Status == "0" && strings.EqualFold(reply.Message, "No transactions found") && len(entries) == 0 {
			return rows, nil
		}
		if reply.Status != "1" || reply.Message != "OK" {
			return rows, fmt.Errorf("%s index rejected the request", action)
		}
		if len(prev) > 0 && slices.Equal(prev, entries) {
			return rows, errors.New("incoming transfer pagination did not advance")
		}
		prev = entries
		for _, r := range entries {
			b, e := strconv.ParseInt(r.BlockNumber, 10, 64)
			ts, te := strconv.ParseInt(r.TimeStamp, 10, 64)
			from, to := CanonicalAddress(r.From), CanonicalAddress(r.To)
			if action == "txlist" && to == "" {
				to = CanonicalAddress(r.ContractAddress)
			}
			if e != nil || b < 0 || b > upper || te != nil || ts <= 0 || !validIndexedHash(r.Hash) || !validIndexedHash(r.BlockHash) || !reEVM.MatchString(from) ||
				(from != addr && to != addr) || (action == "tokentx" && CanonicalAddress(r.ContractAddress) != asset) {
				return rows, fmt.Errorf("invalid scoped %s transaction", action)
			}
			upper = b
			if from == addr || from == riskMint || to != addr || ts >= before {
				continue
			}
			tr, found, err := r.transfer(addr, n, action, b, rpc, seen)
			if err != nil {
				return rows, err
			}
			if found {
				rows = append(rows, tr.t)
				if len(rows) >= limit {
					return rows, nil
				}
			}
		}
		if len(entries) < 100 {
			return rows, nil
		}
	}
	return rows, fmt.Errorf("incoming %s page limit reached for %s before timestamp %d", action, asset, before)
}

// Some public RPCs prune historical contract state. Resolve the scale at the
// log's own block instead of applying today's token decimals to an older amount.
func indexedRiskToken(ctx context.Context, n evmNetwork, addr, asset, from string, lg indexedRiskLog, height int64, value string) (string, int, error) {
	block := strconv.FormatInt(height, 10)
	q := url.Values{"module": {"account"}, "action": {"tokentx"}, "address": {addr}, "contractaddress": {asset}, "startblock": {block}, "endblock": {block}, "offset": {"100"}, "sort": {"desc"}}
	for page := 1; page <= 4; page++ {
		q.Set("page", strconv.Itoa(page))
		reply, err := ledgerScanQuery(ctx, n, q)
		if err != nil {
			return "", 0, err
		}
		var rows []ledgerHistoryRow
		if reply.Status != "1" || reply.Message != "OK" || json.Unmarshal(reply.Result, &rows) != nil || rows == nil || len(rows) > 100 {
			return "", 0, fmt.Errorf("index lacks token metadata at block %s", block)
		}
		for _, r := range rows {
			if r.Hash != lg.TxHash || r.BlockNumber != block || !strings.EqualFold(r.BlockHash, lg.BlockHash) ||
				CanonicalAddress(r.ContractAddress) != asset || CanonicalAddress(r.From) != from || CanonicalAddress(r.To) != addr || r.Value != value {
				continue
			}
			decimals, err := strconv.ParseUint(r.TokenDecimal, 10, 8)
			if err != nil {
				return "", 0, fmt.Errorf("invalid token decimals at block %s", block)
			}
			symbol := r.TokenSymbol
			if symbol == "" {
				symbol = "TOKEN"
			}
			return symbol, int(decimals), nil
		}
		if len(rows) < 100 {
			break
		}
	}
	return "", 0, fmt.Errorf("no matching indexed token metadata for %s at block %s", lg.TxHash, block)
}
