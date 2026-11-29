package bridge

import (
	"context"
	"encoding/json"
	"net/url"
	"strings"
)

const axelarAPI = "https://api.axelarscan.io/gmp/searchGMP"

// axelar - general message passing network used by Squid and interchain tokens
// a hash matches on either side of the call
type axelar struct{ base }

func newAxelar() *axelar {
	return &axelar{base{
		key: "axelar", name: "Axelar", url: "https://axelarscan.io",
		tx:     []hashKind{hashEVM, hashHex64},
		wallet: []addrKind{addrEVM, addrOther},
	}}
}

type axEvent struct {
	Chain           string  `json:"chain"`
	TransactionHash string  `json:"transactionHash"`
	BlockTimestamp  flexInt `json:"block_timestamp"`
	Transaction     struct {
		From string `json:"from"`
	} `json:"transaction"`
	ReturnValues struct {
		Sender             string `json:"sender"`
		DestinationChain   string `json:"destinationChain"`
		DestinationAddress string `json:"destinationContractAddress"`
	} `json:"returnValues"`
}

type axMessage struct {
	Call             *axEvent   `json:"call"`
	Executed         *axEvent   `json:"executed"`
	Status           string     `json:"status"`
	SimplifiedStatus string     `json:"simplified_status"`
	Amount           flexFloat  `json:"amount"` // human units
	Symbol           flexString `json:"symbol"`
	Value            flexFloat  `json:"value"` // USD
	Interchain       *struct {
		SourceAddress      string `json:"sourceAddress"`
		DestinationAddress string `json:"destinationAddress"`
		DestinationChain   string `json:"destinationChain"`
	} `json:"interchain_transfer"`
}

type axResponse struct {
	Data []axMessage `json:"data"`
}

func (a *axelar) search(ctx context.Context, query map[string]any) ([]Transfer, error) {
	payload, err := json.Marshal(query)
	if err != nil {
		return nil, err
	}
	body, err := fetchPost(ctx, axelarAPI, payload)
	if err != nil {
		if absent(err) {
			return nil, nil
		}
		return nil, err
	}
	return parseAxelar(body)
}

func (a *axelar) byTx(ctx context.Context, hash string, _ hashKind) ([]Transfer, error) {
	return a.search(ctx, map[string]any{"txHash": hash, "size": 5})
}

func (a *axelar) byWallet(ctx context.Context, addr string, limit int) ([]Transfer, error) {
	return a.search(ctx, map[string]any{"address": addr, "size": clampLimit(limit, 1, 100)})
}

// parseAxelar - decode message search results into transfers
func parseAxelar(body []byte) ([]Transfer, error) {
	var r axResponse
	if err := json.Unmarshal(body, &r); err != nil {
		return nil, err
	}
	out := make([]Transfer, 0, len(r.Data))
	for i := range r.Data {
		m := &r.Data[i]
		if m.Call == nil || m.Call.TransactionHash == "" {
			continue
		}
		var t Transfer
		t.Source.setChain(chainByName(m.Call.Chain))
		t.Source.TxHash = m.Call.TransactionHash
		t.Source.Address = firstNonEmpty(m.Call.Transaction.From, m.Call.ReturnValues.Sender)
		t.Source.Timestamp = unixSeconds(int64(m.Call.BlockTimestamp))
		t.Source.Token = string(m.Symbol)
		t.Source.Amount = float64(m.Amount)
		t.Source.AmountUSD = float64(m.Value)

		dstChain := m.Call.ReturnValues.DestinationChain
		t.Dest.Address = m.Call.ReturnValues.DestinationAddress
		if it := m.Interchain; it != nil {
			// interchain token transfers name the end parties, plain calls only name contracts
			t.Source.Address = firstNonEmpty(it.SourceAddress, t.Source.Address)
			t.Dest.Address = firstNonEmpty(it.DestinationAddress, t.Dest.Address)
			dstChain = firstNonEmpty(dstChain, it.DestinationChain)
			t.Protocol = "Interchain Token Service"
		} else if t.Dest.Address != "" {
			t.Note = "destination address is the contract that receives the call"
		}
		if e := m.Executed; e != nil {
			dstChain = firstNonEmpty(e.Chain, dstChain)
			t.Dest.TxHash = e.TransactionHash
			t.Dest.Timestamp = unixSeconds(int64(e.BlockTimestamp))
		}
		t.Dest.setChain(chainByName(dstChain))

		switch strings.ToLower(m.SimplifiedStatus) {
		case "received":
			t.Status = StatusCompleted
		case "failed":
			t.Status = StatusFailed
		case "sent", "approved", "confirmed":
			t.Status = StatusPending
		default:
			if strings.EqualFold(m.Status, "executed") {
				t.Status = StatusCompleted
			}
		}
		t.ExplorerURL = "https://axelarscan.io/gmp/" + url.PathEscape(m.Call.TransactionHash)
		out = append(out, t)
	}
	return out, nil
}
