package chains

import (
	"fmt"
	"strconv"
)

// TON - adapter over the public toncenter API
type TON struct{}

const tonAPI = "https://toncenter.com/api/v2"

type tonTxList struct {
	OK     bool `json:"ok"`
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
	addr = CanonicalAddress(addr)
	var bal struct {
		OK     bool   `json:"ok"`
		Result string `json:"result"`
	}
	if err := getJSON(tonAPI+"/getAddressBalance?address="+addr, &bal); err != nil {
		return nil, err
	}
	nano, err := strconv.ParseUint(bal.Result, 10, 64)
	if !bal.OK || err != nil {
		return nil, fmt.Errorf("Toncenter returned an invalid balance")
	}
	var txs tonTxList
	countErr := getJSON(fmt.Sprintf("%s/getTransactions?address=%s&limit=100", tonAPI, addr), &txs)
	return &AddressInfo{
		Address:            addr,
		Chain:              "ton",
		Balance:            float64(nano) / 1e9,
		Asset:              "TON",
		TxCount:            len(txs.Result),
		TxCountUnavailable: countErr != nil || !txs.OK || txs.Result == nil || len(txs.Result) >= 100,
	}, nil
}

func (t *TON) Transfers(addr string, limit int) ([]Transfer, error) {
	addr = CanonicalAddress(addr)
	var txs tonTxList
	url := fmt.Sprintf("%s/getTransactions?address=%s&limit=%d", tonAPI, addr, limit)
	if err := getJSON(url, &txs); err != nil {
		return nil, err
	}
	if !txs.OK || txs.Result == nil {
		return nil, fmt.Errorf("Toncenter returned no transaction list")
	}
	var out []Transfer
	for _, tx := range txs.Result {
		hash := tx.TxHash.Hash
		if amount, exact, ok := exactAmount(tx.InMsg.Value, 9); ok && amount > 0 && tx.InMsg.Source != "" {
			out = append(out, Transfer{
				TxID: hash, Chain: "ton",
				From: CanonicalAddress(tx.InMsg.Source), To: CanonicalAddress(tx.InMsg.Destination),
				Amount: amount, AmountExact: exact, Asset: "TON", Timestamp: tx.Utime,
			})
		}
		for _, m := range tx.OutMsgs {
			amount, exact, ok := exactAmount(m.Value, 9)
			if !ok || amount <= 0 {
				continue
			}
			out = append(out, Transfer{
				TxID: hash, Chain: "ton",
				From: CanonicalAddress(m.Source), To: CanonicalAddress(m.Destination),
				Amount: amount, AmountExact: exact, Asset: "TON", Timestamp: tx.Utime,
			})
		}
	}
	return out, nil
}
