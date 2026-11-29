package evmx

// Asset - a token the presence scan reads on every pass
type Asset struct {
	Symbol   string // display ticker, bridged variants keep their suffix
	Address  string // contract, lowercase
	Decimals int
	Wrapped  bool // wrapped native asset: Deposit and Withdrawal logs are wrap and unwrap
}

// tracked - stablecoins and wrapped majors per chain. Every entry answered
// symbol() and decimals() on its chain when the table was built; the live
// test suite repeats that check.
var tracked = map[string][]Asset{
	"ethereum": {
		{"USDT", "0xdac17f958d2ee523a2206206994597c13d831ec7", 6, false},
		{"USDC", "0xa0b86991c6218b36c1d19d4a2e9eb0ce3606eb48", 6, false},
		{"DAI", "0x6b175474e89094c44da98b954eedeac495271d0f", 18, false},
		{"USDS", "0xdc035d45d973e3ec169d2276ddab16f1e407384f", 18, false},
		{"USDe", "0x4c9edd5852cd905f086c759e8383e09bff1e68b3", 18, false},
		{"FDUSD", "0xc5f0f7b66764f6ec8c8dff7ba683102295e16409", 18, false},
		{"WETH", "0xc02aaa39b223fe8d0a0e5c4f27ead9083c756cc2", 18, true},
		{"stETH", "0xae7ab96520de3a18e5e111b5eaab095312d7fe84", 18, false},
		{"WBTC", "0x2260fac5e5542a773aa44fbcfedf7c193bc2c599", 8, false},
		{"cbBTC", "0xcbb7c0000ab88b473b1f5afd9ef808440eed33bf", 8, false},
	},
	"bsc": {
		{"USDT", "0x55d398326f99059ff775485246999027b3197955", 18, false},
		{"USDC", "0x8ac76a51cc950d9822d68b83fe1ad97b32cd580d", 18, false},
		{"DAI", "0x1af3f329e8be154074d8769d1ffa4ee058b1dbc3", 18, false},
		{"FDUSD", "0xc5f0f7b66764f6ec8c8dff7ba683102295e16409", 18, false},
		{"BUSD", "0xe9e7cea3dedca5984780bafc599bd69add087d56", 18, false},
		{"USD1", "0x8d0d000ee44948fc98c9b98a4fa4921476f08b0d", 18, false},
		{"WBNB", "0xbb4cdb9cbd36b01bd1cbaebf2de08d9173bc095c", 18, true},
		{"ETH", "0x2170ed0880ac9a755fd29b2688956bd959f933f8", 18, false},
		{"BTCB", "0x7130d2a12b9bcbfae4f2634d864a1ee1ce3ead9c", 18, false},
	},
	"base": {
		{"USDC", "0x833589fcd6edb6e08f4c7c32d4f71b54bda02913", 6, false},
		{"USDbC", "0xd9aaec86b65d86f6a7b5b1b0c42ffa531710b6ca", 6, false},
		{"USDT", "0xfde4c96c8593536e31f229ea8f37b2ada2699bb2", 6, false},
		{"DAI", "0x50c5725949a6f0c72e6c4a641f24049a917db0cb", 18, false},
		{"WETH", "0x4200000000000000000000000000000000000006", 18, true},
		{"cbBTC", "0xcbb7c0000ab88b473b1f5afd9ef808440eed33bf", 8, false},
	},
	"arbitrum": {
		{"USDT0", "0xfd086bc7cd5c481dcc9c85ebe478a1c0b69fcbb9", 6, false},
		{"USDC", "0xaf88d065e77c8cc2239327c5edb3a432268e5831", 6, false},
		{"USDC.e", "0xff970a61a04b1ca14834a43f5de4533ebddb5cc8", 6, false},
		{"DAI", "0xda10009cbd5d07dd0cecc66161fc93d7c9000da1", 18, false},
		{"WETH", "0x82af49447d8a07e3bd95bd0d56f35241523fbab1", 18, true},
		{"WBTC", "0x2f2a2543b76a4166549f7aab2e75bef0aefc5b0f", 8, false},
	},
	"polygon": {
		{"USDT0", "0xc2132d05d31c914a87c6611c10748aeb04b58e8f", 6, false},
		{"USDC", "0x3c499c542cef5e3811e1192ce70d8cc03d5c3359", 6, false},
		{"USDC.e", "0x2791bca1f2de4661ed88a30c99a7a9449aa84174", 6, false},
		{"DAI", "0x8f3cf7ad23cd3cadbd9735aff958023239c6a063", 18, false},
		{"WPOL", "0x0d500b1d8e8ef31e21c99d1db9a6444d3adf1270", 18, true},
		{"WETH", "0x7ceb23fd6bc0add59e62ac25578270cff1b9f619", 18, false},
		{"WBTC", "0x1bfd67037b42cf73acf2047067bd4f2c47d9bfd6", 8, false},
	},
	"optimism": {
		{"USDT", "0x94b008aa00579c1307b0ef2c499ad98a8ce58e58", 6, false},
		{"USDC", "0x0b2c639c533813f4aa9d7837caf62653d097ff85", 6, false},
		{"USDC.e", "0x7f5c764cbc14f9669b88837ca1490cca17c31607", 6, false},
		{"DAI", "0xda10009cbd5d07dd0cecc66161fc93d7c9000da1", 18, false},
		{"WETH", "0x4200000000000000000000000000000000000006", 18, true},
		{"WBTC", "0x68f180fcce6836688e9084f035309e29bf0a2095", 8, false},
	},
	"avalanche": {
		{"USDT", "0x9702230a8ea53601f5cd2dc00fdbc13d4df4a8c7", 6, false},
		{"USDC", "0xb97ef9ef8734c71904d8002f8b6bc66dd9c48a6e", 6, false},
		{"USDT.e", "0xc7198437980c041c805a1edcba50c1ce5db95118", 6, false},
		{"USDC.e", "0xa7d7079b0fead91f3e65f86e8915cb59c1a4c664", 6, false},
		{"DAI.e", "0xd586e7f844cea2f87f50152665bcbc2c279d8d70", 18, false},
		{"WAVAX", "0xb31f66aa3c1e785363f0875a1b74e27b85fd66c7", 18, true},
		{"WETH.e", "0x49d5c2bdffac6ce2bfdb6640f4f80f226bc10bab", 18, false},
		{"BTC.b", "0x152b9d0fdc40c096757f570a51e494bd4b943e50", 8, false},
	},
	"linea": {
		{"USDC", "0x176211869ca2b568f2a7d4ee941e073a821ee1ff", 6, false},
		{"USDT", "0xa219439258ca9da29e9cc4ce5596924745e12b93", 6, false},
		{"DAI", "0x4af15ec2a0bd43db75dd04e62faa3b8ef36b00d5", 18, false},
		{"WETH", "0xe5d7c2a44ffddf6b295a15c148167daaaf5cf34f", 18, true},
		{"WBTC", "0x3aab2285ddcddad8edf438c1bab47e1a9d05a9b4", 8, false},
	},
	"zksync": {
		{"USDC", "0x1d17cbcf0d6d143135ae902365d2e5e2a16538d4", 6, false},
		{"USDC.e", "0x3355df6d4c9c3035724fd0e3914de96a5a83aaf4", 6, false},
		{"USDT", "0x493257fd37edb34451f62edf8d2a0c418852ba4c", 6, false},
		{"WETH", "0x5aea5775959fbc2557cc8789bc1bf90a239d9a91", 18, true},
		{"WBTC", "0xbbeb516fb02a01611cbbe0453fe3c580d7281011", 8, false},
	},
	"scroll": {
		{"USDC", "0x06efdbff2a14a7c8e15944d1f4a48f9f95f663a4", 6, false},
		{"USDT", "0xf55bec9cafdbe8730f096aa55dad6d22d44099df", 6, false},
		{"DAI", "0xca77eb3fefe3725dc33bccb54edefc3d9f764f97", 18, false},
		{"WETH", "0x5300000000000000000000000000000000000004", 18, true},
		{"WBTC", "0x3c1bca5a656e69edcd0d4e36bebb3fcdaca60cf1", 8, false},
	},
	"gnosis": {
		{"USDC", "0xddafbb505ad214d7b80b1f830fccc89b60fb7a83", 6, false},
		{"USDC.e", "0x2a22f9c3b484c3629090feed35f17ff8f88f76f0", 6, false},
		{"USDT", "0x4ecaba5870353805a9f068101a40e0f32ed605c6", 6, false},
		{"WXDAI", "0xe91d153e0b41518a2ce8dd3d7944fa863463a97d", 18, true},
		{"WETH", "0x6a023ccd1ff6f2045c3309768ead9e68f978f6e1", 18, false},
	},
	"mantle": {
		{"USDT", "0x201eba5cc46d216ce6dc03f6a759e8e766e956ae", 6, false},
		{"USDC", "0x09bc4e0d864854c6afb6eb9a9cdf58ac190d0df9", 6, false},
		{"USDe", "0x5d3a1ff2b6bab83b63cd9ad0787074081a52ef34", 18, false},
		{"WMNT", "0x78c1b0c915c4faa5fffa6cabf0219da63d7f4cb8", 18, true},
		{"WETH", "0xdeaddeaddeaddeaddeaddeaddeaddeaddead1111", 18, false},
	},
	"sonic": {
		{"USDC", "0x29219dd400f2bf60e5a23d13be72b486d4038894", 6, false},
		{"USDT", "0x6047828dc181963ba44974801ff68e538da5eaf9", 6, false},
		{"wS", "0x039e2fb66102314ce7b64ce5ce3e5183bc94ad38", 18, true},
		{"WETH", "0x50c42deacd8fc9773493ed674b675be577f2634b", 18, false},
	},
	"unichain": {
		{"USDC", "0x078d782b760474a361dda0af3839290b0ef57ad6", 6, false},
		{"USDT0", "0x9151434b16b9763660705744891fa906f660ecc5", 6, false},
		{"WETH", "0x4200000000000000000000000000000000000006", 18, true},
	},
	"berachain": {
		{"USDC.e", "0x549943e04f40284185054145c6e4e9568c1d3241", 6, false},
		{"USDT0", "0x779ded0c9e1022225f8e0630b35a9b54be713736", 6, false},
		{"BUSD", "0xfcbd14dc51f0a4d49d5e53c2e0950e0bc26d0dce", 18, false}, // Bera USD, the former HONEY
		{"WBERA", "0x6969696969696969696969696969696969696969", 18, true},
		{"WETH", "0x2f6f07cdcf3588944bf4c42ac74ff24bf56e7590", 18, false},
	},
	"hyperevm": {
		{"USDT0", "0xb8ce59fc3717ada4c02eadf9682a9e934f625ebb", 6, false},
		{"USDC", "0xb88339cb7199b77e23db6e890353e22632ba630f", 6, false},
		{"WHYPE", "0x5555555555555555555555555555555555555555", 18, true},
		{"UBTC", "0x9fdbda0a5e284c32744d2f17ee5c74b284993463", 8, false},
	},
	"opbnb": {
		{"USDT", "0x9e5aac1ba1a2e6aed6b32689dfcf62a509ca96f3", 18, false},
		{"FDUSD", "0x50c5725949a6f0c72e6c4a641f24049a917db0cb", 18, false},
		{"WBNB", "0x4200000000000000000000000000000000000006", 18, true},
		{"ETH", "0xe7798f023fc62146e8aa1b36da45fb70855a77ea", 18, false},
	},
	"celo": {
		{"USDC", "0xceba9300f2b948710d2653dd7b07f33a8b32118c", 6, false},
		{"USDT", "0x48065fbbe25f71c9282ddf5e1cd6d6a887483d5e", 6, false},
		{"USDm", "0x765de816845861e75a25fca122bb6898b8b1282a", 18, false}, // Mento dollar, the former cUSD
		{"WETH", "0xd221812de1bd094f35587ee8e174b07b6167d9af", 18, false},
	},
	"monad": {
		{"USDC", "0x754704bc059f8c67012fed69bc8a327a5aafb603", 6, false},
		{"USDT0", "0xe7cd86e13ac4309349f30b3435a9d337750fc82d", 6, false},
		{"WMON", "0x3bd359c1119da7da1d913d1c4d2b7c461115433a", 18, true},
		{"WETH", "0xee8c0e9f1bffb4eb878d8f15f368a02a35481242", 18, false},
	},
	"plasma": {
		{"USDT0", "0xb8ce59fc3717ada4c02eadf9682a9e934f625ebb", 6, false},
		{"WXPL", "0x6100e367285b01f48d07953803a2d8dca5d19873", 18, true},
		{"WETH", "0x9895d81bb462a195b4922ed7de0e3acd007c32cb", 18, false},
	},
	"cronos": {
		{"USDC", "0xc21223249ca28397b4b6541dffaecc539bff0c59", 6, false},
		{"USDT", "0x66e428c3f67a68878562e79a0234c1f83c208770", 6, false},
		{"DAI", "0xf2001b145b43032aaf5ee2884e456ccd805f677d", 18, false},
		{"WCRO", "0x5c7f8a570d578ed84e63fdfa7b1ee72deae1ae23", 18, true},
		{"WETH", "0xe44fd7fcb2b1581822d0c862b68222998a0c299a", 18, false},
		{"WBTC", "0x062e66477faf219f25d27dced647bf57c3107d52", 8, false},
	},
	"ronin": {
		{"USDC", "0x0b7007c13325c48911f73a2dad5fa5dcbf808adc", 6, false},
		{"WRON", "0xe514d9deb7966c8be0ca922de8a064264ea6bcd4", 18, true},
		{"WETH", "0xc99a6a985ed2cac1ef41640596c5a5f9f4e19ef5", 18, false},
		{"AXS", "0x97a9107c1793bc407d6f527b77e7fff4d812bece", 18, false},
	},
	"fantom": {
		{"USDC", "0x04068da6c83afcfa0e13ba15a6696662335d5b75", 6, false},
		{"lzUSDC", "0x28a92dde19d9989f39a49905d7c9c2fac7799bdf", 6, false},
		{"axlUSDC", "0x1b6382dbdea11d97f24495c9a90b7c88469134a4", 6, false},
		{"DAI", "0x8d11ec38a3eb5e956b052f67da8bdc9bef8abf3e", 18, false},
		{"WFTM", "0x21be370d5312f44cb42ce377bc9b8a0cef1a4c83", 18, true},
	},
	"sei": {
		{"USDC", "0xe15fc38f6d8c56af07bbcbe3baf5708a2bf42392", 6, false},
		{"USDC.n", "0x3894085ef7ff0f0aedf52e2a2704928d1ec074f1", 6, false},
		{"USDT0", "0x9151434b16b9763660705744891fa906f660ecc5", 6, false},
		{"WSEI", "0xe30fedd158a2e3b13e9badaeabafc5516e95e8c7", 18, true},
		{"WETH", "0x160345fc359604fc6e70e3c5facbde5f7a9342d8", 18, false},
	},
}

// trackedIndex - chain key -> contract -> asset, built once
var trackedIndex = func() map[string]map[string]Asset {
	idx := make(map[string]map[string]Asset, len(tracked))
	for chain, list := range tracked {
		m := make(map[string]Asset, len(list))
		for _, a := range list {
			m[a.Address] = a
		}
		idx[chain] = m
	}
	return idx
}()

// TrackedAssets - tokens the presence scan reads on a chain
func TrackedAssets(chainKey string) []Asset {
	list := tracked[chainKey]
	out := make([]Asset, len(list))
	copy(out, list)
	return out
}

// trackedAsset - registry entry for a contract on a chain
func trackedAsset(chainKey, addr string) (Asset, bool) {
	a, ok := trackedIndex[chainKey][addr]
	return a, ok
}
