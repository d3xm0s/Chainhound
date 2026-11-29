package bridge

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// midgard endpoints reachable without credentials
const (
	thorMidgardURL = "https://gateway.liquify.com/chain/thorchain_midgard/v2"
	mayaMidgardURL = "https://midgard.mayachain.info/v2"
)

// midgard - native asset swap networks that share the Midgard indexer: THORChain and Maya
// a hash matches the inbound and the outbound transaction of a swap
type midgard struct {
	base
	api         string
	explorer    string
	bitcoinAPIs []string
}

func newMidgard(key, name, site, api, explorer string) *midgard {
	return &midgard{
		base: base{
			key: key, name: name, url: site,
			tx: []hashKind{hashEVM, hashHex64},
			// base58 covers litecoin and dogecoin legacy addresses as well
			wallet: []addrKind{addrEVM, addrBitcoin, addrTron, addrSolana, addrOther},
		},
		api:         api,
		explorer:    explorer,
		bitcoinAPIs: []string{"https://blockstream.info/api", "https://mempool.space/api"},
	}
}

type mgCoin struct {
	Amount flexString `json:"amount"`
	Asset  string     `json:"asset"`
}

type mgTx struct {
	Address   string   `json:"address"`
	Coins     []mgCoin `json:"coins"`
	TxID      string   `json:"txID"`
	Affiliate bool     `json:"affiliate"`
}

type mgAction struct {
	Date     flexString `json:"date"` // unix nanoseconds
	In       []mgTx     `json:"in"`
	Out      []mgTx     `json:"out"`
	Status   string     `json:"status"`
	Type     string     `json:"type"`
	Metadata struct {
		Swap *struct {
			Memo        string    `json:"memo"`
			InPriceUSD  flexFloat `json:"inPriceUSD"`
			OutPriceUSD flexFloat `json:"outPriceUSD"`
			IsStreaming bool      `json:"isStreamingSwap"`
		} `json:"swap"`
	} `json:"metadata"`
}

type mgResponse struct {
	Actions []mgAction `json:"actions"`
}

func (m *midgard) byTx(ctx context.Context, hash string, _ hashKind) ([]Transfer, error) {
	// the indexer stores bare hex and rejects the 0x prefix
	body, err := fetch(ctx, m.api+"/actions?txid="+url.QueryEscape(bareHex(hash)))
	if err != nil {
		if absent(err) {
			return nil, nil
		}
		return nil, err
	}
	return m.parse(ctx, body, hash)
}

func (m *midgard) byWallet(ctx context.Context, addr string, limit int) ([]Transfer, error) {
	u := m.api + "/actions?address=" + url.QueryEscape(addr) + "&limit=" + strconv.Itoa(clampLimit(limit, 1, 50))
	body, err := fetch(ctx, u)
	if err != nil {
		// the indexer answers 400 for address formats of chains it does not serve
		if absent(err, http.StatusBadRequest) {
			return nil, nil
		}
		return nil, err
	}
	return m.parse(ctx, body, "")
}

// parse enriches eligible THORChain transfers within a shared budget for the lookup.
func (m *midgard) parse(ctx context.Context, body []byte, queryHash string) ([]Transfer, error) {
	if m.key != "thorchain" {
		return parseMidgard(body, m.key, m.name, m.explorer)
	}
	proofCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	attempts := 0
	enrich := func(a *mgAction, t *Transfer) {
		if attempts >= 4 || proofCtx.Err() != nil {
			return
		}
		if queryHash != "" && !sameHash(queryHash, t.Source.TxHash) && !sameHash(queryHash, t.Dest.TxHash) {
			return
		}
		if recipient := bitcoinSwapRecipient(a, t); recipient != "" {
			attempts++
			m.verifyBitcoinPayout(proofCtx, a, t, recipient)
		}
	}
	return decodeMidgard(body, chainRef{Key: m.key, Name: m.name}, m.explorer, enrich)
}

func parseMidgard(body []byte, key, name, explorer string) ([]Transfer, error) {
	return decodeMidgard(body, chainRef{Key: key, Name: name}, explorer, nil)
}

func decodeMidgard(body []byte, home chainRef, explorer string, enrich func(*mgAction, *Transfer)) ([]Transfer, error) {
	var r mgResponse
	if err := json.Unmarshal(body, &r); err != nil {
		return nil, err
	}
	out := make([]Transfer, 0, len(r.Actions))
	for i := range r.Actions {
		a := &r.Actions[i]
		if (a.Type != "swap" && a.Type != "refund") || len(a.In) == 0 {
			continue
		}
		var t Transfer
		in := &a.In[0]
		mgLeg(&t.Source, in, home)
		t.Source.Timestamp = unixSeconds(parseInt(string(a.Date)))
		if o := mgPayout(a.Out); o != nil {
			mgLeg(&t.Dest, o, home)
		}
		if sw := a.Metadata.Swap; sw != nil {
			t.Source.AmountUSD = t.Source.Amount * float64(sw.InPriceUSD)
			t.Dest.AmountUSD = t.Dest.Amount * float64(sw.OutPriceUSD)
			if sw.IsStreaming {
				t.Protocol = "Streaming swap"
			}
		}
		switch {
		case a.Type == "refund":
			t.Status = StatusRefunded
		case a.Status == "success":
			t.Status = StatusCompleted
		case a.Status == "pending":
			t.Status = StatusPending
		}
		if in.TxID != "" && isHex(in.TxID) {
			t.ExplorerURL = explorer + strings.ToUpper(in.TxID)
		}
		if enrich != nil {
			enrich(a, &t)
		}
		out = append(out, t)
	}
	return out, nil
}

