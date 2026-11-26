// Chainhound - multi-chain investigation engine
// Author: d3xm0s <null0x1sec@proton.me>

package chains

import (
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"
)

// EVM - multi-network adapter over public Blockscout instances
// one address is checked across all major EVM networks at once
type EVM struct {
	Networks []evmNetwork
}

type evmNetwork struct {
	Name   string
	Host   string
	Native string
}

func NewEVM() *EVM {
	return &EVM{Networks: []evmNetwork{
		{Name: "ethereum", Host: "https://eth.blockscout.com", Native: "ETH"},
		{Name: "bsc", Host: "https://bsc.blockscout.com", Native: "BNB"},
		{Name: "polygon", Host: "https://polygon.blockscout.com", Native: "POL"},
		{Name: "arbitrum", Host: "https://arbitrum.blockscout.com", Native: "ETH"},
		{Name: "optimism", Host: "https://optimism.blockscout.com", Native: "ETH"},
		{Name: "base", Host: "https://base.blockscout.com", Native: "ETH"},
	}}
}

type bsAddress struct {
	CoinBalance string `json:"coin_balance"`
}

type bsCounters struct {
	TransactionsCount   string `json:"transactions_count"`
	TokenTransfersCount string `json:"token_transfers_count"`
}

type bsTxList struct {
	Items []struct {
		Hash string `json:"hash"`
		From struct {
			Hash string `json:"hash"`
		} `json:"from"`
		To struct {
			Hash string `json:"hash"`
		} `json:"to"`
		Value     string `json:"value"`
		Timestamp string `json:"timestamp"`
	} `json:"items"`
}

type bsTokenTransfers struct {
	Items []struct {
		From struct {
			Hash string `json:"hash"`
		} `json:"from"`
		To struct {
			Hash string `json:"hash"`
		} `json:"to"`
		Total struct {
			Value    string `json:"value"`
			Decimals string `json:"decimals"`
		} `json:"total"`
		Token struct {
			Symbol   string `json:"symbol"`
			Decimals string `json:"decimals"`
		} `json:"token"`
		TxHash    string `json:"tx_hash"`
		Timestamp string `json:"timestamp"`
	} `json:"items"`
}

func (e *EVM) Chain() string { return "evm" }

func (e *EVM) Info(addr string) (*AddressInfo, error) {
	var mu sync.Mutex
	var wg sync.WaitGroup
	result := &AddressInfo{Address: addr, Chain: "evm", Asset: "MULTI"}
	active := 0
	for _, net := range e.Networks {
		wg.Add(1)
		go func(net evmNetwork) {
			defer wg.Done()
			var a bsAddress
			var c bsCounters
			if err := getJSON(net.Host+"/api/v2/addresses/"+addr, &a); err != nil {
				return
			}
			_ = getJSON(net.Host+"/api/v2/addresses/"+addr+"/counters", &c)
			bal, _ := strconv.ParseFloat(a.CoinBalance, 64)
			txc, _ := strconv.Atoi(c.TransactionsCount)
			mu.Lock()
			if bal > 0 || txc > 0 {
				active++
				result.Balance += bal / 1e18
				result.TxCount += txc
			}
			mu.Unlock()
		}(net)
	}
	wg.Wait()
	if active == 0 {
		return result, nil
	}
	return result, nil
}

// NetworkActivity - per-network balances, used by scan command
func (e *EVM) NetworkActivity(addr string) []AddressInfo {
	var mu sync.Mutex
	var wg sync.WaitGroup
	var out []AddressInfo
	for _, net := range e.Networks {
		wg.Add(1)
		go func(net evmNetwork) {
			defer wg.Done()
			var a bsAddress
			var c bsCounters
			if err := getJSON(net.Host+"/api/v2/addresses/"+addr, &a); err != nil {
				return
			}
			_ = getJSON(net.Host+"/api/v2/addresses/"+addr+"/counters", &c)
			bal, _ := strconv.ParseFloat(a.CoinBalance, 64)
			txc, _ := strconv.Atoi(c.TransactionsCount)
			if bal == 0 && txc == 0 {
				return
			}
			mu.Lock()
			out = append(out, AddressInfo{
				Address: addr,
				Chain:   net.Name,
				Balance: bal / 1e18,
				Asset:   net.Native,
				TxCount: txc,
			})
			mu.Unlock()
		}(net)
	}
	wg.Wait()
	return out
}

func (e *EVM) Transfers(addr string, limit int) ([]Transfer, error) {
	var mu sync.Mutex
	var wg sync.WaitGroup
	var out []Transfer
	addrLower := strings.ToLower(addr)
	for _, net := range e.Networks {
		wg.Add(1)
		go func(net evmNetwork) {
			defer wg.Done()
			var native bsTxList
			url := fmt.Sprintf("%s/api/v2/addresses/%s/transactions?filter=to%%20%%7C%%20from", net.Host, addr)
			if err := getJSON(url, &native); err == nil {
				for _, it := range native.Items {
					val, _ := strconv.ParseFloat(it.Value, 64)
					if val == 0 {
						continue
					}
					mu.Lock()
					out = append(out, Transfer{
						TxID:      it.Hash,
						Chain:     net.Name,
						From:      strings.ToLower(it.From.Hash),
						To:        strings.ToLower(it.To.Hash),
						Amount:    val / 1e18,
						Asset:     net.Native,
						Timestamp: parseTime(it.Timestamp),
					})
					mu.Unlock()
				}
			}
			var tokens bsTokenTransfers
			turl := fmt.Sprintf("%s/api/v2/addresses/%s/token-transfers", net.Host, addr)
			if err := getJSON(turl, &tokens); err == nil {
				for _, it := range tokens.Items {
					raw, _ := strconv.ParseFloat(it.Total.Value, 64)
					dec, _ := strconv.ParseFloat(it.Token.Decimals, 64)
					if dec == 0 {
						dec = 18
					}
					amount := raw
					for i := 0; i < int(dec); i++ {
						amount /= 10
					}
					sym := it.Token.Symbol
					if sym == "" {
						sym = "TOKEN"
					}
					mu.Lock()
					out = append(out, Transfer{
						TxID:      it.TxHash,
						Chain:     net.Name,
						From:      strings.ToLower(it.From.Hash),
						To:        strings.ToLower(it.To.Hash),
						Amount:    amount,
						Asset:     sym,
						Timestamp: parseTime(it.Timestamp),
					})
					mu.Unlock()
				}
			}
		}(net)
	}
	wg.Wait()
	// keep only transfers touching the address, newest first
	var filtered []Transfer
	for _, t := range out {
		if t.From == addrLower || t.To == addrLower {
			filtered = append(filtered, t)
		}
	}
	for i := 0; i < len(filtered); i++ {
		for j := i + 1; j < len(filtered); j++ {
			if filtered[j].Timestamp > filtered[i].Timestamp {
				filtered[i], filtered[j] = filtered[j], filtered[i]
			}
		}
	}
	if len(filtered) > limit {
		filtered = filtered[:limit]
	}
	return filtered, nil
}

func parseTime(s string) int64 {
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		return 0
	}
	return t.Unix()
}
