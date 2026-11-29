package txscan

import (
	"context"
	"encoding/hex"
	"fmt"
	"math/big"
	"strings"
	"sync"
	"time"

	"github.com/d3xm0s/chainhound/internal/chainreg"
	"github.com/d3xm0s/chainhound/internal/evmx"
	"github.com/d3xm0s/chainhound/internal/netx"
	"github.com/d3xm0s/chainhound/internal/safe"
)

const (
	tronAPI     = "https://api.trongrid.io"
	tronTimeout = 10 * time.Second
	// tronTransferTopic - keccak256("Transfer(address,address,uint256)"), shared with the EVM
	tronTransferTopic = "ddf252ad1be2c89b69c2b068fc378daa952ba7f163c4a11628f55a4df523b3ef"
	// tronMaxLookups - unknown tokens resolved per transaction, the rest keeps base units
	tronMaxLookups = 8
	// tronProbeOwner - the all-zero account, a neutral caller for read-only contract calls
	tronProbeOwner = "T9yD14Nj9j7xAB4dbGeiX9h8unkKHxuWwb"
)

// tronToken - symbol and decimals of a TRC-20 contract
type tronToken struct {
	Symbol   string
	Decimals int
	Known    bool // decimals are trustworthy
}

var (
	tronTokens = map[string]tronToken{
		"TR7NHqjeKQxGTCi8q8ZY4pL8otSzgjLj6t": {"USDT", 6, true},
		"TEkxiTehnzSmSe2XqrBj4w32RUN966rdz8": {"USDC", 6, true},
	}
	tronTokensMu sync.Mutex
)

// tronAddress - 21-byte hex address (41 prefix) to its base58check form
func tronAddress(hexAddr string) string {
	hexAddr = strings.TrimPrefix(strings.ToLower(hexAddr), "0x")
	if len(hexAddr) == 40 {
		hexAddr = "41" + hexAddr
	}
	b, err := hex.DecodeString(hexAddr)
	if err != nil || len(b) != 21 || b[0] != 0x41 {
		return hexAddr
	}
	return b58encode(append(b, sha256d(b)[:4]...))
}

// tronTopicAddress - address packed into a 32-byte log topic
func tronTopicAddress(topic string) string {
	if len(topic) != 64 {
		return ""
	}
	return tronAddress(topic[24:])
}

type tronRawTx struct {
	TxID string `json:"txID"`
	Ret  []struct {
		ContractRet string `json:"contractRet"`
	} `json:"ret"`
	RawData struct {
		Contract []struct {
			Type      string `json:"type"`
			Parameter struct {
				Value struct {
					Owner     string  `json:"owner_address"`
					To        string  `json:"to_address"`
					Contract  string  `json:"contract_address"`
					Amount    flexInt `json:"amount"`
					CallValue flexInt `json:"call_value"`
					AssetName string  `json:"asset_name"`
					Data      string  `json:"data"`
				} `json:"value"`
			} `json:"parameter"`
		} `json:"contract"`
		Timestamp int64 `json:"timestamp"`
	} `json:"raw_data"`
}

type tronInfo struct {
	ID        string  `json:"id"`
	Fee       flexInt `json:"fee"`
	Block     int64   `json:"blockNumber"`
	BlockTime int64   `json:"blockTimeStamp"`
	Result    string  `json:"result"`
	Receipt   struct {
		Result string `json:"result"`
	} `json:"receipt"`
	Log []struct {
		Address string   `json:"address"`
		Topics  []string `json:"topics"`
		Data    string   `json:"data"`
	} `json:"log"`
	Internal []struct {
		Caller   string `json:"caller_address"`
		To       string `json:"transferTo_address"`
		Rejected bool   `json:"rejected"`
		Values   []struct {
			CallValue flexInt `json:"callValue"`
			TokenID   string  `json:"tokenId"`
		} `json:"callValueInfo"`
	} `json:"internal_transactions"`
}

// tronLookup - token metadata source, replaced in tests
type tronLookup func(contract string) tronToken

