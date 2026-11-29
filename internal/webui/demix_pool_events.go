package webui

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/d3xm0s/chainhound/internal/chainreg"
	"github.com/d3xm0s/chainhound/internal/chains"
	"github.com/d3xm0s/chainhound/internal/demix"
	"github.com/d3xm0s/chainhound/internal/evmx"
	"github.com/d3xm0s/chainhound/internal/netx"
	"github.com/d3xm0s/chainhound/internal/routescan"
)

const poolEventWindow = 601

const (
	poolDepositTopic    = "0xa945e51eec50ab98c161376f0db4cf2aeba3ec92755fe2fcd388bdbbb80ff196"
	poolWithdrawalTopic = "0xe9e508bad6d4c3227e881ca19068f099da81b5164dd6d62b2eaf1e8bc6c34931"
)

type poolLog struct {
	Address, Data, TransactionHash, BlockNumber, LogIndex string
	Topics                                                []string
	Removed                                               bool
}

type poolEvent struct {
	Kind      string  `json:"kind"`
	Block     uint64  `json:"block"`
	LogIndex  uint64  `json:"log_index"`
	Tx        string  `json:"tx"`
	Amount    string  `json:"amount_wei"`
	Fee       string  `json:"fee_wei,omitempty"`
	Recipient string  `json:"recipient,omitempty"`
	Relayer   string  `json:"relayer,omitempty"`
	Leaf      *uint64 `json:"leaf_index,omitempty"`
}

func decodePoolLog(log poolLog, pool, denomination string, from, to uint64) (poolEvent, error) {
	var event poolEvent
	invalid := errors.New("invalid Ethereum pool event")
	if log.Removed || !strings.EqualFold(log.Address, pool) || !evmx.IsHash(log.TransactionHash) ||
		len(log.Topics) != 2 || !evmx.IsHash(log.Topics[1]) || !strings.HasPrefix(log.Data, "0x") {
		return event, invalid
	}
	block, err := strconv.ParseUint(log.BlockNumber, 0, 64)
	if err != nil || block < from || block > to {
		return event, invalid
	}
	index, err := strconv.ParseUint(log.LogIndex, 0, 64)
	if err != nil {
		return event, invalid
	}
	data, err := hex.DecodeString(log.Data[2:])
	if err != nil {
		return event, invalid
	}
	event = poolEvent{Block: block, LogIndex: index, Tx: log.TransactionHash, Amount: denomination}
	switch log.Topics[0] {
	case poolDepositTopic:
		if len(data) != 64 {
			return event, invalid
		}
		leaf := new(big.Int).SetBytes(data[:32])
		if leaf.BitLen() > 32 {
			return event, invalid
		}
		i := leaf.Uint64()
		event.Kind = "deposit"
		event.Leaf = &i
	case poolWithdrawalTopic:
		if len(data) != 96 || new(big.Int).SetBytes(data[:12]).Sign() != 0 || !strings.HasPrefix(log.Topics[1], "0x000000000000000000000000") {
			return event, invalid
		}
		total, _ := new(big.Int).SetString(denomination, 10)
		fee := new(big.Int).SetBytes(data[64:])
		if fee.Cmp(total) > 0 {
			return event, invalid
		}
		event.Kind = "withdrawal"
		event.Recipient = "0x" + hex.EncodeToString(data[12:32])
		event.Relayer = "0x" + strings.ToLower(log.Topics[1][26:])
		event.Fee = fee.String()
		event.Amount = total.Sub(total, fee).String()
	default:
		return event, invalid
	}
	return event, nil
}

type poolRPC interface {
	Batch(context.Context, chainreg.Chain, []evmx.Call) ([]evmx.Reply, error)
}

type poolIndexRead func(context.Context, string, any, ...netx.Option) error

type poolBlock struct {
	Number string
	Hash   string
}

