package chains

import (
	"fmt"
	"math"
	"strconv"
)

// Tron - adapter over the public TronGrid API
type Tron struct{}

const tronAPI = "https://api.trongrid.io"

type tronAccount struct {
	Success *bool `json:"success"`
	Data    []struct {
		Address string `json:"address"`
		Balance int64  `json:"balance"`
	} `json:"data"`
}

type tronTxList struct {
	Data []struct {
		TxID string `json:"txID"`
		Ret  []struct {
			Result string `json:"contractRet"`
		} `json:"ret"`
		BlockTimestamp int64 `json:"block_timestamp"`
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
			Address  string `json:"address"`
		} `json:"token_info"`
	} `json:"data"`
}

func (t *Tron) Chain() string { return "tron" }

func (t *Tron) Info(addr string) (*AddressInfo, error) {
	var acc tronAccount
	if err := getJSON(tronAPI+"/v1/accounts/"+addr, &acc); err != nil {
		return nil, err
	}
	if acc.Data == nil || len(acc.Data) > 1 || (acc.Success != nil && !*acc.Success) {
		return nil, fmt.Errorf("invalid TronGrid account response")
	}
	var bal int64
	if len(acc.Data) > 0 {
		if tronAddr(acc.Data[0].Address) != addr || acc.Data[0].Balance < 0 {
			return nil, fmt.Errorf("invalid TronGrid account record")
		}
		bal = acc.Data[0].Balance
	}
	var txs tronTxList
	countErr := getJSON(fmt.Sprintf("%s/v1/accounts/%s/transactions?limit=200&only_confirmed=true", tronAPI, addr), &txs)
	return &AddressInfo{
		Address:            addr,
		Chain:              "tron",
		Balance:            float64(bal) / 1e6,
		Asset:              "TRX",
		TxCount:            len(txs.Data),
		TxCountUnavailable: countErr != nil || txs.Data == nil || len(txs.Data) >= 200,
	}, nil
}

func (t *Tron) Transfers(addr string, limit int) ([]Transfer, error) {
	transfers, coverage := t.readTransfers(addr, limit)
	if coverage.Succeeded == 0 {
		return nil, fmt.Errorf("TronGrid transaction sources unavailable")
	}
	return transfers, nil
}

func (t *Tron) readTransfers(addr string, limit int) ([]Transfer, Coverage) {
	var coverage Coverage
	var out []Transfer
	var native tronTxList
	url := fmt.Sprintf("%s/v1/accounts/%s/transactions?limit=%d&only_confirmed=true", tronAPI, addr, limit)
	nativeErr := getJSON(url, &native)
	if nativeErr == nil && native.Data == nil {
		nativeErr = fmt.Errorf("missing native transaction data")
	}
	coverage.record(addr, "tron", "TronGrid", "TronGrid confirmed native transfers", nativeErr)
	if nativeErr == nil {
		for _, tx := range native.Data {
			if len(tx.Ret) == 0 || tx.Ret[0].Result != "SUCCESS" {
				continue
			}
			for _, c := range tx.RawData.Contract {
				if c.Type != "TransferContract" {
					continue
				}
				v := c.Parameter.Value
				amount, exact, _ := exactAmount(strconv.FormatInt(v.Amount, 10), 6)
				out = append(out, Transfer{
					TxID:   tx.TxID,
					Chain:  "tron",
					From:   tronAddr(v.OwnerAddress),
					To:     tronAddr(v.ToAddress),
					Amount: amount, AmountExact: exact,
					Asset: "TRX", AssetID: "native", EventID: "native",
					Timestamp: tx.BlockTimestamp / 1000,
				})
			}
		}
	}
	var tokens tronTRC20List
	turl := fmt.Sprintf("%s/v1/accounts/%s/transactions/trc20?limit=%d&only_confirmed=true", tronAPI, addr, limit)
	tokenErr := getJSON(turl, &tokens)
	if tokenErr == nil && tokens.Data == nil {
		tokenErr = fmt.Errorf("missing token transfer data")
	}
	coverage.record(addr, "tron", "TronGrid", "TronGrid confirmed TRC20 transfers", tokenErr)
	if tokenErr == nil {
		for _, tx := range tokens.Data {
			amount, exact, ok := exactAmount(tx.Value, tx.TokenInfo.Decimals)
			if !ok || amount <= 0 || math.IsInf(amount, 0) {
				continue
			}
			sym := tx.TokenInfo.Symbol
			if sym == "" {
				sym = "TRC20"
			}
			out = append(out, Transfer{
				TxID:   tx.TxID,
				Chain:  "tron",
				From:   tx.From,
				To:     tx.To,
				Amount: amount, AmountExact: exact,
				Asset: sym, AssetID: tx.TokenInfo.Address,
				Timestamp: tx.BlockTimestamp / 1000,
			})
		}
	}
	verified := out[:0]
	for _, row := range out {
		if row.TxID == "" || row.Amount <= 0 || (row.From != addr && row.To != addr) ||
			UserAddressOnNetwork(row.From, "tron") == "" || UserAddressOnNetwork(row.To, "tron") == "" {
			continue
		}
		verified = append(verified, row)
	}
	if len(verified) != len(out) {
		coverage.Limits = append(coverage.Limits, ReadLimit{Address: addr, Chain: "tron", Source: "TronGrid", Detail: "Some transfers could not be verified for this address"})
	}
	return verified, coverage
}