// parseTron - wallet/gettransactionbyid plus wallet/gettransactioninfobyid.
// info may be empty: the transaction is then broadcast but not in a block yet.
func parseTron(txBody, infoBody []byte, lookup tronLookup) (*Tx, error) {
	var raw tronRawTx
	if err := decodeJSON("tron", txBody, &raw); err != nil {
		return nil, err
	}
	if raw.TxID == "" {
		return nil, nil
	}
	var info tronInfo
	if len(infoBody) > 0 {
		if err := decodeJSON("tron", infoBody, &info); err != nil {
			return nil, err
		}
	}
	if info.ID != "" && !strings.EqualFold(info.ID, raw.TxID) {
		return nil, fmt.Errorf("tron: receipt belongs to another transaction")
	}
	ch, _ := chainreg.ByKey("tron")
	tx := &Tx{
		Hash: strings.ToLower(raw.TxID), Chain: ch.Key, ChainName: ch.Name, Status: StatusSuccess,
		Block: info.Block, Timestamp: info.BlockTime / 1000, Fee: units(info.Fee.big(), ch.Decimals),
		FeeAsset: ch.Native, Movements: []Movement{},
	}

	failure := ""
	if len(raw.Ret) > 0 && raw.Ret[0].ContractRet != "" && raw.Ret[0].ContractRet != "SUCCESS" {
		failure = raw.Ret[0].ContractRet
	}
	if failure == "" && (info.Result == "FAILED" || (info.Receipt.Result != "" && info.Receipt.Result != "SUCCESS")) {
		if failure = info.Receipt.Result; failure == "" {
			failure = info.Result
		}
	}

	if len(raw.RawData.Contract) > 0 {
		c := raw.RawData.Contract[0]
		v := c.Parameter.Value
		tx.From = tronAddress(v.Owner)
		tx.Method = c.Type
		switch c.Type {
		case "TransferContract":
			tx.To = tronAddress(v.To)
			tx.Method = "transfer"
			if failure == "" && v.Amount.big().Sign() > 0 {
				tx.Movements = append(tx.Movements, Movement{Kind: KindNative, From: tx.From, To: tx.To,
					Asset: ch.Native, Amount: units(v.Amount.big(), ch.Decimals)})
			}
		case "TransferAssetContract":
			tx.To = tronAddress(v.To)
			tx.Method = "TRC-10 transfer"
			if failure == "" && v.Amount.big().Sign() > 0 {
				id := v.AssetName
				if b, err := hex.DecodeString(id); err == nil {
					id = string(b)
				}
				tx.Movements = append(tx.Movements, Movement{Kind: KindToken, From: tx.From, To: tx.To,
					Asset: symbolOr("TRC10 "+id, id), AssetAddr: evmx.SanitizeSymbol(id), AmountRaw: v.Amount.big().String()})
				tx.Notes = append(tx.Notes, "TRC-10 asset: the amount is given in base units, its precision is set by the issuer")
			}
		case "TriggerSmartContract":
			tx.To = tronAddress(v.Contract)
			tx.Method = ""
			if len(v.Data) >= 8 && isHex(v.Data[:8]) {
				tx.Selector = "0x" + strings.ToLower(v.Data[:8])
				tx.Method = evmx.MethodName(tx.Selector)
			}
			if failure == "" && v.CallValue.big().Sign() > 0 {
				tx.Movements = append(tx.Movements, Movement{Kind: KindNative, From: tx.From, To: tx.To,
					Asset: ch.Native, Amount: units(v.CallValue.big(), ch.Decimals)})
			}
		}
	}

	switch {
	case failure != "":
		tx.Status = StatusFailed
		tx.Notes = append(tx.Notes, "failed with "+evmx.SanitizeSymbol(failure)+": no value moved, the fee was still paid")
		return tx, nil
	case info.ID == "":
		tx.Status = StatusPending
		tx.Movements = []Movement{}
		if raw.RawData.Timestamp > 0 {
			tx.Timestamp = raw.RawData.Timestamp / 1000
		}
		tx.Notes = append(tx.Notes, "not in a block yet: fee and value movements are unconfirmed")
		return tx, nil
	}

	for _, it := range info.Internal {
		if it.Rejected {
			continue
		}
		for _, cv := range it.Values {
			if cv.TokenID != "" || cv.CallValue.big().Sign() <= 0 {
				continue
			}
			tx.Movements = append(tx.Movements, Movement{Kind: KindInternal, From: tronAddress(it.Caller), To: tronAddress(it.To),
				Asset: ch.Native, Amount: units(cv.CallValue.big(), ch.Decimals)})
		}
	}

	lookups := 0
	meta := map[string]tronToken{}
	resolve := func(contract string) tronToken {
		if t, ok := meta[contract]; ok {
			return t
		}
		t, ok := tronCached(contract)
		if !ok && lookup != nil && lookups < tronMaxLookups {
			lookups++
			if t = lookup(contract); t.Known {
				tronStore(contract, t)
			}
		}
		meta[contract] = t
		return t
	}
	for _, lg := range info.Log {
		if len(lg.Topics) < 3 || lg.Topics[0] != tronTransferTopic {
			continue
		}
		contract := tronAddress(lg.Address)
		m := Movement{From: tronTopicAddress(lg.Topics[1]), To: tronTopicAddress(lg.Topics[2]), AssetAddr: contract}
		token := resolve(contract)
		m.Asset = symbolOr(token.Symbol, contract)
		if len(lg.Topics) >= 4 { // the token id is indexed: a TRC-721 transfer
			m.Kind = KindNFT
			m.Amount = 1
			if id, ok := hexBig(lg.Topics[3]); ok {
				m.TokenID = id.String()
			}
		} else {
			m.Kind = KindToken
			raw, ok := hexBig(lg.Data)
			if !ok {
				raw = new(big.Int)
			}
			if token.Known {
				m.Amount = units(raw, token.Decimals)
			} else {
				m.AmountRaw = raw.String()
			}
		}
		tx.Movements = append(tx.Movements, m)
	}
	return tx, nil
}

