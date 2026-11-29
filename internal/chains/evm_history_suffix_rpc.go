package chains

import (
	"context"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/d3xm0s/chainhound/internal/quantity"
)

const polygonReceiptPageSize = 12

type polygonHistoryReceipt struct {
	evmRPCReceipt
	BlockNumber, TransactionIndex, ContractAddress string
}

func (r polygonHistoryReceipt) matches(block evmRPCBlock, index int) bool {
	return strings.EqualFold(r.Hash, block.Transactions[index].Hash) && strings.EqualFold(r.BlockHash, block.Hash) &&
		(r.Status == "0x0" || r.Status == "0x1") &&
		(r.BlockNumber == "" || r.BlockNumber == block.Number) &&
		(r.TransactionIndex == "" || r.TransactionIndex == fmt.Sprintf("0x%x", index))
}

// readPolygonHistoryBlock processes finalized transactions newest first. A
// partial page commits whole transactions, including all of their matching logs.
func readPolygonHistoryBlock(ctx context.Context, rpc *evmRPC, network evmNetwork, address, feed string, height int64, expectedHash string, remaining *int) ([]Transfer, int, string, error) {
	address = CanonicalAddress(address)
	if height < 0 || !reEVM.MatchString(address) || (feed != "native" && feed != "erc20") {
		return nil, 0, "", fmt.Errorf("invalid Polygon history request")
	}
	reader := *rpc
	reader.ctx = ctx
	block, err := reader.block(uint64(height), true)
	if err != nil {
		return nil, 0, "", err
	}
	if !validIndexedHash(block.Hash) || (expectedHash != "" && !strings.EqualFold(expectedHash, block.Hash)) {
		return nil, 0, "", fmt.Errorf("canonical Polygon block %d changed", height)
	}
	start := len(block.Transactions) - 1
	if remaining != nil {
		if *remaining < 0 || *remaining > start || expectedHash == "" {
			return nil, 0, "", fmt.Errorf("invalid position in Polygon block %d", height)
		}
		start = *remaining
	}
	if start < 0 {
		return nil, -1, block.Hash, nil
	}
	hashes := make(map[string]bool, len(block.Transactions))
	for _, tx := range block.Transactions {
		hash := strings.ToLower(tx.Hash)
		if !validIndexedHash(hash) || hashes[hash] {
			return nil, 0, "", fmt.Errorf("invalid transaction list in Polygon block %d", height)
		}
		hashes[hash] = true
	}

	var receipts []polygonHistoryReceipt
	if feed == "erc20" && remaining == nil {
		probe, cancel := context.WithTimeout(ctx, 2*time.Second)
		reader.ctx = probe
		err := reader.call("eth_getBlockReceipts", []any{block.Number}, &receipts)
		cancel()
		reader.ctx = ctx
		if err == nil && len(receipts) > len(block.Transactions) {
			return nil, 0, "", fmt.Errorf("Polygon block %d has receipts outside its transaction list", height)
		}
		if err != nil || len(receipts) != len(block.Transactions) {
			receipts = nil
		}
		for i, receipt := range receipts {
			if !receipt.matches(block, i) || receipt.Logs == nil {
				receipts = nil
				break
			}
		}
	}

	// A node without the bulk method still makes progress on every group
	// of verified receipts, even when none of those transactions match.
	stop := 0
	if feed == "erc20" && receipts == nil {
		stop = max(0, start-polygonReceiptPageSize+1)
	}
	cache := make(map[string]portalToken)
	var transfers []Transfer
	var coverage Coverage
	for index := start; index >= stop; index-- {
		readCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
		reader.ctx = readCtx
		rows, err := polygonTransactionTransfers(&reader, block, index, address, feed, network, receipts, cache, &coverage)
		cancel()
		if err != nil {
			if index == start {
				return nil, index, "", err
			}
			return transfers, index, block.Hash, err
		}
		transfers = append(transfers, rows...)
	}
	return transfers, stop - 1, block.Hash, nil
}

func polygonTransactionTransfers(rpc *evmRPC, block evmRPCBlock, index int, addr, feed string, network evmNetwork,
	receipts []polygonHistoryReceipt, cache map[string]portalToken, coverage *Coverage) ([]Transfer, error) {
	tx := block.Transactions[index]
	if err := rpc.ctx.Err(); err != nil {
		return nil, err
	}
	if feed == "native" {
		value, ok := quantity.Uint256(strings.TrimPrefix(tx.Value, "0x"), 16)
		if !ok || !strings.HasPrefix(tx.Value, "0x") || !reEVM.MatchString(tx.From) || (tx.To != "" && !reEVM.MatchString(tx.To)) {
			return nil, fmt.Errorf("invalid Polygon transaction %s", tx.Hash)
		}
		if value.Sign() == 0 || (tx.To != "" && !strings.EqualFold(tx.From, addr) && !strings.EqualFold(tx.To, addr)) {
			return nil, nil
		}
	}
	var receipt polygonHistoryReceipt
	if receipts != nil {
		receipt = receipts[index]
	} else {
		if err := rpc.call("eth_getTransactionReceipt", []any{tx.Hash}, &receipt); err != nil {
			return nil, err
		}
		if !receipt.matches(block, index) {
			return nil, fmt.Errorf("unverified Polygon receipt for %s", tx.Hash)
		}
	}
	if receipt.Status == "0x0" {
		return nil, nil
	}
	var b portalBlock
	b.Header.Number, _ = strconv.ParseInt(block.Number, 0, 64)
	b.Header.Timestamp, _ = strconv.ParseInt(block.Timestamp, 0, 64)
	if feed == "native" {
		if tx.To == "" {
			if !reEVM.MatchString(receipt.ContractAddress) {
				return nil, fmt.Errorf("missing created contract in Polygon receipt %s", tx.Hash)
			}
			tx.To = receipt.ContractAddress
		}
		status := 1
		b.Transactions = []portalTransaction{{Hash: tx.Hash, From: tx.From, To: tx.To, Value: tx.Value, Status: &status, TransactionIndex: index}}
	} else {
		if receipt.Logs == nil {
			return nil, fmt.Errorf("missing Polygon receipt logs for %s", tx.Hash)
		}
		seen := make(map[int]bool, len(receipt.Logs))
		for _, log := range receipt.Logs {
			pos, err := strconv.ParseUint(log.LogIndex, 0, 31)
			if err != nil || seen[int(pos)] || log.Removed || !strings.EqualFold(log.TxHash, tx.Hash) ||
				!strings.EqualFold(log.BlockHash, block.Hash) || log.BlockNumber != block.Number || !reEVM.MatchString(log.Address) || log.Topics == nil {
				return nil, fmt.Errorf("invalid Polygon receipt log for %s", tx.Hash)
			}
			seen[int(pos)] = true
			for _, topic := range log.Topics {
				if !validIndexedHash(topic) {
					return nil, fmt.Errorf("invalid log topic in Polygon receipt %s", tx.Hash)
				}
			}
			b.Logs = append(b.Logs, portalLog{TransactionHash: tx.Hash, Address: log.Address, Topics: log.Topics, Data: log.Data, LogIndex: int(pos), TransactionIndex: index})
		}
		sort.Slice(b.Logs, func(i, j int) bool { return b.Logs[i].LogIndex > b.Logs[j].LogIndex })
	}
	var rows []Transfer
	for _, event := range b.events(addr, network) {
		t, err := portalTransferAmount(event, rpc, network, addr, cache, coverage)
		if err != nil {
			return nil, err
		}
		rows = append(rows, t)
	}
	return rows, nil
}
