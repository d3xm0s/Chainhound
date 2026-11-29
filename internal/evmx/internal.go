package evmx

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/d3xm0s/chainhound/internal/chainreg"
	"github.com/d3xm0s/chainhound/internal/netx"
	"github.com/d3xm0s/chainhound/internal/quantity"
	"github.com/d3xm0s/chainhound/internal/safe"
)

const (
	traceTimeout    = 8 * time.Second // call traces of busy transactions are heavy
	indexerTimeout  = 7 * time.Second
	indexerPages    = 4   // 50 frames per page
	maxInternal     = 300 // movements kept from one trace
	methodCallTrace = "debug_traceTransaction"
	methodFlatTrace = "trace_transaction"
)

// notes attached when native value moved by contract code cannot be itemized
const (
	noteNoTraces     = "internal native transfers are not exposed by the public endpoints of this chain"
	noteTraceNoise   = "internal native transfers are not itemized on this chain: its traces consist of system contract frames"
	noteTraceFailed  = "internal native transfers could not be loaded right now, retry later"
	noteTracePruned  = "internal native transfers of this transaction are no longer served by public endpoints: the state is pruned"
	noteIndexerLag   = "the indexer has not processed internal transfers of this block yet"
	noteInternalsCut = "internal transfer list truncated: only the first movements are shown"
)

// chains whose traces are dominated by system contract frames and would
// mislead more than inform; they get a note instead of a list
var traceUnsuitable = map[string]bool{"zksync": true}

// internalTransfers - native value moved by contract code. Call traces from
// public endpoints go first: they are exact and fast. The chain's Blockscout
// index is the fallback. final is false when the answer may still improve.
func (c *Client) internalTransfers(ctx context.Context, ch chainreg.Chain, hash string, top Transfer, topValue *big.Int) (moves []Transfer, note string, final bool) {
	state := traceUnsupported
	if !traceUnsuitable[ch.Key] {
		tctx, cancel := context.WithTimeout(ctx, traceTimeout)
		var traced []Transfer
		traced, state = c.traceTransfers(tctx, ch, hash)
		cancel()
		if state == traceOK {
			return capInternal(traced)
		}
	}
	if ch.Blockscout != "" {
		ictx, cancel := context.WithTimeout(ctx, indexerTimeout)
		defer cancel()
		indexed, note, final := indexerTransfers(ictx, ch, hash, top, topValue)
		if note == "" {
			return capInternal(indexed)
		}
		return indexed, note, final
	}
	switch {
	case state == traceFailed:
		return nil, noteTraceFailed, false
	case state == tracePruned:
		return nil, noteTracePruned, true
	case traceUnsuitable[ch.Key]:
		return nil, noteTraceNoise, true
	}
	return nil, noteNoTraces, true
}

func capInternal(moves []Transfer) ([]Transfer, string, bool) {
	if len(moves) > maxInternal {
		return moves[:maxInternal], noteInternalsCut, true
	}
	return moves, "", true
}

type traceState int

const (
	traceOK          traceState = iota // a trace was decoded
	traceUnsupported                   // no endpoint of the chain offers traces to keyless clients
	tracePruned                        // endpoints trace, but no longer hold the state of this transaction
	traceFailed                        // some endpoint may answer, but not right now
)

// errNoTrace - the endpoint knows the method and has nothing for this transaction
var errNoTrace = errors.New("no trace for this transaction")

