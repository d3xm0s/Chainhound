// Package chainreg is the single registry of supported networks: identifiers,
// native assets, public RPC endpoints, explorer links and pricing keys.
// Every platform module resolves chains through it, so a network is added once.
package chainreg

import (
	"net/url"
	"sort"
	"strings"
)

// Chain families - how addresses and transactions of a network are shaped
const (
	FamilyEVM    = "evm"
	FamilyUTXO   = "utxo"
	FamilySolana = "solana"
	FamilyTron   = "tron"
	FamilyTON    = "ton"
	FamilyXRP    = "xrp"
)

// Chain - static description of one network
type Chain struct {
	Key        string   `json:"key"`              // canonical slug used across the engine
	Name       string   `json:"name"`             // display name
	Family     string   `json:"family"`           // address and transaction model
	EVMID      int64    `json:"evm_id,omitempty"` // EIP-155 chain id, zero outside EVM
	Native     string   `json:"native"`           // native asset symbol
	Decimals   int      `json:"decimals"`         // native asset decimals
	RPC        []string `json:"-"`                // public JSON-RPC endpoints, tried in order
	Blockscout string   `json:"-"`                // keyless Blockscout API base, empty when none answers
	AddrURL    string   `json:"-"`                // explorer address page, %s is the address
	TxLinkURL  string   `json:"-"`                // explorer transaction page, %s is the hash
	Llama      string   `json:"llama,omitempty"`  // DefiLlama chain slug for contract pricing
	Gecko      string   `json:"gecko,omitempty"`  // CoinGecko id of the native asset
	Rank       int      `json:"-"`                // display and probing order, lower goes first
}

