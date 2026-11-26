// Chainhound - multi-chain investigation engine
// Author: d3xm0s <null0x1sec@proton.me>

package chains

import (
	"encoding/json"
	"fmt"
	"time"
)

// Blockchair - covers Litecoin, Dogecoin and Bitcoin Cash with one engine
type Blockchair struct {
	Network string // litecoin, dogecoin, bitcoin-cash
	Symbol  string
}

type bcTxRef struct {
	Hash          string
	BalanceChange int64
	Time          string
}

// UnmarshalJSON - blockchair returns tx objects on some chains, plain hashes on others
func (t *bcTxRef) UnmarshalJSON(data []byte) error {
	if len(data) > 0 && data[0] == '"' {
		return json.Unmarshal(data, &t.Hash)
	}
	var obj struct {
		Hash          string `json:"hash"`
		BalanceChange int64  `json:"balance_change"`
		Time          string `json:"time"`
	}
	if err := json.Unmarshal(data, &obj); err != nil {
		return err
	}
	t.Hash, t.BalanceChange, t.Time = obj.Hash, obj.BalanceChange, obj.Time
	return nil
}

type bcDashboard struct {
	Data map[string]struct {
		Address struct {
			Balance            int64  `json:"balance"`
			TransactionCount   int    `json:"transaction_count"`
			FirstSeenReceiving string `json:"first_seen_receiving"`
		} `json:"address"`
		Transactions []bcTxRef `json:"transactions"`
	} `json:"data"`
}

type bcRawTx struct {
	Data map[string]struct {
		Decoded struct {
			Inputs []struct {
				Address string `json:"recipient_address"`
				Value   int64  `json:"value"`
			} `json:"inputs"`
			Outputs []struct {
				Address string `json:"recipient_address"`
				Value   int64  `json:"value"`
			} `json:"outputs"`
			Time string `json:"time"`
		} `json:"decoded_raw_transaction"`
	} `json:"data"`
}

func (b *Blockchair) Chain() string { return b.Network }

func (b *Blockchair) Info(addr string) (*AddressInfo, error) {
	var d bcDashboard
	url := fmt.Sprintf("https://api.blockchair.com/%s/dashboards/address/%s?limit=5", b.Network, addr)
	if err := getJSON(url, &d); err != nil {
		return nil, err
	}
	entry, ok := d.Data[addr]
	if !ok {
		return &AddressInfo{Address: addr, Chain: b.Network, Asset: b.Symbol}, nil
	}
	return &AddressInfo{
		Address: addr,
		Chain:   b.Network,
		Balance: float64(entry.Address.Balance) / 1e8,
		Asset:   b.Symbol,
		TxCount: entry.Address.TransactionCount,
	}, nil
}

func (b *Blockchair) Transfers(addr string, limit int) ([]Transfer, error) {
	var d bcDashboard
	url := fmt.Sprintf("https://api.blockchair.com/%s/dashboards/address/%s?limit=%d", b.Network, addr, limit)
	if err := getJSON(url, &d); err != nil {
		return nil, err
	}
	entry, ok := d.Data[addr]
	if !ok {
		return nil, nil
	}
	var out []Transfer
	for i, tx := range entry.Transactions {
		if i >= 10 {
			break // raw calls are rate limited, keep the window small
		}
		var raw bcRawTx
		rurl := fmt.Sprintf("https://api.blockchair.com/%s/raw/transaction/%s", b.Network, tx.Hash)
		if err := getJSON(rurl, &raw); err != nil {
			continue
		}
		rtx, ok := raw.Data[tx.Hash]
		if !ok {
			continue
		}
		ts := bcParseTime(rtx.Decoded.Time)
		var received, spent bool
		for _, o := range rtx.Decoded.Outputs {
			if o.Address == addr {
				received = true
			}
		}
		for _, in := range rtx.Decoded.Inputs {
			if in.Address == addr {
				spent = true
			}
		}
		if spent {
			for _, o := range rtx.Decoded.Outputs {
				if o.Address == "" || o.Address == addr {
					continue
				}
				out = append(out, Transfer{
					TxID: tx.Hash, Chain: b.Network,
					From: addr, To: o.Address,
					Amount: float64(o.Value) / 1e8, Asset: b.Symbol, Timestamp: ts,
				})
			}
		} else if received {
			var firstSender string
			for _, in := range rtx.Decoded.Inputs {
				if in.Address != "" && in.Address != addr {
					firstSender = in.Address
					break
				}
			}
			var sum int64
			for _, o := range rtx.Decoded.Outputs {
				if o.Address == addr {
					sum += o.Value
				}
			}
			if firstSender != "" && sum > 0 {
				out = append(out, Transfer{
					TxID: tx.Hash, Chain: b.Network,
					From: firstSender, To: addr,
					Amount: float64(sum) / 1e8, Asset: b.Symbol, Timestamp: ts,
				})
			}
		}
		if i < len(entry.Transactions)-1 {
			time.Sleep(300 * time.Millisecond)
		}
	}
	return out, nil
}

func bcParseTime(s string) int64 {
	t, err := time.Parse("2006-01-02 15:04:05", s)
	if err != nil {
		return 0
	}
	return t.UTC().Unix()
}
