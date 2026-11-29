package evmx

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/d3xm0s/chainhound/internal/chainreg"
	"github.com/d3xm0s/chainhound/internal/netx"
)

const (
	callTimeout  = 6 * time.Second // one HTTP round trip to one endpoint
	defaultBatch = 20              // calls per request until an endpoint proves it wants less
	reducedBatch = 3               // free tiers of several providers stop here
	maxRPCBody   = 48 << 20        // receipts of busy transactions carry thousands of logs
)

// Call - one JSON-RPC request
type Call struct {
	Method string
	Params []any
}

// RPCError - error object a node returned for one call
type RPCError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

func (e *RPCError) Error() string { return netx.RPCDiagnostic(e.Code, e.Message) }

// Reply - answer to one call: a raw result or the node's error
type Reply struct {
	Result json.RawMessage
	Err    *RPCError
}

// Null - the node answered with an explicit null, the usual "not found"
func (r Reply) Null() bool {
	return r.Err == nil && (len(r.Result) == 0 || bytes.Equal(r.Result, []byte("null")))
}

// extraRPC - endpoints that complement the registry: verified to serve old
// transactions and receipts where the registered public nodes are pruned, or
// to expose call traces the registered ones keep behind a key
var extraRPC = map[string][]string{
	"bsc":       {"https://bsc-dataseed1.defibit.io"},
	"base":      {"https://base.drpc.org"},
	"arbitrum":  {"https://arbitrum.drpc.org"},
	"optimism":  {"https://optimism.drpc.org"},
	"avalanche": {"https://avalanche.drpc.org"},
	"unichain":  {"https://unichain.drpc.org"},
	"berachain": {"https://berachain.drpc.org"},
	"hyperevm":  {"https://hyperliquid.drpc.org"},
	"celo":      {"https://celo-rpc.publicnode.com", "https://celo.drpc.org"},
	"fantom":    {"https://fantom.drpc.org"},
}

// rpcPace - endpoints that throttle by request count rather than by batch
var rpcPace = map[string]time.Duration{
	"api.roninchain.com": 1100 * time.Millisecond,
}

// Client - JSON-RPC client with endpoint failover and adaptive batching
type Client struct {
	http *netx.Client

	mu      sync.Mutex
	limits  map[string]int    // endpoint -> largest batch it accepted so far
	prefer  map[string]string // chain key -> endpoint that answered last
	noTrace map[string]bool   // "endpoint|method" combinations that refuse traces
	winners map[string]string // chain key -> "endpoint|method" that served the last trace
}

// NewClient - build a client; a nil transport uses the default one, tests plug in here
func NewClient(transport http.RoundTripper) *Client {
	return &Client{
		http: netx.New(netx.Options{
			Timeout:   callTimeout,
			Retries:   -1, // failover across endpoints replaces blind retries
			MaxBody:   maxRPCBody,
			Pace:      rpcPace,
			Transport: transport,
		}),
		limits:  map[string]int{},
		prefer:  map[string]string{},
		noTrace: map[string]bool{},
		winners: map[string]string{},
	}
}

// rpc - process-wide client behind the package level functions
var rpc = NewClient(nil)

// endpoints - every known endpoint of a chain, the last good one first
func (c *Client) endpoints(chain chainreg.Chain) []string {
	all := make([]string, 0, len(chain.RPC)+len(extraRPC[chain.Key]))
	all = append(all, chain.RPC...)
	all = append(all, extraRPC[chain.Key]...)
	c.mu.Lock()
	best := c.prefer[chain.Key]
	c.mu.Unlock()
	if best == "" || len(all) < 2 || all[0] == best {
		return all
	}
	out := make([]string, 0, len(all))
	out = append(out, best)
	for _, ep := range all {
		if ep != best {
			out = append(out, ep)
		}
	}
	if len(out) != len(all) { // preference points outside the current list
		return all
	}
	return out
}

func (c *Client) setPreferred(chainKey, endpoint string) {
	c.mu.Lock()
	c.prefer[chainKey] = endpoint
	c.mu.Unlock()
}

func (c *Client) batchLimit(endpoint string) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	if n, ok := c.limits[endpoint]; ok {
		return n
	}
	return defaultBatch
}