// chains - verified registry; RPC endpoints answered eth_chainId at integration time
var chains = []Chain{
	{Key: "ethereum", Name: "Ethereum", Family: FamilyEVM, EVMID: 1, Native: "ETH", Decimals: 18,
		RPC:        []string{"https://ethereum-rpc.publicnode.com", "https://eth.drpc.org", "https://rpc.mevblocker.io"},
		Blockscout: "https://eth.blockscout.com",
		AddrURL:    "https://etherscan.io/address/%s", TxLinkURL: "https://etherscan.io/tx/%s",
		Llama: "ethereum", Gecko: "ethereum", Rank: 1},
	{Key: "bsc", Name: "BNB Smart Chain", Family: FamilyEVM, EVMID: 56, Native: "BNB", Decimals: 18,
		RPC:     []string{"https://bsc-rpc.publicnode.com", "https://bsc-dataseed.bnbchain.org"},
		AddrURL: "https://bscscan.com/address/%s", TxLinkURL: "https://bscscan.com/tx/%s",
		Llama: "bsc", Gecko: "binancecoin", Rank: 2},
	{Key: "base", Name: "Base", Family: FamilyEVM, EVMID: 8453, Native: "ETH", Decimals: 18,
		RPC:     []string{"https://base-rpc.publicnode.com", "https://mainnet.base.org"},
		AddrURL: "https://basescan.org/address/%s", TxLinkURL: "https://basescan.org/tx/%s",
		Llama: "base", Gecko: "ethereum", Rank: 3},
	{Key: "arbitrum", Name: "Arbitrum One", Family: FamilyEVM, EVMID: 42161, Native: "ETH", Decimals: 18,
		RPC:     []string{"https://arbitrum-one-rpc.publicnode.com", "https://arb1.arbitrum.io/rpc"},
		AddrURL: "https://arbiscan.io/address/%s", TxLinkURL: "https://arbiscan.io/tx/%s",
		Llama: "arbitrum", Gecko: "ethereum", Rank: 4},
	{Key: "polygon", Name: "Polygon PoS", Family: FamilyEVM, EVMID: 137, Native: "POL", Decimals: 18,
		RPC:     []string{"https://polygon.publicnode.com", "https://polygon.drpc.org", "https://polygon-bor-rpc.publicnode.com"},
		AddrURL: "https://polygonscan.com/address/%s", TxLinkURL: "https://polygonscan.com/tx/%s",
		Llama: "polygon", Gecko: "polygon-ecosystem-token", Rank: 5},
	{Key: "optimism", Name: "OP Mainnet", Family: FamilyEVM, EVMID: 10, Native: "ETH", Decimals: 18,
		RPC:        []string{"https://optimism-rpc.publicnode.com", "https://mainnet.optimism.io"},
		Blockscout: "https://explorer.optimism.io",
		AddrURL:    "https://optimistic.etherscan.io/address/%s", TxLinkURL: "https://optimistic.etherscan.io/tx/%s",
		Llama: "optimism", Gecko: "ethereum", Rank: 6},
	{Key: "avalanche", Name: "Avalanche C-Chain", Family: FamilyEVM, EVMID: 43114, Native: "AVAX", Decimals: 18,
		RPC:     []string{"https://avalanche-c-chain-rpc.publicnode.com", "https://api.avax.network/ext/bc/C/rpc"},
		AddrURL: "https://snowscan.xyz/address/%s", TxLinkURL: "https://snowscan.xyz/tx/%s",
		Llama: "avax", Gecko: "avalanche-2", Rank: 7},
	{Key: "linea", Name: "Linea", Family: FamilyEVM, EVMID: 59144, Native: "ETH", Decimals: 18,
		RPC:     []string{"https://linea-rpc.publicnode.com", "https://rpc.linea.build"},
		AddrURL: "https://lineascan.build/address/%s", TxLinkURL: "https://lineascan.build/tx/%s",
		Llama: "linea", Gecko: "ethereum", Rank: 8},
	{Key: "zksync", Name: "ZKsync Era", Family: FamilyEVM, EVMID: 324, Native: "ETH", Decimals: 18,
		RPC:     []string{"https://mainnet.era.zksync.io"},
		AddrURL: "https://explorer.zksync.io/address/%s", TxLinkURL: "https://explorer.zksync.io/tx/%s",
		Llama: "era", Gecko: "ethereum", Rank: 9},
	{Key: "scroll", Name: "Scroll", Family: FamilyEVM, EVMID: 534352, Native: "ETH", Decimals: 18,
		RPC:     []string{"https://scroll-rpc.publicnode.com", "https://rpc.scroll.io"},
		AddrURL: "https://scrollscan.com/address/%s", TxLinkURL: "https://scrollscan.com/tx/%s",
		Llama: "scroll", Gecko: "ethereum", Rank: 10},
	{Key: "gnosis", Name: "Gnosis", Family: FamilyEVM, EVMID: 100, Native: "XDAI", Decimals: 18,
		RPC:     []string{"https://gnosis-rpc.publicnode.com", "https://rpc.gnosischain.com"},
		AddrURL: "https://gnosisscan.io/address/%s", TxLinkURL: "https://gnosisscan.io/tx/%s",
		Llama: "xdai", Gecko: "xdai", Rank: 11},
	{Key: "mantle", Name: "Mantle", Family: FamilyEVM, EVMID: 5000, Native: "MNT", Decimals: 18,
		RPC:     []string{"https://mantle-rpc.publicnode.com", "https://rpc.mantle.xyz"},
		AddrURL: "https://mantlescan.xyz/address/%s", TxLinkURL: "https://mantlescan.xyz/tx/%s",
		Llama: "mantle", Gecko: "mantle", Rank: 12},
	{Key: "sonic", Name: "Sonic", Family: FamilyEVM, EVMID: 146, Native: "S", Decimals: 18,
		RPC:     []string{"https://sonic-rpc.publicnode.com", "https://rpc.soniclabs.com"},
		AddrURL: "https://sonicscan.org/address/%s", TxLinkURL: "https://sonicscan.org/tx/%s",
		Llama: "sonic", Gecko: "sonic-3", Rank: 13},
	{Key: "unichain", Name: "Unichain", Family: FamilyEVM, EVMID: 130, Native: "ETH", Decimals: 18,
		RPC:     []string{"https://unichain-rpc.publicnode.com", "https://mainnet.unichain.org"},
		AddrURL: "https://uniscan.xyz/address/%s", TxLinkURL: "https://uniscan.xyz/tx/%s",
		Llama: "unichain", Gecko: "ethereum", Rank: 14},
	{Key: "berachain", Name: "Berachain", Family: FamilyEVM, EVMID: 80094, Native: "BERA", Decimals: 18,
		RPC:     []string{"https://berachain-rpc.publicnode.com", "https://rpc.berachain.com"},
		AddrURL: "https://berascan.com/address/%s", TxLinkURL: "https://berascan.com/tx/%s",
		Llama: "berachain", Gecko: "berachain-bera", Rank: 15},
	{Key: "hyperevm", Name: "HyperEVM", Family: FamilyEVM, EVMID: 999, Native: "HYPE", Decimals: 18,
		RPC:     []string{"https://rpc.hyperliquid.xyz/evm"},
		AddrURL: "https://hyperevmscan.io/address/%s", TxLinkURL: "https://hyperevmscan.io/tx/%s",
		Llama: "hyperliquid", Gecko: "hyperliquid", Rank: 16},
	{Key: "opbnb", Name: "opBNB", Family: FamilyEVM, EVMID: 204, Native: "BNB", Decimals: 18,
		RPC:     []string{"https://opbnb-rpc.publicnode.com", "https://opbnb-mainnet-rpc.bnbchain.org"},
		AddrURL: "https://opbnbscan.com/address/%s", TxLinkURL: "https://opbnbscan.com/tx/%s",
		Llama: "op_bnb", Gecko: "binancecoin", Rank: 17},
	{Key: "celo", Name: "Celo", Family: FamilyEVM, EVMID: 42220, Native: "CELO", Decimals: 18,
		RPC:     []string{"https://forno.celo.org"},
		AddrURL: "https://celoscan.io/address/%s", TxLinkURL: "https://celoscan.io/tx/%s",
		Llama: "celo", Gecko: "celo", Rank: 18},
	{Key: "monad", Name: "Monad", Family: FamilyEVM, EVMID: 143, Native: "MON", Decimals: 18,
		RPC:     []string{"https://rpc.monad.xyz"},
		AddrURL: "https://monadscan.com/address/%s", TxLinkURL: "https://monadscan.com/tx/%s",
		Llama: "monad", Gecko: "monad", Rank: 19},
	{Key: "plasma", Name: "Plasma", Family: FamilyEVM, EVMID: 9745, Native: "XPL", Decimals: 18,
		RPC:     []string{"https://rpc.plasma.to"},
		AddrURL: "https://plasmascan.to/address/%s", TxLinkURL: "https://plasmascan.to/tx/%s",
		Llama: "plasma", Gecko: "plasma", Rank: 20},
	{Key: "cronos", Name: "Cronos", Family: FamilyEVM, EVMID: 25, Native: "CRO", Decimals: 18,
		RPC:     []string{"https://cronos-evm-rpc.publicnode.com", "https://evm.cronos.org"},
		AddrURL: "https://cronoscan.com/address/%s", TxLinkURL: "https://cronoscan.com/tx/%s",
		Llama: "cronos", Gecko: "crypto-com-chain", Rank: 21},
	{Key: "ronin", Name: "Ronin", Family: FamilyEVM, EVMID: 2020, Native: "RON", Decimals: 18,
		RPC:     []string{"https://api.roninchain.com/rpc"},
		AddrURL: "https://app.roninchain.com/address/%s", TxLinkURL: "https://app.roninchain.com/tx/%s",
		Llama: "ronin", Gecko: "ronin", Rank: 22},
	{Key: "fantom", Name: "Fantom Opera", Family: FamilyEVM, EVMID: 250, Native: "FTM", Decimals: 18,
		RPC:     []string{"https://rpcapi.fantom.network"},
		AddrURL: "https://explorer.fantom.network/address/%s", TxLinkURL: "https://explorer.fantom.network/transactions/%s",
		Llama: "fantom", Gecko: "fantom", Rank: 23},
	{Key: "sei", Name: "Sei EVM", Family: FamilyEVM, EVMID: 1329, Native: "SEI", Decimals: 18,
		RPC:     []string{"https://evm-rpc.sei-apis.com"},
		AddrURL: "https://seitrace.com/address/%s?chain=pacific-1", TxLinkURL: "https://seitrace.com/tx/%s?chain=pacific-1",
		Llama: "sei", Gecko: "sei-network", Rank: 24},

	{Key: "bitcoin", Name: "Bitcoin", Family: FamilyUTXO, Native: "BTC", Decimals: 8,
		AddrURL: "https://mempool.space/address/%s", TxLinkURL: "https://mempool.space/tx/%s",
		Gecko: "bitcoin", Rank: 40},
	{Key: "litecoin", Name: "Litecoin", Family: FamilyUTXO, Native: "LTC", Decimals: 8,
		AddrURL: "https://litecoinspace.org/address/%s", TxLinkURL: "https://litecoinspace.org/tx/%s",
		Gecko: "litecoin", Rank: 41},
	{Key: "dogecoin", Name: "Dogecoin", Family: FamilyUTXO, Native: "DOGE", Decimals: 8,
		AddrURL: "https://blockchair.com/dogecoin/address/%s", TxLinkURL: "https://blockchair.com/dogecoin/transaction/%s",
		Gecko: "dogecoin", Rank: 42},
	{Key: "bitcoin-cash", Name: "Bitcoin Cash", Family: FamilyUTXO, Native: "BCH", Decimals: 8,
		AddrURL: "https://blockchair.com/bitcoin-cash/address/%s", TxLinkURL: "https://blockchair.com/bitcoin-cash/transaction/%s",
		Gecko: "bitcoin-cash", Rank: 43},
	{Key: "solana", Name: "Solana", Family: FamilySolana, Native: "SOL", Decimals: 9,
		RPC:     []string{"https://api.mainnet-beta.solana.com", "https://solana-rpc.publicnode.com"},
		AddrURL: "https://solscan.io/account/%s", TxLinkURL: "https://solscan.io/tx/%s",
		Llama: "solana", Gecko: "solana", Rank: 44},
	{Key: "tron", Name: "TRON", Family: FamilyTron, Native: "TRX", Decimals: 6,
		AddrURL: "https://tronscan.org/#/address/%s", TxLinkURL: "https://tronscan.org/#/transaction/%s",
		Llama: "tron", Gecko: "tron", Rank: 45},
	{Key: "ton", Name: "TON", Family: FamilyTON, Native: "TON", Decimals: 9,
		AddrURL: "https://tonviewer.com/%s", TxLinkURL: "https://tonviewer.com/transaction/%s",
		Llama: "ton", Gecko: "the-open-network", Rank: 46},
	{Key: "xrp", Name: "XRP Ledger", Family: FamilyXRP, Native: "XRP", Decimals: 6,
		AddrURL: "https://xrpscan.com/account/%s", TxLinkURL: "https://xrpscan.com/tx/%s",
		Gecko: "ripple", Rank: 47},
}

