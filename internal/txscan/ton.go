package txscan

import (
	"context"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/d3xm0s/chainhound/internal/chainreg"
	"github.com/d3xm0s/chainhound/internal/evmx"
	"github.com/d3xm0s/chainhound/internal/netx"
	"github.com/d3xm0s/chainhound/internal/tonaddr"
)

const (
	tonTimeout = 10 * time.Second
	tonCenter  = "https://toncenter.com/api/v3"
	tonAPI     = "https://tonapi.io/v2"
	// tonChainNote - why one hash does not show a whole payment
	tonChainNote = "a TON transaction is one step of a message chain: it shows what this account received and sent, the explorer link shows the whole trace"
)

func init() {
	// keyless access is limited to one request per second
	netx.Default.SetPace("toncenter.com", 1100*time.Millisecond)
}

// tonHashHex - transaction hash in hex from hex, base64 or base64url input
func tonHashHex(hash string) (string, bool) {
	if reHex64.MatchString(hash) {
		return strings.ToLower(hash), true
	}
	s := strings.NewReplacer("-", "+", "_", "/").Replace(strings.TrimRight(hash, "="))
	raw, err := base64.RawStdEncoding.DecodeString(s)
	if err != nil || len(raw) != 32 {
		return "", false
	}
	return hex.EncodeToString(raw), true
}

func tonFriendly(address string) string {
	if canonical, ok := tonaddr.Canonical(address); ok {
		return canonical
	}
	return address
}

// tonMsg - a message reduced to what both sources report
type tonMsg struct {
	Source string
	Dest   string
	Value  flexInt
	Op     string
	Bounce bool // the message is a bounce of a failed delivery
}

// tonView - a transaction reduced to what both sources report
type tonView struct {
	HashHex string
	Account string
	Time    int64
	Fees    flexInt
	Failed  bool
	In      *tonMsg
	Out     []tonMsg
}

// buildTON - one account step: the incoming message credits the account, the
// outgoing messages debit it
func buildTON(v tonView) *Tx {
	ch, _ := chainreg.ByKey("ton")
	account := tonFriendly(v.Account)
	tx := &Tx{
		Hash: v.HashHex, Chain: ch.Key, ChainName: ch.Name, Status: StatusSuccess,
		Timestamp: v.Time, Fee: units(v.Fees.big(), ch.Decimals), FeeAsset: ch.Native,
		From: account, Movements: []Movement{},
	}
	if v.In != nil {
		tx.Method = evmx.SanitizeSymbol(v.In.Op)
		if v.In.Source != "" { // an internal message: somebody else started this step
			tx.From, tx.To = tonFriendly(v.In.Source), account
			if v.In.Value.big().Sign() > 0 {
				tx.Movements = append(tx.Movements, Movement{Kind: KindNative, From: tx.From, To: account,
					Asset: ch.Native, Amount: units(v.In.Value.big(), ch.Decimals)})
			}
			if v.In.Bounce {
				tx.Notes = append(tx.Notes, "the incoming message is a bounce: an earlier transfer was rejected and the value came back")
			}
		}
	}
	if v.Failed {
		tx.Status = StatusFailed
		tx.Notes = append(tx.Notes, "the account rejected the message: outgoing transfers were not sent, attached value is normally bounced back")
	}
	for _, m := range v.Out {
		if m.Dest == "" || m.Value.big().Sign() <= 0 {
			continue // log messages carry no value
		}
		to := tonFriendly(m.Dest)
		if tx.To == "" {
			tx.To = to
		}
		tx.Movements = append(tx.Movements, Movement{Kind: KindNative, From: account, To: to,
			Asset: ch.Native, Amount: units(m.Value.big(), ch.Decimals)})
	}
	if strings.Contains(strings.ToLower(tx.Method), "jetton") {
		tx.Notes = append(tx.Notes, "jetton operation: the token amount travels inside the message body and is not decoded here, the listed values are the TON attached for fees")
	}
	tx.Notes = append(tx.Notes, tonChainNote)
	return tx
}

type tonCenterMsg struct {
	Hash    string  `json:"hash"`
	Source  *string `json:"source"`
	Dest    *string `json:"destination"`
	Value   flexInt `json:"value"`
	Opcode  *string `json:"opcode"`
	Decoded *string `json:"decoded_opcode"`
	Bounced bool    `json:"bounced"`
}

func (m tonCenterMsg) msg() tonMsg {
	out := tonMsg{Value: m.Value, Bounce: m.Bounced}
	if m.Source != nil {
		out.Source = *m.Source
	}
	if m.Dest != nil {
		out.Dest = *m.Dest
	}
	switch {
	case m.Decoded != nil && *m.Decoded != "":
		out.Op = *m.Decoded
	case m.Opcode != nil && *m.Opcode != "" && *m.Opcode != "0x00000000":
		out.Op = *m.Opcode
	}
	return out
}

type tonCenterTx struct {
	Account string  `json:"account"`
	Hash    string  `json:"hash"`
	Now     int64   `json:"now"`
	Fees    flexInt `json:"total_fees"`
	Desc    struct {
		Aborted bool `json:"aborted"`
		Compute *struct {
			Skipped bool  `json:"skipped"`
			Success *bool `json:"success"`
		} `json:"compute_ph"`
		Action *struct {
			Success *bool `json:"success"`
		} `json:"action"`
	} `json:"description"`
	In  *tonCenterMsg  `json:"in_msg"`
	Out []tonCenterMsg `json:"out_msgs"`
}

