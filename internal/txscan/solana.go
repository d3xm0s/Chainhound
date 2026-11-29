package txscan

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"sort"
	"time"

	"github.com/d3xm0s/chainhound/internal/chainreg"
	"github.com/d3xm0s/chainhound/internal/netx"
)

const solTimeout = 10 * time.Second

// solMints - mints worth a symbol without a metadata lookup
var solMints = map[string]string{
	"EPjFWdd5AufqSSqeM2qN1xzybapC8G4wEGGkZwyTDt1v": "USDC",
	"Es9vMFrzaCERmJfrF4H2FYD4KCoNkY11McCe8BenwNYB": "USDT",
	"So11111111111111111111111111111111111111112":  "WSOL",
}

type solTokenBalance struct {
	AccountIndex int    `json:"accountIndex"`
	Mint         string `json:"mint"`
	Owner        string `json:"owner"`
	Amount       struct {
		Amount   string `json:"amount"`
		Decimals uint8  `json:"decimals"`
	} `json:"uiTokenAmount"`
}

type solInstruction struct {
	Program string          `json:"program"`
	Parsed  json.RawMessage `json:"parsed"` // object for known programs, a bare string for memos
}

type solParsed struct {
	Type string `json:"type"`
	Info struct {
		Source      string  `json:"source"`
		Destination string  `json:"destination"`
		NewAccount  string  `json:"newAccount"`
		Lamports    flexInt `json:"lamports"`
		Amount      flexInt `json:"amount"`
		Mint        string  `json:"mint"`
		Authority   string  `json:"authority"`
		TokenAmount *struct {
			Amount   flexInt `json:"amount"`
			Decimals uint8   `json:"decimals"`
		} `json:"tokenAmount"`
	} `json:"info"`
}

type solTx struct {
	BlockTime int64 `json:"blockTime"`
	Slot      int64 `json:"slot"`
	Meta      *struct {
		Err               json.RawMessage   `json:"err"`
		Fee               int64             `json:"fee"`
		PreBalances       []int64           `json:"preBalances"`
		PostBalances      []int64           `json:"postBalances"`
		PreTokenBalances  []solTokenBalance `json:"preTokenBalances"`
		PostTokenBalances []solTokenBalance `json:"postTokenBalances"`
		Inner             []struct {
			Instructions []solInstruction `json:"instructions"`
		} `json:"innerInstructions"`
	} `json:"meta"`
	Transaction struct {
		Message struct {
			AccountKeys []struct {
				Pubkey string `json:"pubkey"`
				Signer bool   `json:"signer"`
			} `json:"accountKeys"`
			Instructions []solInstruction `json:"instructions"`
		} `json:"message"`
		Signatures []string `json:"signatures"`
	} `json:"transaction"`
}

// solTokenAccount - what a token account holds and for whom
type solTokenAccount struct {
	Owner    string
	Mint     string
	Decimals int
}

