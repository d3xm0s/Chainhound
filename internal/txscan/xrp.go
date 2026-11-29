package txscan

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/d3xm0s/chainhound/internal/chainreg"
	"github.com/d3xm0s/chainhound/internal/netx"
)

const (
	xrpTimeout = 10 * time.Second
	// rippleEpoch - seconds between the unix epoch and 2000-01-01, the ledger clock zero
	rippleEpoch      = 946684800
	tfPartialPayment = 0x00020000
)

// xrpServers - public JSON-RPC servers with full history
var xrpServers = []string{"https://xrplcluster.com/", "https://s1.ripple.com:51234/"}

// xrpAmount - XRP in drops as a string, or an issued currency object
type xrpAmount struct {
	Drops    string
	Currency string
	Issuer   string
	Value    string
	Set      bool
}

// UnmarshalJSON - accept both wire forms, anything else leaves the amount unset
func (a *xrpAmount) UnmarshalJSON(b []byte) error {
	b = []byte(strings.TrimSpace(string(b)))
	if len(b) == 0 || string(b) == "null" {
		return nil
	}
	if b[0] == '"' {
		var s string
		if err := json.Unmarshal(b, &s); err != nil {
			return err
		}
		if _, ok := parseBig(s); ok {
			a.Drops, a.Set = s, true
		}
		return nil
	}
	var obj struct {
		Currency string `json:"currency"`
		Issuer   string `json:"issuer"`
		Value    string `json:"value"`
	}
	if err := json.Unmarshal(b, &obj); err != nil {
		return nil
	}
	a.Currency, a.Issuer, a.Value, a.Set = obj.Currency, obj.Issuer, obj.Value, obj.Currency != ""
	return nil
}

type xrpTx struct {
	Error          string    `json:"error"`
	ErrorMessage   string    `json:"error_message"`
	Hash           string    `json:"hash"`
	Account        string    `json:"Account"`
	Destination    string    `json:"Destination"`
	DestinationTag *int64    `json:"DestinationTag"`
	SourceTag      *int64    `json:"SourceTag"`
	Type           string    `json:"TransactionType"`
	Flags          uint32    `json:"Flags"`
	Amount         xrpAmount `json:"Amount"`
	DeliverMax     xrpAmount `json:"DeliverMax"`
	Fee            string    `json:"Fee"`
	Date           int64     `json:"date"`
	LedgerIndex    int64     `json:"ledger_index"`
	Validated      bool      `json:"validated"`
	Meta           *struct {
		Result    string    `json:"TransactionResult"`
		Delivered xrpAmount `json:"delivered_amount"`
	} `json:"meta"`
}

// parseXRP - "tx" method result; a clean miss returns (nil, nil)
func parseXRP(result []byte) (*Tx, error) {
	var t xrpTx
	if err := decodeJSON("xrp", result, &t); err != nil {
		return nil, err
	}
	if t.Error != "" {
		if t.Error == "txnNotFound" {
			return nil, nil
		}
		return nil, errors.New("XRP RPC rejected the transaction lookup")
	}
	if t.Hash == "" {
		return nil, errors.New("xrp: answer carries no transaction")
	}
	ch, _ := chainreg.ByKey("xrp")
	tx := &Tx{
		Hash: strings.ToUpper(t.Hash), Chain: ch.Key, ChainName: ch.Name, Status: StatusPending,
		Block: t.LedgerIndex, From: t.Account, To: t.Destination, Method: t.Type,
		FeeAsset: ch.Native, Movements: []Movement{},
	}
	if t.Date > 0 {
		tx.Timestamp = t.Date + rippleEpoch
	}
	if fee, ok := parseBig(t.Fee); ok {
		tx.Fee = units(fee, ch.Decimals)
	}
	if t.DestinationTag != nil {
		tx.Notes = append(tx.Notes, "destination tag "+strconv.FormatInt(*t.DestinationTag, 10)+": identifies the customer account at a shared deposit address")
	}
	if t.SourceTag != nil {
		tx.Notes = append(tx.Notes, "source tag "+strconv.FormatInt(*t.SourceTag, 10))
	}

	switch {
	case !t.Validated || t.Meta == nil:
		tx.Notes = append(tx.Notes, "not validated yet: the transaction is not in a closed ledger")
		return tx, nil
	case t.Meta.Result != "tesSUCCESS":
		tx.Status = StatusFailed
		tx.Notes = append(tx.Notes, "failed with "+t.Meta.Result+": no value moved, the fee was still paid")
		return tx, nil
	}
	tx.Status = StatusSuccess

	if t.Type != "Payment" {
		tx.Notes = append(tx.Notes, "only Payment transactions are decoded into movements, see the explorer for the balance changes of a "+t.Type)
		return tx, nil
	}
	// delivered_amount is what actually arrived: a partial payment may deliver less than Amount
	amt := t.Meta.Delivered
	if !amt.Set {
		if t.Flags&tfPartialPayment != 0 {
			tx.Notes = append(tx.Notes, "the delivered amount of this partial payment is unknown")
			return tx, nil
		}
		if amt = t.Amount; !amt.Set {
			amt = t.DeliverMax
		}
		tx.Notes = append(tx.Notes, "the delivered amount is not reported for this ledger, the requested amount is shown")
	}
	if !amt.Set {
		return tx, nil
	}
	m := Movement{From: t.Account, To: t.Destination}
	if amt.Drops != "" {
		v, _ := parseBig(amt.Drops)
		m.Kind, m.Asset, m.Amount = KindNative, ch.Native, units(v, ch.Decimals)
	} else {
		m.Kind, m.Asset, m.AssetAddr = KindToken, symbolOr(xrpCurrency(amt.Currency), amt.Issuer), amt.Issuer
		if v, err := strconv.ParseFloat(amt.Value, 64); err == nil {
			m.Amount = v
		} else {
			m.AmountRaw = amt.Value
		}
	}
	tx.Movements = append(tx.Movements, m)
	return tx, nil
}

// xrpCurrency - three letter code as is, a 160-bit code decoded when it is padded text
func xrpCurrency(code string) string {
	if len(code) != 40 {
		return code
	}
	raw, err := hex.DecodeString(code)
	if err != nil {
		return code
	}
	text := strings.TrimRight(string(raw), "\x00")
	for _, r := range text {
		if r < 0x20 || r > 0x7e {
			return shorten(code)
		}
	}
	if text == "" {
		return shorten(code)
	}
	return text
}

func decodeXRP(ctx context.Context, hash string) (*Tx, error) {
	payload := map[string]any{
		"method": "tx",
		"params": []any{map[string]any{"transaction": strings.ToUpper(hash), "binary": false}},
	}
	var firstErr error
	for _, server := range xrpServers {
		var resp struct {
			Result json.RawMessage `json:"result"`
		}
		err := netx.PostJSON(ctx, server, payload, &resp, netx.WithTimeout(xrpTimeout), netx.WithRetries(0))
		if err == nil && len(resp.Result) == 0 {
			err = errors.New("empty answer")
		}
		if err == nil {
			var tx *Tx
			if tx, err = parseXRP(resp.Result); err == nil {
				return tx, nil
			}
		}
		if firstErr == nil {
			firstErr = err
		}
	}
	return nil, firstErr
}
