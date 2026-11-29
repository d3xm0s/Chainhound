package chains

import (
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

const dogechainOrigin = "https://dogechain.com/api/v3"

type dogechainProvider struct{ baseURL string }

type dogechainHTTPError int

func (e dogechainHTTPError) Error() string { return fmt.Sprintf("Dogechain HTTP %d", int(e)) }

func newDogecoin() *blockCypher {
	adapter := newBlockCypher("dogecoin", "DOGE", "doge")
	adapter.fallback = &dogechainProvider{baseURL: dogechainOrigin}
	return adapter
}

type dogechainAddress struct {
	Address string `json:"address"`
	Page    int    `json:"page"`
	Summary struct {
		Confirmed   string `json:"confirmed_balance"`
		Unconfirmed string `json:"unconfirmed_balance"`
		TxCount     *int   `json:"txs_total"`
	} `json:"summary"`
	Transactions []struct {
		Hash string `json:"hash"`
	} `json:"transactions"`
}

type dogechainTransaction struct {
	Hash        string `json:"hash"`
	Time        int64  `json:"time"`
	InputCount  int    `json:"inputs_n"`
	OutputCount int    `json:"outputs_n"`
	Inputs      []struct {
		Address        string `json:"address"`
		PreviousOutput *struct {
			Hash  string `json:"hash"`
			Index int64  `json:"index"`
		} `json:"previous_output"`
	} `json:"inputs"`
	Outputs []struct {
		Index   *int   `json:"index"`
		Address string `json:"address"`
		Value   string `json:"value"`
	} `json:"outputs"`
}

func dogechainGet[T any](endpoint string) (*T, error) {
	req, err := http.NewRequest(http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "Chainhound/1.0")
	req.Header.Set("Accept", "application/json")
	response, err := httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return nil, dogechainHTTPError(response.StatusCode)
	}
	var envelope struct {
		Status string `json:"status"`
		Data   *T     `json:"data"`
	}
	if err := json.NewDecoder(io.LimitReader(response.Body, 8<<20)).Decode(&envelope); err != nil {
		return nil, err
	}
	if envelope.Status != "success" || envelope.Data == nil {
		return nil, fmt.Errorf("Dogechain did not return data")
	}
	return envelope.Data, nil
}

func (p *dogechainProvider) address(addr string, page int) (*dogechainAddress, error) {
	data, err := dogechainGet[dogechainAddress](p.baseURL + "/address/" + url.PathEscape(addr) + "?page=" + strconv.Itoa(page))
	if err != nil {
		return nil, err
	}
	if data.Address != addr || data.Page != page || data.Summary.TxCount == nil || *data.Summary.TxCount < 0 {
		return nil, fmt.Errorf("Dogechain returned incomplete or mismatched address data")
	}
	return data, nil
}

// dogechainUnits converts decimal DOGE strings without floating-point rounding.
func dogechainUnits(amount string) (int64, error) {
	whole, fractional, decimal := strings.Cut(amount, ".")
	if whole == "" || whole == "-" || strings.HasPrefix(whole, "+") || len(fractional) > 8 || (decimal && fractional == "") {
		return 0, fmt.Errorf("invalid DOGE amount %q", amount)
	}
	units, err := strconv.ParseInt(whole+fractional+strings.Repeat("0", 8-len(fractional)), 10, 64)
	if err != nil {
		return 0, fmt.Errorf("invalid DOGE amount %q", amount)
	}
	return units, nil
}

func (p *dogechainProvider) info(addr string) (*AddressInfo, error) {
	data, err := p.address(addr, 1)
	if err != nil {
		return nil, err
	}
	confirmed, err := dogechainUnits(data.Summary.Confirmed)
	if err != nil {
		return nil, err
	}
	unconfirmed, err := dogechainUnits(data.Summary.Unconfirmed)
	if err != nil {
		return nil, err
	}
	return &AddressInfo{Address: addr, Chain: "dogecoin", Asset: "DOGE",
		Balance: (float64(confirmed) + float64(unconfirmed)) / utxoUnitsPerCoin, TxCount: *data.Summary.TxCount}, nil
}

