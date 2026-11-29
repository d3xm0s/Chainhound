package chains

import (
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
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
	params["api_version"] = 1
	return postJSON(xrpAPI, req, out)
}

type xrpAccountInfo struct {
	Result struct {
		AccountData struct {
			Account string `json:"Account"`
			Balance string `json:"Balance"`
		} `json:"account_data"`
		Status string `json:"status"`
		Error  string `json:"error"`
	} `json:"result"`
}

type xrpAccountTx struct {
	Result struct {
		Marker       interface{} `json:"marker"`
		Transactions []struct {
			Validated bool `json:"validated"`
			Meta      struct {
				Result    string      `json:"TransactionResult"`
				Delivered interface{} `json:"delivered_amount"`
			} `json:"meta"`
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
		Error  string `json:"error"`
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
	if info.Result.Status != "success" {
		return nil, fmt.Errorf("XRP account_info failed")
	}
	if info.Result.AccountData.Account != addr {
		return nil, fmt.Errorf("XRP account does not match the requested address")
	}
	drops, err := strconv.ParseUint(info.Result.AccountData.Balance, 10, 64)
	if err != nil {
		return nil, err
	}
	var txs xrpAccountTx
	countErr := xrpCall("account_tx", map[string]interface{}{
		"account": addr, "ledger_index_min": -1, "ledger_index_max": -1, "limit": 200,
	}, &txs)
	return &AddressInfo{
		Address:            addr,
		Chain:              "xrp",
		Balance:            float64(drops) / 1e6,
		Asset:              "XRP",
		TxCount:            len(txs.Result.Transactions),
		TxCountUnavailable: countErr != nil || txs.Result.Status != "success" || txs.Result.Transactions == nil || txs.Result.Marker != nil,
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

// xrpExact - the delivered amount as an exact decimal: drops scaled to XRP, an
// issued amount as the ledger wrote it. Empty when the ledger used a notation
// that is not a plain decimal.
func xrpExact(raw interface{}) string {
	switch v := raw.(type) {
	case string:
		return decimalUnits(v, 6)
	case map[string]interface{}:
		if value := strOf(v["value"]); rePlainDecimal.MatchString(value) {
			if strings.Contains(value, ".") {
				value = strings.TrimRight(strings.TrimRight(value, "0"), ".")
			}
			return value
		}
	}
	return ""
}

var rePlainDecimal = regexp.MustCompile(`^[0-9]+(\.[0-9]+)?$`)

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
	if txs.Result.Status != "success" || txs.Result.Transactions == nil {
		return nil, fmt.Errorf("XRP account_tx failed")
	}
	var out []Transfer
	for _, w := range txs.Result.Transactions {
		tx := w.Tx
		if !w.Validated || w.Meta.Result != "tesSUCCESS" || tx.TransactionType != "Payment" {
			continue
		}
		amount, asset := xrpAmount(w.Meta.Delivered)
		assetID := "native"
		if issued, ok := w.Meta.Delivered.(map[string]interface{}); ok {
			assetID = asset + ":" + strOf(issued["issuer"])
		}
		if (tx.Account != addr && tx.Destination != addr) || tx.Hash == "" || amount <= 0 || math.IsNaN(amount) || math.IsInf(amount, 0) {
			continue
		}
		out = append(out, Transfer{
			TxID:   tx.Hash,
			Chain:  "xrp",
			From:   tx.Account,
			To:     tx.Destination,
			Amount: amount, AmountExact: xrpExact(w.Meta.Delivered),
			Asset: asset, AssetID: assetID, EventID: "payment",
			Timestamp: tx.Date + rippleEpoch,
		})
	}
	return out, nil
}
