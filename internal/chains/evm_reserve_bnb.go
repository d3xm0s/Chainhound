package chains

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
)

const bnbScanHost = "https://bnbscan.com"
const bnbScanPageSize = 100

type bnbScanHealth struct {
	LatestBlock  *int64
	Completeness struct {
		Status                                string
		GapCount, MissingBlocks               *int64
		TrackedFromBlock, RetentionFloorBlock *int64
	}
}

func (h bnbScanHealth) covers(start, end int64) error {
	c := h.Completeness
	if c.Status != "ok" || c.GapCount == nil || *c.GapCount != 0 || c.MissingBlocks == nil || *c.MissingBlocks != 0 || h.LatestBlock == nil || c.TrackedFromBlock == nil || c.RetentionFloorBlock == nil {
		return fmt.Errorf("BNBScan cannot confirm contiguous index coverage")
	}
	floor := max(*c.TrackedFromBlock, *c.RetentionFloorBlock)
	if start < floor || end > *h.LatestBlock {
		return fmt.Errorf("BNBScan index covers blocks %d-%d, requested %d-%d", floor, *h.LatestBlock, start, end)
	}
	return nil
}

type bnbScanRow struct {
	BlockNumber                          *int64
	Hash, TxHash, FromAddress, ToAddress string
}

func bnbScanQuery(ctx context.Context, entity string, filter map[string]any, limit int) ([]bnbScanRow, error) {
	payload, err := json.Marshal(map[string]any{"entity": entity, "filter": filter, "orderBy": "asc", "limit": limit})
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, bnbScanHost+"/api/v1/query", bytes.NewReader(payload))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "Chainhound/1.0")
	resp, err := httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("BNBScan returned HTTP %d", resp.StatusCode)
	}
	var reply struct {
		Entity string
		Count  *int
		Data   []bnbScanRow
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20+1))
	if err != nil {
		return nil, err
	}
	if len(body) > 8<<20 {
		return nil, fmt.Errorf("BNBScan returned an oversized page")
	}
	if err := json.Unmarshal(body, &reply); err != nil {
		return nil, err
	}
	if reply.Entity != entity || reply.Data == nil || reply.Count == nil || *reply.Count != len(reply.Data) || len(reply.Data) > limit {
		return nil, fmt.Errorf("invalid BNBScan %s page", entity)
	}
	return reply.Data, nil
}

// The local BNBScan index is retained for a limited range. Its public health
// response bounds the gap-free span. Read that proof after both address lists
// so a prune that runs during the queries cannot turn old empty lists into proof.
func bnbScanPage(ctx context.Context, addr string, network evmNetwork, start, end int64) ([]portalEvent, int64, error) {
	addr = CanonicalAddress(addr)
	if network.ChainID != 56 || !reEVM.MatchString(addr) || start < 0 || end < start {
		return nil, start - 1, fmt.Errorf("invalid BNBScan query")
	}
	filter := map[string]any{"blockFrom": start, "blockTo": end, "address": addr}
	last := end
	candidates := make(map[string]int64)
	for _, entity := range []string{"transactions", "token_transfers"} {
		rows, err := bnbScanQuery(ctx, entity, filter, bnbScanPageSize)
		if err != nil {
			return nil, start - 1, err
		}
		prev := start
		for _, row := range rows {
			hash := row.Hash
			if entity == "token_transfers" {
				hash = row.TxHash
			}
			if row.BlockNumber == nil || *row.BlockNumber < prev || *row.BlockNumber > end || !validIndexedHash(hash) || (!strings.EqualFold(row.FromAddress, addr) && !strings.EqualFold(row.ToAddress, addr)) {
				return nil, start - 1, fmt.Errorf("BNBScan returned an invalid %s row", entity)
			}
			if b, exists := candidates[hash]; exists && b != *row.BlockNumber {
				return nil, start - 1, fmt.Errorf("conflicting BNBScan block for %s", hash)
			}
			candidates[hash] = *row.BlockNumber
			prev = *row.BlockNumber
		}
		if len(rows) == bnbScanPageSize {
			// The endpoint orders by block but does not tie-break within a
			// block. A full last block must be replayed, never offset past.
			last = min(last, prev-1)
		}
	}
	if last < start {
		return nil, start - 1, fmt.Errorf("BNBScan result at block %d reached its %d-row limit", start, bnbScanPageSize)
	}
	var health bnbScanHealth
	if err := getIndexedJSON(ctx, bnbScanHost+"/api/health", &health); err != nil {
		return nil, start - 1, fmt.Errorf("BNBScan index health: %w", err)
	}
	if err := health.covers(start, last); err != nil {
		return nil, start - 1, err
	}
	// Token rows are committed by a separate writer. Require evidence its
	// index has reached our upper bound, including when the address was quiet.
	tip, err := bnbScanQuery(ctx, "token_transfers", map[string]any{"blockFrom": last, "blockTo": *health.LatestBlock}, 1)
	if err != nil {
		return nil, start - 1, err
	}
	if len(tip) != 1 || tip[0].BlockNumber == nil || *tip[0].BlockNumber < last || *tip[0].BlockNumber > *health.LatestBlock || !validIndexedHash(tip[0].TxHash) {
		return nil, start - 1, fmt.Errorf("BNBScan token index has not confirmed block %d", last)
	}
	var events []portalEvent
	rpc := indexedRPC(ctx, network)
	for hash, block := range candidates {
		if block > last {
			continue
		}
		rows, err := indexedCandidateTransaction(rpc, hash, addr, network, block, block)
		if err != nil {
			return nil, start - 1, err
		}
		events = append(events, rows...)
	}
	return events, last, nil
}
