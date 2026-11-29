package txscan

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/d3xm0s/chainhound/internal/chainreg"
	"github.com/d3xm0s/chainhound/internal/netx"
)

// utxoTimeout - one explorer request
const utxoTimeout = 10 * time.Second

// utxoLeg - one input or output of a UTXO transaction, value in base units
type utxoLeg struct {
	Addr  string
	Value int64
	Data  bool // provably unspendable data carrier
}

// utxoTx - a UTXO transaction reduced to what every explorer agrees on
type utxoTx struct {
	Hash      string
	Inputs    []utxoLeg
	Outputs   []utxoLeg
	Fee       int64
	Confirmed bool
	Block     int64
	Time      int64
	Coinbase  bool
	Partial   string // set when the source returned only a part of the legs
}

// buildUTXO - model a UTXO transaction as movements.
//
// A UTXO transaction has no sender per output: all inputs are pooled and all
// outputs are paid from the pool. The convention here is one movement per
// output. From is the spending address when every input belongs to one
// address; with several input addresses From stays empty and the full list of
// spenders goes into Notes, because attributing an output to any single one of
// them would be a guess. Tx.From follows the same rule.
func buildUTXO(chainKey string, u utxoTx) *Tx {
	ch, _ := chainreg.ByKey(chainKey)
	tx := &Tx{
		Hash: strings.ToLower(u.Hash), Chain: ch.Key, ChainName: ch.Name,
		Status: StatusPending, Block: u.Block, Timestamp: u.Time,
		Fee: unitsInt(u.Fee, ch.Decimals), FeeAsset: ch.Native,
		Movements: []Movement{},
	}
	if u.Confirmed {
		tx.Status = StatusSuccess
	} else {
		tx.Notes = append(tx.Notes, "unconfirmed: the transaction is in the mempool and can still be replaced")
	}

	// spenders - distinct input addresses with the total each one put in
	tx.InputsIncomplete = u.Partial != ""
	spent := map[string]int64{}
	var spenders []string
	for _, in := range u.Inputs {
		if in.Addr == "" {
			tx.InputsIncomplete = true
			continue
		}
		if _, ok := spent[in.Addr]; !ok {
			spenders = append(spenders, in.Addr)
		}
		spent[in.Addr] += in.Value
	}
	sort.SliceStable(spenders, func(i, j int) bool { return spent[spenders[i]] > spent[spenders[j]] })

	if !u.Coinbase {
		tx.InputAddresses = spenders
	}

	from := ""
	switch {
	case u.Coinbase:
		tx.Method = "coinbase"
		tx.Fee = 0
		tx.Notes = append(tx.Notes, "coinbase: newly issued coins and collected fees, there is no sender")
	case len(spenders) == 1:
		from = spenders[0]
	case len(spenders) > 1:
		items := make([]string, len(spenders))
		for i, a := range spenders {
			items[i] = a + " (" + amountText(unitsInt(spent[a], ch.Decimals), ch.Native) + ")"
		}
		tx.Notes = append(tx.Notes, listNote(fmt.Sprintf("spent jointly by %d addresses, common-input ownership is likely", len(spenders)), items))
	}
	tx.From = from

	var change []string
	data := false
	for _, o := range u.Outputs {
		if o.Data {
			data = true
		}
		if o.Addr == "" {
			if o.Value == 0 {
				continue
			}
			o.Addr = "non-standard script"
		}
		if _, ok := spent[o.Addr]; ok {
			change = append(change, o.Addr)
		}
		tx.Movements = append(tx.Movements, Movement{
			Kind: KindNative, From: from, To: o.Addr, Asset: ch.Native,
			Amount: unitsInt(o.Value, ch.Decimals),
		})
	}
	if len(tx.Movements) == 1 {
		tx.To = tx.Movements[0].To
	}
	if len(change) > 0 {
		tx.Notes = append(tx.Notes, listNote("change returned to a spending address", change))
	}
	if data {
		tx.Notes = append(tx.Notes, "carries an embedded data output (OP_RETURN)")
	}
	if u.Partial != "" {
		tx.Notes = append(tx.Notes, u.Partial)
	}
	return tx
}

// ---------- Bitcoin and Litecoin: mempool.space compatible explorers ----------

type esploraTx struct {
	TxID string `json:"txid"`
	Vin  []struct {
		Prevout *struct {
			Address string `json:"scriptpubkey_address"`
			Value   int64  `json:"value"`
		} `json:"prevout"`
		Coinbase bool `json:"is_coinbase"`
	} `json:"vin"`
	Vout []struct {
		Address string `json:"scriptpubkey_address"`
		Type    string `json:"scriptpubkey_type"`
		Value   int64  `json:"value"`
	} `json:"vout"`
	Fee    int64 `json:"fee"`
	Status struct {
		Confirmed bool  `json:"confirmed"`
		Height    int64 `json:"block_height"`
		Time      int64 `json:"block_time"`
	} `json:"status"`
}

