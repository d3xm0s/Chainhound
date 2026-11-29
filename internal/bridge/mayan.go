package bridge

import (
	"context"
	"encoding/json"
	"net/url"
	"strconv"
	"strings"
)

const mayanAPI = "https://explorer-api.mayan.finance/v3"

// mayan - cross-chain swap auction settled over Wormhole and CCTP
// a hash matches on either side of the swap
type mayan struct{ base }

func newMayan() *mayan {
	return &mayan{base{
		key: "mayan", name: "Mayan", url: "https://explorer.mayan.finance",
		tx:     []hashKind{hashEVM, hashHex64, hashSolana, hashDigest},
		wallet: []addrKind{addrEVM, addrSolana, addrOther},
	}}
}

// mayanSwap - swap record, chain ids are wormhole ids delivered as strings
type mayanSwap struct {
	Trader           string     `json:"trader"`
	SourceTxHash     string     `json:"sourceTxHash"`
	SourceChain      flexInt    `json:"sourceChain"`
	DestChain        flexInt    `json:"destChain"`
	DestAddress      string     `json:"destAddress"`
	FromTokenAddress string     `json:"fromTokenAddress"`
	FromTokenSymbol  string     `json:"fromTokenSymbol"`
	FromAmount       flexString `json:"fromAmount"`
	FromTokenPrice   flexFloat  `json:"fromTokenPrice"`
	ToTokenAddress   string     `json:"toTokenAddress"`
	ToTokenSymbol    string     `json:"toTokenSymbol"`
	ToAmount         flexString `json:"toAmount"`
	ToTokenPrice     flexFloat  `json:"toTokenPrice"`
	Status           string     `json:"status"`
	ClientStatus     string     `json:"clientStatus"`
	InitiatedAt      string     `json:"initiatedAt"`
	CompletedAt      string     `json:"completedAt"`
	FulfillTxHash    string     `json:"fulfillTxHash"`
	RedeemTxHash     string     `json:"redeemTxHash"`
	Service          string     `json:"service"`
}

func (m *mayan) byTx(ctx context.Context, hash string, _ hashKind) ([]Transfer, error) {
	body, err := fetch(ctx, mayanAPI+"/swap/trx/"+url.PathEscape(hash))
	if err != nil {
		if absent(err) {
			return nil, nil
		}
		return nil, err
	}
	return parseMayanSwap(body)
}

func (m *mayan) byWallet(ctx context.Context, addr string, limit int) ([]Transfer, error) {
	q := "&limit=" + strconv.Itoa(clampLimit(limit, 1, 100))
	var out []Transfer
	var firstErr error
	// the wallet may be the trader or only the receiving side
	for _, role := range []string{"trader", "destAddress"} {
		body, err := fetch(ctx, mayanAPI+"/swaps?"+role+"="+url.QueryEscape(addr)+q)
		if err != nil {
			if firstErr == nil && !absent(err) {
				firstErr = err
			}
			continue
		}
		ts, err := parseMayanList(body)
		if err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		out = append(out, ts...)
	}
	if len(out) == 0 {
		return nil, firstErr
	}
	return uniqueBySource(out), nil
}

// parseMayanSwap - decode a single swap document
func parseMayanSwap(body []byte) ([]Transfer, error) {
	var s mayanSwap
	if err := json.Unmarshal(body, &s); err != nil {
		return nil, err
	}
	if s.SourceTxHash == "" {
		return nil, nil
	}
	return []Transfer{mayanTransfer(&s)}, nil
}

// parseMayanList - decode a swap listing
func parseMayanList(body []byte) ([]Transfer, error) {
	var r struct {
		Data []mayanSwap `json:"data"`
	}
	if err := json.Unmarshal(body, &r); err != nil {
		return nil, err
	}
	out := make([]Transfer, 0, len(r.Data))
	for i := range r.Data {
		out = append(out, mayanTransfer(&r.Data[i]))
	}
	return out, nil
}

func mayanTransfer(s *mayanSwap) Transfer {
	var t Transfer
	t.Source.setChain(wormholeChain(int64(s.SourceChain)))
	t.Source.TxHash = s.SourceTxHash
	t.Source.Address = s.Trader
	t.Source.Token = s.FromTokenSymbol
	t.Source.TokenAddr = s.FromTokenAddress
	t.Source.Amount = parseFloat(string(s.FromAmount))
	t.Source.AmountUSD = t.Source.Amount * float64(s.FromTokenPrice)
	t.Source.Timestamp = parseTime(s.InitiatedAt)

	t.Dest.setChain(wormholeChain(int64(s.DestChain)))
	t.Dest.TxHash = firstNonEmpty(s.FulfillTxHash, s.RedeemTxHash)
	t.Dest.Address = s.DestAddress
	t.Dest.Token = s.ToTokenSymbol
	t.Dest.TokenAddr = s.ToTokenAddress
	t.Dest.Amount = parseFloat(string(s.ToAmount))
	t.Dest.AmountUSD = t.Dest.Amount * float64(s.ToTokenPrice)
	t.Dest.Timestamp = parseTime(s.CompletedAt)

	switch strings.ToUpper(s.ClientStatus) {
	case "COMPLETED":
		t.Status = StatusCompleted
	case "INPROGRESS":
		t.Status = StatusPending
	case "REFUNDED":
		t.Status = StatusRefunded
	case "CANCELED", "CANCELLED":
		t.Status = StatusFailed
	default:
		if strings.Contains(strings.ToUpper(s.Status), "REFUND") {
			t.Status = StatusRefunded
		}
	}
	if s.Service != "" {
		t.Protocol = titleWords(s.Service)
	}
	if s.SourceTxHash != "" {
		t.ExplorerURL = "https://explorer.mayan.finance/swap/" + url.PathEscape(s.SourceTxHash)
	}
	return t
}
