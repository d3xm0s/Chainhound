package chains

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/d3xm0s/chainhound/internal/netx"
)

const (
	rpcNativeBlockLimit = 8
	rpcTokenBlockLimit  = 128
	rpcTokenEventLimit  = 25
	evmTransferTopic    = "0xddf252ad1be2c89b69c2b068fc378daa952ba7f163c4a11628f55a4df523b3ef"
)

type evmRPC struct {
	ctx      context.Context
	endpoint string
	blocks   map[uint64]evmRPCBlock
	receipts map[string]evmRPCReceipt
}

// indexedRPC verifies candidate transactions against the network's block history.
func indexedRPC(ctx context.Context, n evmNetwork) *evmRPC {
	endpoint := n.HistoryRPC
	if endpoint == "" {
		endpoint = n.RPC
	}
	return &evmRPC{ctx: ctx, endpoint: endpoint, blocks: make(map[uint64]evmRPCBlock), receipts: make(map[string]evmRPCReceipt)}
}

type evmRPCBlock struct {
	Hash         string              `json:"hash"`
	Number       string              `json:"number"`
	Timestamp    string              `json:"timestamp"`
	Transactions []evmRPCTransaction `json:"transactions"`
}

type evmRPCTransaction struct {
	Hash  string `json:"hash"`
	From  string `json:"from"`
	To    string `json:"to"`
	Value string `json:"value"`
}

type evmRPCReceipt struct {
	Hash      string      `json:"transactionHash"`
	BlockHash string      `json:"blockHash"`
	Status    string      `json:"status"`
	Logs      []evmRPCLog `json:"logs"`
}

type evmRPCLog struct {
	Address     string   `json:"address"`
	Topics      []string `json:"topics"`
	Data        string   `json:"data"`
	BlockNumber string   `json:"blockNumber"`
	BlockHash   string   `json:"blockHash"`
	TxHash      string   `json:"transactionHash"`
	LogIndex    string   `json:"logIndex"`
	Removed     bool     `json:"removed"`
}

