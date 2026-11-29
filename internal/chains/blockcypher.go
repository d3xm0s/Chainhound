package chains

import (
	"fmt"
	"net/url"
	"strconv"
	"time"
)

const blockCypherOrigin = "https://api.blockcypher.com/v1"

type utxoFallback interface {
	info(string) (*AddressInfo, error)
	readTransfers(string, int) ([]Transfer, Coverage)
}

type blockCypher struct {
	network  string
	symbol   string
	baseURL  string
	fallback utxoFallback
}

func newBlockCypher(network, symbol, coin string) *blockCypher {
	adapter := &blockCypher{network: network, symbol: symbol, baseURL: blockCypherOrigin + "/" + coin + "/main"}
	if network == "litecoin" {
		adapter.fallback = &litecoinEsplora
	}
	return adapter
}

func (b *blockCypher) Chain() string { return b.network }

type blockCypherAddress struct {
	Address      string          `json:"address"`
	FinalBalance *int64          `json:"final_balance"`
	FinalTxCount *int            `json:"final_n_tx"`
	HasMore      bool            `json:"hasMore"`
	Transactions []blockCypherTx `json:"txs"`
}

type blockCypherTx struct {
	Hash        string                      `json:"hash"`
	Height      int                         `json:"block_height"`
	InputCount  int                         `json:"vin_sz"`
	OutputCount int                         `json:"vout_sz"`
	NextInputs  string                      `json:"next_inputs"`
	NextOutputs string                      `json:"next_outputs"`
	Confirmed   time.Time                   `json:"confirmed"`
	Received    time.Time                   `json:"received"`
	Inputs      []blockCypherTransactionRow `json:"inputs"`
	Outputs     []blockCypherTransactionRow `json:"outputs"`
}

type blockCypherTransactionRow struct {
	Addresses   []string `json:"addresses"`
	PrevHash    string   `json:"prev_hash"`
	OutputIndex *int     `json:"output_index"`
	Value       int64    `json:"value"`
}

func (b *blockCypher) Info(addr string) (*AddressInfo, error) {
	addr = CanonicalAddress(addr)
	info, primaryErr := b.info(addr)
	if primaryErr == nil || b.fallback == nil {
		return info, primaryErr
	}
	info, err := b.fallback.info(addr)
	if err != nil {
		return nil, fmt.Errorf("BlockCypher balance: %w. Fallback balance: %w", primaryErr, err)
	}
	return info, nil
}

func (b *blockCypher) info(addr string) (*AddressInfo, error) {
	var response blockCypherAddress
	if err := b.fetchJSON(b.baseURL+"/addrs/"+url.PathEscape(addr)+"/balance", &response); err != nil {
		return nil, err
	}
	if CanonicalAddress(response.Address) != addr || response.FinalBalance == nil || response.FinalTxCount == nil || *response.FinalTxCount < 0 {
		return nil, fmt.Errorf("BlockCypher returned an incomplete address balance")
	}
	return &AddressInfo{Address: addr, Chain: b.network, Asset: b.symbol,
		Balance: float64(*response.FinalBalance) / utxoUnitsPerCoin, TxCount: *response.FinalTxCount}, nil
}

func (b *blockCypher) Transfers(addr string, limit int) ([]Transfer, error) {
	transfers, coverage := b.readTransfers(CanonicalAddress(addr), limit)
	if b.fallback != nil && coverage.Succeeded > 0 {
		return transfers, nil
	}
	return transfers, utxoReadError(coverage)
}

func (b *blockCypher) readTransfers(addr string, limit int) ([]Transfer, Coverage) {
	rows, coverage := b.readHistory(addr, limit)
	if b.fallback == nil || coverage.Failed == 0 || coverage.Succeeded > 0 {
		return rows, coverage
	}
	fallback, alternate := b.fallback.readTransfers(addr, limit)
	coverage.mergeFallback(alternate, "BlockCypher")
	return fallback, coverage
}