func (p *dogechainProvider) transaction(txid string) (utxoTransaction, error) {
	var tx utxoTransaction
	if _, err := hex.DecodeString(txid); len(txid) != 64 || err != nil {
		return tx, fmt.Errorf("invalid transaction hash")
	}
	data, err := dogechainGet[struct {
		Transaction dogechainTransaction `json:"transaction"`
	}](p.baseURL + "/tx/" + txid)
	if err != nil {
		return tx, err
	}
	row := data.Transaction
	if row.Hash != txid || row.InputCount == 0 || row.OutputCount == 0 ||
		len(row.Inputs) != row.InputCount || len(row.Outputs) != row.OutputCount {
		return tx, fmt.Errorf("Dogechain returned incomplete or mismatched transaction details")
	}
	tx.id, tx.timestamp = row.Hash, row.Time
	for _, input := range row.Inputs {
		tx.inputs = append(tx.inputs, input.Address)
		if prev := input.PreviousOutput; prev != nil && prev.Index == 0xffffffff && prev.Hash == strings.Repeat("0", 64) {
			tx.coinbase = true
		}
	}
	tx.outputs = make([]utxoOutput, row.OutputCount)
	occupied := make([]bool, row.OutputCount)
	for _, output := range row.Outputs {
		if output.Index == nil || *output.Index < 0 || *output.Index >= len(tx.outputs) || occupied[*output.Index] {
			return utxoTransaction{}, fmt.Errorf("Dogechain returned an invalid transaction output index")
		}
		units, err := dogechainUnits(output.Value)
		if err != nil || units < 0 {
			return utxoTransaction{}, fmt.Errorf("Dogechain returned an invalid output amount")
		}
		occupied[*output.Index] = true
		tx.outputs[*output.Index] = utxoOutput{address: output.Address, units: units}
	}
	return tx, nil
}

func (p *dogechainProvider) readTransfers(addr string, limit int) ([]Transfer, Coverage) {
	var coverage Coverage
	var transfers []Transfer
	const history, details = "Dogechain v3 address history", "Dogechain v3 transaction detail"
	const maxDetails = 25
	seen := make(map[string]bool)
	visibleLimit := min(limit, maxDetails)
	ambiguous := 0
	for page := 1; len(seen) < visibleLimit; page++ {
		data, err := p.address(addr, page)
		coverage.record(addr, "dogecoin", "Dogechain", history, err)
		if err != nil {
			break
		}
		previous := len(seen)
		for _, row := range data.Transactions {
			if seen[row.Hash] {
				continue
			}
			seen[row.Hash] = true
			tx, err := p.transaction(row.Hash)
			if err != nil {
				coverage.record(addr, "dogecoin", "Dogechain", details, fmt.Errorf("transaction %s: %w", row.Hash, err))
				var status dogechainHTTPError
				if errors.As(err, &status) && (status == http.StatusTooManyRequests || status == http.StatusForbidden || status == http.StatusUnauthorized) {
					recordUTXOAmbiguity(&coverage, addr, "dogecoin", ambiguous)
					return transfers, coverage
				}
			} else {
				coverage.record(addr, "dogecoin", "Dogechain", details, nil)
				observed, unknownSource := projectUTXO("dogecoin", "DOGE", addr, tx)
				transfers = append(transfers, observed...)
				if unknownSource {
					ambiguous++
				}
			}
			if len(seen) >= visibleLimit {
				break
			}
		}
		if len(seen) == previous && len(seen) < *data.Summary.TxCount {
			coverage.Limits = append(coverage.Limits, ReadLimit{Address: addr, Chain: "dogecoin", Source: history,
				Detail: "provider page did not advance through the reported history"})
			break
		}
		if len(seen) >= min(*data.Summary.TxCount, visibleLimit) {
			if len(seen) == maxDetails && len(seen) < min(limit, *data.Summary.TxCount) {
				coverage.Limits = append(coverage.Limits, ReadLimit{Address: addr, Chain: "dogecoin", Source: history,
					Detail: "fallback sampled up to 25 transaction details"})
			}
			break
		}
	}
	recordUTXOAmbiguity(&coverage, addr, "dogecoin", ambiguous)
	return transfers, coverage
}