func (r *evmRPC) call(method string, params []any, out any) error {
	reqBody, err := json.Marshal(struct {
		JSONRPC string `json:"jsonrpc"`
		ID      int    `json:"id"`
		Method  string `json:"method"`
		Params  []any  `json:"params"`
	}{"2.0", 1, method, params})
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(r.ctx, http.MethodPost, r.endpoint, bytes.NewReader(reqBody))
	if err != nil {
		return fmt.Errorf("invalid RPC endpoint")
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "Chainhound/1.0")
	resp, err := httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("%s: %w", method, netx.RequestError(r.endpoint, err))
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("%s: HTTP %d", method, resp.StatusCode)
	}
	var reply struct {
		ID     int             `json:"id"`
		Result json.RawMessage `json:"result"`
		Error  *struct {
			Code    int    `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 16<<20)).Decode(&reply); err != nil {
		return fmt.Errorf("%s: %w", method, err)
	}
	if reply.Error != nil {
		return fmt.Errorf("%s: %s", method, netx.RPCDiagnostic(reply.Error.Code, reply.Error.Message))
	}
	if reply.ID != 1 || len(reply.Result) == 0 || string(reply.Result) == "null" {
		return fmt.Errorf("%s: missing matching result", method)
	}
	return json.Unmarshal(reply.Result, out)
}

func (r *evmRPC) checkChain(want uint64) error {
	var chainID string
	if err := r.call("eth_chainId", []any{}, &chainID); err != nil {
		return err
	}
	if id, err := strconv.ParseUint(chainID, 0, 64); err != nil || id != want {
		return fmt.Errorf("wrong RPC chain ID %q, expected %d", chainID, want)
	}
	return nil
}

func rpcNativeBalance(ctx context.Context, network evmNetwork, addr string) (float64, error) {
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	rpc := &evmRPC{ctx: ctx, endpoint: network.RPC}
	if err := rpc.checkChain(network.ChainID); err != nil {
		return 0, err
	}
	var balance string
	if err := rpc.call("eth_getBalance", []any{addr, "latest"}, &balance); err != nil {
		return 0, err
	}
	return rpcAmount(balance, 18)
}

func readRPCTransfers(ctx context.Context, addr string, network evmNetwork, limit int, native, tokens bool) ([]Transfer, Coverage) {
	return readRPCSample(ctx, addr, network, limit, native, tokens, nil)
}

type rpcBlockWindow struct{ first, last uint64 }

// readRPCTransferRange samples the newest part of a gap in indexed history.
// Both bounds are inclusive; blocks already read by the indexer stay outside this read.
func readRPCTransferRange(ctx context.Context, addr string, network evmNetwork, limit int, lo, hi uint64) ([]Transfer, Coverage) {
	return readRPCSample(ctx, addr, network, limit, true, true, &rpcBlockWindow{first: lo, last: hi})
}

func readRPCSample(ctx context.Context, addr string, network evmNetwork, limit int, native, tokens bool, window *rpcBlockWindow) ([]Transfer, Coverage) {
	var coverage Coverage
	if window != nil && window.first > window.last {
		coverage.record(addr, network.Name, providerHost(network.RPC), "rpc-range", fmt.Errorf("invalid RPC block range %d-%d", window.first, window.last))
		return nil, coverage
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	rpc := &evmRPC{
		ctx: ctx, endpoint: network.RPC,
		blocks: make(map[uint64]evmRPCBlock), receipts: make(map[string]evmRPCReceipt),
	}
	var latest string
	err := rpc.checkChain(network.ChainID)
	if err == nil {
		err = rpc.call("eth_blockNumber", []any{}, &latest)
	}
	tip, numberErr := strconv.ParseUint(latest, 0, 64)
	if err == nil && numberErr != nil {
		err = fmt.Errorf("invalid RPC block number: %w", numberErr)
	}
	if err != nil {
		coverage.record(addr, network.Name, providerHost(network.RPC), "rpc-recent-blocks", err)
		return nil, coverage
	}
	// Exclude the current head to avoid reading a block that is still changing.
	end := tip
	if end > 0 {
		end--
	}
	var first uint64
	if window != nil {
		first = window.first
		if end < first {
			coverage.record(addr, network.Name, providerHost(network.RPC), "rpc-range",
				fmt.Errorf("RPC history up to block %d is behind requested blocks %d-%d", end, first, window.last))
			return nil, coverage
		}
		if end < window.last {
			coverage.Limits = append(coverage.Limits, ReadLimit{Address: addr, Chain: network.Name, Source: "rpc-range",
				Detail: fmt.Sprintf("blocks %d-%d were outside the available RPC history", end+1, window.last)})
		}
		end = min(end, window.last)
	}
	var transfers []Transfer
	if native {
		start := max(first, evmWindowStart(end, rpcNativeBlockLimit))
		rows, blocks, err := rpc.nativeTransfers(addr, network, start, end)
		transfers = append(transfers, rows...)
		if blocks > 0 {
			coverage.record(addr, network.Name, providerHost(network.RPC), "rpc-native-sample", nil)
			coverage.Limits = append(coverage.Limits, ReadLimit{
				Address: addr, Chain: network.Name, Source: "rpc-native-sample",
				Detail: fmt.Sprintf("%d blocks read in %d-%d, direct successful native transfers only", blocks, start, end),
			})
		}
		if err != nil {
			coverage.record(addr, network.Name, providerHost(network.RPC), "rpc-native-sample-completeness", err)
		}
	}
	if tokens {
		start := max(first, evmWindowStart(end, rpcTokenBlockLimit))
		if limit <= 0 || limit > rpcTokenEventLimit {
			limit = rpcTokenEventLimit
		}
		rows, logQueries, err := rpc.tokenTransfers(addr, network, start, end, limit, &coverage)
		transfers = append(transfers, rows...)
		if logQueries > 0 {
			coverage.record(addr, network.Name, providerHost(network.RPC), "rpc-erc20-sample", nil)
			coverage.Limits = append(coverage.Limits, ReadLimit{
				Address: addr, Chain: network.Name, Source: "rpc-erc20-sample",
				Detail: fmt.Sprintf("blocks %d-%d, %d of 2 direction queries, up to %d events from configured ERC-20 contracts: %s",
					start, end, logQueries, limit, strings.Join(network.RPCTokenContracts, ", ")),
			})
		}
		if err != nil {
			coverage.record(addr, network.Name, providerHost(network.RPC), "rpc-erc20-sample-completeness", err)
		}
	}
	return transfers, coverage
}

func evmWindowStart(end, blocks uint64) uint64 {
	if end < blocks-1 {
		return 0
	}
	return end - (blocks - 1)
}

func (r *evmRPC) block(number uint64, full bool) (evmRPCBlock, error) {
	if block, ok := r.blocks[number]; ok && (!full || block.Transactions != nil) {
		return block, nil
	}
	var block evmRPCBlock
	bn := fmt.Sprintf("0x%x", number)
	if full {
		if err := r.call("eth_getBlockByNumber", []any{bn, true}, &block); err != nil {
			return block, err
		}
	} else {
		var header struct {
			Hash      string `json:"hash"`
			Number    string `json:"number"`
			Timestamp string `json:"timestamp"`
		}
		if err := r.call("eth_getBlockByNumber", []any{bn, false}, &header); err != nil {
			return block, err
		}
		block = evmRPCBlock{Hash: header.Hash, Number: header.Number, Timestamp: header.Timestamp}
	}
	if ts, err := strconv.ParseInt(block.Timestamp, 0, 64); err != nil || ts <= 0 || block.Hash == "" || block.Number != bn {
		return block, fmt.Errorf("incomplete or mismatched RPC block %s", bn)
	}
	if full && block.Transactions == nil {
		return block, fmt.Errorf("missing transactions in RPC block %s", bn)
	}
	r.blocks[number] = block
	return block, nil
}

func (r *evmRPC) receipt(txHash, blockHash string) (evmRPCReceipt, error) {
	receipt, ok := r.receipts[txHash]
	if !ok {
		if err := r.call("eth_getTransactionReceipt", []any{txHash}, &receipt); err != nil {
			return receipt, err
		}
	}
	if txHash == "" || receipt.Hash != txHash || receipt.BlockHash != blockHash ||
		(receipt.Status != "0x1" && receipt.Status != "0x0") {
		return receipt, fmt.Errorf("unverified receipt for %s", txHash)
	}
	r.receipts[txHash] = receipt
	return receipt, nil
}

func (r *evmRPC) nativeTransfers(addr string, network evmNetwork, start, end uint64) ([]Transfer, int, error) {
	var transfers []Transfer
	var failures error
	read := 0
	for number := start; number <= end; number++ {
		block, err := r.block(number, true)
		if err != nil {
			failures = errors.Join(failures, err)
			continue
		}
		read++
		timestamp, _ := strconv.ParseInt(block.Timestamp, 0, 64)
		for _, tx := range block.Transactions {
			from, to := CanonicalAddress(tx.From), CanonicalAddress(tx.To)
			if !reEVM.MatchString(from) || !reEVM.MatchString(to) || (from != addr && to != addr) {
				continue
			}
			amount, err := rpcAmount(tx.Value, 18)
			if err != nil {
				failures = errors.Join(failures, fmt.Errorf("transaction %s: %w", tx.Hash, err))
				continue
			}
			if amount == 0 {
				continue
			}
			receipt, err := r.receipt(tx.Hash, block.Hash)
			if err != nil {
				failures = errors.Join(failures, err)
				continue
			}
			if receipt.Status == "0x1" {
				transfers = append(transfers, Transfer{
					TxID: tx.Hash, Chain: network.Name, From: from, To: to, Amount: amount, AmountExact: decimalUnits(tx.Value, 18),
					Asset: network.Native, AssetID: "native", EventID: "native", Timestamp: timestamp,
				})
			}
		}
	}
	return transfers, read, failures
}

func (r *evmRPC) tokenTransfers(addr string, network evmNetwork, start, end uint64, limit int, coverage *Coverage) ([]Transfer, int, error) {
	if len(network.RPCTokenContracts) == 0 {
		return nil, 0, fmt.Errorf("RPC ERC-20 fallback has no configured contracts")
	}
	topicAddr := "0x" + strings.Repeat("0", 24) + strings.TrimPrefix(addr, "0x")
	queryCount := 0
	var failures error
	var logs []evmRPCLog
	for _, topics := range [][]any{{evmTransferTopic, topicAddr}, {evmTransferTopic, nil, topicAddr}} {
		filter := map[string]any{
			"fromBlock": fmt.Sprintf("0x%x", start), "toBlock": fmt.Sprintf("0x%x", end), "topics": topics,
			"address": network.RPCTokenContracts,
		}
		var rows []evmRPCLog
		err := r.call("eth_getLogs", []any{filter}, &rows)
		if err != nil {
			failures = errors.Join(failures, err)
			continue
		}
		queryCount++
		logs = append(logs, rows...)
	}
	sort.SliceStable(logs, func(i, j int) bool {
		a, _ := strconv.ParseUint(logs[i].BlockNumber, 0, 64)
		b, _ := strconv.ParseUint(logs[j].BlockNumber, 0, 64)
		if a != b {
			return a > b
		}
		ai, _ := strconv.ParseUint(logs[i].LogIndex, 0, 64)
		bi, _ := strconv.ParseUint(logs[j].LogIndex, 0, 64)
		return ai > bi
	})
	seen := map[string]bool{}
	var transfers []Transfer
	checked := 0
	for _, event := range logs {
		if event.Removed || len(event.Topics) != 3 || event.Topics[0] != evmTransferTopic ||
			len(event.Topics[1]) != 66 || len(event.Topics[2]) != 66 || len(event.Data) != 66 ||
			!slices.Contains(network.RPCTokenContracts, CanonicalAddress(event.Address)) {
			continue
		}
		from := "0x" + strings.ToLower(event.Topics[1][26:])
		to := "0x" + strings.ToLower(event.Topics[2][26:])
		if (from != addr && to != addr) || !reEVM.MatchString(from) || !reEVM.MatchString(to) {
			continue
		}
		blockNumber, blockErr := strconv.ParseUint(event.BlockNumber, 0, 64)
		logIndex, indexErr := strconv.ParseUint(event.LogIndex, 0, 64)
		if blockErr != nil || indexErr != nil || blockNumber < start || blockNumber > end {
			failures = errors.Join(failures, fmt.Errorf("invalid ERC-20 log position"))
			continue
		}
		key := event.TxHash + ":" + strconv.FormatUint(logIndex, 10)
		if seen[key] {
			continue
		}
		if checked == limit {
			break
		}
		checked++
		seen[key] = true
		transfer, err := r.tokenTransfer(addr, network, blockNumber, logIndex, from, to, event, coverage)
		if err != nil {
			failures = errors.Join(failures, err)
			continue
		}
		if transfer.Amount > 0 {
			transfers = append(transfers, transfer)
		}
	}
	return transfers, queryCount, failures
}

func (r *evmRPC) tokenTransfer(addr string, network evmNetwork, number, logIndex uint64, from, to string, event evmRPCLog, coverage *Coverage) (Transfer, error) {
	block, err := r.block(number, false)
	if err != nil {
		return Transfer{}, err
	}
	if event.BlockHash != block.Hash {
		return Transfer{}, fmt.Errorf("ERC-20 log block changed for %s", event.TxHash)
	}
	receipt, err := r.receipt(event.TxHash, block.Hash)
	if err != nil {
		return Transfer{}, err
	}
	var confirmed bool
	for _, log := range receipt.Logs {
		if log.LogIndex == event.LogIndex && log.Address == event.Address && log.Data == event.Data &&
			len(log.Topics) == 3 && log.Topics[0] == event.Topics[0] &&
			log.Topics[1] == event.Topics[1] && log.Topics[2] == event.Topics[2] {
			confirmed = true
			break
		}
	}
	if !confirmed || receipt.Status != "0x1" {
		return Transfer{}, fmt.Errorf("unverified ERC-20 log %s:%d", event.TxHash, logIndex)
	}
	contract := CanonicalAddress(event.Address)
	symbol, scale, err := r.indexedTokenMetadata(network, addr, contract, event.BlockNumber, coverage)
	if err != nil {
		return Transfer{}, err
	}
	amount, err := rpcAmount(event.Data, scale)
	if err != nil {
		return Transfer{}, err
	}
	timestamp, _ := strconv.ParseInt(block.Timestamp, 0, 64)
	return Transfer{
		TxID: event.TxHash, Chain: network.Name, From: from, To: to, Amount: amount, AmountExact: decimalUnits(event.Data, scale),
		Asset: symbol, AssetID: contract, EventID: "log:" + strconv.FormatUint(logIndex, 10),
		Timestamp: timestamp,
	}, nil
}

// Indexed transfers need the token scale at their block, including for older proxy contracts.
func (r *evmRPC) indexedTokenMetadata(network evmNetwork, addr, contract, block string, coverage *Coverage) (string, int, error) {
	symbol, decimals, primaryErr := r.tokenMetadata(contract, block)
	primary, source := providerHost(r.endpoint), "ERC-20 metadata "+contract
	coverage.record(addr, network.Name, primary, source, primaryErr)
	if primaryErr == nil || network.ArchiveRPC == "" {
		return symbol, decimals, primaryErr
	}
	archive := evmRPC{ctx: r.ctx, endpoint: network.ArchiveRPC}
	err := archive.checkChain(network.ChainID)
	if err == nil {
		symbol, decimals, err = archive.tokenMetadata(contract, block)
	}
	var backup Coverage
	backup.record(addr, network.Name, providerHost(network.ArchiveRPC), source, err)
	coverage.mergeFallback(backup, primary)
	if err != nil {
		return "", 0, fmt.Errorf("primary: %v; archive: %w", primaryErr, err)
	}
	return symbol, decimals, nil
}

func (r *evmRPC) tokenMetadata(contract, blockTag string) (string, int, error) {
	var decimals string
	if err := r.call("eth_call", []any{map[string]string{"to": contract, "data": "0x313ce567"}, blockTag}, &decimals); err != nil {
		return "", 0, err
	}
	scale, err := strconv.ParseUint(decimals, 0, 8)
	if err != nil {
		return "", 0, fmt.Errorf("invalid ERC-20 decimals for %s", contract)
	}
	var symbol string
	_ = r.call("eth_call", []any{map[string]string{"to": contract, "data": "0x95d89b41"}, blockTag}, &symbol)
	return rpcTokenSymbol(symbol), int(scale), nil
}

func rpcAmount(value string, decimals int) (float64, error) {
	if !strings.HasPrefix(value, "0x") || len(value) > 66 {
		return 0, fmt.Errorf("invalid RPC numeric value")
	}
	integer, ok := new(big.Int).SetString(value[2:], 16)
	if !ok || integer.Sign() < 0 {
		return 0, fmt.Errorf("invalid RPC numeric value")
	}
	denominator := new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(decimals)), nil)
	amount, _ := new(big.Rat).SetFrac(integer, denominator).Float64()
	return amount, nil
}

func rpcTokenSymbol(encoded string) string {
	data, err := hex.DecodeString(strings.TrimPrefix(encoded, "0x"))
	if err != nil {
		return "TOKEN"
	}
	if len(data) >= 64 {
		offset := new(big.Int).SetBytes(data[:32])
		if offset.Cmp(big.NewInt(32)) != 0 {
			return "TOKEN"
		}
		length := new(big.Int).SetBytes(data[32:64])
		if !length.IsUint64() || length.Uint64() > uint64(len(data)-64) {
			return "TOKEN"
		}
		data = data[64 : 64+int(length.Uint64())]
	} else if len(data) == 32 {
		data = bytes.TrimRight(data, "\x00")
	} else {
		return "TOKEN"
	}
	symbol := strings.TrimSpace(string(data))
	if symbol == "" || len(symbol) > 32 || strings.ContainsAny(symbol, "\r\n\t") {
		return "TOKEN"
	}
	return symbol
}
