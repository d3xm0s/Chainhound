package bridge

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"strconv"
	"strings"

	"github.com/d3xm0s/chainhound/internal/netx"
)

type allbridge struct {
	base
	api    string
	tokens memo[map[string]allbridgeNetwork]
}

func newAllbridge() *allbridge {
	return &allbridge{
		base: base{
			key: "allbridge", name: "Allbridge Core", url: "https://core.allbridge.io",
			tx:     []hashKind{hashEVM, hashHex64, hashSolana, hashDigest},
			wallet: []addrKind{addrEVM, addrTron, addrSolana, addrOther},
			note:   "Allbridge Core indexed transfers within the requested wallet limit",
		},
		api: "https://api.core.allbridge.io",
	}
}

type allbridgeRow struct {
	ID           string    `json:"id"`
	Status       string    `json:"status"`
	Refunded     bool      `json:"refunded"`
	Timestamp    int64     `json:"timestamp"`
	Messenger    string    `json:"messagingType"`
	FromChain    string    `json:"fromChainSymbol"`
	ToChain      string    `json:"toChainSymbol"`
	Sender       string    `json:"fromAddress"`
	Recipient    string    `json:"toAddress"`
	FromToken    string    `json:"fromTokenAddress"`
	ToToken      string    `json:"toTokenAddress"`
	FromAmount   flexFloat `json:"fromAmount"`
	ToAmount     flexFloat `json:"toAmount"`
	FromUSD      flexFloat `json:"fromAmountUsd"`
	ToUSD        flexFloat `json:"toAmountUsd"`
	SendHash     string    `json:"sendTransactionHash"`
	ReceiveHash  string    `json:"receiveTransactionHash"`
	Transactions []struct {
		Chain string `json:"chainSymbol"`
		Hash  string `json:"txId"`
		Time  int64  `json:"blockTime"`
	} `json:"transactions"`
}

type allbridgeNetwork struct {
	Tokens []struct {
		Address string `json:"tokenAddress"`
		Symbol  string `json:"symbol"`
	} `json:"tokens"`
}

func (a *allbridge) get(ctx context.Context, path string, dst any, opts ...netx.Option) error {
	opts = append(opts, netx.WithHeader("X-Allbridge-Client", "chainhound"))
	body, err := fetch(ctx, a.api+path, opts...)
	if err != nil {
		return err
	}
	return json.Unmarshal(body, dst)
}

func (a *allbridge) byTx(ctx context.Context, hash string, _ hashKind) ([]Transfer, error) {
	var hits []struct {
		Type string `json:"itemType"`
		ID   string `json:"value"`
	}
	if err := a.get(ctx, "/search?q="+url.QueryEscape(hash), &hits); err != nil {
		return nil, err
	}
	if hits == nil {
		return nil, errDecode
	}
	var rows []allbridgeRow
	seen := make(map[string]bool)
	for _, hit := range hits {
		if hit.Type == "" || !allbridgeRef(hit.ID) {
			return nil, errDecode
		}
		if hit.Type != "Transfer" || seen[hit.ID] {
			continue
		}
		seen[hit.ID] = true
		var row allbridgeRow
		if err := a.get(ctx, "/transfers/"+url.PathEscape(hit.ID), &row); err != nil {
			return nil, err
		}
		if row.ID != hit.ID || !row.valid() {
			return nil, errDecode
		}
		if sameHash(hash, row.SendHash) || (!row.isRefund() && sameHash(hash, row.ReceiveHash)) {
			rows = append(rows, row)
		}
	}
	return a.transfers(ctx, rows), nil
}

func (a *allbridge) byWallet(ctx context.Context, address string, limit int) ([]Transfer, error) {
	limit = clampLimit(limit, 1, maxWalletLimit)
	// The explorer accepts at most 20 and includes the next page's first
	// item as a lookahead. Page offsets use the same limit on every request.
	pageSize := min(limit, 20)
	query := url.Values{"account": {address}, "limit": {strconv.Itoa(pageSize)}}
	rows := make([]allbridgeRow, 0, limit)
	seen := make(map[string]bool)
	nextID := ""
	for number := 1; ; number++ {
		query.Set("page", strconv.Itoa(number))
		var page struct {
			Items []allbridgeRow `json:"items"`
		}
		err := a.get(ctx, "/transfers?"+query.Encode(), &page)
		if err != nil {
			return a.transfers(ctx, rows), fmt.Errorf("wallet page %d: %w", number, err)
		}
		if page.Items == nil || len(page.Items) > pageSize+1 {
			return a.transfers(ctx, rows), fmt.Errorf("wallet page %d: %w", number, errDecode)
		}
		start := 0
		if nextID != "" {
			// New activity may push already-read items onto the next page.
			// Resume at the known boundary if those rows account for the shift.
			for start < len(page.Items) && seen[page.Items[start].ID] {
				start++
			}
			if start >= min(pageSize, len(page.Items)) || page.Items[start].ID != nextID {
				return a.transfers(ctx, rows), fmt.Errorf("wallet page %d: history changed during pagination", number)
			}
		}
		for i := start; i < len(page.Items); i++ {
			row := page.Items[i]
			if !row.valid() || seen[row.ID] {
				return a.transfers(ctx, rows), fmt.Errorf("wallet page %d: invalid or repeated transfer", number)
			}
			if i == pageSize {
				nextID = row.ID
				break
			}
			seen[row.ID] = true
			if sameAddr(address, row.Sender) || (!row.isRefund() && sameAddr(address, row.Recipient)) {
				rows = append(rows, row)
				if len(rows) == limit {
					return a.transfers(ctx, rows), nil
				}
			}
		}
		if len(page.Items) <= pageSize {
			return a.transfers(ctx, rows), nil
		}
	}
}