// traceTransfers - race every endpoint and trace dialect that is not known to
// be unsupported; the combination that answered is asked alone next time
func (c *Client) traceTransfers(ctx context.Context, ch chainreg.Chain, hash string) ([]Transfer, traceState) {
	worst := traceUnsupported
	note := func(endpoint, method string, err error) {
		switch state := classifyTraceError(err); state {
		case traceUnsupported:
			c.markTrace(endpoint, method)
		default:
			if state > worst {
				worst = state
			}
		}
	}

	if w := c.traceWinner(ch.Key); w != "" {
		ep, method, _ := strings.Cut(w, "|")
		moves, err := c.traceOn(ctx, ch, ep, method, hash)
		if err == nil {
			return moves, traceOK
		}
		note(ep, method, err)
	}

	type attempt struct{ endpoint, method string }
	var plan []attempt
	for _, ep := range c.endpoints(ch) {
		for _, method := range []string{methodCallTrace, methodFlatTrace} {
			if !c.traceMarked(ep, method) {
				plan = append(plan, attempt{ep, method})
			}
		}
	}
	if len(plan) == 0 {
		return nil, worst
	}

	type result struct {
		attempt
		moves []Transfer
		err   error
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	results := make(chan result, len(plan))
	for _, a := range plan {
		go func(a attempt) {
			defer safe.Recover(func(f error) { results <- result{a, nil, f} })
			moves, err := c.traceOn(ctx, ch, a.endpoint, a.method, hash)
			results <- result{a, moves, err}
		}(a)
	}
	for range plan {
		r := <-results
		if r.err == nil {
			c.setTraceWinner(ch.Key, r.endpoint+"|"+r.method)
			return r.moves, traceOK
		}
		note(r.endpoint, r.method, r.err)
	}
	return nil, worst
}

// traceOn - one trace request in one dialect against one endpoint
func (c *Client) traceOn(ctx context.Context, ch chainreg.Chain, endpoint, method, hash string) ([]Transfer, error) {
	params := []any{hash}
	if method == methodCallTrace {
		params = append(params, map[string]string{"tracer": "callTracer"})
	}
	replies, err := c.BatchOn(ctx, endpoint, []Call{{Method: method, Params: params}})
	if err != nil {
		return nil, err
	}
	r := replies[0]
	if r.Err != nil {
		return nil, r.Err
	}
	if r.Null() {
		return nil, errNoTrace
	}
	if method == methodCallTrace {
		var root callFrame
		if err := json.Unmarshal(r.Result, &root); err != nil {
			return nil, fmt.Errorf("%s: malformed call trace: %w", hostOf(endpoint), err)
		}
		return callTraceMoves(ch, root), nil
	}
	var flat []flatTrace
	if err := json.Unmarshal(r.Result, &flat); err != nil {
		return nil, fmt.Errorf("%s: malformed trace: %w", hostOf(endpoint), err)
	}
	return flatTraceMoves(ch, flat), nil
}

// phrases nodes use when a method is switched off, as opposed to failing
var methodOffMarks = []string{
	"does not exist", "is not available", "not available", "method not found", "not supported",
	"unsupported", "not whitelisted", "request filter", "personal token", "namespace", "disabled",
}

// phrases nodes use when they trace, but lack the state of this transaction
var prunedMarks = []string{
	"transaction not found", "missing trie node", "pruned", "historical state", "state not available",
	"state is not available", "block not found", "header not found", "archive", "required historical",
}

// classifyTraceError - tell a switched-off method from a pruned transaction
// from a passing failure; only the first one is remembered against the endpoint
func classifyTraceError(err error) traceState {
	if errors.Is(err, errNoTrace) {
		return tracePruned
	}
	var re *RPCError
	if errors.As(err, &re) {
		msg := strings.ToLower(re.Message)
		if containsAny(msg, prunedMarks) {
			return tracePruned
		}
		if re.Code == -32601 || re.Code == -32002 || containsAny(msg, methodOffMarks) {
			return traceUnsupported
		}
		return traceFailed
	}
	var se *netx.StatusError
	if errors.As(err, &se) {
		switch se.Code {
		case http.StatusUnauthorized, http.StatusForbidden, http.StatusMethodNotAllowed, http.StatusNotAcceptable:
			return traceUnsupported
		case http.StatusBadRequest, http.StatusNotFound:
			body := strings.ToLower(se.Body)
			if strings.Contains(body, "-32601") || containsAny(body, methodOffMarks) {
				return traceUnsupported
			}
		}
	}
	return traceFailed
}

func containsAny(s string, marks []string) bool {
	for _, m := range marks {
		if strings.Contains(s, m) {
			return true
		}
	}
	return false
}

func (c *Client) traceMarked(endpoint, method string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.noTrace[endpoint+"|"+method]
}

func (c *Client) markTrace(endpoint, method string) {
	source := endpoint + "|" + method
	c.mu.Lock()
	c.noTrace[source] = true
	for chain, winner := range c.winners {
		if winner == source {
			delete(c.winners, chain)
		}
	}
	c.mu.Unlock()
}

func (c *Client) traceWinner(chainKey string) string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.winners[chainKey]
}

