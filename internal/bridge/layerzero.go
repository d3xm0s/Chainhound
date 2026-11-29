package bridge

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"net/url"
	"strconv"
	"strings"
)

const layerZeroAPI = "https://scan.layerzero-api.com/v1"

// layerZero - messaging layer under Stargate, USDT0 and most omnichain tokens
// a hash matches on either side of the message
type layerZero struct{ base }

func newLayerZero() *layerZero {
	return &layerZero{base{
		key: "layerzero", name: "LayerZero", url: "https://layerzeroscan.com",
		tx:     []hashKind{hashEVM, hashHex64, hashSolana, hashDigest},
		wallet: []addrKind{addrEVM, addrSolana, addrTron, addrOther},
	}}
}

type lzEndpoint struct {
	Address string `json:"address"`
	Name    string `json:"name"`
	Chain   string `json:"chain"`
}

type lzTx struct {
	TxHash         string     `json:"txHash"`
	BlockTimestamp flexInt    `json:"blockTimestamp"`
	From           string     `json:"from"`
	Payload        flexString `json:"payload"`
}

type lzMessage struct {
	Pathway struct {
		Sender   lzEndpoint `json:"sender"`
		Receiver lzEndpoint `json:"receiver"`
	} `json:"pathway"`
	Source struct {
		Tx lzTx `json:"tx"`
	} `json:"source"`
	Destination struct {
		Tx lzTx `json:"tx"`
	} `json:"destination"`
	Status struct {
		Name string `json:"name"`
	} `json:"status"`
	Transfers []struct {
		Token    string     `json:"token"`
		Symbol   string     `json:"symbol"`
		Amount   flexString `json:"amount"`
		USDValue flexFloat  `json:"usdValue"`
	} `json:"transfers"`
}

type lzResponse struct {
	Data []lzMessage `json:"data"`
}

func (l *layerZero) byTx(ctx context.Context, hash string, _ hashKind) ([]Transfer, error) {
	body, err := fetch(ctx, layerZeroAPI+"/messages/tx/"+url.PathEscape(hash))
	if err != nil {
		if absent(err) {
			return nil, nil
		}
		return nil, err
	}
	return parseLayerZero(body)
}

func (l *layerZero) byWallet(ctx context.Context, addr string, limit int) ([]Transfer, error) {
	u := layerZeroAPI + "/messages/wallet/" + url.PathEscape(addr) + "?limit=" + strconv.Itoa(clampLimit(limit, 1, 100))
	body, err := fetch(ctx, u)
	if err != nil {
		if absent(err) {
			return nil, nil
		}
		return nil, err
	}
	return parseLayerZero(body)
}

// parseLayerZero - decode scan messages into transfers
func parseLayerZero(body []byte) ([]Transfer, error) {
	var r lzResponse
	if err := json.Unmarshal(body, &r); err != nil {
		return nil, err
	}
	out := make([]Transfer, 0, len(r.Data))
	for i := range r.Data {
		out = append(out, lzTransfer(&r.Data[i]))
	}
	return out, nil
}

func lzTransfer(m *lzMessage) Transfer {
	var t Transfer
	src, dst := chainByName(m.Pathway.Sender.Chain), chainByName(m.Pathway.Receiver.Chain)
	t.Source.setChain(src)
	t.Dest.setChain(dst)

	t.Source.TxHash = m.Source.Tx.TxHash
	t.Source.Address = m.Source.Tx.From
	t.Source.Timestamp = unixSeconds(int64(m.Source.Tx.BlockTimestamp))
	t.Dest.TxHash = m.Destination.Tx.TxHash
	t.Dest.Timestamp = unixSeconds(int64(m.Destination.Tx.BlockTimestamp))

	if len(m.Transfers) > 0 {
		tr := m.Transfers[0]
		t.Source.Token = tr.Symbol
		t.Source.TokenAddr = tr.Token
		t.Source.Amount = parseFloat(string(tr.Amount))
		t.Source.AmountUSD = float64(tr.USDValue)
	}
	if rcpt, raw, ok := decodeOFTPayload(string(m.Source.Tx.Payload), dst); ok {
		t.Dest.Address = rcpt
		t.Note = "recipient decoded from the omnichain token message"
		if len(m.Transfers) == 0 {
			t.Source.AmountRaw = raw
			t.Note += ", amount is in the token shared decimals"
		}
	}

	if name := m.Pathway.Sender.Name; name != "" && !strings.EqualFold(name, "unknown") {
		t.Protocol = name
	}
	switch strings.ToUpper(m.Status.Name) {
	case "DELIVERED":
		t.Status = StatusCompleted
	case "INFLIGHT", "CONFIRMING", "PAYLOAD_STORED":
		t.Status = StatusPending
	case "FAILED", "BLOCKED", "APPLICATION_BURNED", "APPLICATION_SKIPPED", "UNRESOLVABLE_COMMAND", "MALFORMED_COMMAND":
		t.Status = StatusFailed
	}
	if t.Source.TxHash != "" {
		t.ExplorerURL = "https://layerzeroscan.com/tx/" + url.PathEscape(t.Source.TxHash)
	}
	return t
}

// oftPayloadLen - plain omnichain token send: 32-byte recipient followed by a 64-bit amount
const oftPayloadLen = 40

// nonEVMLayouts - destination names whose 32-byte recipients are not EVM accounts
var nonEVMLayouts = map[string]bool{
	"aptos": true, "sui": true, "ton": true, "starknet": true, "initia": true,
	"movement": true, "near": true, "stellar": true, "bitcoin": true, "xrp": true,
}

// decodeOFTPayload - recover recipient and base amount from a plain token send
// only the fixed 40-byte layout is trusted, composed messages carry application data
func decodeOFTPayload(payload string, dst chainRef) (recipient, amountRaw string, ok bool) {
	if !has0x(payload) || len(payload) != 2+oftPayloadLen*2 {
		return "", "", false
	}
	raw, err := hex.DecodeString(payload[2:])
	if err != nil {
		return "", "", false
	}
	to, amount := raw[:32], raw[32:]
	amountRaw = beUint(amount)

	padded := true
	for _, b := range to[:12] {
		if b != 0 {
			padded = false
			break
		}
	}
	switch {
	case dst.family() == "solana":
		return b58encode(to), amountRaw, true
	case dst.family() == "tron" && padded:
		return tronAddress(to[12:]), amountRaw, true
	case padded && (dst.family() == "evm" || (!dst.known() && !nonEVMLayouts[dst.Key])):
		return "0x" + hex.EncodeToString(to[12:]), amountRaw, true
	}
	return "", "", false
}

// beUint - decimal rendering of a big-endian unsigned integer of up to 8 bytes
func beUint(b []byte) string {
	var v uint64
	for _, c := range b {
		v = v<<8 | uint64(c)
	}
	return strconv.FormatUint(v, 10)
}