// shrink - lower the batch size of an endpoint after a rejection, false at the floor
func (c *Client) shrink(endpoint string, attempted int) bool {
	next := 0
	switch {
	case attempted > reducedBatch:
		next = reducedBatch
	case attempted > 1:
		next = 1
	default:
		return false
	}
	c.mu.Lock()
	c.limits[endpoint] = next
	c.mu.Unlock()
	return true
}

// Batch - run calls against a chain: endpoints are tried in order, calls that
// hit a transient node error move on to the next endpoint. The error return
// is reserved for the case when no endpoint answered at all; per-call
// failures travel inside the replies.
func (c *Client) Batch(ctx context.Context, chain chainreg.Chain, calls []Call) ([]Reply, error) {
	if len(calls) == 0 {
		return nil, nil
	}
	eps := c.endpoints(chain)
	if len(eps) == 0 {
		return nil, fmt.Errorf("%s: no rpc endpoint registered", chain.Key)
	}
	out := make([]Reply, len(calls))
	pending := make([]int, len(calls))
	for i := range pending {
		pending[i] = i
	}
	answered := false
	var lastErr error
	for pass := 0; pass < 2 && len(pending) > 0; pass++ {
		if pass > 0 {
			if err := pause(ctx, 350*time.Millisecond); err != nil {
				break
			}
		}
		for _, ep := range eps {
			if len(pending) == 0 || ctx.Err() != nil {
				break
			}
			subset := make([]Call, len(pending))
			for i, idx := range pending {
				subset[i] = calls[idx]
			}
			replies, err := c.BatchOn(ctx, ep, subset)
			if err != nil {
				lastErr = err
				continue
			}
			answered = true
			var still []int
			for i, idx := range pending {
				out[idx] = replies[i]
				if replies[i].Err != nil && transient(replies[i].Err) {
					still = append(still, idx)
				}
			}
			if len(still) == 0 {
				c.setPreferred(chain.Key, ep)
			}
			pending = still
		}
	}
	if !answered {
		if lastErr == nil {
			lastErr = ctx.Err()
		}
		return nil, fmt.Errorf("%s: no rpc endpoint answered: %w", chain.Key, lastErr)
	}
	return out, nil
}

// BatchOn - run calls against one endpoint, split to the batch size it accepts
func (c *Client) BatchOn(ctx context.Context, endpoint string, calls []Call) ([]Reply, error) {
	out := make([]Reply, len(calls))
	for start := 0; start < len(calls); {
		end := start + c.batchLimit(endpoint)
		if end > len(calls) {
			end = len(calls)
		}
		replies, err := c.post(ctx, endpoint, calls[start:end])
		if err != nil {
			var rej *batchRejected
			if errors.As(err, &rej) && c.shrink(endpoint, end-start) {
				continue // same window again, smaller chunk
			}
			return nil, err
		}
		copy(out[start:], replies)
		start = end
	}
	return out, nil
}

// batchRejected - the endpoint refused the batch as a whole, a smaller one may pass
type batchRejected struct{ cause error }

func (e *batchRejected) Error() string { return "batch rejected: " + e.cause.Error() }
func (e *batchRejected) Unwrap() error { return e.cause }

type wireRequest struct {
	JSONRPC string `json:"jsonrpc"`
	ID      int    `json:"id"`
	Method  string `json:"method"`
	Params  []any  `json:"params"`
}

type wireReply struct {
	ID     json.RawMessage `json:"id"`
	Result json.RawMessage `json:"result"`
	Error  *RPCError       `json:"error"`
}

func (r wireReply) reply() Reply {
	if (r.Error == nil) == (len(r.Result) == 0) {
		return Reply{Err: &RPCError{Code: codeNoReply, Message: "invalid RPC response fields"}}
	}
	return Reply{Result: r.Result, Err: r.Error}
}

