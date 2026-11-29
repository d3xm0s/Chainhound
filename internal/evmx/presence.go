package evmx

import (
	"context"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/d3xm0s/chainhound/internal/chainreg"
	"github.com/d3xm0s/chainhound/internal/safe"
)

// presenceTimeout - budget for one chain, a slow network never stalls the scan
const presenceTimeout = 9 * time.Second

// delegationPrefix - EIP-7702 designator: an externally owned account that runs borrowed code
const delegationPrefix = "0xef0100"

// Presence - scan every registered EVM chain for one address in parallel:
// native balance, outgoing transaction count, deployed code and tracked token
// balances. Chains that answered come first in registry order with the active
// ones on top. A chain that could not be read carries Error and is never
// reported as empty. An address that is not 20-byte hex yields nil.
func Presence(ctx context.Context, addr string) []ChainPresence {
	return rpc.Presence(ctx, addr)
}

// Presence - see the package level function
func (c *Client) Presence(ctx context.Context, addr string) []ChainPresence {
	if !IsAddress(addr) {
		return nil
	}
	addr = lowerAddr(addr)
	chains := chainreg.EVM()
	out := make([]ChainPresence, len(chains))
	var wg sync.WaitGroup
	for i, ch := range chains {
		wg.Add(1)
		go func(i int, ch chainreg.Chain) {
			defer wg.Done()
			defer safe.Recover(func(f error) { out[i] = ChainPresence{Chain: ch.Key, ChainName: ch.Name, Error: f.Error()} })
			cctx, cancel := context.WithTimeout(ctx, presenceTimeout)
			defer cancel()
			out[i] = c.presenceOn(cctx, ch, addr)
		}(i, ch)
	}
	wg.Wait()
	sort.SliceStable(out, func(a, b int) bool { return out[a].Active && !out[b].Active })
	return out
}

// presenceOn - one chain: three account calls and a balanceOf per tracked asset
func (c *Client) presenceOn(ctx context.Context, ch chainreg.Chain, addr string) ChainPresence {
	p := ChainPresence{
		Chain:       ch.Key,
		ChainName:   ch.Name,
		NativeAsset: ch.Native,
		ExplorerURL: chainreg.AddressURL(ch.Key, addr),
	}
	assets := tracked[ch.Key]
	calls := make([]Call, 0, 3+len(assets))
	calls = append(calls,
		Call{Method: "eth_getBalance", Params: []any{addr, "latest"}},
		Call{Method: "eth_getTransactionCount", Params: []any{addr, "latest"}},
		Call{Method: "eth_getCode", Params: []any{addr, "latest"}},
	)
	arg := selBalanceOf + strings.Repeat("0", 24) + addr[2:]
	for _, a := range assets {
		calls = append(calls, Call{Method: "eth_call", Params: []any{map[string]string{"to": a.Address, "data": arg}, "latest"}})
	}

	replies, err := c.Batch(ctx, ch, calls)
	if err != nil {
		p.Error = err.Error()
		return p
	}
	balance, okB := replyBig(replies[0])
	nonce, okN := replyBig(replies[1])
	code, okC := replyString(replies[2])
	if !okB || !okN || !okC || len(code) < 2 || len(code)%2 != 0 || !isHexOfLen(code, len(code)-2) || !nonce.IsUint64() {
		p.Error = "incomplete answer: " + firstError(replies[:3])
		return p
	}

	p.Native = Units(balance, ch.Decimals)
	p.Nonce = nonce.Uint64()
	switch code = strings.ToLower(code); {
	case len(code) == 48 && strings.HasPrefix(code, delegationPrefix):
		p.Delegate = "0x" + code[8:]
	case len(trim0x(code)) > 0:
		p.IsContract = true
	}

	var unread []string
	for i, a := range assets {
		word, ok := replyString(replies[3+i])
		if !ok || !isHexOfLen(word, 64) {
			unread = append(unread, a.Symbol)
			continue
		}
		v, _ := hexBig(word)
		if v.Sign() > 0 {
			p.Tokens = append(p.Tokens, Holding{Asset: a.Symbol, AssetAddr: a.Address, Amount: Units(v, a.Decimals)})
		}
	}
	if len(unread) > 0 {
		p.Warning = "token balances not read: " + strings.Join(unread, ", ")
	}
	p.Active = balance.Sign() > 0 || p.Nonce > 0 || p.IsContract || p.Delegate != "" || len(p.Tokens) > 0
	return p
}

// firstError - first failure among replies, for a readable diagnostic
func firstError(replies []Reply) string {
	for _, r := range replies {
		if r.Err != nil {
			return r.Err.Error()
		}
	}
	return "malformed result"
}
