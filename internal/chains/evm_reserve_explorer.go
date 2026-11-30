package chains

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/d3xm0s/chainhound/internal/keys"
	"github.com/d3xm0s/chainhound/internal/quantity"
)

var blockbookInstances = map[string]string{
	"bsc": "https://bsc.trezor.io", "polygon": "https://pol.trezor.io",
	"arbitrum": "https://arb.trezor.io", "base": "https://base.trezor.io",
}

type indexHTTPError struct {
	status     int
	retryAfter time.Duration
}

func (e *indexHTTPError) Error() string { return fmt.Sprintf("HTTP %d", e.status) }

func getIndexedJSON(ctx context.Context, endpoint string, result any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return fmt.Errorf("invalid index endpoint")
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "Chainhound/1.0")
	for attempt := 0; ; attempt++ {
		resp, err := httpClient.Do(req)
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return fmt.Errorf("index connection failed")
		}
		if resp.StatusCode == http.StatusOK {
			defer resp.Body.Close()
			return json.NewDecoder(io.LimitReader(resp.Body, 8<<20)).Decode(result)
		}
		resp.Body.Close()
		delay := time.Second
		if retry := resp.Header.Get("Retry-After"); retry != "" {
			if seconds, err := strconv.ParseUint(retry, 10, 31); err == nil {
				delay = max(delay, time.Duration(seconds)*time.Second)
			} else if date, err := http.ParseTime(retry); err == nil {
				delay = max(delay, time.Until(date))
			}
		}
		if attempt > 0 || resp.StatusCode != http.StatusServiceUnavailable || delay > 2*time.Second {
			return &indexHTTPError{resp.StatusCode, delay}
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(delay):
		}
	}
}

func validIndexedHash(hash string) bool {
	if len(hash) != 66 || !strings.HasPrefix(hash, "0x") {
		return false
	}
	_, err := hex.DecodeString(hash[2:])
	return err == nil
}

// Blockbook's index includes token counterparties as well as transaction senders
// and recipients. Fetch receipts for its candidates: an index entry can also
// represent an NFT, a reverted transaction or an internal call.
func blockbookPage(ctx context.Context, addr string, network evmNetwork, from, to int64) ([]portalEvent, int64, error) {
	base := blockbookInstances[network.Name]
	if override := keys.BlockbookURL(network.Name); override != "" {
		base = strings.TrimRight(override, "/")
	}
	addr = CanonicalAddress(addr)
	if base == "" || !reEVM.MatchString(addr) || from < 0 || to < from {
		return nil, from - 1, fmt.Errorf("invalid Blockbook network, address or range")
	}
	var indexed struct{ BlockHash string }
	if err := getIndexedJSON(ctx, fmt.Sprintf("%s/api/v2/block-index/%d", base, to), &indexed); err != nil {
		return nil, from - 1, err
	}
	if !validIndexedHash(indexed.BlockHash) {
		return nil, from - 1, fmt.Errorf("Blockbook has no indexed hash for block %d", to)
	}
	rpc := indexedRPC(ctx, network)
	if err := rpc.checkChain(network.ChainID); err != nil {
		return nil, from - 1, err
	}
	last, err := rpc.block(uint64(to), false)
	if err != nil {
		return nil, from - 1, err
	}
	if !strings.EqualFold(last.Hash, indexed.BlockHash) {
		return nil, from - 1, fmt.Errorf("Blockbook and RPC disagree on block %d", to)
	}
	const pageSize = 64
	const pageLimit = 32
	seen := make(map[string]bool)
	var events []portalEvent
	for page := 1; page <= pageLimit; page++ {
		url := fmt.Sprintf("%s/api/v2/address/%s?details=txids&from=%d&to=%d&page=%d&pageSize=%d", base, addr, from, to, page, pageSize)
		var data struct {
			Page, TotalPages, ItemsOnPage int
			Address                       string
			Txs                           *int
			Txids                         []string
		}
		if err := getIndexedJSON(ctx, url, &data); err != nil {
			return nil, from - 1, err
		}
		if CanonicalAddress(data.Address) != addr || data.Page != page || data.ItemsOnPage != pageSize || data.Txs == nil ||
			*data.Txs < 0 || (data.TotalPages < page && data.TotalPages != -1) || len(data.Txids) > pageSize {
			return nil, from - 1, fmt.Errorf("incomplete Blockbook address page %d", page)
		}
		for _, hash := range data.Txids {
			if !validIndexedHash(hash) || seen[hash] {
				return nil, from - 1, fmt.Errorf("invalid or repeated Blockbook transaction on page %d", page)
			}
			seen[hash] = true
			rows, err := indexedCandidateTransaction(rpc, hash, addr, network, from, to)
			if err != nil {
				return nil, from - 1, err
			}
			events = append(events, rows...)
		}
		if data.TotalPages == page || (data.TotalPages == -1 && len(data.Txids) < pageSize) {
			return events, to, nil
		}
		if len(data.Txids) != pageSize {
			return nil, from - 1, fmt.Errorf("short intermediate Blockbook page %d", page)
		}
	}
	return nil, from - 1, fmt.Errorf("Blockbook address pagination limit reached")
}

