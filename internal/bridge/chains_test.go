package bridge

import (
	"encoding/hex"
	"testing"
)

func TestChainByName(t *testing.T) {
	cases := []struct{ in, key, name string }{
		{"ethereum", "ethereum", "Ethereum"},
		{"binance", "bsc", "BNB Smart Chain"},
		{"Bsc", "bsc", "BNB Smart Chain"},
		{"bera", "berachain", "Berachain"},
		{"cronosevm", "cronos", "Cronos"},
		{"hyperliquid", "hyperevm", "HyperEVM"},
		{"Solana", "solana", "Solana"},
		{"Tron", "tron", "TRON"},
		{"osmosis", "osmosis", "Osmosis"},
		{"Assethub", "assethub", "Assethub"},
		{"", "", ""},
	}
	for _, c := range cases {
		got := chainByName(c.in)
		if got.Key != c.key || got.Name != c.name {
			t.Errorf("chainByName(%q) = %+v, want {%s %s}", c.in, got, c.key, c.name)
		}
	}
}

func TestChainByEVM(t *testing.T) {
	cases := []struct {
		id        int64
		hint      string
		key, name string
	}{
		{137, "", "polygon", "Polygon PoS"},
		{8453, "ignored", "base", "Base"},
		{1672, "", "evm:1672", "Pharos"},
		{4663, "Robinhood Chain", "evm:4663", "Robinhood Chain"},
		{999999, "", "evm:999999", "EVM chain 999999"},
		{0, "", "", ""},
		{-1, "", "", ""},
	}
	for _, c := range cases {
		got := chainByEVM(c.id, c.hint)
		if got.Key != c.key || got.Name != c.name {
			t.Errorf("chainByEVM(%d, %q) = %+v, want {%s %s}", c.id, c.hint, got, c.key, c.name)
		}
	}
}

func TestProviderChainTables(t *testing.T) {
	type check struct {
		got  chainRef
		key  string
		name string
	}
	checks := []check{
		{wormholeChain(1), "solana", "Solana"},
		{wormholeChain(2), "ethereum", "Ethereum"},
		{wormholeChain(4), "bsc", "BNB Smart Chain"},
		{wormholeChain(23), "arbitrum", "Arbitrum One"},
		{wormholeChain(30), "base", "Base"},
		{wormholeChain(15), "wormhole:15", "NEAR"},
		{wormholeChain(32), "wormhole:32", "Sei Cosmos"},
		{wormholeChain(40), "sei", "Sei EVM"},
		{wormholeChain(9999), "wormhole:9999", "Wormhole chain 9999"},
		{wormholeChain(0), "", ""},
		{cctpChain(0), "ethereum", "Ethereum"},
		{cctpChain(3), "arbitrum", "Arbitrum One"},
		{cctpChain(5), "solana", "Solana"},
		{cctpChain(6), "base", "Base"},
		{cctpChain(31), "cctp:31", "Pharos"},
		{cctpChain(77), "cctp:77", "CCTP domain 77"},
		{acrossChain(acrossSolana, nil), "solana", "Solana"},
		{acrossChain(acrossTron, nil), "tron", "TRON"},
		{acrossChain(42161, nil), "arbitrum", "Arbitrum One"},
		{deBridgeChain(deBridgeSolana, nil), "solana", "Solana"},
		{deBridgeChain(deBridgeTron, nil), "tron", "TRON"},
		{deBridgeChain(100000022, map[int64]dbChain{100000022: {Original: 999, Name: "HyperEVM"}}), "hyperevm", "HyperEVM"},
		{deBridgeChain(100000099, nil), "debridge:100000099", "deBridge chain 100000099"},
		{deBridgeChain(56, nil), "bsc", "BNB Smart Chain"},
		{symChain(symbiosisBitcoin), "bitcoin", "Bitcoin"},
		{symChain(symbiosisTron), "tron", "TRON"},
		{socketChain(socketSolana), "solana", "Solana"},
		{relayChain(relaySolana), "solana", "Solana"},
		{relayChain(relayHyperliquid), "hyperliquid-core", "Hyperliquid"},
		{mgChain("BTC"), "bitcoin", "Bitcoin"},
		{mgChain("GAIA"), "cosmos", "Cosmos Hub"},
		{mgChain("THOR"), "thorchain", "THORChain"},
		{mgChain("NEW"), "new", "NEW"},
	}
	for i, c := range checks {
		if c.got.Key != c.key || c.got.Name != c.name {
			t.Errorf("check %d: got %+v, want {%s %s}", i, c.got, c.key, c.name)
		}
	}
}