func (b poolBlock) height() (uint64, error) {
	if !strings.HasPrefix(b.Number, "0x") || !evmx.IsHash(b.Hash) {
		return 0, errors.New("invalid finalized header")
	}
	n, err := strconv.ParseUint(b.Number[2:], 16, 64)
	if err != nil || n == 0 {
		return 0, errors.New("invalid finalized height")
	}
	return n, nil
}

func poolCall(ctx context.Context, rpc poolRPC, chain chainreg.Chain, call evmx.Call, out any) error {
	primary, cancel := context.WithTimeout(ctx, 7*time.Second)
	defer cancel()
	replies, err := rpc.Batch(primary, chain, []evmx.Call{call})
	if err != nil {
		return err
	}
	if len(replies) != 1 || replies[0].Err != nil || replies[0].Null() {
		return errors.New("Ethereum RPC could not serve " + call.Method)
	}
	return json.Unmarshal(replies[0].Result, out)
}

func finalizedPoolHeight(ctx context.Context, rpc poolRPC, chain chainreg.Chain, index poolIndexRead) (uint64, error) {
	var head poolBlock
	if err := poolCall(ctx, rpc, chain, evmx.Call{Method: "eth_getBlockByNumber", Params: []any{"finalized", false}}, &head); err == nil {
		if n, err := head.height(); err == nil {
			return n, nil
		}
	}
	var reply struct{ Result poolBlock }
	err := index(ctx, routescan.EthereumAPI+"?module=proxy&action=eth_getBlockByNumber&tag=finalized&boolean=false", &reply, netx.WithCache(8*time.Second))
	if err != nil {
		return 0, err
	}
	return reply.Result.height()
}

func indexedPoolLogs(ctx context.Context, get poolIndexRead, address string, from, to uint64) ([]poolLog, error) {
	const capRows = 1000
	var reply struct {
		Status, Message string
		Result          []poolLog
	}
	q := url.Values{"module": {"logs"}, "action": {"getLogs"}, "address": {address}, "fromBlock": {strconv.FormatUint(from, 10)}, "toBlock": {strconv.FormatUint(to, 10)}, "page": {"1"}, "offset": {strconv.Itoa(capRows)}}
	if err := get(ctx, routescan.EthereumAPI+"?"+q.Encode(), &reply); err != nil {
		return nil, err
	}
	validEmpty := reply.Status == "0" && (strings.EqualFold(reply.Message, "No records found") || strings.EqualFold(reply.Message, "No logs found")) && len(reply.Result) == 0
	if reply.Result == nil || !(reply.Status == "1" && strings.EqualFold(reply.Message, "OK") || validEmpty) {
		return nil, errors.New("Routescan reported a logs error")
	}
	if len(reply.Result) < capRows {
		return reply.Result, nil
	}
	if from == to {
		return nil, errors.New("Routescan log ceiling reached in a single block")
	}
	mid := from + (to-from)/2
	left, err := indexedPoolLogs(ctx, get, address, from, mid)
	if err != nil {
		return nil, err
	}
	right, err := indexedPoolLogs(ctx, get, address, mid+1, to)
	if err != nil {
		return nil, err
	}
	return append(left, right...), nil
}

func decodedPoolEvents(logs []poolLog, address, wei string, from, to uint64) ([]poolEvent, error) {
	if logs == nil {
		return nil, errors.New("provider returned no log array")
	}
	events := make([]poolEvent, 0, len(logs))
	for _, log := range logs {
		// The archive filters by emitting contract. Constructors may emit other events.
		if len(log.Topics) > 0 && evmx.IsHash(log.Topics[0]) && log.Topics[0] != poolDepositTopic && log.Topics[0] != poolWithdrawalTopic {
			n, err := strconv.ParseUint(log.BlockNumber, 0, 64)
			if err != nil || n < from || n > to || !strings.EqualFold(log.Address, address) || log.Removed {
				return nil, errors.New("unrelated archive log")
			}
			continue
		}
		event, err := decodePoolLog(log, address, wei, from, to)
		if err != nil {
			return nil, err
		}
		events = append(events, event)
	}
	sort.Slice(events, func(i, j int) bool {
		a, b := events[i], events[j]
		if a.Block != b.Block {
			return a.Block > b.Block
		}
		return a.LogIndex > b.LogIndex
	})
	for i := 1; i < len(events); i++ {
		if events[i].Block == events[i-1].Block && events[i].LogIndex == events[i-1].LogIndex {
			return nil, errors.New("duplicate pool event")
		}
	}
	return events, nil
}

