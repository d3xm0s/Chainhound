package bridge

import (
	"context"
	"encoding/json"
	"net/url"
	"strconv"
	"strings"

	"github.com/d3xm0s/chainhound/internal/netx"
)

const acrossAPI = "https://app.across.to/api"

// across chain ids outside EIP-155
const (
	acrossSolana = 34268394551451
	acrossTron   = 728126428
)

// across - intent bridge with a public deposit indexer
// lookups work by the deposit transaction, the fill hash is not searchable
type across struct{ base }

func newAcross() *across {
	return &across{base{
		key: "across", name: "Across", url: "https://app.across.to",
		note:   "indexed by the deposit transaction, a fill hash alone does not match",
		tx:     []hashKind{hashEVM, hashSolana},
		wallet: []addrKind{addrEVM, addrSolana},
	}}
}

// acrossDeposit - fields of a deposit record as the indexer returns them
// chain ids arrive as numbers in listings and as strings in single lookups
type acrossDeposit struct {
	OriginChainID         flexInt    `json:"originChainId"`
	DestinationChainID    flexInt    `json:"destinationChainId"`
	Depositor             string     `json:"depositor"`
	Recipient             string     `json:"recipient"`
	InputToken            string     `json:"inputToken"`
	InputAmount           flexString `json:"inputAmount"`
	OutputToken           string     `json:"outputToken"`
	OutputAmount          flexString `json:"outputAmount"`
	DepositTxHash         string     `json:"depositTxHash"`
	DepositTxnRef         string     `json:"depositTxnRef"`
	DepositBlockTimestamp string     `json:"depositBlockTimestamp"`
	Status                string     `json:"status"`
	FillTx                string     `json:"fillTx"`
	FillTxnRef            string     `json:"fillTxnRef"`
	FillBlockTimestamp    string     `json:"fillBlockTimestamp"`
	InputPriceUSD         flexFloat  `json:"inputPriceUsd"`
	OutputPriceUSD        flexFloat  `json:"outputPriceUsd"`
}

type acrossSingle struct {
	Deposit    *acrossDeposit `json:"deposit"`
	Pagination struct {
		MaxIndex int `json:"maxIndex"`
	} `json:"pagination"`
}

// acrossToken - symbol and precision of a token the bridge supports
type acrossToken struct {
	Symbol   string `json:"symbol"`
	Decimals int    `json:"decimals"`
}

// acrossMeta - token and chain tables fetched once and kept for the cache lifetime
type acrossMeta struct {
	tokens map[string]acrossToken // "chainId|lowercase address"
	chains map[int64]string
}

func (m *acrossMeta) token(chainID int64, addr string) (acrossToken, bool) {
	if m == nil {
		return acrossToken{}, false
	}
	t, ok := m.tokens[acrossTokenKey(chainID, addr)]
	return t, ok
}

func (m *acrossMeta) chainName(id int64) string {
	if m == nil {
		return ""
	}
	return m.chains[id]
}

func acrossTokenKey(chainID int64, addr string) string {
	if has0x(addr) {
		addr = strings.ToLower(addr)
	}
	return strconv.FormatInt(chainID, 10) + "|" + addr
}

func (a *across) byTx(ctx context.Context, hash string, _ hashKind) ([]Transfer, error) {
	body, err := fetch(ctx, acrossAPI+"/deposit?depositTxHash="+url.QueryEscape(hash))
	if err != nil {
		if absent(err) {
			return nil, nil
		}
		return nil, err
	}
	return parseAcrossSingle(body, a.meta(ctx))
}