func TestSplitAsset(t *testing.T) {
	cases := []struct {
		in                      string
		chain, symbol, contract string
		native                  bool
	}{
		{"BTC.BTC", "BTC", "BTC", "", true},
		{"ETH.USDT-0XDAC17F958D2EE523A2206206994597C13D831EC7", "ETH", "USDT", "0xdac17f958d2ee523a2206206994597c13d831ec7", true},
		{"TRON.USDT-TR7NHQJEKQXGTCI8Q8ZY4PL8OTSZGJLJ6T", "TRON", "USDT", "", true},
		{"ETH~USDT-0XDAC17F958D2EE523A2206206994597C13D831EC7", "ETH", "USDT", "0xdac17f958d2ee523a2206206994597c13d831ec7", false},
		{"BTC/BTC", "BTC", "BTC", "", false},
		{"BTC-BTC", "BTC", "BTC", "", false},
		{"THOR.RUNE", "THOR", "RUNE", "", true},
		{"RUNE", "", "RUNE", "", false},
		{"", "", "", "", false},
	}
	for _, c := range cases {
		chain, symbol, contract, native := splitAsset(c.in)
		if chain != c.chain || symbol != c.symbol || contract != c.contract || native != c.native {
			t.Errorf("splitAsset(%q) = (%q, %q, %q, %v)", c.in, chain, symbol, contract, native)
		}
	}
}

func TestBase58(t *testing.T) {
	raw, _ := hex.DecodeString("00010966776006953D5567439E5E39F86A0D273BEED61967F6")
	if got := b58encode(raw); got != "16UwLL9Risc3QfPqBUvKofHmBQ7wMtjvM" {
		t.Errorf("b58encode = %q", got)
	}
	account, _ := hex.DecodeString("a614f803b6fd780986a42c78ec9c7f77e6ded13c")
	if got := tronAddress(account); got != "TR7NHqjeKQxGTCi8q8ZY4pL8otSzgjLj6t" {
		t.Errorf("tronAddress = %q", got)
	}
	if got := tronAddress([]byte{1, 2, 3}); got != "" {
		t.Errorf("tronAddress accepts only 20 bytes, got %q", got)
	}
}

func TestDecodeOFTPayload(t *testing.T) {
	const payload = "0x000000000000000000000000161537090510614db39d451c84916e7a111464bc0000000679a06ac0"
	rcpt, raw, ok := decodeOFTPayload(payload, chainByName("monad"))
	if !ok || rcpt != "0x161537090510614db39d451c84916e7a111464bc" || raw != "27810360000" {
		t.Errorf("EVM destination: %q %q %v", rcpt, raw, ok)
	}
	rcpt, _, ok = decodeOFTPayload(payload, chainByName("tron"))
	if !ok || len(rcpt) != 34 || rcpt[0] != 'T' {
		t.Errorf("tron destination: %q %v", rcpt, ok)
	}
	rcpt, _, ok = decodeOFTPayload(payload, chainByName("solana"))
	if !ok || !isBase58(rcpt) {
		t.Errorf("solana destination: %q %v", rcpt, ok)
	}
	// layouts that are not a plain token send must be left alone
	for _, p := range []string{
		"", "0x", "0x01000101000075960000000000006211", payload + "00", "0xzz", payload[2:],
	} {
		if _, _, ok := decodeOFTPayload(p, chainByName("ethereum")); ok {
			t.Errorf("payload %q must not decode", p)
		}
	}
	// a full 32-byte recipient is not an EVM account
	full := "0x" + "11" + payload[4:]
	if _, _, ok := decodeOFTPayload(full, chainByName("ethereum")); ok {
		t.Error("unpadded recipient must not be reported as an EVM address")
	}
	if _, _, ok := decodeOFTPayload(payload, chainByName("aptos")); ok {
		t.Error("recipients on non-EVM layouts must not be guessed")
	}
}

func TestEVMTxHash(t *testing.T) {
	const want = "0x12dff6b69e63cfc9f4b79c0007af44cb738507c0409b5d5685e71feadc3819a2"
	if got := evmTxHash("12DFF6B69E63CFC9F4B79C0007AF44CB738507C0409B5D5685E71FEADC3819A2"); got != want {
		t.Errorf("evmTxHash = %q", got)
	}
	if got := evmTxHash("0x1234"); got != "" {
		t.Errorf("short input must be rejected, got %q", got)
	}
}

func TestCFDecimals(t *testing.T) {
	cases := []struct {
		chain, asset string
		want         int
		ok           bool
	}{
		{"Ethereum", "USDT", 6, true},
		{"Bsc", "USDT", 18, true},
		{"Bitcoin", "BTC", 8, true},
		{"Solana", "SOL", 9, true},
		{"Arbitrum", "ETH", 18, true},
		{"Polkadot", "DOT", 10, true},
		{"Somewhere", "USDC", 0, false},
		{"Ethereum", "NEWCOIN", 0, false},
	}
	for _, c := range cases {
		got, ok := cfDecimals(c.chain, c.asset)
		if got != c.want || ok != c.ok {
			t.Errorf("cfDecimals(%s, %s) = %d %v", c.chain, c.asset, got, ok)
		}
	}
}