func indexedCandidateTransaction(rpc *evmRPC, hash, addr string, network evmNetwork, from, to int64) ([]portalEvent, error) {
	var tx struct {
		evmRPCTransaction
		BlockHash, BlockNumber, TransactionIndex string
	}
	if err := rpc.call("eth_getTransactionByHash", []any{hash}, &tx); err != nil {
		return nil, err
	}
	number, err := strconv.ParseInt(tx.BlockNumber, 0, 64)
	index, idxErr := strconv.ParseUint(tx.TransactionIndex, 0, 31)
	amount, validValue := quantity.Uint256(strings.TrimPrefix(tx.Value, "0x"), 16)
	if err != nil || idxErr != nil || number < from || number > to || tx.Hash != hash || !reEVM.MatchString(tx.From) ||
		(tx.To != "" && !reEVM.MatchString(tx.To)) || !strings.HasPrefix(tx.Value, "0x") || !validValue || amount.Sign() < 0 || amount.BitLen() > 256 {
		return nil, fmt.Errorf("invalid indexed candidate transaction %s", hash)
	}
	header, err := rpc.block(uint64(number), false)
	if err != nil {
		return nil, err
	}
	if header.Hash != tx.BlockHash {
		return nil, fmt.Errorf("indexed transaction %s is outside its canonical block", hash)
	}
	receipt, err := rpc.receipt(hash, tx.BlockHash)
	if err != nil || receipt.Status == "0x0" {
		return nil, err
	}
	if receipt.Logs == nil {
		return nil, fmt.Errorf("missing RPC receipt logs for %s", hash)
	}
	var b portalBlock
	b.Header.Number = number
	b.Header.Timestamp, _ = strconv.ParseInt(header.Timestamp, 0, 64)
	status := 1
	b.Transactions = []portalTransaction{{Hash: hash, From: tx.From, To: tx.To, Value: tx.Value, TransactionIndex: int(index), Status: &status}}
	for _, log := range receipt.Logs {
		logIndex, err := strconv.ParseUint(log.LogIndex, 0, 31)
		if err != nil || log.Removed || log.TxHash != hash || log.BlockHash != tx.BlockHash || log.BlockNumber != tx.BlockNumber || !reEVM.MatchString(log.Address) || log.Topics == nil {
			return nil, fmt.Errorf("invalid RPC receipt log for %s", hash)
		}
		b.Logs = append(b.Logs, portalLog{TransactionHash: hash, Address: log.Address, Topics: log.Topics, Data: log.Data,
			LogIndex: int(logIndex), TransactionIndex: int(index)})
	}
	return b.events(addr, network), nil
}