func (a *across) byWallet(ctx context.Context, addr string, limit int) ([]Transfer, error) {
	meta := a.meta(ctx)
	q := "&limit=" + strconv.Itoa(clampLimit(limit, 1, 100))
	var out []Transfer
	var firstErr error
	// the wallet may sit on either side of a deposit
	for _, role := range []string{"depositor", "recipient"} {
		body, err := fetch(ctx, acrossAPI+"/deposits?"+role+"="+url.QueryEscape(addr)+q)
		if err != nil {
			if firstErr == nil && !absent(err) {
				firstErr = err
			}
			continue
		}
		ts, err := parseAcrossList(body, meta)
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

// parseAcrossSingle - decode the answer of a lookup by deposit transaction
func parseAcrossSingle(body []byte, meta *acrossMeta) ([]Transfer, error) {
	var r acrossSingle
	if err := json.Unmarshal(body, &r); err != nil {
		return nil, err
	}
	if r.Deposit == nil {
		return nil, nil
	}
	t := acrossTransfer(r.Deposit, meta)
	if r.Pagination.MaxIndex > 0 {
		t.Note = "the transaction carries " + strconv.Itoa(r.Pagination.MaxIndex+1) + " deposits, the first one is shown"
	}
	return []Transfer{t}, nil
}

// parseAcrossList - decode a deposit listing
func parseAcrossList(body []byte, meta *acrossMeta) ([]Transfer, error) {
	var rows []acrossDeposit
	if err := json.Unmarshal(body, &rows); err != nil {
		return nil, err
	}
	out := make([]Transfer, 0, len(rows))
	for i := range rows {
		out = append(out, acrossTransfer(&rows[i], meta))
	}
	return out, nil
}

func acrossTransfer(d *acrossDeposit, meta *acrossMeta) Transfer {
	var t Transfer
	srcID, dstID := int64(d.OriginChainID), int64(d.DestinationChainID)
	t.Source.setChain(acrossChain(srcID, meta))
	t.Dest.setChain(acrossChain(dstID, meta))

	t.Source.TxHash = firstNonEmpty(d.DepositTxnRef, d.DepositTxHash)
	t.Source.Address = d.Depositor
	t.Source.Timestamp = parseTime(d.DepositBlockTimestamp)
	t.Source.TokenAddr = d.InputToken
	t.Source.AmountRaw = string(d.InputAmount)
	if tok, ok := meta.token(srcID, d.InputToken); ok {
		t.Source.Token = tok.Symbol
		t.Source.Amount = scale(string(d.InputAmount), tok.Decimals)
		t.Source.AmountUSD = t.Source.Amount * float64(d.InputPriceUSD)
	}

	t.Dest.TxHash = firstNonEmpty(d.FillTxnRef, d.FillTx)
	t.Dest.Address = d.Recipient
	t.Dest.Timestamp = parseTime(d.FillBlockTimestamp)
	t.Dest.TokenAddr = d.OutputToken
	t.Dest.AmountRaw = string(d.OutputAmount)
	if tok, ok := meta.token(dstID, d.OutputToken); ok {
		t.Dest.Token = tok.Symbol
		t.Dest.Amount = scale(string(d.OutputAmount), tok.Decimals)
		t.Dest.AmountUSD = t.Dest.Amount * float64(d.OutputPriceUSD)
	}

	switch strings.ToLower(d.Status) {
	case "filled":
		t.Status = StatusCompleted
	case "pending", "slowfillrequested", "unfilled":
		t.Status = StatusPending
	case "refunded":
		t.Status = StatusRefunded
	case "expired":
		t.Status = StatusFailed
		t.Note = "deposit expired without a fill, the bridge refunds it on the origin chain"
	}
	return t
}

func acrossChain(id int64, meta *acrossMeta) chainRef {
	switch id {
	case acrossSolana:
		return chainByName("solana")
	case acrossTron:
		return chainByName("tron")
	}
	return chainByEVM(id, meta.chainName(id))
}

// acrossTables - parsed metadata shared by all lookups
var acrossTables memo[*acrossMeta]

// meta - token and chain tables, an outage degrades amounts to base units instead of failing
func (a *across) meta(ctx context.Context) *acrossMeta {
	return acrossTables.get(staticTTL, func() (*acrossMeta, bool) {
		m := &acrossMeta{tokens: map[string]acrossToken{}, chains: map[int64]string{}}
		body, err := fetch(ctx, acrossAPI+"/token-list", netx.WithCache(staticTTL))
		if err == nil {
			m.tokens = parseAcrossTokens(body)
		}
		if body, err := fetch(ctx, acrossAPI+"/swap/chains", netx.WithCache(staticTTL)); err == nil {
			m.chains = parseAcrossChains(body)
		}
		return m, len(m.tokens) > 0
	})
}

// parseAcrossTokens - index the supported token list by chain and address
func parseAcrossTokens(body []byte) map[string]acrossToken {
	var rows []struct {
		Symbol   string  `json:"symbol"`
		ChainID  flexInt `json:"chainId"`
		Address  string  `json:"address"`
		Decimals int     `json:"decimals"`
		IsNative bool    `json:"isNative"`
	}
	out := map[string]acrossToken{}
	if json.Unmarshal(body, &rows) != nil {
		return out
	}
	for _, t := range rows {
		key := acrossTokenKey(int64(t.ChainID), t.Address)
		// the wrapped entry describes the contract, its native twin shares the address
		if _, dup := out[key]; dup && t.IsNative {
			continue
		}
		out[key] = acrossToken{Symbol: t.Symbol, Decimals: t.Decimals}
	}
	return out
}

// parseAcrossChains - display names for chain ids the registry does not know
func parseAcrossChains(body []byte) map[int64]string {
	var rows []struct {
		ChainID flexInt `json:"chainId"`
		Name    string  `json:"name"`
	}
	out := map[int64]string{}
	if json.Unmarshal(body, &rows) != nil {
		return out
	}
	for _, c := range rows {
		out[int64(c.ChainID)] = cleanLabel(c.Name)
	}
	return out
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

// uniqueBySource - drop repeats inside one provider answer, keyed by both transaction hashes
func uniqueBySource(in []Transfer) []Transfer {
	seen := map[string]bool{}
	out := in[:0]
	for _, t := range in {
		key := normHash(t.Source.TxHash) + "|" + normHash(t.Dest.TxHash) + "|" + t.Source.AmountRaw + "|" + t.Dest.Address
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, t)
	}
	return out
}
