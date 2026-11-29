package bridge

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math/big"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/d3xm0s/chainhound/internal/chainreg"
	"github.com/d3xm0s/chainhound/internal/evmx"
	"github.com/d3xm0s/chainhound/internal/netx"
)

// Ethereum mainnet router listed in https://dev.thorchain.org/concepts/querying-thorchain.html.
const thorETHRouter = "0xd37bbe5744d730a1d98d8dc97c42f0ca46ad7146"

const thorDepositTopic = "0xef519b7eb82aaf6ac376a6df2d793843ebfd593de5f1a0601d3cc6ab49ebb395"

var thorRPC = evmx.NewClient(nil)

type btcOutput struct {
	Address string `json:"scriptpubkey_address"`
	Script  string `json:"scriptpubkey"`
	Value   int64  `json:"value"`
}
type btcInput struct {
	TxID    string    `json:"txid"`
	Vout    int       `json:"vout"`
	Prevout btcOutput `json:"prevout"`
}
type btcPayment struct {
	TxID   string      `json:"txid"`
	Vin    []btcInput  `json:"vin"`
	Vout   []btcOutput `json:"vout"`
	Status struct {
		Confirmed   bool  `json:"confirmed"`
		BlockTime   int64 `json:"block_time"`
		BlockHeight int64 `json:"block_height"`
	} `json:"status"`
}

func bitcoinSwapRecipient(a *mgAction, t *Transfer) string {
	sw := a.Metadata.Swap
	if a.Type != "swap" || sw == nil || len(a.In) != 1 || t.Source.Chain != "ethereum" || t.Source.Token != "ETH" || t.Source.TokenAddr != "" ||
		!evmx.IsHash(t.Source.TxHash) || (a.Status != "pending" && a.Status != "success") ||
		(t.Status == StatusCompleted && t.Dest.TxHash != "") {
		return ""
	}
	fields := strings.Split(sw.Memo, ":")
	if len(fields) < 3 || !(fields[0] == "=" || strings.EqualFold(fields[0], "swap") || strings.EqualFold(fields[0], "s")) ||
		!(strings.EqualFold(fields[1], "BTC.BTC") || strings.EqualFold(fields[1], "b")) {
		return ""
	}
	address := fields[2]
	if strings.HasPrefix(strings.ToLower(address), "bc1") && address == strings.ToUpper(address) {
		address = strings.ToLower(address)
	}
	if !isBitcoinAddr(address) || (t.Dest.TxHash != "" && (t.Dest.Chain != "bitcoin" || t.Dest.Address != address)) {
		return ""
	}
	return address
}

func (m *midgard) verifyBitcoinPayout(ctx context.Context, a *mgAction, t *Transfer, address string) {
	if !hasEthereumDeposit(ctx, t.Source, a.Metadata.Swap.Memo) {
		return
	}
	leg, ok := m.bitcoinPayout(ctx, t.Source.TxHash, address, t.Dest)
	if !ok || t.Source.Timestamp <= 0 || leg.Timestamp < t.Source.Timestamp {
		return
	}
	leg.AmountUSD = leg.Amount * float64(a.Metadata.Swap.OutPriceUSD)
	t.Dest, t.Status, t.PayoutProof = leg, StatusCompleted, "thorchain_bitcoin_outbound"
}

// The indexed swap memo must also be present in the mined Ethereum receipt from the router.
func hasEthereumDeposit(ctx context.Context, from Leg, memo string) bool {
	ch, _ := chainreg.ByKey("ethereum")
	replies, err := thorRPC.Batch(ctx, ch, []evmx.Call{{Method: "eth_getTransactionReceipt", Params: []any{from.TxHash}}})
	if err != nil || len(replies) != 1 || replies[0].Err != nil {
		return false
	}
	return matchesDeposit(replies[0].Result, from, memo)
}

func matchesDeposit(receipt json.RawMessage, from Leg, memo string) bool {
	if len(memo) == 0 || len(memo) > 250 {
		return false
	}
	var r struct {
		Status, TransactionHash, From, To string
		Logs                              []struct {
			Address, Data string
			Topics        []string
			Removed       bool
		}
	}
	if json.Unmarshal(receipt, &r) != nil || r.Status != "0x1" || !sameHash(r.TransactionHash, from.TxHash) ||
		!sameAddr(r.From, from.Address) || !sameAddr(r.To, thorETHRouter) {
		return false
	}
	// Deposit(address indexed vault,address indexed asset,uint256 amount,string memo).
	suffix := fmt.Sprintf("%064x%064x%x", 64, len(memo), []byte(memo)) + strings.Repeat("00", (32-len(memo)%32)%32)
	const nativeAsset = "0x0000000000000000000000000000000000000000000000000000000000000000"
	for _, log := range r.Logs {
		if log.Removed || !sameAddr(log.Address, r.To) || len(log.Topics) != 3 || !strings.EqualFold(log.Topics[0], thorDepositTopic) || log.Topics[2] != nativeAsset ||
			!strings.HasPrefix(log.Data, "0x") || len(log.Data) != 2+64+len(suffix) || !strings.EqualFold(log.Data[66:], suffix) {
			continue
		}
		wei, ok := new(big.Int).SetString(log.Data[2:66], 16)
		// Midgard truncates native ETH to eight decimal places.
		if ok && wei.Sign() > 0 && wei.Quo(wei, big.NewInt(10000000000)).String() == from.AmountRaw {
			return true
		}
	}

	return false
}