func (c *Client) setTraceWinner(chainKey, source string) {
	c.mu.Lock()
	c.winners[chainKey] = source
	c.mu.Unlock()
}

// callFrame - one node of a geth style callTracer result
type callFrame struct {
	Type  string      `json:"type"`
	From  string      `json:"from"`
	To    string      `json:"to"`
	Value string      `json:"value"`
	Error string      `json:"error"`
	Calls []callFrame `json:"calls"`
}

// callTraceMoves - walk a call tree and keep frames that moved native value.
// The root is the transaction itself and is skipped. A reverted frame takes
// its whole subtree with it. Delegate and static calls carry no value of
// their own, but calls made beneath them do.
func callTraceMoves(ch chainreg.Chain, root callFrame) []Transfer {
	var out []Transfer
	var walk func(f callFrame, top bool)
	walk = func(f callFrame, top bool) {
		if f.Error != "" || len(out) > maxInternal {
			return
		}
		if !top {
			switch strings.ToUpper(f.Type) {
			case "CALL", "CREATE", "CREATE2", "SELFDESTRUCT":
				if m, ok := internalMove(ch, f.From, f.To, f.Value, 16); ok {
					out = append(out, m)
				}
			}
		}
		for _, child := range f.Calls {
			walk(child, false)
		}
	}
	walk(root, true)
	return out
}

// flatTrace - one entry of a parity style trace_transaction result
type flatTrace struct {
	Type   string `json:"type"`
	Action struct {
		CallType      string `json:"callType"`
		From          string `json:"from"`
		To            string `json:"to"`
		Value         string `json:"value"`
		Address       string `json:"address"`       // self-destructed contract
		RefundAddress string `json:"refundAddress"` // heir of its balance
		Balance       string `json:"balance"`
	} `json:"action"`
	Result *struct {
		Address string `json:"address"` // created contract
	} `json:"result"`
	Error        string `json:"error"`
	TraceAddress []int  `json:"traceAddress"`
}

// flatTraceMoves - the same extraction over the flat dialect: an errored entry
// invalidates every entry whose trace address it prefixes
func flatTraceMoves(ch chainreg.Chain, traces []flatTrace) []Transfer {
	var reverted [][]int
	for _, t := range traces {
		if t.Error != "" {
			if len(t.TraceAddress) == 0 {
				return nil
			}
			reverted = append(reverted, t.TraceAddress)
		}
	}
	// Sort reverted paths and retain only subtree roots. The predecessor of
	// a path in this ordered, prefix-free list is its only possible ancestor.
	slices.SortFunc(reverted, slices.Compare[[]int])
	roots := reverted[:0]
	for _, path := range reverted {
		if len(roots) == 0 || !pathPrefix(roots[len(roots)-1], path) {
			roots = append(roots, path)
		}
	}
	var out []Transfer
	for _, t := range traces {
		if len(out) > maxInternal {
			break
		}
		if len(t.TraceAddress) == 0 {
			continue
		}
		pos, found := slices.BinarySearchFunc(roots, t.TraceAddress, slices.Compare[[]int])
		if found || pos > 0 && pathPrefix(roots[pos-1], t.TraceAddress) {
			continue
		}
		var m Transfer
		var ok bool
		switch strings.ToLower(t.Type) {
		case "call":
			if strings.ToLower(t.Action.CallType) == "call" {
				m, ok = internalMove(ch, t.Action.From, t.Action.To, t.Action.Value, 16)
			}
		case "create":
			if t.Result != nil {
				m, ok = internalMove(ch, t.Action.From, t.Result.Address, t.Action.Value, 16)
			}
		case "suicide", "selfdestruct":
			m, ok = internalMove(ch, t.Action.Address, t.Action.RefundAddress, t.Action.Balance, 16)
		}
		if ok {
			out = append(out, m)
		}
	}
	return out
}