// parseEsplora - mempool.space style transaction object
func parseEsplora(chainKey string, body []byte) (*Tx, error) {
	var t esploraTx
	if err := decodeJSON(chainKey, body, &t); err != nil {
		return nil, err
	}
	if t.TxID == "" {
		return nil, fmt.Errorf("%s: answer carries no transaction", chainKey)
	}
	u := utxoTx{Hash: t.TxID, Fee: t.Fee, Confirmed: t.Status.Confirmed, Block: t.Status.Height, Time: t.Status.Time}
	for _, in := range t.Vin {
		if in.Coinbase {
			u.Coinbase = true
			continue
		}
		if in.Prevout != nil {
			u.Inputs = append(u.Inputs, utxoLeg{Addr: in.Prevout.Address, Value: in.Prevout.Value})
		}
	}
	for _, o := range t.Vout {
		u.Outputs = append(u.Outputs, utxoLeg{Addr: o.Address, Value: o.Value, Data: o.Type == "op_return"})
	}
	return buildUTXO(chainKey, u), nil
}

func decodeEsplora(ctx context.Context, chainKey, base, hash string) (*Tx, error) {
	body, err := netx.GetBytes(ctx, base+"/tx/"+strings.ToLower(hash), netx.WithTimeout(utxoTimeout), netx.WithRetries(1))
	if netx.NotFound(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return parseEsplora(chainKey, body)
}

func decodeBitcoin(ctx context.Context, hash string) (*Tx, error) {
	return decodeEsplora(ctx, "bitcoin", "https://mempool.space/api", hash)
}

func decodeLitecoin(ctx context.Context, hash string) (*Tx, error) {
	return decodeEsplora(ctx, "litecoin", "https://litecoinspace.org/api", hash)
}

// ---------- Bitcoin Cash: Haskoin ----------

type haskoinTx struct {
	TxID   string `json:"txid"`
	Fee    int64  `json:"fee"`
	Time   int64  `json:"time"`
	Inputs []struct {
		Coinbase bool   `json:"coinbase"`
		Address  string `json:"address"`
		Value    int64  `json:"value"`
	} `json:"inputs"`
	Outputs []struct {
		Address  string `json:"address"`
		PkScript string `json:"pkscript"`
		Value    int64  `json:"value"`
	} `json:"outputs"`
	Block struct {
		Height  int64 `json:"height"`
		Mempool int64 `json:"mempool"`
	} `json:"block"`
	Deleted bool `json:"deleted"`
}

// parseHaskoin - Haskoin store transaction object
func parseHaskoin(chainKey string, body []byte) (*Tx, error) {
	var t haskoinTx
	if err := decodeJSON(chainKey, body, &t); err != nil {
		return nil, err
	}
	if t.TxID == "" {
		return nil, fmt.Errorf("%s: answer carries no transaction", chainKey)
	}
	u := utxoTx{Hash: t.TxID, Fee: t.Fee, Confirmed: t.Block.Height > 0, Block: t.Block.Height, Time: t.Time}
	for _, in := range t.Inputs {
		if in.Coinbase {
			u.Coinbase = true
			continue
		}
		u.Inputs = append(u.Inputs, utxoLeg{Addr: in.Address, Value: in.Value})
	}
	for _, o := range t.Outputs {
		u.Outputs = append(u.Outputs, utxoLeg{Addr: o.Address, Value: o.Value, Data: strings.HasPrefix(o.PkScript, "6a")})
	}
	tx := buildUTXO(chainKey, u)
	if t.Deleted {
		tx.Status = StatusFailed
		tx.Notes = append(tx.Notes, "dropped: the transaction was removed from the mempool or replaced, nothing moved")
	}
	return tx, nil
}

func decodeBitcoinCash(ctx context.Context, hash string) (*Tx, error) {
	body, err := netx.GetBytes(ctx, "https://api.haskoin.com/bch/transaction/"+strings.ToLower(hash),
		netx.WithTimeout(utxoTimeout), netx.WithRetries(1))
	if netx.NotFound(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return parseHaskoin("bitcoin-cash", body)
}

// ---------- Dogecoin: BlockCypher, 3xpl as the second source ----------

type blockcypherTx struct {
	Hash      string `json:"hash"`
	Height    int64  `json:"block_height"`
	Fees      int64  `json:"fees"`
	Confirmed string `json:"confirmed"`
	VinSize   int    `json:"vin_sz"`
	VoutSize  int    `json:"vout_sz"`
	Inputs    []struct {
		PrevHash    string   `json:"prev_hash"`
		OutputIndex int64    `json:"output_index"`
		OutputValue int64    `json:"output_value"`
		Addresses   []string `json:"addresses"`
	} `json:"inputs"`
	Outputs []struct {
		Value      int64    `json:"value"`
		Addresses  []string `json:"addresses"`
		ScriptType string   `json:"script_type"`
	} `json:"outputs"`
}

// parseBlockcypher - BlockCypher transaction object
func parseBlockcypher(chainKey string, body []byte) (*Tx, error) {
	var t blockcypherTx
	if err := decodeJSON(chainKey, body, &t); err != nil {
		return nil, err
	}
	if t.Hash == "" {
		return nil, fmt.Errorf("%s: answer carries no transaction", chainKey)
	}
	u := utxoTx{Hash: t.Hash, Fee: t.Fees, Confirmed: t.Height > 0, Block: t.Height}
	if u.Block < 0 {
		u.Block = 0
	}
	if ts, err := time.Parse(time.RFC3339, t.Confirmed); err == nil && u.Confirmed {
		u.Time = ts.Unix()
	}
	first := func(a []string) string {
		if len(a) == 0 {
			return ""
		}
		return a[0]
	}
	for _, in := range t.Inputs {
		if in.OutputIndex < 0 || (in.PrevHash == "" && len(in.Addresses) == 0) {
			u.Coinbase = true
			continue
		}
		// A multi-address script does not identify a single spending address.
		addr := ""
		if len(in.Addresses) == 1 {
			addr = in.Addresses[0]
		}
		u.Inputs = append(u.Inputs, utxoLeg{Addr: addr, Value: in.OutputValue})
	}
	for _, o := range t.Outputs {
		u.Outputs = append(u.Outputs, utxoLeg{Addr: first(o.Addresses), Value: o.Value, Data: o.ScriptType == "null-data"})
	}
	if t.VinSize > len(t.Inputs) || t.VoutSize > len(t.Outputs) {
		u.Partial = fmt.Sprintf("partial view: the source returned %d of %d inputs and %d of %d outputs",
			len(t.Inputs), t.VinSize, len(t.Outputs), t.VoutSize)
	}
	return buildUTXO(chainKey, u), nil
}

type xplTx struct {
	Data struct {
		Transaction *struct {
			Block int64  `json:"block"`
			Hash  string `json:"transaction"`
			Time  string `json:"time"`
		} `json:"transaction"`
		Events map[string][]struct {
			Address string `json:"address"`
			Effect  string `json:"effect"`
			Failed  bool   `json:"failed"`
		} `json:"events"`
	} `json:"data"`
}

// parse3xpl - 3xpl transaction with its balance events: negative effects are
// inputs, positive ones are outputs and the "the-void" sink is the fee
func parse3xpl(chainKey, module string, body []byte) (*Tx, error) {
	var t xplTx
	if err := decodeJSON(chainKey, body, &t); err != nil {
		return nil, err
	}
	if t.Data.Transaction == nil || t.Data.Transaction.Hash == "" {
		return nil, nil
	}
	head := t.Data.Transaction
	if head.Block == 0 && len(t.Data.Events[module]) == 0 {
		return nil, nil // the source echoes unknown hashes back with nothing attached
	}
	u := utxoTx{Hash: head.Hash, Block: head.Block, Confirmed: head.Block > 0}
	if ts, err := time.Parse("2006-01-02T15:04:05.999999Z07:00", head.Time); err == nil && u.Confirmed {
		u.Time = ts.Unix()
	}
	for _, ev := range t.Data.Events[module] {
		v, ok := parseBig(strings.TrimPrefix(ev.Effect, "+"))
		if !ok || !v.IsInt64() {
			continue
		}
		switch n := v.Int64(); {
		case ev.Address == "the-void" && n > 0:
			u.Fee += n
		case ev.Address == "the-void":
			u.Coinbase = true
		case n < 0:
			u.Inputs = append(u.Inputs, utxoLeg{Addr: ev.Address, Value: -n})
		default:
			u.Outputs = append(u.Outputs, utxoLeg{Addr: ev.Address, Value: n})
		}
	}
	return buildUTXO(chainKey, u), nil
}

func decodeDogecoin(ctx context.Context, hash string) (*Tx, error) {
	hash = strings.ToLower(hash)
	body, err := netx.GetBytes(ctx, "https://api.blockcypher.com/v1/doge/main/txs/"+hash+"?limit=400",
		netx.WithTimeout(utxoTimeout), netx.WithRetries(0))
	if netx.NotFound(err) {
		return nil, nil
	}
	if err == nil {
		return parseBlockcypher("dogecoin", body)
	}
	// the first source is rate limited per address of the caller, ask the second one
	body, err2 := netx.GetBytes(ctx, "https://sandbox-api.3xpl.com/dogecoin/transaction/"+hash+"?data=transaction,events&from=dogecoin-main",
		netx.WithTimeout(utxoTimeout), netx.WithRetries(0))
	if netx.NotFound(err2) {
		return nil, nil
	}
	if err2 != nil {
		return nil, fmt.Errorf("blockcypher: %v; 3xpl: %w", err, err2)
	}
	return parse3xpl("dogecoin", "dogecoin-main", body)
}
