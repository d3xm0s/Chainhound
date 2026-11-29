package chains

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Bor emits this distinct event for positive native value movements. Its
// separate fee event and ERC-20 Transfer events must never count as POL history.
const polygonNativeSystem = "0x0000000000000000000000000000000000001010"
const polygonNativeTransfer = "0xe6497e3ee548a3372136af2fcb0696db31fc6cf20260707645068bd3fe97f3c4"

// Request just one matching event. Only the index's explicit successful
// empty-list response can establish absence across a range.
func polygonNativeLog(ctx context.Context, n evmNetwork, lo, hi int64, pos int, topic string) ([]evmRPCLog, bool) {
	q := url.Values{
		"module": {"logs"}, "action": {"getLogs"}, "address": {polygonNativeSystem},
		"fromBlock": {strconv.FormatInt(lo, 10)}, "toBlock": {strconv.FormatInt(hi, 10)},
		"topic0": {polygonNativeTransfer}, "page": {"1"}, "offset": {"1"},
	}
	if pos != 0 {
		q.Set(fmt.Sprintf("topic%d", pos), topic)
		q.Set(fmt.Sprintf("topic0_%d_opr", pos), "and")
	}
	reply, err := ledgerScanQuery(ctx, n, q)
	var logs []evmRPCLog
	if err != nil || json.Unmarshal(reply.Result, &logs) != nil || logs == nil {
		return nil, false
	}
	if len(logs) == 0 {
		return logs, reply.Status == "0" && strings.EqualFold(reply.Message, "No records found")
	}
	return logs, reply.Status == "1" && reply.Message == "OK" && len(logs) == 1
}

func polygonLogIndex(s string) (uint64, error) {
	if s == "0x" { // Etherscan renders zero this way.
		return 0, nil
	}
	return strconv.ParseUint(s, 0, 32)
}

func samePolygonLog(a, b evmRPCLog) bool {
	x, ex := polygonLogIndex(a.LogIndex)
	y, ey := polygonLogIndex(b.LogIndex)
	return !a.Removed && !b.Removed && x == y && ex == nil && ey == nil &&
		a.BlockHash == b.BlockHash && a.TxHash == b.TxHash && a.BlockNumber == b.BlockNumber &&
		a.Address == b.Address && a.Data == b.Data && slices.Equal(a.Topics, b.Topics)
}

func canonicalPolygonNativeLog(ctx context.Context, n evmNetwork, log evmRPCLog, high int64) (int64, bool) {
	height, err := strconv.ParseInt(log.BlockNumber, 0, 64)
	if err != nil || height < 0 || height > high || log.Removed || log.Address != polygonNativeSystem ||
		!validIndexedHash(log.BlockHash) || !validIndexedHash(log.TxHash) || len(log.Topics) != 4 ||
		log.Topics[0] != polygonNativeTransfer || log.Topics[1] != "0x000000000000000000000000"+polygonNativeSystem[2:] ||
		len(log.Data) != 322 || !strings.HasPrefix(log.Data, "0x") {
		return 0, false
	}
	for _, topic := range log.Topics[2:] {
		if !validIndexedHash(topic) || !strings.HasPrefix(topic, "0x000000000000000000000000") {
			return 0, false
		}
	}
	if _, err := hex.DecodeString(log.Data[2:]); err != nil || strings.Trim(log.Data[2:66], "0") == "" {
		return 0, false
	}
	rpc := indexedRPC(ctx, n)
	block, err := rpc.block(uint64(height), false)
	if err != nil || block.Hash != log.BlockHash {
		return 0, false
	}
	receipt, err := rpc.receipt(log.TxHash, block.Hash)
	if err != nil || receipt.Status != "0x1" {
		return 0, false
	}
	for _, event := range receipt.Logs {
		if samePolygonLog(event, log) {
			return height, true
		}
	}
	return 0, false
}

// A busy token contract can have millions of zero-value calls. Skip an empty
// native suffix only after checking both address filters against a real Bor
// receipt. Blocks older than the control remain on the normal account reader.
func polygonEmptyNativeFloor(ctx context.Context, n evmNetwork, addr string, high int64, rows []ledgerHistoryRow) (int64, bool) {
	if len(rows) == 0 {
		return 0, false
	}
	for _, row := range rows {
		if row.Value != "0" {
			return 0, false
		}
	}
	ctx, cancel := context.WithTimeout(ctx, 16*time.Second)
	defer cancel()
	global, ok := polygonNativeLog(ctx, n, 0, high, 0, "")
	if !ok || len(global) != 1 {
		return 0, false
	}
	control := global[0]
	floor, ok := canonicalPolygonNativeLog(ctx, n, control, high)
	if !ok {
		return 0, false
	}
	topic := "0x000000000000000000000000" + addr[2:]
	for _, pos := range []int{2, 3} {
		hits, ok := polygonNativeLog(ctx, n, floor, high, pos, topic)
		if !ok || len(hits) != 0 {
			return 0, false
		}
		test, ok := polygonNativeLog(ctx, n, floor, floor, pos, control.Topics[pos])
		if !ok || len(test) != 1 || !samePolygonLog(test[0], control) {
			return 0, false
		}
	}
	return floor, true
}
