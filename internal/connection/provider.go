package connection

import (
	"context"
	"encoding/json"
	"fmt"
	"math/big"
	"net/url"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/d3xm0s/chainhound/internal/chainreg"
	"github.com/d3xm0s/chainhound/internal/evmx"
	"github.com/d3xm0s/chainhound/internal/netx"
	"github.com/d3xm0s/chainhound/internal/quantity"
	"github.com/d3xm0s/chainhound/internal/routescan"
	"github.com/d3xm0s/chainhound/internal/safe"
)

const indexedBlocks = "https://api.routescan.io/v2/network/mainnet/evm/1/blocks?limit=1"

type Provider struct {
	http      *netx.Client
	rpc       *evmx.Client
	pageSize  int
	pageLimit int
}

func NewProvider() *Provider {
	return &Provider{
		http: netx.New(netx.Options{Pace: map[string]time.Duration{"api.routescan.io": 500 * time.Millisecond}, Retries: 1}),
		rpc:  evmx.NewClient(nil), pageSize: 500, pageLimit: 12,
	}
}

// Head returns a block both finalized on Ethereum and present in the history index.
func (p *Provider) Head(ctx context.Context) (int64, error) {
	var tip struct {
		Items []struct {
			Number  int64
			ChainID string
		}
	}
	if err := p.http.GetJSON(ctx, indexedBlocks, &tip, netx.WithCache(12*time.Second)); err != nil {
		return 0, fmt.Errorf("Routescan index head: %w", err)
	}
	if len(tip.Items) == 0 || tip.Items[0].ChainID != "1" || tip.Items[0].Number <= 0 {
		return 0, fmt.Errorf("Routescan returned an invalid Ethereum index head")
	}
	chain, _ := chainreg.ByKey("ethereum")
	resp, err := p.rpc.Batch(ctx, chain, []evmx.Call{{Method: "eth_getBlockByNumber", Params: []any{"finalized", false}}})
	if err != nil {
		return 0, fmt.Errorf("Ethereum finalized head: %w", err)
	}
	var block struct{ Number string }
	if len(resp) != 1 || resp[0].Err != nil || json.Unmarshal(resp[0].Result, &block) != nil || !strings.HasPrefix(block.Number, "0x") {
		return 0, fmt.Errorf("Ethereum RPC returned no finalized block")
	}
	number, err := strconv.ParseInt(block.Number[2:], 16, 64)
	if err != nil || number <= 0 {
		return 0, fmt.Errorf("invalid finalized block number")
	}
	return min(number, tip.Items[0].Number), nil
}

type historyFeed struct{ action, kind string }

var feeds = [...]historyFeed{
	{"txlist", "native"}, {"txlistinternal", "internal"}, {"tokentx", "erc20"},
	{"tokennfttx", "erc721"}, {"token1155tx", "erc1155"},
}

// History retains results from independent feeds when one feed fails.
func (p *Provider) History(ctx context.Context, address string, from, to int64) History {
	var parts [len(feeds)]History
	var wg sync.WaitGroup
	for i, feed := range feeds {
		wg.Add(1)
		go func(i int, f historyFeed) {
			defer wg.Done()
			defer safe.Recover(func(fault error) {
				parts[i] = History{Gaps: []string{fmt.Sprintf("Routescan %s %s [%d-%d]: %s", f.kind, address, from, to, fault)}}
			})
			parts[i] = p.readFeed(ctx, strings.ToLower(address), from, to, f)
		}(i, feed)
	}
	wg.Wait()
	var h History
	for _, part := range parts {
		h.Events = append(h.Events, part.Events...)
		h.Gaps = append(h.Gaps, part.Gaps...)
	}
	return h
}

type historyRow struct {
	BlockNumber, TimeStamp, TransactionIndex, LogIndex json.Number
	Hash, From, To, ContractAddress                    string
	IsError                                            string
	ReceiptStatus                                      string `json:"txreceipt_status"`
	Type, CallType, TraceID                            string
	Value, TokenDecimal, TokenID, TokenValue           json.Number
	TokenSymbol                                        string
}

