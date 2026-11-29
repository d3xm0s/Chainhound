package evmx

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"strings"
	"sync"
	"time"

	"github.com/d3xm0s/chainhound/internal/chainreg"
	"github.com/d3xm0s/chainhound/internal/safe"
)

// ErrNotFound - every endpoint of the chain answered and none knows the transaction
var ErrNotFound = errors.New("transaction not found")

const (
	locateTimeout    = 8 * time.Second // budget to find a hash on one chain
	txCacheLimit     = 512
	plainTransferGas = 21000 // gas of a value transfer that executes no code
)

// notes the decoder attaches to a transaction
const (
	notePending       = "pending: the transaction is not mined yet, nothing has moved"
	noteNoReceipt     = "the receipt is not served by any public endpoint: status, fee and token movements are unknown"
	noteNoTimestamp   = "block timestamp could not be loaded"
	noteReverted      = "reverted: no value moved, the fee was still paid"
	noteStatusAssumed = "status inferred: receipts before the Byzantium fork carry no status code"
	noteCreation      = "contract creation"
)

// Location - a chain on which a transaction hash resolved
type Location struct {
	Chain   chainreg.Chain
	Pending bool // known to a node but not mined yet

	client   *Client
	endpoint string          // endpoint that served the transaction, asked first for the rest
	raw      json.RawMessage // transaction object as the node returned it
}

// FindTx - look a hash up on every registered EVM chain in parallel. Public
// nodes prune history differently, so every endpoint of a chain is asked and
// one positive answer is enough. failed maps chain key to the reason when the
// outcome on that chain is uncertain; a clean miss is not listed.
func FindTx(ctx context.Context, hash string) (found []Location, failed map[string]string) {
	return rpc.FindTx(ctx, chainreg.EVM(), hash)
}

// FindTx - see the package level function, restricted to the given chains
func (c *Client) FindTx(ctx context.Context, chains []chainreg.Chain, hash string) (found []Location, failed map[string]string) {
	if !IsHash(hash) {
		return nil, nil
	}
	hash = strings.ToLower(hash)
	type outcome struct {
		loc *Location
		err error
	}
	results := make([]outcome, len(chains))
	var wg sync.WaitGroup
	for i, ch := range chains {
		wg.Add(1)
		go func(i int, ch chainreg.Chain) {
			defer wg.Done()
			defer safe.Recover(func(f error) { results[i] = outcome{nil, f} })
			cctx, cancel := context.WithTimeout(ctx, locateTimeout)
			defer cancel()
			loc, err := c.locate(cctx, ch, hash)
			results[i] = outcome{loc, err}
		}(i, ch)
	}
	wg.Wait()
	for i, r := range results {
		switch {
		case r.loc != nil:
			found = append(found, *r.loc)
		case r.err != nil:
			if failed == nil {
				failed = map[string]string{}
			}
			failed[chains[i].Key] = r.err.Error()
		}
	}
	return found, failed
}

