// Chainhound - multi-chain investigation engine
// Author: d3xm0s <null0x1sec@proton.me>

package chains

import "fmt"

// BTC - adapter over the public mempool.space API
type BTC struct{}

type btcAddressResp struct {
	ChainStats struct {
		FundedTxoSum int64 `json:"funded_txo_sum"`
		SpentTxoSum  int64 `json:"spent_txo_sum"`
		TxCount      int   `json:"tx_count"`
	} `json:"chain_stats"`
	MempoolStats struct {
		FundedTxoSum int64 `json:"funded_txo_sum"`
		SpentTxoSum  int64 `json:"spent_txo_sum"`
		TxCount      int   `json:"tx_count"`
	} `json:"mempool_stats"`
}

type btcTx struct {
	TxID string `json:"txid"`
	Vin  []struct {
		Prevout struct {
			Address string `json:"scriptpubkey_address"`
			Value   int64  `json:"value"`
		} `json:"prevout"`
	} `json:"vin"`
	Vout []struct {
		Address string `json:"scriptpubkey_address"`
		Value   int64  `json:"value"`
	} `json:"vout"`
	Status struct {
		BlockTime int64 `json:"block_time"`
	} `json:"status"`
}

func (b *BTC) Chain() string { return "bitcoin" }

func (b *BTC) Info(addr string) (*AddressInfo, error) {
	var r btcAddressResp
	if err := getJSON("https://mempool.space/api/address/"+addr, &r); err != nil {
		return nil, err
	}
	balanceSats := (r.ChainStats.FundedTxoSum - r.ChainStats.SpentTxoSum) +
		(r.MempoolStats.FundedTxoSum - r.MempoolStats.SpentTxoSum)
	return &AddressInfo{
		Address: addr,
		Chain:   "bitcoin",
		Balance: float64(balanceSats) / 1e8,
		Asset:   "BTC",
		TxCount: r.ChainStats.TxCount + r.MempoolStats.TxCount,
	}, nil
}

func (b *BTC) Transfers(addr string, limit int) ([]Transfer, error) {
	if limit > 50 {
		limit = 50
	}
	var txs []btcTx
	url := fmt.Sprintf("https://mempool.space/api/address/%s/txs", addr)
	if err := getJSON(url, &txs); err != nil {
		return nil, err
	}
	var out []Transfer
	for i, tx := range txs {
		if i >= limit {
			break
		}
		inFromSelf := false
		var firstSender string
		for _, vin := range tx.Vin {
			if vin.Prevout.Address == addr {
				inFromSelf = true
			}
			if firstSender == "" && vin.Prevout.Address != "" {
				firstSender = vin.Prevout.Address
			}
		}
		if inFromSelf {
			for _, vout := range tx.Vout {
				if vout.Address == "" || vout.Address == addr {
					continue
				}
				out = append(out, Transfer{
					TxID:      tx.TxID,
					Chain:     "bitcoin",
					From:      addr,
					To:        vout.Address,
					Amount:    float64(vout.Value) / 1e8,
					Asset:     "BTC",
					Timestamp: tx.Status.BlockTime,
				})
			}
		} else {
			var received int64
			for _, vout := range tx.Vout {
				if vout.Address == addr {
					received += vout.Value
				}
			}
			if received > 0 && firstSender != "" {
				out = append(out, Transfer{
					TxID:      tx.TxID,
					Chain:     "bitcoin",
					From:      firstSender,
					To:        addr,
					Amount:    float64(received) / 1e8,
					Asset:     "BTC",
					Timestamp: tx.Status.BlockTime,
				})
			}
		}
	}
	return out, nil
}

// TxInputs - all input addresses of a transaction, used for clustering
func (b *BTC) TxInputs(txid string) ([]string, error) {
	var tx btcTx
	if err := getJSON("https://mempool.space/api/tx/"+txid, &tx); err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	var addrs []string
	for _, vin := range tx.Vin {
		a := vin.Prevout.Address
		if a != "" && !seen[a] {
			seen[a] = true
			addrs = append(addrs, a)
		}
	}
	return addrs, nil
}