func (p *Provider) readFeed(ctx context.Context, address string, from, to int64, feed historyFeed) History {
	var h History
	query := url.Values{"module": {"account"}, "action": {feed.action}, "address": {address},
		"startblock": {strconv.FormatInt(from, 10)}, "endblock": {strconv.FormatInt(to, 10)},
		"sort": {"asc"}, "offset": {strconv.Itoa(p.pageSize)}}
	note := func(reason string) {
		h.Gaps = append(h.Gaps, fmt.Sprintf("Routescan %s %s [%d-%d]: %s", feed.kind, address, from, to, reason))
	}
	var previous []historyRow
	lastBlock := from
	for page := 1; page <= p.pageLimit; page++ {
		query.Set("page", strconv.Itoa(page))
		var reply struct {
			Status, Message string
			Result          json.RawMessage
		}
		if err := p.http.GetJSON(ctx, routescan.EthereumAPI+"?"+query.Encode(), &reply); err != nil {
			note(err.Error())
			return h
		}
		var rows []historyRow
		err := json.Unmarshal(reply.Result, &rows)
		empty := reply.Status == "0" && strings.EqualFold(reply.Message, "No transactions found") && err == nil && rows != nil && len(rows) == 0
		if empty {
			return h
		}
		if reply.Status != "1" || err != nil || rows == nil || len(rows) > p.pageSize {
			note(fmt.Sprintf("invalid page %d (status %q, message %.120q)", page, reply.Status, reply.Message))
			return h
		}
		if len(rows) > 0 && reflect.DeepEqual(previous, rows) {
			note("pagination repeated a page")
			return h
		}
		invalid := 0
		for _, row := range rows {
			block, err := row.BlockNumber.Int64()
			if err != nil || block < lastBlock || block > to {
				note("out-of-range or unordered page")
				return h
			}
			lastBlock = block
			event, keep, err := row.event(feed.kind, address, block)
			if err != nil {
				invalid++
				continue
			}
			if keep {
				h.Events = append(h.Events, event)
			}
		}
		if invalid > 0 {
			note(fmt.Sprintf("page %d contained %d invalid transfer records", page, invalid))
		}
		if len(rows) < p.pageSize {
			return h
		}
		previous = rows
	}
	note(fmt.Sprintf("limit of %d records reached at block %d", p.pageLimit*p.pageSize, lastBlock))
	return h
}

const nullAddress = "0x0000000000000000000000000000000000000000"

func position(raw json.Number) int64 {
	n, err := raw.Int64()
	if err != nil || n < 0 {
		return -1
	}
	return n
}

func unsigned(s string) (*big.Int, bool) {
	return quantity.Uint256(s, 10)
}

func displayAmount(n *big.Int, decimals int64) string {
	if decimals == 0 {
		return n.String()
	}
	s := n.String()
	if len(s) <= int(decimals) {
		s = strings.Repeat("0", int(decimals)-len(s)+1) + s
	}
	cut := len(s) - int(decimals)
	return strings.TrimRight(strings.TrimRight(s[:cut]+"."+s[cut:], "0"), ".")
}

func (r historyRow) event(kind, address string, block int64) (Event, bool, error) {
	var e Event
	native := kind == "native" || kind == "internal"
	if r.IsError == "1" || r.ReceiptStatus == "0" {
		return e, false, nil
	}
	if kind == "internal" {
		switch strings.ToLower(r.Type) {
		case "delegatecall", "callcode", "staticcall", "reward":
			return e, false, nil
		case "call", "create", "create2", "selfdestruct", "suicide":
		default:
			return e, false, fmt.Errorf("unknown trace type")
		}
		switch strings.ToLower(r.CallType) {
		case "delegatecall", "callcode", "staticcall":
			return e, false, nil
		}
	}
	amount := r.Value.String()
	switch kind {
	case "erc721":
		amount = "1"
	case "erc1155":
		amount = r.TokenValue.String()
	}
	quantity, ok := unsigned(amount)
	if !ok {
		return e, false, fmt.Errorf("invalid quantity")
	}
	if quantity.Sign() == 0 {
		return e, false, nil
	}
	from, to := strings.ToLower(r.From), strings.ToLower(r.To)
	if to == "" && native {
		to = strings.ToLower(r.ContractAddress)
	}
	if !evmx.IsAddress(from) || !evmx.IsAddress(to) || (from != address && to != address) {
		return e, false, fmt.Errorf("invalid endpoints")
	}
	if from == nullAddress || to == nullAddress || from == to {
		return e, false, nil
	}
	if native && r.IsError != "0" && r.ReceiptStatus != "1" {
		return e, false, fmt.Errorf("unknown execution status")
	}
	ts, err := r.TimeStamp.Int64()
	if err != nil || ts <= 0 || !evmx.IsHash(r.Hash) {
		return e, false, fmt.Errorf("invalid event location")
	}
	e = Event{From: from, To: to, Kind: kind, Block: block, Timestamp: ts, TxID: strings.ToLower(r.Hash),
		TxIndex: position(r.TransactionIndex), LogIndex: position(r.LogIndex)}
	var decimals int64
	if native {
		e.Asset, e.AssetID = "ETH", "native"
		decimals = 18
		if kind == "native" {
			e.EventID = "native"
		} else if r.TraceID != "" {
			e.EventID = "trace:" + r.TraceID
		}
	} else {
		e.AssetID = strings.ToLower(r.ContractAddress)
		if !evmx.IsAddress(e.AssetID) || e.AssetID == nullAddress {
			return e, false, fmt.Errorf("invalid token contract")
		}
		e.Asset = r.TokenSymbol
		if e.Asset == "" {
			e.Asset = strings.ToUpper(kind)
		}
		if kind == "erc20" {
			decimals, err = r.TokenDecimal.Int64()
			if err != nil || decimals < 0 || decimals > 255 {
				return e, false, fmt.Errorf("invalid token decimals")
			}
		} else {
			id, ok := unsigned(r.TokenID.String())
			if !ok {
				return e, false, fmt.Errorf("invalid token ID")
			}
			e.TokenID = id.String()
		}
		if e.LogIndex >= 0 {
			e.EventID = "log:" + strconv.FormatInt(e.LogIndex, 10)
		}
	}
	e.AmountExact = displayAmount(quantity, decimals)
	return e, true, nil
}
