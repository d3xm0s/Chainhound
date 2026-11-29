package bridge

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

const wormholeAPI = "https://api.wormholescan.io/api/v1"

// wormhole - guardian network behind Portal, native token transfers and Mayan
// a hash matches on either side of the operation
type wormhole struct{ base }

func newWormhole() *wormhole {
	return &wormhole{base{
		key: "wormhole", name: "Wormhole", url: "https://wormholescan.io",
		tx:     []hashKind{hashEVM, hashHex64, hashSolana, hashDigest},
		wallet: []addrKind{addrEVM, addrSolana, addrTron, addrBitcoin, addrOther},
	}}
}

// wormholeChains - protocol chain ids, source: the public wormhole SDK chain table
// legacy ids stay listed because historical operations still reference them
var wormholeChains = map[int64]string{
	1: "solana", 2: "ethereum", 3: "Terra Classic", 4: "bsc", 5: "polygon", 6: "avalanche",
	7: "Oasis", 8: "Algorand", 9: "Aurora", 10: "fantom", 11: "Karura", 12: "Acala",
	13: "Klaytn", 14: "celo", 15: "NEAR", 16: "Moonbeam", 18: "Terra", 19: "Injective",
	20: "Osmosis", 21: "Sui", 22: "Aptos", 23: "arbitrum", 24: "optimism", 25: "gnosis",
	26: "Pythnet", 28: "XPLA", 29: "bitcoin", 30: "base", 32: "Sei Cosmos", 34: "scroll",
	35: "mantle", 36: "Blast", 37: "X Layer", 38: "linea", 39: "berachain", 40: "sei",
	44: "unichain", 45: "World Chain", 46: "Ink", 47: "hyperevm", 48: "monad", 50: "Mezo",
	51: "Fogo", 52: "sonic", 53: "Converge", 55: "Plume", 57: "XRPL EVM", 58: "plasma",
	59: "Creditcoin", 60: "Stacks", 63: "Moca", 64: "MegaETH", 66: "xrp", 67: "0G",
	68: "Tempo", 69: "Nexus", 71: "Arc", 72: "Robinhood", 73: "Hydration", 74: "Elysium",
	3104: "Wormchain", 4000: "Cosmos Hub", 4001: "Evmos", 4002: "Kujira", 4003: "Neutron",
	4004: "Celestia", 4005: "Stargaze", 4006: "Seda", 4007: "Dymension", 4008: "Provenance",
	4009: "Noble", 65000: "HyperCore",
}

// wormholeChain - resolve a wormhole chain id, unknown ids keep a neutral label
func wormholeChain(id int64) chainRef {
	if id <= 0 {
		return chainRef{}
	}
	name, ok := wormholeChains[id]
	if !ok {
		return chainRef{Key: "wormhole:" + strconv.FormatInt(id, 10), Name: "Wormhole chain " + strconv.FormatInt(id, 10)}
	}
	if name == strings.ToLower(name) {
		return chainByName(name) // registry key
	}
	return chainRef{Key: "wormhole:" + strconv.FormatInt(id, 10), Name: name}
}

type whSide struct {
	ChainID     flexInt `json:"chainId"`
	Timestamp   string  `json:"timestamp"`
	Transaction struct {
		TxHash string `json:"txHash"`
	} `json:"transaction"`
	From   string `json:"from"`
	To     string `json:"to"`
	Status string `json:"status"`
}

type whOperation struct {
	ID      string `json:"id"`
	Content struct {
		Props struct {
			AppIDs       []string   `json:"appIds"`
			FromChain    flexInt    `json:"fromChain"`
			FromAddress  string     `json:"fromAddress"`
			ToChain      flexInt    `json:"toChain"`
			ToAddress    string     `json:"toAddress"`
			TokenAddress string     `json:"tokenAddress"`
			Amount       flexString `json:"amount"`
		} `json:"standarizedProperties"`
	} `json:"content"`
	SourceChain *whSide `json:"sourceChain"`
	TargetChain *whSide `json:"targetChain"`
	Data        struct {
		Symbol      string     `json:"symbol"`
		TokenAmount flexString `json:"tokenAmount"`
		USDAmount   flexFloat  `json:"usdAmount"`
	} `json:"data"`
}

