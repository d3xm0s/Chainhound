package osint

import "strings"

// Label - known attribution for an address
type Label struct {
	Name     string `json:"name"`
	Category string `json:"category"` // mixer, sanctioned, exchange, exploit, service
}

// Ethereum entries follow https://docs.tornadocash.eth.limo/general/deployments.html.
var ethereumTornadoLabels = map[string]Label{
	"0x12d66f87a04a9e220743712ce6d9bb1b5616b8fc": {"Tornado Cash 0.1 ETH", "mixer"},
	"0x47ce0c6ed5b0ce3d3a51fdb1c52dc66a7c3c2936": {"Tornado Cash 1 ETH", "mixer"},
	"0x910cbd523d972eb0a6f4cae4618ad62622b39dbf": {"Tornado Cash 10 ETH", "mixer"},
	"0xa160cdab225685da1d56aa342ad8841c3b53f291": {"Tornado Cash 100 ETH", "mixer"},
	"0xd4b88df4d29f5cedd6857912842cff3b20c8cfa3": {"Tornado Cash 100 DAI", "mixer"},
	"0xfd8610d20aa15b7b2e3be39b396a1bc3516c7144": {"Tornado Cash 1000 DAI", "mixer"},
	"0x07687e702b410fa43f4cb4af7fa097918ffd2730": {"Tornado Cash 10000 DAI", "mixer"},
	"0x23773e65ed146a459791799d01336db287f25334": {"Tornado Cash 100000 DAI", "mixer"},
	"0x722122df12d4e14e13ac3b6895a86e84145b6967": {"Tornado Cash Proxy", "mixer"},
	"0xd90e2f925da726b50c4ed8d0fb90ad053324f31b": {"Tornado Cash Router", "mixer"},
	"0xca0840578f57fe71599d29375e16783424023357": {"Tornado Cash Nova L1 Deposit Helper", "service"},
	"0x3f615ba21bc6cc5d4a6d798c5950cc5c42937fbd": {"Tornado Cash Nova L1 Withdrawal Helper", "service"},
	// https://etherscan.io/address/0x8589427373d6d84e98730d7795d8f6f8731fda16
	"0x8589427373d6d84e98730d7795d8f6f8731fda16": {"Tornado Cash Donation Address", "service"},
}

