package intel

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/d3xm0s/chainhound/internal/chainreg"
	"github.com/d3xm0s/chainhound/internal/netx"
)

// Custodial stablecoins keep an on-chain blacklist. Asking the token contract
// is the ground truth for "the issuer froze this address" and needs no indexer.

// freezeContract - a stablecoin contract with a public blacklist getter
type freezeContract struct {
	asset    string
	contract string
	selector string // 4-byte selector of the getter taking one address
}

const (
	selIsBlackListed = "e47d6060" // isBlackListed(address), Tether
	selIsBlacklisted = "fe575a87" // isBlacklisted(address), Circle
	tronUSDT         = "TR7NHqjeKQxGTCi8q8ZY4pL8otSzgjLj6t"
	tronTriggerURL   = "https://api.trongrid.io/wallet/triggerconstantcontract"
	rpcBatchLimit    = 100
)

// freezeContracts - getters verified against live contracts
var freezeContracts = map[string][]freezeContract{
	"ethereum": {
		{"USDT", "0xdac17f958d2ee523a2206206994597c13d831ec7", selIsBlackListed},
		{"USDC", "0xa0b86991c6218b36c1d19d4a2e9eb0ce3606eb48", selIsBlacklisted},
	},
	"base":      {{"USDC", "0x833589fcd6edb6e08f4c7c32d4f71b54bda02913", selIsBlacklisted}},
	"arbitrum":  {{"USDC", "0xaf88d065e77c8cc2239327c5edb3a432268e5831", selIsBlacklisted}},
	"polygon":   {{"USDC", "0x3c499c542cef5e3811e1192ce70d8cc03d5c3359", selIsBlacklisted}},
	"optimism":  {{"USDC", "0x0b2c639c533813f4aa9d7837caf62653d097ff85", selIsBlacklisted}},
	"avalanche": {{"USDC", "0xb97ef9ef8734c71904d8002f8b6bc66dd9c48a6e", selIsBlacklisted}},
}

type rpcRequest struct {
	JSONRPC string `json:"jsonrpc"`
	ID      int    `json:"id"`
	Method  string `json:"method"`
	Params  []any  `json:"params"`
}

type rpcResponse struct {
	ID     int         `json:"id"`
	Result looseString `json:"result"`
	Error  *struct {
		Message looseString `json:"message"`
	} `json:"error"`
}

// rpcBatch retries unresolved blacklist getters on the remaining endpoints.
func rpcBatch(ctx context.Context, chain string, reqs []rpcRequest) (map[int]bool, error) {
	c, ok := chainreg.ByKey(chain)
	if !ok || len(c.RPC) == 0 {
		return nil, fmt.Errorf("no public RPC registered for %s", chain)
	}
	out := make(map[int]bool, len(reqs))
	pending := append([]rpcRequest(nil), reqs...)
	var lastErr error
	for _, endpoint := range c.RPC {
		if err := ctx.Err(); err != nil {
			return out, err
		}
		var resps []rpcResponse
		err := client.PostJSON(ctx, endpoint, pending, &resps, netx.WithTimeout(8*time.Second), netx.WithRetries(0))
		if err != nil {
			lastErr = err
			continue
		}
		type answer struct{ value, valid bool }
		byID := make(map[int]answer, len(resps))
		for _, r := range resps {
			_, duplicate := byID[r.ID]
			value, valid := boolWord(string(r.Result))
			byID[r.ID] = answer{value, valid && !duplicate && r.Error == nil}
		}
		unresolved := pending[:0]
		for _, req := range pending {
			if a := byID[req.ID]; a.valid {
				out[req.ID] = a.value
			} else {
				unresolved = append(unresolved, req)
			}
		}
		pending = unresolved
		if len(pending) == 0 {
			return out, nil
		}
		lastErr = errors.New("missing or invalid contract result")
	}
	return out, fmt.Errorf("%d of %d issuer checks unresolved: %w", len(pending), len(reqs), lastErr)
}

