package bridge

import (
	"crypto/sha256"
	"math"
	"math/big"
	"strconv"
	"strings"

	"github.com/d3xm0s/chainhound/internal/chainreg"
)

// chainRef - identity of a network: registry key when known, provider naming otherwise
type chainRef struct {
	Key  string
	Name string
}

// nameAliases - spellings bridge indexers use that the registry does not carry
var nameAliases = map[string]string{
	"bera":              "berachain",
	"cronosevm":         "cronos",
	"seievm":            "sei",
	"bnb chain":         "bsc",
	"bnb smart chain":   "bsc",
	"op mainnet":        "optimism",
	"polygon pos":       "polygon",
	"arbitrum one":      "arbitrum",
	"avalanche c-chain": "avalanche",
	"zksync era":        "zksync",
	"xrp ledger":        "xrp",
}

// chainByName - resolve a provider chain name against the registry
func chainByName(raw string) chainRef {
	k := strings.ToLower(strings.TrimSpace(raw))
	if k == "" {
		return chainRef{}
	}
	if a, ok := nameAliases[k]; ok {
		k = a
	}
	if c, ok := chainreg.ByKey(k); ok {
		return chainRef{Key: c.Key, Name: c.Name}
	}
	name := strings.TrimSpace(raw)
	if name == strings.ToLower(name) {
		name = titleWords(name)
	}
	return chainRef{Key: strings.ReplaceAll(k, " ", "-"), Name: name}
}

// evmNames - display names of EVM networks the registry does not describe yet
// taken from the chain tables bridge indexers publish, links are not built for them
var evmNames = map[int64]string{
	50: "XDC", 169: "Manta Pacific", 196: "X Layer", 252: "Fraxtal", 480: "World Chain",
	1088: "Metis", 1101: "Polygon zkEVM", 1135: "Lisk", 1284: "Moonbeam", 1514: "Story",
	1672: "Pharos", 1776: "Injective EVM", 1868: "Soneium", 2337: "Lighter", 2741: "Abstract",
	4217: "Tempo", 4326: "MegaETH", 4663: "Robinhood", 5042: "Arc", 13371: "Immutable zkEVM",
	34443: "Mode", 42170: "Arbitrum Nova", 48900: "Zircuit", 57073: "Ink", 60808: "BOB",
	81457: "Blast", 98866: "Plume", 167000: "Taiko", 7777777: "Zora",
}

// chainByEVM - resolve an EIP-155 chain id, name is the provider label for unknown ids
func chainByEVM(id int64, name string) chainRef {
	if id <= 0 {
		return chainRef{}
	}
	if c, ok := chainreg.ByEVMID(id); ok {
		return chainRef{Key: c.Key, Name: c.Name}
	}
	if name == "" {
		name = evmNames[id]
	}
	if name == "" {
		name = "EVM chain " + strconv.FormatInt(id, 10)
	}
	return chainRef{Key: "evm:" + strconv.FormatInt(id, 10), Name: name}
}

// known - the registry describes this chain
func (c chainRef) known() bool {
	_, ok := chainreg.ByKey(c.Key)
	return ok
}

// family - registry family of the chain, empty when unknown
func (c chainRef) family() string {
	if rc, ok := chainreg.ByKey(c.Key); ok {
		return rc.Family
	}
	return ""
}

// setChain - stamp a leg with a resolved chain
func (l *Leg) setChain(c chainRef) {
	l.Chain, l.ChainName = c.Key, c.Name
}

// finalizeLeg - sanitize provider data and attach registry names and explorer links
func finalizeLeg(l *Leg) {
	l.TxHash = cleanRef(l.TxHash)
	l.Address = cleanRef(l.Address)
	l.TokenAddr = cleanRef(l.TokenAddr)
	l.Token = cleanLabel(l.Token)
	l.Chain = cleanRef(strings.TrimSpace(l.Chain))
	l.ChainName = cleanLabel(l.ChainName)
	l.AmountRaw = rawInt(l.AmountRaw)
	l.Amount = finite(l.Amount)
	l.AmountUSD = finite(l.AmountUSD)
	if l.Timestamp < 0 {
		l.Timestamp = 0
	}
	l.TxURL = cleanURL(l.TxURL)
	l.AddrURL = cleanURL(l.AddrURL)
	if c, ok := chainreg.ByKey(l.Chain); ok && l.Chain != "" {
		l.Chain, l.ChainName = c.Key, c.Name
		// the registry explorer wins on a known network, a provider link only fills the gaps
		if u := chainreg.TxURL(c.Key, l.TxHash); u != "" {
			l.TxURL = u
		}
		if u := chainreg.AddressURL(c.Key, l.Address); u != "" {
			l.AddrURL = u
		}
	}
	if l.ChainName == "" {
		l.ChainName = l.Chain
	}
}

// finite - positive finite number or zero
func finite(f float64) float64 {
	if math.IsNaN(f) || math.IsInf(f, 0) || f < 0 {
		return 0
	}
	return f
}

// evmTxHash - registry form of an EVM transaction hash
func evmTxHash(s string) string {
	s = strings.TrimSpace(s)
	if has0x(s) {
		s = s[2:]
	}
	if len(s) != 64 || !isHex(s) {
		return ""
	}
	return "0x" + strings.ToLower(s)
}

// b58encode - base58 with the bitcoin alphabet
func b58encode(b []byte) string {
	zeros := 0
	for zeros < len(b) && b[zeros] == 0 {
		zeros++
	}
	x := new(big.Int).SetBytes(b)
	base := big.NewInt(58)
	mod := new(big.Int)
	var out []byte
	for x.Sign() > 0 {
		x.DivMod(x, base, mod)
		out = append(out, base58Alphabet[mod.Int64()])
	}
	for i := 0; i < zeros; i++ {
		out = append(out, '1')
	}
	for i, j := 0, len(out)-1; i < j; i, j = i+1, j-1 {
		out[i], out[j] = out[j], out[i]
	}
	return string(out)
}

// tronAddress - base58check form of a 20-byte tron account
func tronAddress(account []byte) string {
	if len(account) != 20 {
		return ""
	}
	payload := append([]byte{0x41}, account...)
	h1 := sha256.Sum256(payload)
	h2 := sha256.Sum256(h1[:])
	return b58encode(append(payload, h2[:4]...))
}

// family - registry family of the chain a leg sits on, empty when unknown
func (l *Leg) family() string {
	return chainRef{Key: l.Chain}.family()
}