// labels - built-in attribution database
// sources: OFAC SDN list, public exploit post-mortems, exchange wallet disclosures
var labels = map[string]Label{
	// sanctioned exploiters - OFAC SDN
	"0x098b716b8aaf21512996dc57eb0615e2383e2f96": {"Ronin Exploiter (Lazarus Group)", "sanctioned"},
	"0x53b6936513e738f44fb50d2b9476730c0ab3bfc1": {"Ronin Exploiter 2 (Lazarus Group)", "sanctioned"},
	"0xa0e1c89ef1a489c9c7de96311ed5ce5d32c20e4b": {"Harmony Exploiter (Lazarus Group)", "sanctioned"},
	"0x3cffd56b47b7b41c56258d9c7731abadc360e073": {"Lazarus Group (OFAC)", "sanctioned"},
	// mixers and privacy services
	"0x8041e0a56f4b3b9d8d1a1c48a9a68dbfed34c85e": {"eXch (mixer)", "mixer"},
	// major exchange hot wallets - attribution helps end traces at CEX deposits
	"0x3f5ce5fbfe3e9af3971dd833d26ba9b5c936f0be": {"Binance 1", "exchange"},
	"0xd551234ae421e3bcba99a0da6d736074f22192ff": {"Binance 2", "exchange"},
	"0x564286362092d8e7936f0549571a803b203aaced": {"Binance 3", "exchange"},
	"0x0681d8db095565fe8a346fa0277bffde9c0edbbf": {"Binance 4", "exchange"},
	"0xbe0eb53f46cd790cd13851d5eff43d12404d33e8": {"Binance: Cold Wallet 7", "exchange"},
	"0xa9d1e08c7793af67e9d92fe308d5697fb81d3e43": {"Coinbase 10", "exchange"},
	"0x503828976d22510aad0201ac7ec88293211d23da": {"Coinbase 12", "exchange"},
	"0xddfabcdc4d8ffc6d5beaf154f18b778f892a0740": {"Coinbase 23", "exchange"},
	"0x2910543af39aba0cd09dbb2d50200b3e800a63d2": {"Kraken 1", "exchange"},
	"0x0a869d79a7052c7f1b55a8ebabbea3420f0d1e13": {"Kraken 2", "exchange"},
	"0x6cc5f688a315f3dc28a7781717a9a798a59fda7b": {"OKX 1", "exchange"},
	"0x236f9f97e0e62388479bf9e5ba4889e46b0273c3": {"OKX 2", "exchange"},
	"0xe3031c1bfaa7825813c562cbdcc69d96fcad2087": {"Gopax: WBTC Merchant Deposit Address", "exchange"},
	"0xf89d7b9c864f589bbf53a82105107622b35eaa40": {"Bybit: Hot Wallet", "exchange"},
	"0x2faf487a4414fe77e2327f0bf4ae2a264a776ad2": {"FTX (collapsed)", "exchange"},
	"0xc098b2a3aa256d2140208c3de6543aaef5cd3a94": {"FTX 2 (collapsed)", "exchange"},
	"0x2b5634c42055806a59e9107ed44d43c426e58258": {"KuCoin 1", "exchange"},
	"0x689c56aef474df92d44a1b70850f808488f9769c": {"KuCoin 2", "exchange"},
	"0x0d0707963952f2fba59dd06f2b425ace40b492fe": {"Gate Deposit", "exchange"},
	"0x75e89d5979e4f6fba9f97c104c2f0afb3f1dcb88": {"MEXC 1", "exchange"},
	"0x6748f50f686bfbca6fe8ad62b22228b87f31ff2b": {"HTX 12", "exchange"},
	"0x6262998ced04146fa42253a5c0af90ca02dfd2a3": {"Crypto.com 1", "exchange"},
	"0x1c4b70a3968436b9a0a9cf5205c787eb81bb558c": {"Gate Deposit", "exchange"},
	"0x6c8c6b02e7b2be14d4fa6022dfd6d75921d90e4e": {"Compound cBAT", "service"},
	"0x28c6c06298d514db089934071355e5743bf21d60": {"Binance 14", "exchange"},
	"0x21a31ee1afc51d94c2efccaa2092ad1028285549": {"Binance 15", "exchange"},
	"0xdfd5293d8e347dfe59e90efd55b2956a1343963d": {"Binance 16", "exchange"},
	"0x56eddb7aa87536c09ccc2793473599fd21a8b17f": {"Binance 17", "exchange"},
	// bitcoin attribution
	"1A1zP1eP5QGefi2DMPTfTL5SLmv7DivfNa":         {"Satoshi Nakamoto (Genesis)", "service"},
	"bc1qm34lsc65zpw79lxes69zkqmk6ee3ewf0j77s3h": {"Binance Cold Wallet", "exchange"},
	"34xp4vRoCGJym3xR7yCVPFHoCNxv4Twseo":         {"Binance Cold Wallet 2", "exchange"},
	"bc1qazcm763858nkj2dj986etajv6wquslv8uxwczt": {"Bitfinex hack seizure wallet (2022)", "service"},
	// tron attribution
	// "tpyagdgmydjqtrgfatngueyqvsxwu8bhzz" reserved for tron exchange wallets
	"TR7NHqjeKQxGTCi8q8ZY4pL8otSzgjLj6t": {"Tether USDT Contract (Tron)", "service"},
}

// Lookup preserves Base58 case and accepts uniformly cased Bitcoin Bech32.
func Lookup(addr string) (Label, bool) {
	return LookupOnChain(addr, "")
}

func labelAddress(addr string) string {
	addr = strings.TrimSpace(addr)
	if strings.HasPrefix(addr, "0x") || strings.HasPrefix(addr, "0X") ||
		(strings.HasPrefix(addr, "BC1") && strings.ToUpper(addr) == addr) {
		return strings.ToLower(addr)
	}
	return addr
}

// LookupOnChain preserves unscoped legacy lookups while confining each published
// label to its network when the caller supplies one.
func LookupOnChain(addr, chain string) (Label, bool) {
	addr = labelAddress(addr)
	switch {
	case chain == "":
	case strings.HasPrefix(addr, "0x"):
		if chain != "ethereum" && chain != "evm" {
			return Label{}, false
		}
	case strings.HasPrefix(addr, "T"):
		if chain != "tron" {
			return Label{}, false
		}
	case chain != "bitcoin":
		return Label{}, false
	}
	if label, ok := ethereumTornadoLabels[addr]; ok {
		return label, true
	}
	label, ok := labels[addr]
	return label, ok
}

// CategoryColor - UI hint for graph rendering
func CategoryColor(category string) string {
	switch category {
	case "mixer":
		return "#ff6b35"
	case "sanctioned", "exploit":
		return "#ff3355"
	case "exchange":
		return "#35d0ff"
	case "service":
		return "#9dff35"
	}
	return "#c8c8d0"
}