var (
	byKey = map[string]*Chain{}
	byID  = map[int64]*Chain{}
)

// aliases - names other data sources use for the same networks
var aliases = map[string]string{
	"eth": "ethereum", "mainnet": "ethereum", "ether": "ethereum",
	"bnb": "bsc", "binance": "bsc", "bnbchain": "bsc", "binance-smart-chain": "bsc", "bsc-mainnet": "bsc",
	"matic": "polygon", "polygon-pos": "polygon", "pol": "polygon",
	"arb": "arbitrum", "arbitrum-one": "arbitrum", "arbitrumone": "arbitrum",
	"op": "optimism", "optimism-mainnet": "optimism", "op-mainnet": "optimism",
	"avax": "avalanche", "avalanche-c": "avalanche", "avalanche-c-chain": "avalanche",
	"zksync-era": "zksync", "era": "zksync", "zksyncera": "zksync",
	"xdai": "gnosis", "hyperliquid": "hyperevm", "hyper-evm": "hyperevm",
	"op_bnb": "opbnb", "bera": "berachain", "ftm": "fantom",
	"btc": "bitcoin", "ltc": "litecoin", "doge": "dogecoin", "bch": "bitcoin-cash", "bitcoincash": "bitcoin-cash",
	"sol": "solana", "trx": "tron", "trc20": "tron", "toncoin": "ton", "ripple": "xrp", "xrpl": "xrp",
}