func readPoolEvents(ctx context.Context, rpc poolRPC, chain chainreg.Chain, get poolIndexRead, address, wei string, from, to uint64) ([]poolEvent, string, error) {
	filter := map[string]any{"fromBlock": fmt.Sprintf("0x%x", from), "toBlock": fmt.Sprintf("0x%x", to), "address": address, "topics": [][]string{{poolDepositTopic, poolWithdrawalTopic}}}
	var logs []poolLog
	err := poolCall(ctx, rpc, chain, evmx.Call{Method: "eth_getLogs", Params: []any{filter}}, &logs)
	primaryEmpty := false
	if err == nil {
		events, decodeErr := decodedPoolEvents(logs, address, wei, from, to)
		if decodeErr == nil && len(events) > 0 {
			return events, "Ethereum RPC", nil
		}
		primaryEmpty = decodeErr == nil
	}
	var tip struct {
		Items []struct {
			Number  uint64
			ChainID string
		}
	}
	if err = get(ctx, "https://api.routescan.io/v2/network/mainnet/evm/1/blocks?limit=1", &tip, netx.WithCache(8*time.Second)); err != nil {
		return nil, "", err
	}
	if len(tip.Items) != 1 || tip.Items[0].ChainID != "1" || tip.Items[0].Number == 0 || tip.Items[0].Number < to {
		return nil, "", errors.New("range exceeds Routescan's indexed Ethereum head")
	}
	logs, err = indexedPoolLogs(ctx, get, address, from, to)
	if err != nil {
		return nil, "", err
	}
	events, err := decodedPoolEvents(logs, address, wei, from, to)
	if err != nil {
		return nil, "", err
	}
	if len(events) == 0 {
		if !primaryEmpty {
			return nil, "", errors.New("empty fallback window could not be corroborated on Ethereum")
		}
		return events, "Ethereum RPC + Routescan", nil
	}
	return events, "Routescan", nil
}

func demixPoolEventsHandler(rpc poolRPC, index poolIndexRead) http.HandlerFunc {
	ch, _ := chainreg.ByKey("ethereum")
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		fail := func(status int, msg string) { writeJSON(w, status, map[string]string{"error": msg}) }
		if r.Method != http.MethodGet {
			w.Header().Set("Allow", "GET")
			fail(405, "GET required")
			return
		}
		q := r.URL.Query()
		address := chains.UserAddress(q.Get("address"))
		_, wei, ok := demix.PoolDenomination(address)
		from, fromErr := strconv.ParseUint(q.Get("from_block"), 10, 63)
		to, toErr := strconv.ParseUint(q.Get("to_block"), 10, 63)
		if !ok || fromErr != nil || toErr != nil || to < from || to-from >= poolEventWindow {
			fail(400, "a known ETH pool and a range of 1 to 601 blocks are required")
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 40*time.Second)
		defer cancel()
		height, err := finalizedPoolHeight(ctx, rpc, ch, index)
		if err != nil {
			fail(502, "could not verify the finalized Ethereum block")
			return
		}
		if to > height {
			fail(400, "range exceeds the finalized Ethereum block")
			return
		}
		events, source, err := readPoolEvents(ctx, rpc, ch, index, address, wei, from, to)
		if err != nil {
			fail(502, err.Error())
			return
		}
		writeJSON(w, 200, struct {
			From   uint64      `json:"from_block"`
			To     uint64      `json:"to_block"`
			Source string      `json:"source"`
			Events []poolEvent `json:"events"`
		}{from, to, source, events})
	}
}
