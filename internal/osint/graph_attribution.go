package osint

import (
	"maps"
	"strings"
)

// GraphAttribution describes the role of one address on one network. SourceURL
// identifies the published evidence. A missing record means the role is unknown.
type GraphAttribution struct {
	Kind         string `json:"kind"`
	Name         string `json:"name"`
	Source       string `json:"source"`
	SourceURL    string `json:"source_url"`
	RiskCategory string `json:"risk_category,omitempty"`
}

// EthereumIntermediary returns a known shared intermediary excluded by the connection search.
func EthereumIntermediary(address string) (GraphAttribution, bool) {
	fact, ok := ethereumIntermediaries[labelAddress(address)]
	return fact, ok
}

var ethereumIntermediaries = map[string]GraphAttribution{
	"0x7a250d5630b4cf539739df2c5dacb4c659f2488d": {Kind: "contract", Name: "Uniswap V2 Router02", Source: "Uniswap", SourceURL: "https://developers.uniswap.org/docs/protocols/v2/deployments"},
	"0xb4e16d0168e52d35cacd2c6185b44281ec28c9dc": {Kind: "contract", Name: "Uniswap V2 USDC/WETH", Source: "Uniswap", SourceURL: "https://app.uniswap.org/explore/pools/ethereum/0xb4e16d0168e52d35cacd2c6185b44281ec28c9dc"},
	"0x1231deb6f5749ef6ce6943a275a1d3e7486f4eae": {Kind: "contract", Name: "LI.FI Diamond", Source: "LI.FI", SourceURL: "https://github.com/lifinance/contracts/blob/main/deployments/mainnet.json"},
	"0x59e16fccd424cc24e280be16e11bcd56fb0ce547": {Kind: "contract", Name: "ENS ETH Registrar Controller", Source: "ENS", SourceURL: "https://docs.ens.domains/learn/deployments/"},
	"0xa397a8c2086c554b531c02e29f3291c9704b00c7": {Kind: "contract", Name: "Compound MainnetBulker", Source: "Etherscan", SourceURL: "https://etherscan.io/address/0xa397a8c2086c554b531c02e29f3291c9704b00c7"},
	"0x5c7bcd6e7de5423a257d81b442095a1a6ced35c5": {Kind: "contract", Name: "Across SpokePool", Source: "Across Protocol", SourceURL: "https://github.com/across-protocol/contracts/blob/master/broadcast/deployed-addresses.json"},
	"0x2cff890f0378a11913b6129b2e97417a2c302680": {Kind: "service", Name: "NEAR Intents Treasury", Source: "NEAR Intents", SourceURL: "https://github.com/defuse-protocol/gitbook-docs/blob/main/treasury-addresses.md"},
	"0x2fc617e933a52713247ce25730f6695920b3befe": {Kind: "service", Name: "Layerswap 1", Source: "Etherscan", SourceURL: "https://etherscan.io/address/0x2fc617e933a52713247ce25730f6695920b3befe"},
}

var graphAttributions = buildGraphAttributions()