// queryFreezeEVM - issuer blacklist status on Ethereum and on the asked chain
func queryFreezeEVM(ctx context.Context, q *query) (map[string]*facts, error) {
	chains := []string{"ethereum"}
	if _, ok := freezeContracts[q.chain]; ok && q.chain != "ethereum" {
		chains = append(chains, q.chain)
	}
	out := map[string]*facts{}
	var firstErr error
	failed := map[string]bool{}
	for _, chain := range chains {
		if err := freezeOnChain(ctx, chain, q.subjects, out, failed); err != nil && firstErr == nil {
			firstErr = fmt.Errorf("%s: %w", chain, err)
		}
	}
	if firstErr != nil {
		return out, &partialError{failed: failed, err: firstErr}
	}
	return out, nil
}

func freezeOnChain(ctx context.Context, chain string, subjects []subject, out map[string]*facts, failed map[string]bool) error {
	var firstErr error
	contracts := freezeContracts[chain]
	type call struct {
		canon string
		asset string
	}
	per := rpcBatchLimit / len(contracts)
	for start := 0; start < len(subjects); start += per {
		end := start + per
		if end > len(subjects) {
			end = len(subjects)
		}
		var reqs []rpcRequest
		calls := map[int]call{}
		for _, s := range subjects[start:end] {
			arg := "000000000000000000000000" + strings.TrimPrefix(s.canon, "0x")
			for _, fc := range contracts {
				id := len(reqs) + 1
				reqs = append(reqs, rpcRequest{
					JSONRPC: "2.0", ID: id, Method: "eth_call",
					Params: []any{map[string]string{"to": fc.contract, "data": "0x" + fc.selector + arg}, "latest"},
				})
				calls[id] = call{canon: s.canon, asset: fc.asset}
			}
		}
		results, err := rpcBatch(ctx, chain, reqs)
		if err != nil && firstErr == nil {
			firstErr = err
		}
		for id, c := range calls {
			frozen, answered := results[id]
			if !answered {
				failed[c.canon] = true
			}
			if !frozen {
				continue
			}
			f := out[c.canon]
			if f == nil {
				f = &facts{}
				out[c.canon] = f
			}
			f.flag(FlagBlockedByIssuer, SeverityHigh, srcFreeze,
				c.asset+" on "+chainreg.Name(chain)+": the issuer blacklisted this address, its balance is frozen")
		}
	}
	return firstErr
}

// boolWord decodes the ABI boolean returned by EVM and TRON contracts.
func boolWord(hexWord string) (bool, bool) {
	w := strings.TrimPrefix(hexWord, "0x")
	if len(w) != 64 {
		return false, false
	}
	switch strings.TrimLeft(w, "0") {
	case "":
		return false, true
	case "1":
		return true, true
	default:
		return false, false
	}
}

// queryFreezeTron - USDT blacklist status on TRON, where most freezes happen
func queryFreezeTron(ctx context.Context, q *query) (map[string]*facts, error) {
	out := map[string]*facts{}
	for _, s := range q.subjects {
		hex20, err := tronHex20(s.addr)
		if err != nil {
			continue
		}
		req := map[string]any{
			"owner_address":     s.addr,
			"contract_address":  tronUSDT,
			"function_selector": "isBlackListed(address)",
			"parameter":         "000000000000000000000000" + hex20,
			"visible":           true,
		}
		var resp struct {
			Result struct {
				Result bool `json:"result"`
			} `json:"result"`
			Constant []looseString `json:"constant_result"`
		}
		err = client.PostJSON(ctx, tronTriggerURL, req, &resp, netx.WithTimeout(8*time.Second), netx.WithRetries(remoteRetries))
		if err != nil {
			return out, err
		}
		if !resp.Result.Result || len(resp.Constant) == 0 {
			return out, errors.New("contract call did not return a result")
		}
		frozen, valid := boolWord(string(resp.Constant[0]))
		if !valid {
			return out, errors.New("contract returned an invalid ABI boolean")
		}
		if frozen {
			f := &facts{}
			f.flag(FlagBlockedByIssuer, SeverityHigh, srcFreeze,
				"USDT on TRON: the issuer blacklisted this address, its balance is frozen")
			out[s.canon] = f
		}
	}
	return out, nil
}
