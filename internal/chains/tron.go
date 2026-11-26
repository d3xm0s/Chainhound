// Chainhound - multi-chain investigation engine
// Author: d3xm0s <null0x1sec@proton.me>

package chains

import (
	"fmt"
	"strconv"
)

// Tron - adapter over the public TronGrid API
type Tron struct{}

const tronAPI = "https://api.trongrid.io"

type tronAccount struct {
	Data []struct {
		Balance int64 `json:"balance"`
	} `json:"data"`
}

type tronTxList struct {
	Data []struct {
		TxID           string `json:"txID"`
		BlockTimestamp int64  `json:"block_timestamp"`
		RawData        struct {
			Contract []struct {
				Type      string `json:"type"`
				Parameter struct {
					Value struct {
						OwnerAddress string `json:"owner_address"`
						ToAddress    string `json:"to_address"`
						Amount       int64  `json:"amount"`
					} `json:"value"`
				} `json:"parameter"`
			} `json:"contract"`
		} `json:"raw_data"`
	} `json:"data"`
}

type tronTRC20List struct {
	Data []struct {
		TxID           string `json:"transaction_id"`
		From           string `json:"from"`
		To             string `json:"to"`
		Value          string `json:"value"`
		BlockTimestamp int64  `json:"block_timestamp"`
		TokenInfo      struct {
			Symbol   string `json:"symbol"`
			Decimals int    `json:"decimals"`
		} `json:"token_info"`
	} `json:"data"`
}

func (t *Tron) Chain() string { return "tron" }

func (t *Tron) Info(addr string) (*AddressInfo, error) {
	var acc tronAccount
	if err := getJSON(tronAPI+"/v1/accounts/"+addr, &acc); err != nil {
		return nil, err
	}
	var bal int64
	if len(acc.Data) > 0 {
		bal = acc.Data[0].Balance
	}
	var txs tronTxList
	_ = getJSON(fmt.Sprintf("%s/v1/accounts/%s/transactions?limit=200&only_confirmed=true", tronAPI, addr), &txs)
	return &AddressInfo{
		Address: addr,
		Chain:   "tron",
		Balance: float64(bal) / 1e6,
		Asset:   "TRX",
		TxCount: len(txs.Data),
	}, nil
}

func (t *Tron) Transfers(addr string, limit int) ([]Transfer, error) {
	var out []Transfer
	var native tronTxList
	url := fmt.Sprintf("%s/v1/accounts/%s/transactions?limit=%d&only_confirmed=true", tronAPI, addr, limit)
	if err := getJSON(url, &native); err == nil {
		for _, tx := range native.Data {
			for _, c := range tx.RawData.Contract {
				if c.Type != "TransferContract" {
					continue
				}
				v := c.Parameter.Value
				out = append(out, Transfer{
					TxID:      tx.TxID,
					Chain:     "tron",
					From:      tronAddr(v.OwnerAddress),
					To:        tronAddr(v.ToAddress),
					Amount:    float64(v.Amount) / 1e6,
					Asset:     "TRX",
					Timestamp: tx.BlockTimestamp / 1000,
				})
			}
		}
	}
	var tokens tronTRC20List
	turl := fmt.Sprintf("%s/v1/accounts/%s/transactions/trc20?limit=%d&only_confirmed=true", tronAPI, addr, limit)
	if err := getJSON(turl, &tokens); err == nil {
		for _, tx := range tokens.Data {
			raw, _ := strconv.ParseFloat(tx.Value, 64)
			amount := raw
			for i := 0; i < tx.TokenInfo.Decimals; i++ {
				amount /= 10
			}
			sym := tx.TokenInfo.Symbol
			if sym == "" {
				sym = "TRC20"
			}
			out = append(out, Transfer{
				TxID:      tx.TxID,
				Chain:     "tron",
				From:      tx.From,
				To:        tx.To,
				Amount:    amount,
				Asset:     sym,
				Timestamp: tx.BlockTimestamp / 1000,
			})
		}
	}
	return out, nil
}