func buildGraphAttributions() map[string]map[string]GraphAttribution {
	catalog := make(map[string]map[string]GraphAttribution)
	add := func(network string, evidence GraphAttribution, addresses ...string) {
		if catalog[network] == nil {
			catalog[network] = make(map[string]GraphAttribution)
		}
		for _, address := range addresses {
			catalog[network][labelAddress(address)] = evidence
		}
	}
	binance := GraphAttribution{
		Kind: "exchange", Name: "Binance", Source: "Binance",
		SourceURL: "https://www.binance.com/en/blog/community/2895840147147652626",
	}
	add("ethereum", binance,
		"0xbe0eb53f46cd790cd13851d5eff43d12404d33e8", "0xf977814e90da44bfa03b6295a0616a897441acec",
		"0x5a52e96bacdabb82fd05763e25335261b270efcb", "0x28c6c06298d514db089934071355e5743bf21d60",
		"0x9696f59e4d72e237be84ffd425dcad154bf96976", "0x21a31ee1afc51d94c2efccaa2092ad1028285549",
		"0xdfd5293d8e347dfe59e90efd55b2956a1343963d", "0x56eddb7aa87536c09ccc2793473599fd21a8b17f",
		"0x4976a4a02f38326660d17bf34b431dc6e2eb2327", "0xa344c7ada83113b3b56941f6e85bf2eb425949f3",
		"0x47ac0fb4f2d84898e4d9e7b4dab3c24507a6d503",
	)
	add("bitcoin", binance, "34xp4vRoCGJym3xR7yCVPFHoCNxv4Twseo", "3LYJfcfHPXYJreMsASk2jkn69LWEYKzexb",
		"3M219KR5vEneNb47ewrPfWyb5jQ2DjxRP6", "bc1qm34lsc65zpw79lxes69zkqmk6ee3ewf0j77s3h")
	add("bsc", binance, "0xf977814e90da44bfa03b6295a0616a897441acec", "0xbe0eb53f46cd790cd13851d5eff43d12404d33e8",
		"0x5a52e96bacdabb82fd05763e25335261b270efcb", "0x3c783c21a0383057d128bae431894a5c19f9cf06",
		"0xdccf3b77da55107280bd850ea519df3705d1a75a", "0x8894e0a0c962cb723c1976a4421c95949be2d4e3")
	add("tron", binance, "TNXoiAJ3dct8Fjg4M9fkLFh9S2v9TXc32G", "TV6MuMXfmLbBqPZvBHdwFsDnQeVfnmiuSi",
		"TJDENsfBJs4RFETt1X1W8wMDc8M5XnJhCe", "TAzsQ9Gx8eqFNFSKbeXrbi45CuVPHzA8wr",
		"TQrY8tryqsYVCYS3MFbtffiPp2ccyn4STm", "TYASr5UV6HEcXatwdFQfmLVUqQQQMUxHLS")

	// For the remaining Ethereum exchange entries, Etherscan publishes a
	// public name tag on the exact address page. Keep issuer disclosures first.
	for address, label := range labels {
		if !strings.HasPrefix(address, "0x") || label.Category != "exchange" {
			continue
		}
		if _, hasDisclosure := catalog["ethereum"][address]; !hasDisclosure {
			add("ethereum", GraphAttribution{Kind: "exchange", Name: label.Name, Source: "Etherscan",
				SourceURL: "https://etherscan.io/address/" + address}, address)
		}
	}

	const mevBot = "0x000000000035b5e5ad9019092c665357240f594e"
	add("ethereum", GraphAttribution{Kind: "bot", Name: "MEV Bot", Source: "Etherscan",
		SourceURL: "https://etherscan.io/address/" + mevBot}, mevBot)
	add("bitcoin", GraphAttribution{Kind: "person", Name: "Greg Walker", Source: "Learn Me a Bitcoin",
		SourceURL: "https://learnmeabitcoin.com/about/"}, "3Beer3irc1vgs76ENA4coqsEQpGZeM5CTd")
	add("bitcoin", GraphAttribution{Kind: "wallet", Name: "Bitfinex hack seizure wallet (2022)", Source: "Arkham",
		SourceURL: "https://arkm.com/announcements/the-us-government-is-now-an-entity-on-arkham"},
		"bc1qazcm763858nkj2dj986etajv6wquslv8uxwczt")
	add("ethereum", GraphAttribution{Kind: "attacker", Name: "Lazarus Group", Source: "U.S. Treasury / OFAC",
		SourceURL: "https://ofac.treasury.gov/recent-actions/20220422", RiskCategory: "sanctioned"},
		"0x098b716b8aaf21512996dc57eb0615e2383e2f96", "0xa0e1c89ef1a489c9c7de96311ed5ce5d32c20e4b",
		"0x3cffd56b47b7b41c56258d9c7731abadc360e073", "0x53b6936513e738f44fb50d2b9476730c0ab3bfc1")

	for address, fact := range ethereumIntermediaries {
		add("ethereum", fact, address)
	}
	for network, manifest := range map[string]string{
		"base": "base", "bsc": "bsc",
		"arbitrum": "arbitrum", "optimism": "optimism", "polygon": "polygon",
	} {
		add(network, GraphAttribution{Kind: "contract", Name: "LI.FI Diamond", Source: "LI.FI",
			SourceURL: "https://github.com/lifinance/contracts/blob/main/deployments/" + manifest + ".json"},
			"0x1231deb6f5749ef6ce6943a275a1d3e7486f4eae")
	}
	for network, address := range map[string]string{
		"ethereum": "0xa0b86991c6218b36c1d19d4a2e9eb0ce3606eb48", "polygon": "0x3c499c542cef5e3811e1192ce70d8cc03d5c3359",
		"base": "0x833589fcd6edb6e08f4c7c32d4f71b54bda02913", "arbitrum": "0xaf88d065e77c8cc2239327c5edb3a432268e5831",
		"optimism": "0x0b2c639c533813f4aa9d7837caf62653d097ff85",
	} {
		add(network, GraphAttribution{Kind: "contract", Name: "USDC", Source: "Circle",
			SourceURL: "https://developers.circle.com/stablecoins/usdc-contract-addresses"}, address)
	}
	tether := GraphAttribution{Kind: "contract", Name: "Tether USD", Source: "Tether",
		SourceURL: "https://tether.to/en/supported-protocols/"}
	add("tron", tether, "TR7NHqjeKQxGTCi8q8ZY4pL8otSzgjLj6t")
	add("ethereum", tether, "0xdac17f958d2ee523a2206206994597c13d831ec7")
	add("ethereum", GraphAttribution{Kind: "contract", Name: "Compound cBAT", Source: "Compound",
		SourceURL: "https://docs.compound.finance/v2/"}, "0x6c8c6b02e7b2be14d4fa6022dfd6d75921d90e4e")

	const tornadoDocs = "https://github.com/tornadocash-community/docs/blob/en/general/tornado-cash-smart-contracts.md"
	for address, label := range ethereumTornadoLabels {
		evidence := GraphAttribution{Kind: "contract", Name: label.Name, Source: "Tornado Cash", SourceURL: tornadoDocs}
		switch address {
		case "0x8589427373d6d84e98730d7795d8f6f8731fda16":
			evidence.Kind = "service"
			evidence.Source, evidence.SourceURL = "Etherscan", "https://etherscan.io/address/"+address
		case "0x722122df12d4e14e13ac3b6895a86e84145b6967":
			evidence.Source, evidence.SourceURL = "Etherscan", "https://etherscan.io/address/"+address
		}
		if label.Category == "mixer" {
			evidence.RiskCategory = label.Category
		}
		add("ethereum", evidence, address)
	}
	return catalog
}

// GraphAttributionOnChain requires a concrete network. EVM addresses may have
// different contracts or owners at identical addresses on different networks.
func GraphAttributionOnChain(address, network string) (GraphAttribution, bool) {
	fact, ok := graphAttributions[network][labelAddress(address)]
	return fact, ok
}

// GraphAttributionCatalog returns a snapshot for offline graph rendering.
func GraphAttributionCatalog() map[string]map[string]GraphAttribution {
	result := make(map[string]map[string]GraphAttribution, len(graphAttributions))
	for network, entries := range graphAttributions {
		result[network] = maps.Clone(entries)
	}
	return result
}
