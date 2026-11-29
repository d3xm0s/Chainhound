package demix

import (
	"context"
	"encoding/json"
	"fmt"
	"math/big"
	"strconv"
	"strings"

	"github.com/d3xm0s/chainhound/internal/chainreg"
	"github.com/d3xm0s/chainhound/internal/evmx"
	"github.com/d3xm0s/chainhound/internal/quantity"
)

// PoolDenomination identifies the supported Tornado Cash Classic pools on Ethereum mainnet and their fixed deposit value in wei.
func PoolDenomination(addr string) (name, wei string, ok bool) {
	p := poolOf(addr)
	if p == nil {
		return "", "", false
	}
	return p.Name, p.Wei, true
}

type PoolSnapshot struct {
	Name            string `json:"name"`
	DenominationETH string `json:"denomination_eth"`
	Block           uint64 `json:"block"`
	DepositCount    uint64 `json:"deposit_count"`
	BalanceETH      string `json:"balance_eth"`
}

func ethString(wei *big.Int) string {
	raw := new(big.Rat).SetFrac(wei, big.NewInt(1e18)).FloatString(18)
	return strings.TrimRight(strings.TrimRight(raw, "0"), ".")
}

func poolReport(ctx context.Context, p *ethPool, blockRead func() error) (*Report, error) {
	ch, _ := chainreg.ByKey("ethereum")
	get := func(calls []evmx.Call) ([]json.RawMessage, error) {
		replies, err := rpc.Batch(ctx, ch, calls)
		if err != nil {
			return nil, err
		}
		if len(replies) != len(calls) {
			return nil, fmt.Errorf("incomplete Ethereum RPC response")
		}
		data := make([]json.RawMessage, len(calls))
		for i, r := range replies {
			if r.Err != nil {
				return nil, r.Err
			}
			if r.Null() {
				return nil, fmt.Errorf("Ethereum returned no data for %s", calls[i].Method)
			}
			data[i] = r.Result
		}
		return data, nil
	}
	block, err := get([]evmx.Call{{Method: "eth_getBlockByNumber", Params: []any{"finalized", false}}})
	if err != nil {
		return nil, err
	}
	var head struct{ Number string }
	if err = json.Unmarshal(block[0], &head); err != nil {
		return nil, err
	}
	height, err := strconv.ParseUint(head.Number, 0, 64)
	if err != nil || height == 0 {
		return nil, fmt.Errorf("invalid finalized Ethereum block")
	}
	if err := blockRead(); err != nil {
		return nil, err
	}
	data, err := get([]evmx.Call{
		{Method: "eth_call", Params: []any{map[string]string{"to": p.Address, "data": "0xfc7e9c6f"}, head.Number}}, // nextIndex()
		{Method: "eth_getBalance", Params: []any{p.Address, head.Number}},
	})
	if err != nil {
		return nil, err
	}
	var count, balance string
	if json.Unmarshal(data[0], &count) != nil || json.Unmarshal(data[1], &balance) != nil || len(count) != 66 || !strings.HasPrefix(count, "0x") || !strings.HasPrefix(balance, "0x") {
		return nil, fmt.Errorf("invalid pool snapshot")
	}
	leaves, err := strconv.ParseUint(count[2:], 16, 32)
	if err != nil {
		return nil, err
	}
	wei, ok := quantity.Uint256(balance[2:], 16)
	if !ok || wei.Sign() < 0 {
		return nil, fmt.Errorf("invalid pool balance")
	}
	denom, _ := new(big.Int).SetString(p.Wei, 10)
	return &Report{Address: p.Address, SubjectIsPool: true, Complete: true, Deposits: []Deposit{}, Withdrawals: []Withdrawal{},
		Pool:   &PoolSnapshot{Name: p.Name, DenominationETH: ethString(denom), Block: height, DepositCount: leaves, BalanceETH: ethString(wei)},
		Note:   "The contract snapshot shows the lifetime deposit count and ETH balance at one finalized block. Each withdrawal proves membership in the pool without disclosing its deposit.",
		NoteRU: "Снимок контракта показывает число депозитов за всё время и баланс ETH на одном финализированном блоке. При выводе пул подтверждает право на средства и скрывает конкретный депозит."}, nil
}