// mgPayout - the outbound that pays the swapper: affiliate cuts are skipped,
// an outbound with an external transaction is preferred over internal bookkeeping
func mgPayout(outs []mgTx) *mgTx {
	var pick *mgTx
	for i := range outs {
		o := &outs[i]
		if o.Affiliate {
			continue
		}
		if o.TxID != "" {
			return o
		}
		if pick == nil {
			pick = o
		}
	}
	return pick
}

// mgLeg - fill one side from a Midgard transaction, amounts carry eight decimals
func mgLeg(l *Leg, tx *mgTx, home chainRef) {
	l.Address = tx.Address
	asset := ""
	if len(tx.Coins) > 0 {
		asset = tx.Coins[0].Asset
		l.AmountRaw = string(tx.Coins[0].Amount)
	}
	chain, symbol, contract, native := splitAsset(asset)
	l.Token = symbol
	l.TokenAddr = contract
	l.Amount = scale(l.AmountRaw, mgDecimals(asset))

	ref := mgChain(chain)
	if !native || ref.Key == "" {
		// trade, synthetic and secured assets never leave the network ledger
		ref = home
	}
	l.setChain(ref)
	switch {
	case tx.TxID == "" || !isHex(tx.TxID):
	case ref.family() == "evm":
		l.TxHash = "0x" + strings.ToLower(tx.TxID)
	case ref.Key == home.Key || ref.Key == "cosmos":
		l.TxHash = strings.ToUpper(tx.TxID)
	default:
		l.TxHash = strings.ToLower(tx.TxID)
	}
}

// mgDecimals - ledger precision: eight decimals everywhere, ten for Maya CACAO
func mgDecimals(asset string) int {
	if strings.EqualFold(asset, "MAYA.CACAO") {
		return 10
	}
	return 8
}

// splitAsset - parse CHAIN.SYMBOL-CONTRACT notation
// the dot marks a native layer one asset, other separators mark ledger representations
func splitAsset(asset string) (chain, symbol, contract string, native bool) {
	i := strings.IndexAny(asset, ".~/")
	if i < 0 {
		// secured assets use a dash between chain and symbol
		i = strings.IndexByte(asset, '-')
		if i < 0 {
			return "", asset, "", false
		}
	}
	chain, rest := asset[:i], asset[i+1:]
	native = asset[i] == '.'
	symbol = rest
	if j := strings.IndexByte(rest, '-'); j >= 0 {
		symbol, contract = rest[:j], rest[j+1:]
	}
	// contracts are upper cased by the ledger: hex survives that, base58 does not
	if len(contract) == 42 && has0x(contract) && isHex(contract[2:]) {
		contract = "0x" + strings.ToLower(contract[2:])
	} else {
		contract = ""
	}
	return chain, symbol, contract, native
}

// mgChains - ledger chain prefixes
var mgChains = map[string]string{
	"BTC": "bitcoin", "ETH": "ethereum", "BSC": "bsc", "AVAX": "avalanche", "BASE": "base",
	"ARB": "arbitrum", "LTC": "litecoin", "DOGE": "dogecoin", "BCH": "bitcoin-cash",
	"XRP": "xrp", "TRON": "tron", "SOL": "solana",
}

// mgForeign - prefixes of networks the registry does not describe
var mgForeign = map[string]chainRef{
	"GAIA": {Key: "cosmos", Name: "Cosmos Hub"},
	"THOR": {Key: "thorchain", Name: "THORChain"},
	"MAYA": {Key: "maya", Name: "Maya Protocol"},
	"KUJI": {Key: "kujira", Name: "Kujira"},
	"DASH": {Key: "dash", Name: "Dash"},
	"ZEC":  {Key: "zcash", Name: "Zcash"},
	"XRD":  {Key: "radix", Name: "Radix"},
}

func mgChain(prefix string) chainRef {
	p := strings.ToUpper(prefix)
	if key, ok := mgChains[p]; ok {
		return chainByName(key)
	}
	if ref, ok := mgForeign[p]; ok {
		return ref
	}
	if p == "" {
		return chainRef{}
	}
	return chainRef{Key: strings.ToLower(p), Name: p}
}