func (b *blockCypher) readHistory(addr string, limit int) ([]Transfer, Coverage) {
	var coverage Coverage
	var transfers []Transfer
	if limit < 1 {
		return transfers, coverage
	}
	const source = "BlockCypher address history"
	base := b.baseURL + "/addrs/" + url.PathEscape(addr) + "/full"
	seen := make(map[string]bool)
	before, ambiguous, truncated := 0, 0, 0
	for len(seen) < limit {
		pageSize := min(limit-len(seen), 50)
		query := url.Values{"limit": {strconv.Itoa(pageSize)}, "txlimit": {"100"}}
		if before > 0 {
			query.Set("before", strconv.Itoa(before))
		}
		var page blockCypherAddress
		err := b.fetchJSON(base+"?"+query.Encode(), &page)
		if err == nil && CanonicalAddress(page.Address) != addr {
			err = fmt.Errorf("BlockCypher history did not identify the requested address")
		} else if err == nil && page.FinalTxCount != nil && *page.FinalTxCount > 0 && before == 0 && len(page.Transactions) == 0 {
			err = fmt.Errorf("BlockCypher history had a nonzero count and no transaction rows")
		}
		coverage.record(addr, b.network, "BlockCypher", source, err)
		if err != nil {
			break
		}
		oldest, previous := 0, len(seen)
		for _, item := range page.Transactions {
			if item.Height > 0 && (oldest == 0 || item.Height < oldest) {
				oldest = item.Height
			}
			if item.Hash == "" {
				coverage.record(addr, b.network, "BlockCypher", source, fmt.Errorf("history row is missing its transaction hash"))
				continue
			}
			if seen[item.Hash] {
				continue
			}
			seen[item.Hash] = true
			transaction, incomplete := item.utxo()
			if incomplete {
				truncated++
			}
			result, unknownSource := projectUTXO(b.network, b.symbol, addr, transaction)
			if unknownSource {
				ambiguous++
			}
			transfers = append(transfers, result...)
			if len(seen) == limit {
				break
			}
		}
		if len(seen) == limit || (!page.HasMore && len(page.Transactions) < pageSize) {
			break
		}
		if len(seen) == previous || oldest == 0 || (before > 0 && oldest >= before) {
			coverage.Limits = append(coverage.Limits, ReadLimit{Address: addr, Chain: b.network, Source: source, Detail: "provider history cursor could not advance"})
			break
		}
		before = oldest
	}
	if truncated > 0 {
		coverage.Limits = append(coverage.Limits, ReadLimit{Address: addr, Chain: b.network, Source: source,
			Detail: fmt.Sprintf("%d transaction(s) had truncated inputs or outputs", truncated)})
	}
	recordUTXOAmbiguity(&coverage, addr, b.network, ambiguous)
	return transfers, coverage
}

func (item blockCypherTx) utxo() (utxoTransaction, bool) {
	tx := utxoTransaction{id: item.Hash, inputs: make([]string, len(item.Inputs)), outputs: make([]utxoOutput, len(item.Outputs)),
		truncatedInputs: item.NextInputs != "" || item.InputCount > len(item.Inputs)}
	if !item.Confirmed.IsZero() {
		tx.timestamp = item.Confirmed.Unix()
	} else if !item.Received.IsZero() {
		tx.timestamp = item.Received.Unix()
	}
	if len(item.Inputs) == 1 {
		input := item.Inputs[0]
		tx.coinbase = !tx.truncatedInputs && input.PrevHash == "" && input.OutputIndex != nil && *input.OutputIndex == -1
	}
	for i, input := range item.Inputs {
		if len(input.Addresses) == 1 {
			tx.inputs[i] = input.Addresses[0]
		}
	}
	for i, output := range item.Outputs {
		if len(output.Addresses) == 1 {
			tx.outputs[i] = utxoOutput{address: output.Addresses[0], units: output.Value}
		}
	}
	return tx, tx.truncatedInputs || len(item.Inputs) == 0 || len(item.Outputs) == 0 || item.NextOutputs != "" || item.OutputCount > len(item.Outputs)
}