// parseTonCenter - toncenter v3 /transactions answer; an empty list is a clean miss
func parseTonCenter(body []byte, expected string, byMessage bool) (*Tx, error) {
	var resp struct {
		Transactions []tonCenterTx `json:"transactions"`
	}
	if err := decodeJSON("ton", body, &resp); err != nil {
		return nil, err
	}
	if resp.Transactions == nil {
		return nil, errors.New("ton: response has no transaction list")
	}
	if len(resp.Transactions) == 0 {
		return nil, nil
	}
	t := resp.Transactions[0]
	hashHex, ok := tonHashHex(t.Hash)
	if !ok {
		return nil, errors.New("ton: answer carries no transaction hash")
	}
	matched := hashHex == expected
	if byMessage {
		matched = false
		if t.In != nil {
			inHash, ok := tonHashHex(t.In.Hash)
			matched = ok && inHash == expected
		}
	}
	if !matched {
		return nil, errors.New("ton: response does not identify the requested transaction or message")
	}
	v := tonView{HashHex: hashHex, Account: t.Account, Time: t.Now, Fees: t.Fees, Failed: t.Desc.Aborted}
	if c := t.Desc.Compute; c != nil && !c.Skipped && c.Success != nil && !*c.Success {
		v.Failed = true
	}
	if a := t.Desc.Action; a != nil && a.Success != nil && !*a.Success {
		v.Failed = true
	}
	if t.In != nil {
		m := t.In.msg()
		v.In = &m
	}
	for _, o := range t.Out {
		v.Out = append(v.Out, o.msg())
	}
	return buildTON(v), nil
}

type tonAPIMsg struct {
	Source *struct {
		Address string `json:"address"`
	} `json:"source"`
	Dest *struct {
		Address string `json:"address"`
	} `json:"destination"`
	Value   flexInt `json:"value"`
	OpName  string  `json:"decoded_op_name"`
	Bounced bool    `json:"bounced"`
}

func (m tonAPIMsg) msg() tonMsg {
	out := tonMsg{Value: m.Value, Op: m.OpName, Bounce: m.Bounced}
	if m.Source != nil {
		out.Source = m.Source.Address
	}
	if m.Dest != nil {
		out.Dest = m.Dest.Address
	}
	return out
}

// parseTonAPI - tonapi /blockchain/transactions/{hash} answer
func parseTonAPI(body []byte) (*Tx, error) {
	var t struct {
		Hash    string `json:"hash"`
		Account struct {
			Address string `json:"address"`
		} `json:"account"`
		Success bool        `json:"success"`
		Aborted bool        `json:"aborted"`
		Utime   int64       `json:"utime"`
		Fees    flexInt     `json:"total_fees"`
		In      *tonAPIMsg  `json:"in_msg"`
		Out     []tonAPIMsg `json:"out_msgs"`
	}
	if err := decodeJSON("ton", body, &t); err != nil {
		return nil, err
	}
	if !reHex64.MatchString(t.Hash) {
		return nil, errors.New("ton: answer carries no transaction hash")
	}
	v := tonView{HashHex: strings.ToLower(t.Hash), Account: t.Account.Address, Time: t.Utime, Fees: t.Fees,
		Failed: t.Aborted || !t.Success}
	if t.In != nil {
		m := t.In.msg()
		v.In = &m
	}
	for _, o := range t.Out {
		v.Out = append(v.Out, o.msg())
	}
	return buildTON(v), nil
}

// decodeTON - the hash of a transaction, or of the message that triggered one.
// Wallets usually show the message hash, explorers the transaction hash.
func decodeTON(ctx context.Context, hash string) (*Tx, error) {
	hashHex, ok := tonHashHex(hash)
	if !ok {
		return nil, fmt.Errorf("not a TON hash: %q", hash)
	}
	opts := []netx.Option{netx.WithTimeout(tonTimeout), netx.WithRetries(0)}

	var centerErr error
	for i, path := range []string{"/transactions?limit=1&hash=", "/transactionsByMessage?limit=1&direction=in&msg_hash="} {
		body, err := netx.GetBytes(ctx, tonCenter+path+url.QueryEscape(hashHex), opts...)
		if err != nil {
			centerErr = err
			break
		}
		tx, err := parseTonCenter(body, hashHex, i == 1)
		if err != nil {
			centerErr = err
			break
		}
		if tx != nil {
			return tx, nil
		}
	}
	if centerErr == nil {
		return nil, nil
	}

	// the first source failed: the second one knows transaction hashes only
	body, err := netx.GetBytes(ctx, tonAPI+"/blockchain/transactions/"+hashHex, opts...)
	if netx.NotFound(err) {
		return nil, fmt.Errorf("ton: message lookup unavailable: %w", centerErr)
	}
	if err != nil {
		return nil, fmt.Errorf("toncenter: %v; tonapi: %w", centerErr, err)
	}
	tx, err := parseTonAPI(body)
	if err == nil && tx.Hash != hashHex {
		return nil, errors.New("ton: provider returned a different transaction")
	}
	return tx, err
}