func proofJSON(ctx context.Context, endpoint string, out any) bool {
	body, err := fetch(ctx, endpoint, netx.WithRetries(0), netx.WithTimeout(3*time.Second))
	return err == nil && json.Unmarshal(body, out) == nil
}

func (m *midgard) bitcoinJSON(ctx context.Context, path string, out any) bool {
	for _, endpoint := range m.bitcoinAPIs {
		if proofJSON(ctx, endpoint+path, out) {
			return true
		}
		if ctx.Err() != nil {
			break
		}
	}
	return false
}

// The normal case needs one page. Busy or unavailable histories remain unverified.
func (m *midgard) bitcoinPayout(ctx context.Context, inbound, address string, reported Leg) (Leg, bool) {
	linked := reported.TxHash != ""
	endpoint := "/address/" + url.PathEscape(address) + "/txs/chain"
	for page := 0; page < 3 && ctx.Err() == nil; page++ {
		var txs []btcPayment
		if linked {
			var tx btcPayment
			if classifyHash(reported.TxHash) != hashHex64 || !m.bitcoinJSON(ctx, "/tx/"+reported.TxHash, &tx) || !sameHash(tx.TxID, reported.TxHash) {
				break
			}
			txs = []btcPayment{tx}
		} else if !m.bitcoinJSON(ctx, endpoint, &txs) {
			break
		}
		for _, tx := range txs {
			amount := tx.payout(inbound, address)
			if amount <= 0 || (reported.AmountRaw != "" && reported.Chain == "bitcoin" && reported.AmountRaw != strconv.FormatInt(amount, 10)) {
				continue
			}
			if !linked && !m.spendsProtocolDeposit(ctx, tx) {
				continue
			}
			leg := Leg{Token: "BTC", Address: address, TxHash: tx.TxID, Amount: float64(amount) / 1e8, AmountRaw: strconv.FormatInt(amount, 10), Timestamp: tx.Status.BlockTime}
			leg.setChain(mgChain("BTC"))
			return leg, true
		}
		if linked || len(txs) != 25 {
			break
		}
		last := txs[len(txs)-1].TxID
		if classifyHash(last) != hashHex64 {
			break
		}
		endpoint = "/address/" + url.PathEscape(address) + "/txs/chain/" + last
	}
	return Leg{}, false
}

func (tx *btcPayment) payout(inbound, address string) int64 {
	if !tx.Status.Confirmed || tx.Status.BlockHeight <= 0 || tx.Status.BlockTime <= 0 || classifyHash(tx.TxID) != hashHex64 || len(tx.Vin) == 0 {
		return 0
	}
	payload := []byte("OUT:" + bareHex(inbound))
	var sat int64
	matched := false
	for _, v := range tx.Vin {
		if v.Prevout.Address == "" || v.Prevout.Address == address {
			return 0
		}
	}
	for _, o := range tx.Vout {
		if o.Address == address {
			if sat != 0 || o.Value <= 0 || o.Value > 21000000*100000000 {
				return 0
			}
			sat = o.Value
		}
		if strings.HasPrefix(o.Script, "6a") {
			raw, err := hex.DecodeString(o.Script)
			if err != nil {
				return 0
			}
			data := raw[1:]
			// Direct push, or equivalent OP_PUSHDATA1 encoding.
			if len(data) > 0 && data[0] == 0x4c {
				data = data[1:]
			}
			if matched || len(data) != 1+len(payload) || int(data[0]) != len(payload) || !bytes.EqualFold(data[1:], payload) {
				return 0
			}
			matched = true
		}
	}
	if !matched {
		return 0
	}
	return sat
}

// A public OUT memo can be copied. For an outbound not recognized by Midgard,
// establish custody from a spent UTXO of another, independently indexed BTC deposit.
func (m *midgard) spendsProtocolDeposit(ctx context.Context, tx btcPayment) bool {
	for i, input := range tx.Vin {
		if i == 3 || ctx.Err() != nil {
			break
		}
		if input.Vout < 0 || classifyHash(input.TxID) != hashHex64 || input.Prevout.Value <= 0 {
			continue
		}
		var history mgResponse
		if !proofJSON(ctx, m.api+"/actions?txid="+bareHex(input.TxID), &history) {
			continue
		}
		known := false
		for _, action := range history.Actions {
			if action.Status != "success" || len(action.In) != 1 {
				continue
			}
			in := action.In[0]
			if sameHash(in.TxID, input.TxID) && in.Address != input.Prevout.Address && len(in.Coins) == 1 && in.Coins[0].Asset == "BTC.BTC" &&
				string(in.Coins[0].Amount) == strconv.FormatInt(input.Prevout.Value, 10) {
				known = true
				break
			}
		}
		if !known {
			continue
		}
		var parent btcPayment
		if !m.bitcoinJSON(ctx, "/tx/"+input.TxID, &parent) || !sameHash(parent.TxID, input.TxID) || !parent.Status.Confirmed || input.Vout >= len(parent.Vout) {
			continue
		}
		utxo := parent.Vout[input.Vout]
		if utxo.Address != input.Prevout.Address || utxo.Value != input.Prevout.Value {
			continue
		}
		count := 0
		for _, o := range parent.Vout {
			if o.Value == utxo.Value {
				count++
			}
		}
		if count == 1 {
			return true
		}
	}
	return false
}
