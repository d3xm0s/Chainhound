package bridge

import (
	"context"
	"encoding/json"
	"net/url"
	"strconv"
	"strings"
)

const symbiosisAPI = "https://api.symbiosis.finance/explorer/v1/transactions"

// symbiosis chain ids outside EIP-155, seen in live records
const (
	symbiosisTron    = 728126428
	symbiosisBitcoin = 3652501241
)

// symbiosis - cross-chain AMM, its explorer searches by either hash and by address
type symbiosis struct{ base }

func newSymbiosis() *symbiosis {
	return &symbiosis{base{
		key: "symbiosis", name: "Symbiosis", url: "https://explorer.symbiosis.finance",
		tx:     []hashKind{hashEVM, hashHex64, hashSolana},
		wallet: []addrKind{addrEVM, addrTron, addrBitcoin, addrSolana, addrOther},
	}}
}

type symHop struct {
	ChainID flexInt    `json:"chain_id"`
	Amount  flexString `json:"amount"`
	Token   struct {
		Symbol   string `json:"symbol"`
		Address  string `json:"address"`
		Decimals *int   `json:"decimals"`
	} `json:"token"`
}

type symRecord struct {
	FromChainID     flexInt   `json:"from_chain_id"`
	FromTxHash      string    `json:"from_tx_hash"`
	ToChainID       flexInt   `json:"to_chain_id"`
	ToTxHash        string    `json:"to_tx_hash"`
	State           *int      `json:"state"`
	CreatedAt       string    `json:"created_at"`
	SuccessAt       string    `json:"success_at"`
	FromAddress     string    `json:"from_address"`
	ToAddress       string    `json:"to_address"`
	ToBTCAddress    string    `json:"to_btc_address"`
	ToSolanaAddress string    `json:"to_solana_address"`
	ToSolanaTxHash  string    `json:"to_solana_tx_hash"`
	FromAmountUSD   flexFloat `json:"from_amount_usd"`
	ToAmountUSD     flexFloat `json:"to_amount_usd"`
	FromRoute       []symHop  `json:"from_route"`
	ToRoute         []symHop  `json:"to_route"`
}

type symResponse struct {
	Records []symRecord `json:"records"`
}

func (s *symbiosis) search(ctx context.Context, term string, limit int) ([]symRecord, error) {
	u := symbiosisAPI + "?search=" + url.QueryEscape(term) + "&limit=" + strconv.Itoa(limit)
	body, err := fetch(ctx, u)
	if err != nil {
		if absent(err) {
			return nil, nil
		}
		return nil, err
	}
	var r symResponse
	if err := json.Unmarshal(body, &r); err != nil {
		return nil, err
	}
	return r.Records, nil
}

func (s *symbiosis) byTx(ctx context.Context, hash string, _ hashKind) ([]Transfer, error) {
	recs, err := s.search(ctx, hash, 5)
	if err != nil {
		return nil, err
	}
	var out []Transfer
	for i := range recs {
		r := &recs[i]
		// the search is textual, keep only records that really carry the hash
		if sameHash(r.FromTxHash, hash) || sameHash(r.ToTxHash, hash) || sameHash(r.ToSolanaTxHash, hash) {
			out = append(out, symTransfer(r))
		}
	}
	return out, nil
}

func (s *symbiosis) byWallet(ctx context.Context, addr string, limit int) ([]Transfer, error) {
	recs, err := s.search(ctx, addr, clampLimit(limit, 1, 100))
	if err != nil {
		return nil, err
	}
	var out []Transfer
	for i := range recs {
		r := &recs[i]
		row := symTransfer(r)
		if sameAddr(row.Source.Address, addr) || sameAddr(row.Dest.Address, addr) {
			out = append(out, row)
			continue
		}
		for _, recipient := range []string{r.ToAddress, r.ToBTCAddress, r.ToSolanaAddress} {
			if sameAddr(recipient, addr) {
				row.additionalRecipient = recipient
				row.Note = strings.TrimSpace(row.Note + " The source lists the queried wallet as an additional recipient.")
				out = append(out, row)
				break
			}
		}
	}
	return out, nil
}

// parseSymbiosis - decode explorer records without any filtering
func parseSymbiosis(body []byte) ([]Transfer, error) {
	var r symResponse
	if err := json.Unmarshal(body, &r); err != nil {
		return nil, err
	}
	out := make([]Transfer, 0, len(r.Records))
	for i := range r.Records {
		out = append(out, symTransfer(&r.Records[i]))
	}
	return out, nil
}

func symTransfer(r *symRecord) Transfer {
	var t Transfer
	t.Source.setChain(symChain(int64(r.FromChainID)))
	t.Source.TxHash = r.FromTxHash
	t.Source.Address = r.FromAddress
	t.Source.Timestamp = parseTime(r.CreatedAt)
	t.Source.AmountUSD = float64(r.FromAmountUSD)
	if len(r.FromRoute) > 0 {
		symFill(&t.Source, &r.FromRoute[0])
	}

	t.Dest.setChain(symChain(int64(r.ToChainID)))
	t.Dest.TxHash = firstNonEmpty(r.ToSolanaTxHash, r.ToTxHash)
	t.Dest.Address = firstNonEmpty(r.ToBTCAddress, r.ToSolanaAddress, r.ToAddress)
	t.Dest.Timestamp = parseTime(r.SuccessAt)
	t.Dest.AmountUSD = float64(r.ToAmountUSD)
	if n := len(r.ToRoute); n > 0 {
		symFill(&t.Dest, &r.ToRoute[n-1])
	}

	switch {
	case r.State == nil:
	case *r.State == 0:
		t.Status = StatusCompleted
	case *r.State == 1:
		t.Status = StatusPending
	default:
		t.Note = "explorer reports state code " + strconv.Itoa(*r.State)
	}
	if id := int64(r.FromChainID); id > 0 && r.FromTxHash != "" {
		t.ExplorerURL = "https://explorer.symbiosis.finance/transactions/" + strconv.FormatInt(id, 10) + "/" + url.PathEscape(r.FromTxHash)
	}
	return t
}

func symFill(l *Leg, h *symHop) {
	l.Token = h.Token.Symbol
	l.AmountRaw = string(h.Amount)
	if h.Token.Decimals != nil {
		l.Amount = scale(l.AmountRaw, *h.Token.Decimals)
	}
	// token addresses of non-EVM chains arrive in an EVM-like hex form, keep them only for EVM legs
	if l.family() == "evm" {
		l.TokenAddr = h.Token.Address
	}
}

func symChain(id int64) chainRef {
	switch id {
	case symbiosisTron:
		return chainByName("tron")
	case symbiosisBitcoin:
		return chainByName("bitcoin")
	}
	return chainByEVM(id, "")
}