type whResponse struct {
	Operations []whOperation `json:"operations"`
}

func (w *wormhole) byTx(ctx context.Context, hash string, _ hashKind) ([]Transfer, error) {
	body, err := fetch(ctx, wormholeAPI+"/operations?txHash="+url.QueryEscape(hash))
	if err != nil {
		// the indexer rejects hash formats of chains it does not serve
		if absent(err, http.StatusBadRequest) {
			return nil, nil
		}
		return nil, err
	}
	return parseWormhole(body)
}

func (w *wormhole) byWallet(ctx context.Context, addr string, limit int) ([]Transfer, error) {
	u := wormholeAPI + "/operations?address=" + url.QueryEscape(addr) + "&pageSize=" + strconv.Itoa(clampLimit(limit, 1, 100)) + "&sortOrder=DESC"
	body, err := fetch(ctx, u)
	if err != nil {
		if absent(err, http.StatusBadRequest) {
			return nil, nil
		}
		return nil, err
	}
	return parseWormhole(body)
}

// parseWormhole - decode scan operations into transfers
func parseWormhole(body []byte) ([]Transfer, error) {
	var r whResponse
	if err := json.Unmarshal(body, &r); err != nil {
		return nil, err
	}
	out := make([]Transfer, 0, len(r.Operations))
	for i := range r.Operations {
		if t, ok := whTransfer(&r.Operations[i]); ok {
			out = append(out, t)
		}
	}
	return out, nil
}

func whTransfer(op *whOperation) (Transfer, bool) {
	var t Transfer
	p := &op.Content.Props
	if op.SourceChain == nil {
		return t, false
	}
	t.Source.setChain(wormholeChain(firstID(int64(op.SourceChain.ChainID), int64(p.FromChain))))
	t.Source.TxHash = op.SourceChain.Transaction.TxHash
	t.Source.Address = firstNonEmpty(p.FromAddress, op.SourceChain.From)
	t.Source.Timestamp = parseTime(op.SourceChain.Timestamp)
	t.Source.Token = op.Data.Symbol
	t.Source.TokenAddr = p.TokenAddress
	t.Source.Amount = parseFloat(string(op.Data.TokenAmount))
	t.Source.AmountUSD = float64(op.Data.USDAmount)
	if t.Source.Amount == 0 {
		t.Source.AmountRaw = string(p.Amount)
	}

	dstID := int64(p.ToChain)
	t.Status = StatusPending
	if op.TargetChain != nil {
		dstID = firstID(dstID, int64(op.TargetChain.ChainID))
		t.Dest.TxHash = op.TargetChain.Transaction.TxHash
		t.Dest.Timestamp = parseTime(op.TargetChain.Timestamp)
		switch strings.ToLower(op.TargetChain.Status) {
		case "completed":
			t.Status = StatusCompleted
		case "failed":
			t.Status = StatusFailed
		}
	}
	t.Dest.setChain(wormholeChain(dstID))
	t.Dest.Address = p.ToAddress

	if len(p.AppIDs) > 0 {
		names := make([]string, 0, len(p.AppIDs))
		for _, a := range p.AppIDs {
			names = append(names, titleWords(a))
		}
		t.Protocol = strings.Join(names, " + ")
	}
	if t.Source.TxHash != "" {
		t.ExplorerURL = "https://wormholescan.io/#/tx/" + url.PathEscape(t.Source.TxHash)
	}
	return t, true
}

func firstID(ids ...int64) int64 {
	for _, id := range ids {
		if id > 0 {
			return id
		}
	}
	return 0
}