func init() {
	sort.SliceStable(chains, func(i, j int) bool { return chains[i].Rank < chains[j].Rank })
	for i := range chains {
		c := &chains[i]
		byKey[c.Key] = c
		if c.EVMID != 0 {
			byID[c.EVMID] = c
		}
	}
}

// ByKey - look a chain up by its canonical slug or a known alias
func ByKey(key string) (Chain, bool) {
	k := strings.ToLower(strings.TrimSpace(key))
	if c, ok := byKey[k]; ok {
		return *c, true
	}
	if a, ok := aliases[k]; ok {
		return *byKey[a], true
	}
	return Chain{}, false
}

// ByEVMID - look an EVM chain up by its EIP-155 chain id
func ByEVMID(id int64) (Chain, bool) {
	if c, ok := byID[id]; ok {
		return *c, true
	}
	return Chain{}, false
}

// All - every registered chain in display order
func All() []Chain {
	out := make([]Chain, len(chains))
	copy(out, chains)
	return out
}

// EVM - registered EVM chains in probing order
func EVM() []Chain {
	out := make([]Chain, 0, len(chains))
	for _, c := range chains {
		if c.Family == FamilyEVM {
			out = append(out, c)
		}
	}
	return out
}

// Name - display name for a chain key, the key itself when unknown
func Name(key string) string {
	if c, ok := ByKey(key); ok {
		return c.Name
	}
	return key
}

// AddressURL - explorer page for an address, empty when the chain is unknown
// or the value cannot be an address
func AddressURL(key, addr string) string {
	c, ok := ByKey(key)
	segment, fits := linkSegment(addr)
	if !ok || c.AddrURL == "" || !fits {
		return ""
	}
	return strings.Replace(c.AddrURL, "%s", segment, 1)
}

// TxURL - explorer page for a transaction, empty when the chain is unknown or
// the value cannot be a transaction id
func TxURL(key, hash string) string {
	c, ok := ByKey(key)
	segment, fits := linkSegment(hash)
	if !ok || c.TxLinkURL == "" || !fits {
		return ""
	}
	return strings.Replace(c.TxLinkURL, "%s", segment, 1)
}

// linkSegment - an address or a transaction id as one piece of an explorer
// link. The value often arrives from a third party, an indexer or the chain
// itself, so it is never allowed to shape the URL: text that no network uses
// for an identifier gives no link, and everything else is escaped.
func linkSegment(value string) (string, bool) {
	if value == "" || len(value) > 256 {
		return "", false
	}
	for _, r := range value {
		if r <= 0x20 || r >= 0x7f {
			return "", false
		}
	}
	return url.PathEscape(value), true
}
