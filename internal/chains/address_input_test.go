package chains

import (
	"strings"
	"testing"
)

func TestMainnetAddressEncodings(t *testing.T) {
	for _, tc := range []struct{ chain, address string }{
		{"bitcoin", "1A1zP1eP5QGefi2DMPTfTL5SLmv7DivfNa"},
		{"bitcoin", "3CWFddi6m4ndiGyKqzYvsFYagqDLPVMTzC"},
		{"bitcoin", "bc1qw508d6qejxtdg4y5r3zarvary0c5xw7kv8f3t4"},
		{"bitcoin", "bc1p0xlxvlhemja6c4dqv22uapctqupfhlxm9h8z3k2e72q4k9hcz7vqzk5jj0"},
		{"bitcoin", "bc1sw50qgdz25j"},
		{"litecoin", "ltc1qenf7zag3wk5cje5rtxha8wpa8gxdend67mqruc"},
		{"bitcoin-cash", "bitcoincash:qpm2qsznhks23z7629mms6s4cwef74vcwvy22gdx6a"},
		{"dogecoin", "DH5yaieqoZN36fDVciNyRueRGvGLR3mr7L"},
		{"tron", "TR7NHqjeKQxGTCi8q8ZY4pL8otSzgjLj6t"},
		{"xrp", "rHb9CJAWyB4rj91VRWn96DkukG4bwdtyTh"},
		{"ton", "EQAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAM9c"},
		{"solana", "11111111111111111111111111111111"},
		{"solana", "So11111111111111111111111111111111111111112"},
	} {
		t.Run(tc.chain+"/"+tc.address, func(t *testing.T) {
			if UserAddress(tc.address) != tc.address || Detect(tc.address) != tc.chain || UserAddressOnNetwork(tc.address, tc.chain) != tc.address {
				t.Fatalf("failed to identify %q on %s", tc.address, tc.chain)
			}
			if tc.chain != "solana" {
				last := "q"
				if strings.HasSuffix(tc.address, last) {
					last = "p"
				}
				mutated := tc.address[:len(tc.address)-1] + last
				if got := UserAddressOnNetwork(mutated, tc.chain); got != "" || UserAddress(mutated) != "" {
					t.Fatalf("mistyped address %q was accepted as %q", mutated, got)
				}
			}
		})
	}
}

func TestScopedAndLegacyAddresses(t *testing.T) {
	const legacy = "3CWFddi6m4ndiGyKqzYvsFYagqDLPVMTzC"
	const cash = "bitcoincash:ppm2qsznhks23z7629mms6s4cwef74vcwvn0h829pq"
	if UserAddressOnNetwork(legacy, "bitcoin-cash") != cash || UserAddress(legacy) != legacy ||
		UserAddress(strings.ToUpper(cash)) != cash || UserAddress(strings.TrimPrefix(cash, mainCashPrefix)) != cash {
		t.Fatal("shared Bitcoin and BCH address versions must respect network hints")
	}
	ltc := UserAddressOnNetwork(legacy, "litecoin")
	if !strings.HasPrefix(ltc, "M") || Detect(ltc) != "litecoin" || UserAddressOnNetwork(ltc, "bitcoin") != "" {
		t.Fatal("legacy Litecoin P2SH must normalize to the Litecoin-specific encoding")
	}
	if UserAddressOnNetwork("11111111111111111111111111111111", "bitcoin") != "" ||
		UserAddressOnNetwork("TR7NHqjeKQxGTCi8q8ZY4pL8otSzgjLj6t", "solana") != "" ||
		UserAddressOnNetwork(strings.Repeat("1", 31), "solana") != "" || UserAddressOnNetwork(strings.Repeat("1", 33), "solana") != "" {
		t.Fatal("wrong network or decoded length accepted")
	}
	if UserAddress("BC1SW50QGDZ25J") != "bc1sw50qgdz25j" {
		t.Fatal("uppercase witness address should normalize to lowercase")
	}
}

func TestAddressEncodingRejectsInvalidPayloads(t *testing.T) {
	for _, addr := range []string{
		"bc1p0xlxvlhemja6c4dqv22uapctqupfhlxm9h8z3k2e72q4k9hcz7vqh2y7hd", // Bech32 in place of Bech32m
		"bc1qw508d6qejxtdg4y5r3zarvary0c5xw7kemeawh",                     // Bech32m instead of Bech32
		"bc1pw5dgrnzv", // undersized witness program
		"bc1p0xlxvlhemja6c4dqv22uapctqupfhlxm9h8z3k2e72q4k9hcz7v07qwwzcrf", // invalid padding
		"BC1SW50QgDZ25J",
		"bitcoincash:qpzry9x8gf2tvdw0s3jn54khce6mua7lcw20ayyn", // valid polymod, invalid payload
		"bitcoincash:QPM2QSZNHKS23Z7629MMS6S4CWEF74VCWVY22GDX6A",
		"bitcoincash:q9adhakpwzztepkpwp5z0dq62m6u5v5xtyj7j3h2ws4mr9g0", // valid encoding, unsupported P2PKH hash size
		"bchtest:testnetaddress4d6njnut",
		"mipcBbFg9gMiCh81Kj8tqqdgoZub1ZJRfn", // Bitcoin testnet
	} {
		if got := UserAddress(addr); got != "" {
			t.Errorf("accepted invalid mainnet address %q as %q", addr, got)
		}
	}
}
