// Chainhound - multi-chain investigation engine
// Author: d3xm0s <null0x1sec@proton.me>

package chains

import (
	"strconv"
)

// XRP - adapter over the public XRP ledger cluster
type XRP struct{}

const xrpAPI = "https://s1.ripple.com:51234/"

const rippleEpoch = 946684800

type xrpReq struct {
	Method string        `json:"method"`
	Params []interface{} `json:"params"`
}

func xrpCall(method string, params map[string]interface{}, out interface{}) error {
	req := xrpReq{Method: method, Params: []interface{}{params}}
	return postJSON(xrpAPI, req, out)
}

type xrpAccountInfo struct {
	Result struct {
		AccountData struct {
			Balance string `json:"Balance"`
		} `json:"account_data"`
		Status string `json:"status"`
	} `json:"result"`
}

type xrpAccountTx struct {
	Result struct {
		Transactions []struct {
			Tx struct {
				Hash            string      `json:"hash"`
				TransactionType string      `json:"TransactionType"`
				Account         string      `json:"Account"`
				Destination     string      `json:"Destination"`
				Amount          interface{} `json:"Amount"`
				Date            int64       `json:"date"`
			} `json:"tx"`
		} `json:"transactions"`
		Status string `json:"status"`
	} `json:"result"`
}

func (x *XRP) Chain() string { return "xrp" }

func (x *XRP) Info(addr string) (*AddressInfo, error) {
	var info xrpAccountInfo
	if err := xrpCall("account_info", map[string]interface{}{
		"account": addr, "ledger_index": "validated",
	}, &info); err != nil {
		return nil, err
	}
	drops, _ := strconv.ParseFloat(info.Result.AccountData.Balance, 64)
	var txs xrpAccountTx
	_ = xrpCall("account_tx", map[string]interface{}{
		"account": addr, "ledger_index_min": -1, "ledger_index_max": -1, "limit": 200,
	}, &txs)
	return &AddressInfo{
		Address: addr,
		Chain:   "xrp",
		Balance: drops / 1e6,
		Asset:   "XRP",
		TxCount: len(txs.Result.Transactions),
	}, nil
}

// xrpAmount - Amount is drops as string for XRP, an object for issued tokens
func xrpAmount(raw interface{}) (float64, string) {
	switch v := raw.(type) {
	case string:
		drops, _ := strconv.ParseFloat(v, 64)
		return drops / 1e6, "XRP"
	case map[string]interface{}:
		val, _ := strconv.ParseFloat(strOf(v["value"]), 64)
		cur := strOf(v["currency"])
		if cur == "" {
			cur = "IOU"
		}
		return val, cur
	}
	return 0, "XRP"
}

func strOf(v interface{}) string {
	if s, ok := v.(string); ok {
		return s
	}
	return ""
}

func (x *XRP) Transfers(addr string, limit int) ([]Transfer, error) {
	var txs xrpAccountTx
	if err := xrpCall("account_tx", map[string]interface{}{
		"account": addr, "ledger_index_min": -1, "ledger_index_max": -1, "limit": limit,
	}, &txs); err != nil {
		return nil, err
	}
	var out []Transfer
	for _, w := range txs.Result.Transactions {
		tx := w.Tx
		if tx.TransactionType != "Payment" {
			continue
		}
		amount, asset := xrpAmount(tx.Amount)
		if amount == 0 {
			continue
		}
		out = append(out, Transfer{
			TxID:      tx.Hash,
			Chain:     "xrp",
			From:      tx.Account,
			To:        tx.Destination,
			Amount:    amount,
			Asset:     asset,
			Timestamp: tx.Date + rippleEpoch,
		})
	}
	return out, nil
}