// parseSolana - getTransaction result in jsonParsed encoding.
//
// Movements come from the parsed System and SPL Token transfer instructions,
// top level and inner, so a swap shows every leg it executed. Token accounts
// are replaced by their owners. When a successful transaction moved value
// without a single parsed transfer the net balance changes are used instead,
// but only if exactly one party paid: anything else would be a guess.
func parseSolana(sig string, result []byte) (*Tx, error) {
	var t solTx
	if err := decodeJSON("solana", result, &t); err != nil {
		return nil, err
	}
	if len(t.Transaction.Signatures) == 0 || t.Transaction.Signatures[0] != sig {
		return nil, errors.New("solana: response does not identify the requested transaction")
	}
	ch, _ := chainreg.ByKey("solana")
	tx := &Tx{
		Hash: sig, Chain: ch.Key, ChainName: ch.Name, Status: StatusSuccess,
		Block: t.Slot, Timestamp: t.BlockTime, FeeAsset: ch.Native, Movements: []Movement{},
	}
	keys := t.Transaction.Message.AccountKeys
	if len(keys) > 0 {
		tx.From = keys[0].Pubkey // the fee payer signs first
		if keys[0].Signer {
			tx.FeePayer = keys[0].Pubkey
		}
	}
	if t.Meta == nil || len(t.Meta.Err) == 0 {
		tx.Status = StatusUnknown
		tx.Notes = append(tx.Notes, "the node returned the transaction without its execution metadata: status, fee and movements are unknown")
		return tx, nil
	}
	tx.Fee = unitsInt(t.Meta.Fee, ch.Decimals)
	if len(t.Meta.Err) > 0 && string(t.Meta.Err) != "null" {
		tx.Status = StatusFailed
		tx.Notes = append(tx.Notes, "failed: no value moved, the fee was still paid")
		return tx, nil
	}

	accounts := map[string]solTokenAccount{}
	for _, list := range [][]solTokenBalance{t.Meta.PreTokenBalances, t.Meta.PostTokenBalances} {
		for _, b := range list {
			if b.AccountIndex < 0 || b.AccountIndex >= len(keys) {
				continue
			}
			accounts[keys[b.AccountIndex].Pubkey] = solTokenAccount{Owner: b.Owner, Mint: b.Mint, Decimals: int(b.Amount.Decimals)}
		}
	}
	ownerOf := func(account string) string {
		if a, ok := accounts[account]; ok && a.Owner != "" {
			return a.Owner
		}
		return account
	}

	unresolved := false
	visit := func(ix solInstruction) {
		if len(ix.Parsed) == 0 || ix.Parsed[0] != '{' {
			return
		}
		var p solParsed
		if json.Unmarshal(ix.Parsed, &p) != nil {
			return
		}
		switch {
		case ix.Program == "system" && (p.Type == "transfer" || p.Type == "transferWithSeed"):
			if v := p.Info.Lamports.big(); v.Sign() > 0 {
				tx.Movements = append(tx.Movements, Movement{Kind: KindNative, From: p.Info.Source, To: p.Info.Destination,
					Asset: ch.Native, Amount: units(v, ch.Decimals)})
			}
		case ix.Program == "system" && (p.Type == "createAccount" || p.Type == "createAccountWithSeed"):
			if v := p.Info.Lamports.big(); v.Sign() > 0 {
				tx.Movements = append(tx.Movements, Movement{Kind: KindNative, From: p.Info.Source, To: p.Info.NewAccount,
					Asset: ch.Native, Amount: units(v, ch.Decimals)})
			}
		case ix.Program == "spl-token" && (p.Type == "transfer" || p.Type == "transferChecked"):
			acct, known := accounts[p.Info.Source]
			if !known {
				acct, known = accounts[p.Info.Destination]
			}
			raw := p.Info.Amount.big()
			mint, decimals := acct.Mint, acct.Decimals
			if p.Info.TokenAmount != nil {
				raw, decimals = p.Info.TokenAmount.Amount.big(), int(p.Info.TokenAmount.Decimals)
				if p.Info.Mint != "" {
					mint = p.Info.Mint
				}
				known = true
			}
			if raw.Sign() <= 0 {
				return
			}
			m := Movement{Kind: KindToken, From: ownerOf(p.Info.Source), To: ownerOf(p.Info.Destination), AssetAddr: mint}
			if known && mint != "" {
				m.Asset = solSymbol(mint)
				m.Amount = units(raw, decimals)
			} else {
				unresolved = true
				m.Asset = "SPL token"
				m.AmountRaw = raw.String()
			}
			tx.Movements = append(tx.Movements, m)
		}
	}
	for _, ix := range t.Transaction.Message.Instructions {
		visit(ix)
	}
	for _, inner := range t.Meta.Inner {
		for _, ix := range inner.Instructions {
			visit(ix)
		}
	}
	if unresolved {
		tx.Notes = append(tx.Notes, "a token account closed inside the transaction: its mint is not visible, the amount is given in base units")
	}

	if len(tx.Movements) == 0 {
		solFromBalances(tx, &t, ch)
	}
	return tx, nil
}

