package bridge

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

const liFiAPI = "https://li.quest"

// liFiSolana - aggregator chain id of Solana, seen in live records
const liFiSolana = 1151111081099710

// liFi - bridge aggregator behind Jumper and many wallets
// it knows the end user of a transfer even when a router contract touched the bridge
type liFi struct{ base }

func newLiFi() *liFi {
	return &liFi{base{
		key: "lifi", name: "LI.FI", url: "https://scan.li.fi",
		note:   "covers transfers routed through LI.FI contracts only",
		tx:     []hashKind{hashEVM, hashHex64, hashSolana, hashDigest},
		wallet: []addrKind{addrEVM, addrSolana, addrBitcoin, addrOther},
	}}
}

type liFiSide struct {
	TxHash string `json:"txHash"`
	TxLink string `json:"txLink"`
	Token  struct {
		Address  string `json:"address"`
		Symbol   string `json:"symbol"`
		Decimals *int   `json:"decimals"`
	} `json:"token"`
	ChainID   flexInt    `json:"chainId"`
	Amount    flexString `json:"amount"`
	AmountUSD flexFloat  `json:"amountUSD"`
	Timestamp flexInt    `json:"timestamp"`
}

type liFiStatus struct {
	Sending      *liFiSide `json:"sending"`
	Receiving    *liFiSide `json:"receiving"`
	FromAddress  string    `json:"fromAddress"`
	ToAddress    string    `json:"toAddress"`
	Tool         string    `json:"tool"`
	Status       string    `json:"status"`
	Substatus    string    `json:"substatus"`
	ExplorerLink string    `json:"lifiExplorerLink"`
}

func (l *liFi) byTx(ctx context.Context, hash string, _ hashKind) ([]Transfer, error) {
	body, err := fetch(ctx, liFiAPI+"/v1/status?txHash="+url.QueryEscape(hash))
	if err != nil {
		// 404 means the transaction never touched the aggregator, 400 an unsupported hash format
		if absent(err, http.StatusBadRequest) {
			return nil, nil
		}
		return nil, err
	}
	var s liFiStatus
	if err := json.Unmarshal(body, &s); err != nil {
		return nil, err
	}
	if t, ok := liFiTransfer(&s); ok {
		return []Transfer{t}, nil
	}
	return nil, nil
}

func (l *liFi) byWallet(ctx context.Context, addr string, limit int) ([]Transfer, error) {
	u := liFiAPI + "/v2/analytics/transfers?wallet=" + url.QueryEscape(addr) + "&limit=" + strconv.Itoa(clampLimit(limit, 1, 100))
	body, err := fetch(ctx, u)
	if err != nil {
		if absent(err, http.StatusBadRequest) {
			return nil, nil
		}
		return nil, err
	}
	ts, err := parseLiFiList(body)
	if err != nil {
		return nil, err
	}
	out := ts[:0]
	for _, t := range ts {
		if sameAddr(t.Source.Address, addr) || sameAddr(t.Dest.Address, addr) {
			out = append(out, t)
		}
	}
	return out, nil
}

// parseLiFiList - decode an analytics transfer listing
func parseLiFiList(body []byte) ([]Transfer, error) {
	var r struct {
		Data []liFiStatus `json:"data"`
	}
	if err := json.Unmarshal(body, &r); err != nil {
		return nil, err
	}
	out := make([]Transfer, 0, len(r.Data))
	for i := range r.Data {
		if t, ok := liFiTransfer(&r.Data[i]); ok {
			out = append(out, t)
		}
	}
	return out, nil
}

func liFiTransfer(s *liFiStatus) (Transfer, bool) {
	var t Transfer
	status := strings.ToUpper(s.Status)
	if s.Sending == nil || s.Sending.TxHash == "" || status == "NOT_FOUND" || status == "INVALID" {
		return t, false
	}
	liFiLeg(&t.Source, s.Sending)
	t.Source.Address = s.FromAddress
	if s.Receiving != nil {
		liFiLeg(&t.Dest, s.Receiving)
	}
	t.Dest.Address = s.ToAddress

	switch status {
	case "DONE":
		t.Status = StatusCompleted
		switch strings.ToUpper(s.Substatus) {
		case "REFUNDED":
			t.Status = StatusRefunded
		case "PARTIAL":
			t.Note = "completed partially: the recipient got a different token than requested"
		}
	case "PENDING":
		t.Status = StatusPending
	case "FAILED":
		t.Status = StatusFailed
	}
	t.Protocol = s.Tool
	if strings.HasPrefix(s.ExplorerLink, "https://scan.li.fi/") {
		t.ExplorerURL = s.ExplorerLink
	}
	return t, true
}

func liFiLeg(l *Leg, s *liFiSide) {
	id := int64(s.ChainID)
	if id == liFiSolana {
		l.setChain(chainByName("solana"))
	} else {
		l.setChain(chainByEVM(id, ""))
	}
	l.TxHash = s.TxHash
	l.Token = s.Token.Symbol
	l.TokenAddr = s.Token.Address
	l.AmountRaw = string(s.Amount)
	if s.Token.Decimals != nil {
		l.Amount = scale(l.AmountRaw, *s.Token.Decimals)
	}
	l.AmountUSD = float64(s.AmountUSD)
	l.Timestamp = unixSeconds(int64(s.Timestamp))
	// the aggregator links its own explorer choice, used when the registry has none
	l.TxURL = s.TxLink
}