func (r *allbridgeRow) valid() bool {
	return allbridgeRef(r.ID) && allbridgeRef(r.FromChain) && allbridgeRef(r.ToChain) &&
		classifyHash(r.SendHash) != hashInvalid && (r.ReceiveHash == "" || classifyHash(r.ReceiveHash) != hashInvalid)
}

func allbridgeRef(s string) bool {
	return s != "" && s != "." && s != ".." && cleanRef(s) == s
}

func (r *allbridgeRow) isRefund() bool {
	return r.Refunded || strings.EqualFold(r.Status, "refunded")
}

func (a *allbridge) transfers(ctx context.Context, rows []allbridgeRow) []Transfer {
	if len(rows) == 0 {
		return nil
	}
	// Amounts are already in token units. A metadata outage only omits symbols.
	networks := a.tokens.get(staticTTL, func() (map[string]allbridgeNetwork, bool) {
		var networks map[string]allbridgeNetwork
		err := a.get(ctx, "/token-info", &networks, netx.WithCache(staticTTL))
		return networks, err == nil && len(networks) > 0
	})
	out := make([]Transfer, 0, len(rows))
	for _, row := range rows {
		t := Transfer{
			Protocol: row.Messenger,
			Status:   StatusUnknown,
			Source: Leg{
				TxHash: row.SendHash, Address: row.Sender, Timestamp: unixSeconds(row.Timestamp),
				TokenAddr: row.FromToken, Token: networks[row.FromChain].symbol(row.FromToken),
				Amount: float64(row.FromAmount), AmountUSD: float64(row.FromUSD),
			},
			Dest: Leg{
				TxHash: row.ReceiveHash, Address: row.Recipient,
				TokenAddr: row.ToToken, Token: networks[row.ToChain].symbol(row.ToToken),
				Amount: float64(row.ToAmount), AmountUSD: float64(row.ToUSD),
			},
			ExplorerURL: "https://core.allbridge.io/history/" + url.PathEscape(row.FromChain) + "/" + url.PathEscape(row.SendHash),
		}
		t.Source.setChain(allbridgeChain(row.FromChain))
		t.Dest.setChain(allbridgeChain(row.ToChain))
		for _, event := range row.Transactions {
			if event.Chain == row.ToChain && sameHash(event.Hash, row.ReceiveHash) {
				t.Dest.Timestamp = unixSeconds(event.Time)
			}
		}
		switch strings.ToLower(row.Status) {
		case "complete":
			if row.ReceiveHash != "" {
				t.Status = StatusCompleted
			}
		case "pending":
			t.Status = StatusPending
		case "failed":
			t.Status = StatusFailed
		}
		if row.isRefund() {
			t.Status = StatusRefunded
			t.Dest = Leg{}
			t.Note = "the provider reports a refund"
		}
		out = append(out, t)
	}
	return out
}

func (n allbridgeNetwork) symbol(address string) string {
	for _, token := range n.Tokens {
		if sameAddr(token.Address, address) {
			return token.Symbol
		}
	}
	return ""
}

// Allbridge's chainId is an internal ID, not EIP-155.
var allbridgeChains = map[string]string{
	"ETH": "ethereum", "POL": "polygon", "ARB": "arbitrum", "AVA": "avalanche",
	"OPT": "optimism", "BAS": "base", "UNI": "unichain", "BSC": "bsc", "TRX": "tron",
	"SOL": "solana", "SRB": "stellar", "STLR": "stellar", "SUI": "sui", "STX": "stacks",
}

func allbridgeChain(symbol string) chainRef {
	if symbol == "RBH" {
		return chainByEVM(4663, "")
	}
	return chainByName(firstNonEmpty(allbridgeChains[symbol], symbol))
}