// solFromBalances - movements from net balance changes when exactly one party paid
func solFromBalances(tx *Tx, t *solTx, ch chainreg.Chain) {
	keys := t.Transaction.Message.AccountKeys
	type delta struct {
		who string
		v   *big.Int
	}
	pair := func(kind, asset, assetAddr string, decimals int, deltas []delta) bool {
		var losers, gainers []delta
		for _, d := range deltas {
			switch d.v.Sign() {
			case -1:
				losers = append(losers, d)
			case 1:
				gainers = append(gainers, d)
			}
		}
		if len(losers) != 1 || len(gainers) == 0 {
			return len(losers)+len(gainers) > 0
		}
		for _, g := range gainers {
			tx.Movements = append(tx.Movements, Movement{Kind: kind, From: losers[0].who, To: g.who,
				Asset: asset, AssetAddr: assetAddr, Amount: units(g.v, decimals)})
		}
		return false
	}

	ambiguous := false
	var native []delta
	for i := range keys {
		if i >= len(t.Meta.PreBalances) || i >= len(t.Meta.PostBalances) {
			break
		}
		d := t.Meta.PostBalances[i] - t.Meta.PreBalances[i]
		if i == 0 {
			d += t.Meta.Fee // the fee is not a transfer
		}
		native = append(native, delta{keys[i].Pubkey, big.NewInt(d)})
	}
	ambiguous = pair(KindNative, ch.Native, "", ch.Decimals, native) || ambiguous

	type holder struct{ owner, mint string }
	sums := map[holder]*big.Int{}
	decimals := map[string]int{}
	add := func(list []solTokenBalance, sign int64) {
		for _, b := range list {
			v, ok := parseBig(b.Amount.Amount)
			if !ok {
				continue
			}
			k := holder{b.Owner, b.Mint}
			if sums[k] == nil {
				sums[k] = new(big.Int)
			}
			sums[k].Add(sums[k], v.Mul(v, big.NewInt(sign)))
			decimals[b.Mint] = int(b.Amount.Decimals)
		}
	}
	add(t.Meta.PreTokenBalances, -1)
	add(t.Meta.PostTokenBalances, 1)
	byMint := map[string][]delta{}
	for k, v := range sums {
		byMint[k.mint] = append(byMint[k.mint], delta{k.owner, v})
	}
	mints := make([]string, 0, len(byMint))
	for m := range byMint {
		mints = append(mints, m)
	}
	sort.Strings(mints)
	for _, m := range mints {
		ds := byMint[m]
		sort.Slice(ds, func(i, j int) bool { return ds[i].who < ds[j].who })
		ambiguous = pair(KindToken, solSymbol(m), m, decimals[m], ds) || ambiguous
	}

	switch {
	case len(tx.Movements) > 0:
		tx.Notes = append(tx.Notes, "movements are derived from net balance changes: the program moved value without a plain transfer instruction")
	case ambiguous:
		tx.Notes = append(tx.Notes, "balances changed for several parties at once and cannot be reduced to single transfers, see the explorer for the balance table")
	}
}

func solSymbol(mint string) string {
	if s, ok := solMints[mint]; ok {
		return s
	}
	return shorten(mint)
}

// decodeSolana - ask the public RPC endpoints in order. Only the first one
// keeps the full history, so a "not found" from a later endpoint settles
// nothing while the first one is silent.
func decodeSolana(ctx context.Context, sig string) (*Tx, error) {
	ch, _ := chainreg.ByKey("solana")
	payload := map[string]any{
		"jsonrpc": "2.0", "id": 1, "method": "getTransaction",
		"params": []any{sig, map[string]any{"encoding": "jsonParsed", "maxSupportedTransactionVersion": 0, "commitment": "confirmed"}},
	}
	var firstErr error
	for i, endpoint := range ch.RPC {
		var resp struct {
			Result json.RawMessage `json:"result"`
			Error  *struct {
				Code    int    `json:"code"`
				Message string `json:"message"`
			} `json:"error"`
		}
		err := netx.PostJSON(ctx, endpoint, payload, &resp, netx.WithTimeout(solTimeout), netx.WithRetries(0))
		if err == nil && resp.Error != nil {
			err = fmt.Errorf("Solana: %s", netx.RPCDiagnostic(resp.Error.Code, resp.Error.Message))
		}
		if err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		if len(resp.Result) == 0 {
			if firstErr == nil {
				firstErr = errors.New("Solana: RPC response has no result")
			}
			continue
		}
		if string(resp.Result) == "null" {
			if i == 0 || firstErr == nil {
				return nil, nil
			}
			return nil, fmt.Errorf("not found on a pruned endpoint, the archive endpoint did not answer: %w", firstErr)
		}
		tx, err := parseSolana(sig, resp.Result)
		if err == nil {
			return tx, nil
		}
		if firstErr == nil {
			firstErr = err
		}
	}
	if firstErr == nil {
		firstErr = errors.New("no RPC endpoint is registered")
	}
	return nil, firstErr
}
