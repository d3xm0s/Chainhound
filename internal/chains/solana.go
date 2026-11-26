// Chainhound - multi-chain investigation engine
// Author: d3xm0s <null0x1sec@proton.me>

package chains

import (
	"encoding/json"
	"strconv"
	"time"
)

// Solana - adapter over the public mainnet RPC
type Solana struct{}

const solRPCEndpoint = "https://api.mainnet-beta.solana.com"

type solRPCReq struct {
	JSONRPC string        `json:"jsonrpc"`
	ID      int           `json:"id"`
	Method  string        `json:"method"`
	Params  []interface{} `json:"params"`
}

type solRPCResp struct {
	ID     int             `json:"id"`
	Result json.RawMessage `json:"result"`
	Error  *struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

func solCall(method string, params []interface{}, out interface{}) error {
	req := solRPCReq{JSONRPC: "2.0", ID: 1, Method: method, Params: params}
	var resp solRPCResp
	if err := postJSON(solRPCEndpoint, req, &resp); err != nil {
		return err
	}
	if resp.Error != nil {
		return &rpcError{msg: resp.Error.Message}
	}
	if len(resp.Result) == 0 {
		return &rpcError{msg: "empty result"}
	}
	return json.Unmarshal(resp.Result, out)
}

// solCallBatch - many RPC calls in one HTTP request, deep traces need this
func solCallBatch(reqs []solRPCReq) ([]solRPCResp, error) {
	var resp []solRPCResp
	if err := postJSON(solRPCEndpoint, reqs, &resp); err != nil {
		return nil, err
	}
	return resp, nil
}

type rpcError struct{ msg string }

func (e *rpcError) Error() string { return "solana rpc: " + e.msg }

type solSignature struct {
	Signature string      `json:"signature"`
	BlockTime int64       `json:"blockTime"`
	Err       interface{} `json:"err"`
}

type solTokenBalance struct {
	AccountIndex  int    `json:"accountIndex"`
	Mint          string `json:"mint"`
	Owner         string `json:"owner"`
	UITokenAmount struct {
		UIAmountString string `json:"uiAmountString"`
	} `json:"uiTokenAmount"`
}

type solTransaction struct {
	BlockTime int64 `json:"blockTime"`
	Meta      struct {
		PreBalances       []uint64          `json:"preBalances"`
		PostBalances      []uint64          `json:"postBalances"`
		PreTokenBalances  []solTokenBalance `json:"preTokenBalances"`
		PostTokenBalances []solTokenBalance `json:"postTokenBalances"`
	} `json:"meta"`
	Transaction struct {
		Message struct {
			AccountKeys json.RawMessage `json:"accountKeys"`
		} `json:"message"`
	} `json:"transaction"`
}

func (s *Solana) Chain() string { return "solana" }

func (s *Solana) Info(addr string) (*AddressInfo, error) {
	var bal struct {
		Value uint64 `json:"value"`
	}
	if err := solCall("getBalance", []interface{}{addr}, &bal); err != nil {
		return nil, err
	}
	var sigs []solSignature
	_ = solCall("getSignaturesForAddress", []interface{}{addr, map[string]int{"limit": 1000}}, &sigs)
	return &AddressInfo{
		Address: addr,
		Chain:   "solana",
		Balance: float64(bal.Value) / 1e9,
		Asset:   "SOL",
		TxCount: len(sigs),
	}, nil
}

// solAccountKeys - accountKeys comes as objects in jsonParsed, strings otherwise
func solAccountKeys(raw json.RawMessage) []string {
	var objs []struct {
		Pubkey string `json:"pubkey"`
	}
	if err := json.Unmarshal(raw, &objs); err == nil && len(objs) > 0 {
		keys := make([]string, 0, len(objs))
		for _, o := range objs {
			keys = append(keys, o.Pubkey)
		}
		return keys
	}
	var strs []string
	if err := json.Unmarshal(raw, &strs); err == nil {
		return strs
	}
	return nil
}

func (s *Solana) Transfers(addr string, limit int) ([]Transfer, error) {
	var sigs []solSignature
	if err := solCall("getSignaturesForAddress", []interface{}{addr, map[string]int{"limit": limit}}, &sigs); err != nil {
		return nil, err
	}
	var out []Transfer

	// fetch transactions in RPC batches - one HTTP call per chunk
	const chunk = 15
	for start := 0; start < len(sigs); start += chunk {
		end := start + chunk
		if end > len(sigs) {
			end = len(sigs)
		}
		part := sigs[start:end]
		var reqs []solRPCReq
		var valid []solSignature
		for i, sig := range part {
			if sig.Err != nil {
				continue
			}
			reqs = append(reqs, solRPCReq{
				JSONRPC: "2.0",
				ID:      i + 1,
				Method:  "getTransaction",
				Params: []interface{}{
					sig.Signature,
					map[string]interface{}{"encoding": "jsonParsed", "maxSupportedTransactionVersion": 0},
				},
			})
			valid = append(valid, sig)
		}
		if len(reqs) == 0 {
			continue
		}
		resps, err := solCallBatch(reqs)
		if err != nil {
			continue
		}
		byID := map[int]json.RawMessage{}
		for _, r := range resps {
			if r.Error == nil {
				byID[r.ID] = r.Result
			}
		}
		for i, sig := range valid {
			raw, ok := byID[i+1]
			if !ok {
				continue
			}
			var tx solTransaction
			if err := json.Unmarshal(raw, &tx); err != nil {
				continue
			}
			out = append(out, solTransfersFromTx(sig.Signature, &tx)...)
		}
		if end < len(sigs) {
			time.Sleep(100 * time.Millisecond)
		}
	}
	return out, nil
}

// solTransfersFromTx - extract value flows from one parsed transaction
func solTransfersFromTx(sig string, tx *solTransaction) []Transfer {
	var out []Transfer
	keys := solAccountKeys(tx.Transaction.Message.AccountKeys)
	if len(keys) == 0 {
		return nil
	}
	// native SOL movement from balance diffs
	type delta struct {
		account  string
		lamports int64
	}
	var senders, receivers []delta
	for i := range keys {
		if i >= len(tx.Meta.PreBalances) || i >= len(tx.Meta.PostBalances) {
			break
		}
		d := int64(tx.Meta.PostBalances[i]) - int64(tx.Meta.PreBalances[i])
		if d < -5000 {
			senders = append(senders, delta{keys[i], -d})
		} else if d > 5000 {
			receivers = append(receivers, delta{keys[i], d})
		}
	}
	if len(senders) > 0 && len(receivers) > 0 {
		main := senders[0]
		for _, s2 := range senders {
			if s2.lamports > main.lamports {
				main = s2
			}
		}
		for _, r := range receivers {
			out = append(out, Transfer{
				TxID:      sig,
				Chain:     "solana",
				From:      main.account,
				To:        r.account,
				Amount:    float64(r.lamports) / 1e9,
				Asset:     "SOL",
				Timestamp: tx.BlockTime,
			})
		}
	}
	// SPL token movement - diff per owner per mint
	type tokenKey struct {
		owner string
		mint  string
	}
	diffs := map[tokenKey]float64{}
	for _, p := range tx.Meta.PreTokenBalances {
		if p.Owner == "" {
			continue
		}
		amt, _ := strconv.ParseFloat(p.UITokenAmount.UIAmountString, 64)
		diffs[tokenKey{p.Owner, p.Mint}] -= amt
	}
	for _, p := range tx.Meta.PostTokenBalances {
		if p.Owner == "" {
			continue
		}
		amt, _ := strconv.ParseFloat(p.UITokenAmount.UIAmountString, 64)
		diffs[tokenKey{p.Owner, p.Mint}] += amt
	}
	type mintFlow struct {
		sender    string
		sent      float64
		receivers map[string]float64
	}
	flows := map[string]*mintFlow{}
	for k, d := range diffs {
		f, ok := flows[k.mint]
		if !ok {
			f = &mintFlow{receivers: map[string]float64{}}
			flows[k.mint] = f
		}
		if d < 0 && -d > f.sent {
			f.sent = -d
			f.sender = k.owner
		} else if d > 0 {
			f.receivers[k.owner] += d
		}
	}
	for mint, f := range flows {
		if f.sender == "" {
			continue
		}
		for recv, amt := range f.receivers {
			out = append(out, Transfer{
				TxID:      sig,
				Chain:     "solana",
				From:      f.sender,
				To:        recv,
				Amount:    amt,
				Asset:     shortMint(mint),
				Timestamp: tx.BlockTime,
			})
		}
	}
	return out
}

func shortMint(mint string) string {
	switch mint {
	case "EPjFWdd5AufqSSqeM2qN1xzybapC8G4wEGGkZwyTDt1v":
		return "USDC"
	case "Es9vMFrzaCERmJfrF4H2FYD4KCoNkY11McCe8BenwNYB":
		return "USDT"
	}
	if len(mint) > 8 {
		return mint[:4] + ".." + mint[len(mint)-4:]
	}
	return mint
}
