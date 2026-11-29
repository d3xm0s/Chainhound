package chains

import (
	"fmt"
	"net/url"
	"strconv"
)

const haskoinBCHOrigin = "https://api.blockchain.info/haskoin-store/bch"

type haskoinBCH struct{ baseURL string }

func newHaskoinBCH() *haskoinBCH { return &haskoinBCH{baseURL: haskoinBCHOrigin} }

func (*haskoinBCH) Chain() string { return "bitcoin-cash" }

type haskoinBalance struct {
	Address     string `json:"address"`
	Confirmed   *int64 `json:"confirmed"`
	Unconfirmed *int64 `json:"unconfirmed"`
	Txs         *int   `json:"txs"`
}

type haskoinTx struct {
	ID      string       `json:"txid"`
	Time    int64        `json:"time"`
	Deleted bool         `json:"deleted"`
	Inputs  []haskoinRow `json:"inputs"`
	Outputs []haskoinRow `json:"outputs"`
}

type haskoinRow struct {
	Address  string `json:"address"`
	Value    int64  `json:"value"`
	Coinbase bool   `json:"coinbase"`
}

func (h *haskoinBCH) Info(addr string) (*AddressInfo, error) {
	addr = CanonicalAddress(addr)
	var response haskoinBalance
	if err := getJSON(h.baseURL+"/address/"+url.PathEscape(addr)+"/balance", &response); err != nil {
		return nil, err
	}
	if CanonicalAddress(response.Address) != addr || response.Confirmed == nil || response.Unconfirmed == nil || response.Txs == nil || *response.Txs < 0 {
		return nil, fmt.Errorf("Haskoin returned an incomplete address balance")
	}
	return &AddressInfo{Address: addr, Chain: h.Chain(), Asset: "BCH",
		Balance: (float64(*response.Confirmed) + float64(*response.Unconfirmed)) / utxoUnitsPerCoin, TxCount: *response.Txs}, nil
}

func (h *haskoinBCH) Transfers(addr string, limit int) ([]Transfer, error) {
	transfers, coverage := h.readTransfers(CanonicalAddress(addr), limit)
	return transfers, utxoReadError(coverage)
}

func (h *haskoinBCH) readTransfers(addr string, limit int) ([]Transfer, Coverage) {
	var coverage Coverage
	if limit < 1 {
		return nil, coverage
	}
	const source = "Haskoin address history"
	var history []haskoinTx
	endpoint := h.baseURL + "/address/" + url.PathEscape(addr) + "/transactions/full?limit=" + strconv.Itoa(limit)
	err := getJSON(endpoint, &history)
	if err == nil && history == nil {
		err = fmt.Errorf("Haskoin returned no transaction list")
	}
	coverage.record(addr, h.Chain(), "Haskoin", source, err)
	if err != nil {
		return nil, coverage
	}
	var transfers []Transfer
	ambiguous := 0
	for _, item := range history[:min(limit, len(history))] {
		if item.Deleted {
			continue
		}
		if item.ID == "" || len(item.Inputs) == 0 || len(item.Outputs) == 0 {
			coverage.record(addr, h.Chain(), "Haskoin", source, fmt.Errorf("history row is missing its transaction hash, inputs or outputs"))
			continue
		}
		tx := utxoTransaction{id: item.ID, timestamp: item.Time, inputs: make([]string, len(item.Inputs)), outputs: make([]utxoOutput, len(item.Outputs))}
		for i, input := range item.Inputs {
			tx.inputs[i] = input.Address
			tx.coinbase = tx.coinbase || input.Coinbase
		}
		for i, output := range item.Outputs {
			tx.outputs[i] = utxoOutput{address: output.Address, units: output.Value}
		}
		result, unknownSource := projectUTXO(h.Chain(), "BCH", addr, tx)
		if unknownSource {
			ambiguous++
		}
		transfers = append(transfers, result...)
	}
	recordUTXOAmbiguity(&coverage, addr, h.Chain(), ambiguous)
	return transfers, coverage
}