func tronCached(contract string) (tronToken, bool) {
	tronTokensMu.Lock()
	defer tronTokensMu.Unlock()
	t, ok := tronTokens[contract]
	return t, ok
}

func tronStore(contract string, t tronToken) {
	tronTokensMu.Lock()
	defer tronTokensMu.Unlock()
	if len(tronTokens) < 4096 {
		tronTokens[contract] = t
	}
}

// tronConstant - read-only contract call, returns the first result word(s) as hex
func tronConstant(ctx context.Context, contract, selector string) (string, error) {
	var resp struct {
		Result []string `json:"constant_result"`
	}
	err := netx.PostJSON(ctx, tronAPI+"/wallet/triggerconstantcontract", map[string]any{
		"owner_address": tronProbeOwner, "contract_address": contract, "function_selector": selector, "visible": true,
	}, &resp, netx.WithTimeout(5*time.Second), netx.WithRetries(0))
	if err != nil {
		return "", err
	}
	if len(resp.Result) == 0 || !isHex(resp.Result[0]) {
		return "", fmt.Errorf("no result for %s", selector)
	}
	return resp.Result[0], nil
}

// tronABIString - decode an ABI string or a bytes32 packed symbol
func tronABIString(word string) string {
	raw, err := hex.DecodeString(word)
	if err != nil {
		return ""
	}
	if len(raw) >= 96 {
		offset := new(big.Int).SetBytes(raw[:32])
		if offset.IsInt64() && offset.Int64() == 32 {
			n := new(big.Int).SetBytes(raw[32:64])
			if n.IsInt64() && n.Int64() <= int64(len(raw)-64) {
				return string(raw[64 : 64+n.Int64()])
			}
		}
	}
	if len(raw) > 32 {
		raw = raw[:32]
	}
	return strings.TrimRight(string(raw), "\x00")
}

// tronTokenMeta - symbol and decimals of a TRC-20 contract straight from the chain
func tronTokenMeta(ctx context.Context) tronLookup {
	return func(contract string) tronToken {
		var t tronToken
		if word, err := tronConstant(ctx, contract, "decimals()"); err == nil {
			if d, ok := hexBig(word); ok && d.IsInt64() && d.Int64() >= 0 && d.Int64() <= 77 {
				t.Decimals, t.Known = int(d.Int64()), true
			}
		}
		if word, err := tronConstant(ctx, contract, "symbol()"); err == nil {
			t.Symbol = tronABIString(word)
		}
		return t
	}
}

func decodeTron(ctx context.Context, hash string) (*Tx, error) {
	payload := map[string]string{"value": strings.ToLower(hash)}
	var (
		wg               sync.WaitGroup
		txBody, infoBody []byte
		txErr, infoErr   error
	)
	wg.Add(2)
	go func() {
		defer wg.Done()
		defer safe.Recover(func(f error) { txErr = f })
		txBody, txErr = netx.Default.Do(ctx, "POST", tronAPI+"/wallet/gettransactionbyid", mustJSON(payload),
			netx.WithHeader("Content-Type", "application/json"), netx.WithTimeout(tronTimeout), netx.WithRetries(1))
	}()
	go func() {
		defer wg.Done()
		defer safe.Recover(func(f error) { infoErr = f })
		infoBody, infoErr = netx.Default.Do(ctx, "POST", tronAPI+"/wallet/gettransactioninfobyid", mustJSON(payload),
			netx.WithHeader("Content-Type", "application/json"), netx.WithTimeout(tronTimeout), netx.WithRetries(1))
	}()
	wg.Wait()
	if txErr != nil {
		return nil, txErr
	}
	tx, err := parseTron(txBody, infoBody, tronTokenMeta(ctx))
	if err != nil || tx == nil {
		return tx, err
	}
	if infoErr != nil && tx.Status != StatusFailed {
		tx.Status = StatusUnknown
		tx.Notes = []string{"the receipt could not be loaded: fee, token and internal movements are unknown (" + brief(infoErr) + ")"}
	}
	return tx, nil
}