func pathPrefix(prefix, path []int) bool {
	return len(prefix) <= len(path) && slices.Equal(prefix, path[:len(prefix)])
}

// internalMove - build a movement when both ends are known and the amount is positive
func internalMove(ch chainreg.Chain, from, to, value string, base int) (Transfer, bool) {
	from, to = lowerAddr(from), lowerAddr(to)
	if !IsAddress(from) || !IsAddress(to) {
		return Transfer{}, false
	}
	digits := value
	if base == 16 {
		digits = trim0x(value)
	}
	v, ok := quantity.Uint256(digits, base)
	if !ok || v.Sign() <= 0 {
		return Transfer{}, false
	}
	return Transfer{Kind: KindInternal, From: from, To: to, Asset: ch.Native, Amount: Units(v, ch.Decimals)}, true
}

type bsAddress struct {
	Hash string `json:"hash"`
}

type bsInternal struct {
	Type            string     `json:"type"`
	From            bsAddress  `json:"from"`
	To              *bsAddress `json:"to"`
	CreatedContract *bsAddress `json:"created_contract"`
	Value           string     `json:"value"`
	Success         bool       `json:"success"`
	Error           *string    `json:"error"`
	Index           int        `json:"index"`
}

type bsInternalPage struct {
	Items []bsInternal   `json:"items"`
	Next  map[string]any `json:"next_page_params"`
	Meta  *struct {
		Message string `json:"message"`
	} `json:"meta"`
}

// indexerTransfers - the Blockscout view of internal transactions; old blocks
// are traced on demand there and can take longer than the caller will wait
func indexerTransfers(ctx context.Context, ch chainreg.Chain, hash string, top Transfer, topValue *big.Int) (moves []Transfer, note string, final bool) {
	base := strings.TrimRight(ch.Blockscout, "/") + "/api/v2/transactions/" + hash + "/internal-transactions"
	query := ""
	for page := 0; page < indexerPages; page++ {
		var p bsInternalPage
		if err := netx.Default.GetJSON(ctx, base+query, &p, netx.WithTimeout(indexerTimeout), netx.WithRetries(0)); err != nil {
			return moves, noteTraceFailed, false
		}
		if p.Meta != nil && p.Meta.Message != "" && len(p.Items) == 0 {
			return moves, noteIndexerLag, false
		}
		moves = append(moves, indexerMoves(ch, p.Items, top, topValue)...)
		if len(p.Next) == 0 {
			return moves, "", true
		}
		q := url.Values{}
		for k, v := range p.Next {
			q.Set(k, fmt.Sprint(v))
		}
		query = "?" + q.Encode()
	}
	return moves, noteInternalsCut, true
}

// indexerMoves - successful value-carrying frames of one page; the top level
// frame that repeats the transaction itself is dropped
func indexerMoves(ch chainreg.Chain, items []bsInternal, top Transfer, topValue *big.Int) []Transfer {
	var out []Transfer
	for _, it := range items {
		switch strings.ToLower(it.Type) {
		case "call", "create", "create2", "selfdestruct":
		default:
			continue
		}
		if !it.Success || it.Error != nil {
			continue
		}
		to := ""
		switch {
		case it.To != nil && it.To.Hash != "":
			to = it.To.Hash
		case it.CreatedContract != nil:
			to = it.CreatedContract.Hash
		}
		m, ok := internalMove(ch, it.From.Hash, to, it.Value, 10)
		if !ok {
			continue
		}
		if it.Index == 0 && topValue != nil && m.From == top.From && m.To == top.To {
			if v, ok := quantity.Uint256(it.Value, 10); ok && v.Cmp(topValue) == 0 {
				continue
			}
		}
		out = append(out, m)
	}
	return out
}
