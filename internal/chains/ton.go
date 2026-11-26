// Chainhound - multi-chain investigation engine
// Author: d3xm0s <null0x1sec@proton.me>

package chains

import (
	"fmt"
	"strconv"
)

// TON - adapter over the public toncenter API
type TON struct{}

const tonAPI = "https://toncenter.com/api/v2"

type tonTxList struct {
	Result []struct {
		Utime  int64 `json:"utime"`
		TxHash struct {
			Hash string `json:"hash"`
		} `json:"transaction_id"`
		InMsg struct {
			Source      string `json:"source"`
			Destination string `json:"destination"`
			Value       string `json:"value"`
		} `json:"in_msg"`
		OutMsgs []struct {
			Source      string `json:"source"`
			Destination string `json:"destination"`
			Value       string `json:"value"`
		} `json:"out_msgs"`
	} `json:"result"`
}

func (t *TON) Chain() string { return "ton" }

func (t *TON) Info(addr string) (*AddressInfo, error) {
	var bal struct {
		Result string `json:"result"`
	}
	if err := getJSON(tonAPI+"/getAddressBalance?address="+addr, &bal); err != nil {
		return nil, err
	}
	nano, _ := strconv.ParseFloat(bal.Result, 64)
	var txs tonTxList
	_ = getJSON(fmt.Sprintf("%s/getTransactions?address=%s&limit=100", tonAPI, addr), &txs)
	return &AddressInfo{
		Address: addr,
		Chain:   "ton",
		Balance: nano / 1e9,
		Asset:   "TON",
		TxCount: len(txs.Result),
	}, nil
}

func (t *TON) Transfers(addr string, limit int) ([]Transfer, error) {
	var txs tonTxList
	url := fmt.Sprintf("%s/getTransactions?address=%s&limit=%d", tonAPI, addr, limit)
	if err := getJSON(url, &txs); err != nil {
		return nil, err
	}
	var out []Transfer
	for _, tx := range txs.Result {
		hash := tx.TxHash.Hash
		if tx.InMsg.Source != "" && tx.InMsg.Value != "0" && tx.InMsg.Value != "" {
			val, _ := strconv.ParseFloat(tx.InMsg.Value, 64)
			out = append(out, Transfer{
				TxID: hash, Chain: "ton",
				From: tx.InMsg.Source, To: tx.InMsg.Destination,
				Amount: val / 1e9, Asset: "TON", Timestamp: tx.Utime,
			})
		}
		for _, m := range tx.OutMsgs {
			if m.Value == "" || m.Value == "0" {
				continue
			}
			val, _ := strconv.ParseFloat(m.Value, 64)
			out = append(out, Transfer{
				TxID: hash, Chain: "ton",
				From: m.Source, To: m.Destination,
				Amount: val / 1e9, Asset: "TON", Timestamp: tx.Utime,
			})
		}
	}
	return out, nil
}