// post - one HTTP request carrying one call or one batch
func (c *Client) post(ctx context.Context, endpoint string, calls []Call) ([]Reply, error) {
	reqs := make([]wireRequest, len(calls))
	for i, call := range calls {
		params := call.Params
		if params == nil {
			params = []any{}
		}
		reqs[i] = wireRequest{JSONRPC: "2.0", ID: i + 1, Method: call.Method, Params: params}
	}
	var payload []byte
	var err error
	if len(reqs) == 1 {
		payload, err = json.Marshal(reqs[0])
	} else {
		payload, err = json.Marshal(reqs)
	}
	if err != nil {
		return nil, err
	}

	body, err := c.http.Do(ctx, http.MethodPost, endpoint, payload,
		netx.WithHeader("Content-Type", "application/json"))
	if err != nil {
		code := netx.Status(err)
		if len(calls) > 1 && (code == http.StatusBadRequest || code == http.StatusRequestEntityTooLarge) {
			return nil, &batchRejected{cause: err}
		}
		return nil, err
	}

	body = bytes.TrimSpace(body)
	if len(body) == 0 {
		return nil, fmt.Errorf("%s: empty rpc response", hostOf(endpoint))
	}
	if body[0] != '[' {
		var one wireReply
		if err := json.Unmarshal(body, &one); err != nil {
			return nil, fmt.Errorf("%s: malformed rpc response", hostOf(endpoint))
		}
		if len(calls) == 1 {
			if _, ok := replyIndex(one.ID, 1); !ok {
				return nil, fmt.Errorf("%s: unexpected RPC response ID", hostOf(endpoint))
			}
			return []Reply{one.reply()}, nil
		}
		if one.Error != nil { // a single error object answering a whole batch
			return nil, &batchRejected{cause: one.Error}
		}
		return nil, fmt.Errorf("%s: batch answered with a single object", hostOf(endpoint))
	}

	var items []wireReply
	if err := json.Unmarshal(body, &items); err != nil {
		return nil, fmt.Errorf("%s: malformed rpc batch response", hostOf(endpoint))
	}
	out := make([]Reply, len(calls))
	seen := make([]bool, len(calls))
	for _, it := range items {
		idx, ok := replyIndex(it.ID, len(calls))
		if !ok {
			continue
		}
		if it.Error != nil && len(calls) > 1 && batchSizeComplaint(it.Error) {
			return nil, &batchRejected{cause: it.Error}
		}
		if seen[idx] {
			out[idx] = Reply{Err: &RPCError{Code: codeNoReply, Message: "duplicate RPC response ID"}}
			continue
		}
		out[idx] = it.reply()
		seen[idx] = true
	}
	for i := range out {
		if !seen[i] {
			out[i] = Reply{Err: &RPCError{Code: codeNoReply, Message: "no reply for this call in the batch"}}
		}
	}
	return out, nil
}

// codeNoReply - synthetic code for a call the endpoint left unanswered
const codeNoReply = -32099

// replyIndex - map a reply id back to its position, ids are 1-based integers
func replyIndex(raw json.RawMessage, n int) (int, bool) {
	s := strings.Trim(strings.TrimSpace(string(raw)), `"`)
	id, err := strconv.Atoi(s)
	if err != nil || id < 1 || id > n {
		return 0, false
	}
	return id - 1, true
}

func batchSizeComplaint(e *RPCError) bool {
	return strings.Contains(strings.ToLower(e.Message), "batch")
}

// transientMarks - node messages that describe the endpoint, not the call
var transientMarks = []string{
	"rate limit", "ratelimit", "too many", "exceeded", "capacity", "throttle",
	"timeout", "timed out", "try again", "busy", "unavailable", "overloaded",
	"archive", "personal token", "pruned", "upstream", "missing trie node",
	"header not found", "no reply", "internal error", "limit reached", "quota",
	"not supported", "not available", "method not found", "does not exist",
}

// transient - true when another endpoint may answer the same call properly
func transient(e *RPCError) bool {
	if e == nil {
		return false
	}
	switch e.Code {
	case -32005, -32029, -32016, -32097, codeNoReply, 429:
		return true
	}
	msg := strings.ToLower(e.Message)
	if strings.Contains(msg, "revert") {
		return false // a contract level answer, the same everywhere
	}
	for _, mark := range transientMarks {
		if strings.Contains(msg, mark) {
			return true
		}
	}
	return false
}

func pause(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// hostOf - host part of an endpoint for error messages
func hostOf(endpoint string) string { return netx.EndpointHost(endpoint) }