// locate - ask every endpoint of one chain for the transaction at once.
// (nil, nil) is a clean miss: all endpoints answered and none has the hash.
func (c *Client) locate(ctx context.Context, ch chainreg.Chain, hash string) (*Location, error) {
	eps := c.endpoints(ch)
	if len(eps) == 0 {
		return nil, errors.New("no rpc endpoint registered")
	}
	type answer struct {
		endpoint string
		reply    Reply
		err      error
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	answers := make(chan answer, len(eps))
	call := []Call{{Method: "eth_getTransactionByHash", Params: []any{hash}}}
	for _, ep := range eps {
		go func(ep string) {
			defer safe.Recover(func(f error) { answers <- answer{endpoint: ep, err: f} })
			replies, err := c.BatchOn(ctx, ep, call)
			a := answer{endpoint: ep, err: err}
			if err == nil {
				a.reply = replies[0]
				if a.reply.Err != nil {
					a.err = a.reply.Err
				}
			}
			answers <- a
		}(ep)
	}

	misses, trusted := 0, 0
	var firstErr error
	for range eps {
		a := <-answers
		switch {
		case a.err != nil:
			if firstErr == nil {
				firstErr = a.err
			}
		case a.reply.Null():
			misses++
			if !historyLimited(a.endpoint) {
				trusted++
			}
		default:
			var head struct {
				Hash        string  `json:"hash"`
				BlockNumber *string `json:"blockNumber"`
			}
			if err := json.Unmarshal(a.reply.Result, &head); err != nil || !strings.EqualFold(head.Hash, hash) {
				if firstErr == nil {
					firstErr = fmt.Errorf("%s: malformed transaction object", hostOf(a.endpoint))
				}
				continue
			}
			c.setPreferred(ch.Key, a.endpoint)
			return &Location{
				Chain: ch, Pending: head.BlockNumber == nil,
				client: c, endpoint: a.endpoint, raw: a.reply.Result,
			}, nil
		}
	}
	switch {
	case firstErr == nil || trusted > 0:
		return nil, nil // a full-history endpoint said no, or everybody did
	case misses == 0:
		return nil, fmt.Errorf("no endpoint answered: %w", firstErr)
	}
	return nil, fmt.Errorf("not found on %d pruned endpoint(s), %d more did not answer: %w", misses, len(eps)-misses, firstErr)
}

// historyLimited - endpoints observed to drop or refuse old transactions:
// their "not found" does not settle the question while another endpoint is silent
func historyLimited(endpoint string) bool {
	host := hostOf(endpoint)
	return strings.HasSuffix(host, "publicnode.com") || strings.HasSuffix(host, ".drpc.org") ||
		host == "forno.celo.org" || host == "evm-rpc.sei-apis.com"
}

// DecodeTx - load and decode one transaction on one chain
func DecodeTx(ctx context.Context, chain chainreg.Chain, hash string) (*Tx, error) {
	return rpc.DecodeTx(ctx, chain, hash)
}

// DecodeTx - see the package level function
func (c *Client) DecodeTx(ctx context.Context, chain chainreg.Chain, hash string) (*Tx, error) {
	if !IsHash(hash) {
		return nil, fmt.Errorf("not an EVM transaction hash: %q", hash)
	}
	hash = strings.ToLower(hash)
	if tx, ok := cachedTx(chain.Key, hash); ok {
		return tx, nil
	}
	cctx, cancel := context.WithTimeout(ctx, locateTimeout)
	loc, err := c.locate(cctx, chain, hash)
	cancel()
	if loc == nil {
		if err != nil {
			return nil, fmt.Errorf("%s: %w", chain.Key, err)
		}
		return nil, ErrNotFound
	}
	return c.decode(ctx, *loc)
}

// Decode - decode the located transaction, reusing what the lookup already fetched
func (l Location) Decode(ctx context.Context) (*Tx, error) {
	c := l.client
	if c == nil {
		c = rpc
	}
	if tx, ok := cachedTx(l.Chain.Key, l.hash()); ok {
		return tx, nil
	}
	return c.decode(ctx, l)
}

func (l Location) hash() string {
	var head struct {
		Hash string `json:"hash"`
	}
	if json.Unmarshal(l.raw, &head) != nil {
		return ""
	}
	return strings.ToLower(head.Hash)
}

type rpcTx struct {
	Hash           string  `json:"hash"`
	From           string  `json:"from"`
	To             *string `json:"to"`
	Value          string  `json:"value"`
	Input          string  `json:"input"`
	Gas            string  `json:"gas"`
	GasPrice       string  `json:"gasPrice"`
	Nonce          string  `json:"nonce"`
	BlockNumber    *string `json:"blockNumber"`
	BlockTimestamp string  `json:"blockTimestamp"`
	BlockHash      string  `json:"blockHash"`
}

type rpcReceipt struct {
	TransactionHash   string   `json:"transactionHash"`
	BlockNumber       string   `json:"blockNumber"`
	BlockHash         string   `json:"blockHash"`
	Status            *string  `json:"status"`
	GasUsed           string   `json:"gasUsed"`
	EffectiveGasPrice string   `json:"effectiveGasPrice"`
	ContractAddress   *string  `json:"contractAddress"`
	L1Fee             string   `json:"l1Fee"`
	Logs              []rpcLog `json:"logs"`
}

// decode - transaction, receipt, block time, token metadata and internal transfers
func (c *Client) decode(ctx context.Context, loc Location) (*Tx, error) {
	ch := loc.Chain
	var tx rpcTx
	if err := json.Unmarshal(loc.raw, &tx); err != nil {
		return nil, fmt.Errorf("%s: malformed transaction object: %w", ch.Key, err)
	}
	out := &Tx{
		Hash: strings.ToLower(tx.Hash), Chain: ch.Key, ChainName: ch.Name,
		From: lowerAddr(tx.From), FeeAsset: ch.Native, Transfers: []Transfer{},
	}
	if n, ok := hexUint64(tx.Nonce); ok {
		out.Nonce = n
	}
	value, ok := hexBig(tx.Value)
	if !ok {
		value = new(big.Int)
	}
	out.Value = Units(value, ch.Decimals)
	if tx.To != nil {
		out.To = lowerAddr(*tx.To)
		if out.Selector = SelectorOf(tx.Input); out.Selector != "" {
			out.Signature = MethodSignature(out.Selector)
			out.Method = MethodName(out.Selector)
		}
	} else {
		out.Method = noteCreation
	}

	if tx.BlockNumber == nil {
		out.Status = StatusPending
		out.Notes = append(out.Notes, notePending)
		return out, nil
	}
	if n, ok := hexUint64(*tx.BlockNumber); ok {
		out.Block = int64(n)
	}
	if tx.BlockTimestamp != "" {
		if ts, ok := hexUint64(tx.BlockTimestamp); ok {
			out.Timestamp = int64(ts)
		}
	}

	receipt, ts := c.receiptAndTime(ctx, ch, loc.endpoint, out.Hash, *tx.BlockNumber, tx.BlockHash, out.Timestamp == 0)
	if out.Timestamp == 0 {
		if out.Timestamp = ts; ts == 0 {
			out.Notes = append(out.Notes, noteNoTimestamp)
		}
	}
	if receipt == nil {
		out.Status = StatusUnknown
		out.Notes = append(out.Notes, noteNoReceipt)
		return out, nil
	}

	if receipt.ContractAddress != nil && *receipt.ContractAddress != "" {
		out.Created = lowerAddr(*receipt.ContractAddress)
		if out.To == "" {
			out.To = out.Created
		}
	}
	out.Fee = Units(feeOf(tx, receipt), ch.Decimals)
	out.Status = statusOf(tx, receipt, &out.Notes)
	if out.Status == StatusFailed {
		out.Notes = append(out.Notes, noteReverted)
		storeTx(out)
		return copyTx(out), nil
	}

	var top Transfer
	if value.Sign() > 0 && out.To != "" {
		top = Transfer{Kind: KindNative, From: out.From, To: out.To, Asset: ch.Native, Amount: out.Value}
		out.Transfers = append(out.Transfers, top)
	}
	// a plain transfer that burned exactly the base gas ran no code: nothing internal to look for
	final := true
	type internals struct {
		moves []Transfer
		note  string
		final bool
	}
	var pending chan internals
	if used, ok := hexUint64(receipt.GasUsed); !ok || used != plainTransferGas || len(trim0x(tx.Input)) > 0 {
		pending = make(chan internals, 1)
		go func() {
			defer safe.Recover(func(error) {
				pending <- internals{nil, "internal transfers could not be decoded and are missing from this view", false}
			})
			found, note, settled := c.internalTransfers(ctx, ch, out.Hash, top, value)
			pending <- internals{found, note, settled}
		}()
	}

	moves, skipped := decodeLogs(receipt.Logs, func(contract string) bool {
		a, ok := trackedAsset(ch.Key, contract)
		return ok && a.Wrapped
	})
	tokens := c.tokenTransfers(ctx, ch, moves)
	if pending != nil {
		in := <-pending
		out.Transfers = append(out.Transfers, in.moves...)
		if in.note != "" {
			out.Notes = append(out.Notes, in.note)
		}
		final = in.final
	}
	out.Transfers = append(out.Transfers, tokens...)
	if skipped > 0 {
		out.Notes = append(out.Notes, fmt.Sprintf("%d Transfer-like log(s) with a non-standard layout were not decoded", skipped))
	}

	if final {
		storeTx(out)
	}
	return copyTx(out), nil
}

// receiptAndTime - receipt and block timestamp, the endpoint that had the
// transaction goes first, the others cover what it cannot serve
func (c *Client) receiptAndTime(ctx context.Context, ch chainreg.Chain, first, hash, blockHex, blockHash string, needTime bool) (*rpcReceipt, int64) {
	order := []string{first}
	for _, ep := range c.endpoints(ch) {
		if ep != first {
			order = append(order, ep)
		}
	}
	var receipt *rpcReceipt
	var ts int64
	for _, ep := range order {
		if ep == "" || ctx.Err() != nil {
			continue
		}
		var calls []Call
		wantReceipt, wantTime := receipt == nil, needTime && ts == 0
		if wantReceipt {
			calls = append(calls, Call{Method: "eth_getTransactionReceipt", Params: []any{hash}})
		}
		if wantTime {
			calls = append(calls, Call{Method: "eth_getBlockByNumber", Params: []any{blockHex, false}})
		}
		if len(calls) == 0 {
			break
		}
		replies, err := c.BatchOn(ctx, ep, calls)
		if err != nil {
			continue
		}
		i := 0
		if wantReceipt {
			if r := replies[i]; r.Err == nil && !r.Null() {
				var rc rpcReceipt
				if json.Unmarshal(r.Result, &rc) == nil && strings.EqualFold(rc.TransactionHash, hash) &&
					strings.EqualFold(rc.BlockNumber, blockHex) && (blockHash == "" || strings.EqualFold(rc.BlockHash, blockHash)) &&
					rc.Logs != nil && rc.GasUsed != "" && (rc.Status == nil || *rc.Status == "0x0" || *rc.Status == "0x1") {
					receipt = &rc
				}
			}
			i++
		}
		if wantTime {
			if r := replies[i]; r.Err == nil && !r.Null() {
				var header struct {
					Number    string `json:"number"`
					Hash      string `json:"hash"`
					Timestamp string `json:"timestamp"`
				}
				if json.Unmarshal(r.Result, &header) == nil && strings.EqualFold(header.Number, blockHex) &&
					(blockHash == "" || strings.EqualFold(header.Hash, blockHash)) {
					if v, ok := hexUint64(header.Timestamp); ok {
						ts = int64(v)
					}
				}
			}
		}
	}
	return receipt, ts
}

// feeOf - execution fee plus the data fee rollups charge on top
func feeOf(tx rpcTx, rc *rpcReceipt) *big.Int {
	used, ok := hexBig(rc.GasUsed)
	if !ok {
		used = new(big.Int)
	}
	priceHex := rc.EffectiveGasPrice
	if priceHex == "" {
		priceHex = tx.GasPrice
	}
	price, ok := hexBig(priceHex)
	if !ok {
		price = new(big.Int)
	}
	fee := new(big.Int).Mul(used, price)
	if rc.L1Fee != "" {
		if l1, ok := hexBig(rc.L1Fee); ok {
			fee.Add(fee, l1)
		}
	}
	return fee
}

// statusOf - receipt status; before Byzantium there is none and the outcome is
// inferred the way explorers do: a failure burned the whole gas limit
func statusOf(tx rpcTx, rc *rpcReceipt, notes *[]string) string {
	if rc.Status != nil {
		if v, ok := hexUint64(*rc.Status); ok && v == 1 {
			return StatusSuccess
		}
		return StatusFailed
	}
	*notes = append(*notes, noteStatusAssumed)
	used, ok1 := hexBig(rc.GasUsed)
	limit, ok2 := hexBig(tx.Gas)
	plain := len(trim0x(tx.Input)) == 0
	if len(rc.Logs) > 0 || plain || (ok1 && ok2 && used.Cmp(limit) < 0) {
		return StatusSuccess
	}
	return StatusFailed
}

// tokenTransfers - attach symbols and decimals to movements read from logs
func (c *Client) tokenTransfers(ctx context.Context, ch chainreg.Chain, moves []rawMove) []Transfer {
	if len(moves) == 0 {
		return nil
	}
	addrs := make([]string, 0, len(moves))
	for _, m := range moves {
		addrs = append(addrs, m.token)
	}
	meta := c.TokenMetadata(ctx, ch, addrs)
	out := make([]Transfer, 0, len(moves))
	for _, m := range moves {
		info := meta[m.token]
		t := Transfer{Kind: m.kind, From: m.from, To: m.to, Asset: info.Symbol, AssetAddr: m.token}
		switch {
		case m.kind == KindNFT:
			t.TokenID = m.tokenID.String()
			t.Amount = 1
			if m.value != nil {
				t.Amount = Units(m.value, 0)
			}
		case info.HasDecimals:
			t.Amount = Units(m.value, info.Decimals)
		default:
			t.AmountRaw = m.value.String()
		}
		out = append(out, t)
	}
	return out
}

var txCache = struct {
	sync.Mutex
	items map[string]*Tx
}{items: map[string]*Tx{}}

// storeTx - remember a fully decoded, mined transaction: it will not change
func storeTx(tx *Tx) {
	txCache.Lock()
	defer txCache.Unlock()
	if len(txCache.items) >= txCacheLimit {
		txCache.items = map[string]*Tx{}
	}
	txCache.items[tx.Chain+":"+tx.Hash] = copyTx(tx)
}

func cachedTx(chainKey, hash string) (*Tx, bool) {
	if hash == "" {
		return nil, false
	}
	txCache.Lock()
	defer txCache.Unlock()
	tx, ok := txCache.items[chainKey+":"+hash]
	if !ok {
		return nil, false
	}
	return copyTx(tx), true
}

// copyTx - callers get their own slices, the cache keeps its copy intact
func copyTx(tx *Tx) *Tx {
	cp := *tx
	cp.Transfers = append([]Transfer{}, tx.Transfers...)
	cp.Notes = append([]string(nil), tx.Notes...)
	return &cp
}
