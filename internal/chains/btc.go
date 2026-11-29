package chains

import (
	"fmt"
	"net/url"
)

// BTC - adapter over the public mempool.space API
type BTC struct{}

type esploraProvider struct {
	baseURL  string
	source   string
	provider string
	chain    string
	asset    string
}

var bitcoinEsplora = esploraProvider{"https://mempool.space/api", "mempool.space Esplora address history", "mempool.space", "bitcoin", "BTC"}
var litecoinEsplora = esploraProvider{"https://litecoinspace.org/api", "Litecoin Space Esplora address history", "Litecoin Space", "litecoin", "LTC"}

type esploraStats struct {
	FundedTxoSum *int64 `json:"funded_txo_sum"`
	SpentTxoSum  *int64 `json:"spent_txo_sum"`
	TxCount      *int   `json:"tx_count"`
}

func (s *esploraStats) complete() bool {
	return s != nil && s.FundedTxoSum != nil && s.SpentTxoSum != nil && s.TxCount != nil &&
		*s.FundedTxoSum >= 0 && *s.SpentTxoSum >= 0 && *s.TxCount >= 0
}

type btcAddressResp struct {
	Address      string        `json:"address"`
	ChainStats   *esploraStats `json:"chain_stats"`
	MempoolStats *esploraStats `json:"mempool_stats"`
}

type btcTx struct {
	TxID string `json:"txid"`
	Vin  []struct {
		Coinbase bool `json:"is_coinbase"`
		Prevout  struct {
			Address string `json:"scriptpubkey_address"`
			Value   int64  `json:"value"`
		} `json:"prevout"`
	} `json:"vin"`
	Vout []struct {
		Address string `json:"scriptpubkey_address"`
		Value   int64  `json:"value"`
	} `json:"vout"`
	Status struct {
		Confirmed bool  `json:"confirmed"`
		BlockTime int64 `json:"block_time"`
	} `json:"status"`
}

func (b *BTC) Chain() string { return "bitcoin" }

func (b *BTC) Info(addr string) (*AddressInfo, error) {
	return bitcoinEsplora.info(addr)
}

func (p esploraProvider) info(addr string) (*AddressInfo, error) {
	addr = CanonicalAddress(addr)
	var r btcAddressResp
	if err := getJSON(p.baseURL+"/address/"+url.PathEscape(addr), &r); err != nil {
		return nil, err
	}
	if CanonicalAddress(r.Address) != addr || !r.ChainStats.complete() || !r.MempoolStats.complete() {
		return nil, fmt.Errorf("%s returned incomplete address data", p.baseURL)
	}
	balanceSats := (*r.ChainStats.FundedTxoSum - *r.ChainStats.SpentTxoSum) +
		(*r.MempoolStats.FundedTxoSum - *r.MempoolStats.SpentTxoSum)
	return &AddressInfo{
		Address: addr,
		Chain:   p.chain,
		Balance: float64(balanceSats) / utxoUnitsPerCoin,
		Asset:   p.asset,
		TxCount: *r.ChainStats.TxCount + *r.MempoolStats.TxCount,
	}, nil
}

func (b *BTC) Transfers(addr string, limit int) ([]Transfer, error) {
	transfers, coverage := b.readTransfers(addr, limit)
	return transfers, utxoReadError(coverage)
}

func (b *BTC) readTransfers(addr string, limit int) ([]Transfer, Coverage) {
	return bitcoinEsplora.readTransfers(addr, limit)
}

func (p esploraProvider) readTransfers(addr string, limit int) ([]Transfer, Coverage) {
	addr = CanonicalAddress(addr)
	txs, coverage := p.readTransactions(addr, limit)
	var transfers []Transfer
	ambiguous := 0
	for _, item := range txs {
		tx := utxoTransaction{id: item.TxID, timestamp: item.Status.BlockTime,
			inputs: make([]string, len(item.Vin)), outputs: make([]utxoOutput, len(item.Vout))}
		for i, input := range item.Vin {
			tx.inputs[i] = input.Prevout.Address
			tx.coinbase = tx.coinbase || input.Coinbase
		}
		for i, output := range item.Vout {
			tx.outputs[i] = utxoOutput{address: output.Address, units: output.Value}
		}
		rows, unknownSource := projectUTXO(p.chain, p.asset, addr, tx)
		if unknownSource {
			ambiguous++
		}
		transfers = append(transfers, rows...)
	}
	recordUTXOAmbiguity(&coverage, addr, p.chain, ambiguous)
	return transfers, coverage
}

// TransactionIDs returns the history sample before projecting attributable flows.
func (b *BTC) TransactionIDs(addr string, limit int) ([]string, Coverage) {
	txs, coverage := bitcoinEsplora.readTransactions(CanonicalAddress(addr), limit)
	ids := make([]string, len(txs))
	for i, tx := range txs {
		ids[i] = tx.TxID
	}
	return ids, coverage
}

func (p esploraProvider) readTransactions(addr string, limit int) ([]btcTx, Coverage) {
	const (
		confirmedPageSize = 25
		mempoolPageSize   = 50
	)
	var coverage Coverage
	var txs []btcTx
	seen := make(map[string]bool)
	base := p.baseURL + "/address/" + url.PathEscape(addr) + "/txs"
	endpoint, cursor := base, ""
	for len(txs) < limit {
		var page []btcTx
		err := getJSON(endpoint, &page)
		if err == nil && page == nil {
			err = fmt.Errorf("address history did not contain a transaction list")
		}
		coverage.record(addr, p.chain, p.provider, p.source, err)
		if err != nil {
			break
		}

		lastConfirmed := ""
		confirmed, mempool, invalid, previous := 0, 0, 0, len(txs)
		for _, tx := range page {
			if tx.Status.Confirmed {
				confirmed++
				if tx.TxID != "" {
					lastConfirmed = tx.TxID
				}
			} else {
				mempool++
			}
			if tx.TxID == "" {
				invalid++
				continue
			}
			if len(txs) == limit || seen[tx.TxID] {
				continue
			}
			seen[tx.TxID] = true
			txs = append(txs, tx)
		}
		if invalid > 0 {
			coverage.record(addr, p.chain, p.provider, p.source, fmt.Errorf("%d history rows missing transaction IDs", invalid))
		}
		if cursor == "" && mempool >= mempoolPageSize {
			coverage.Limits = append(coverage.Limits, ReadLimit{Address: addr, Chain: p.chain, Source: p.source,
				Detail: "Esplora returns up to 50 unconfirmed transactions without pagination"})
		}
		if len(txs) == limit || confirmed < confirmedPageSize {
			break
		}
		if lastConfirmed == "" || lastConfirmed == cursor || len(txs) == previous {
			coverage.Limits = append(coverage.Limits, ReadLimit{Address: addr, Chain: p.chain, Source: p.source,
				Detail: "confirmed transaction cursor could not advance"})
			break
		}
		cursor = lastConfirmed
		endpoint = base + "/chain/" + url.PathEscape(cursor)
	}
	return txs, coverage
}

// TxInputs - all input addresses of a transaction, used for clustering
func (b *BTC) TxInputs(txid string) ([]string, error) {
	var tx btcTx
	if err := getJSON(bitcoinEsplora.baseURL+"/tx/"+url.PathEscape(txid), &tx); err != nil {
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
