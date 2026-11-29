package intel

import (
	"strings"
	"testing"
)

func TestClassify(t *testing.T) {
	cases := []struct {
		hint, addr            string
		family, chain, canonc string
	}{
		{"", addrRonin, famEVM, "ethereum", strings.ToLower(addrRonin)},
		{"evm", addrRonin, famEVM, "ethereum", strings.ToLower(addrRonin)},
		{"BSC", addrRonin, famEVM, "bsc", strings.ToLower(addrRonin)},
		{"bnb", addrRonin, famEVM, "bsc", strings.ToLower(addrRonin)},
		{"", "0X" + strings.ToUpper(addrRonin[2:]), famEVM, "ethereum", strings.ToLower(addrRonin)},
		{"ethereum", addrTronHot, famTron, "tron", addrTronHot}, // the hint does not fit, the format decides
		{"", "  " + addrTronHot + "\n", famTron, "tron", addrTronHot},
		{"", "BC1QM34LSC65ZPW79LXES69ZKQMK6EE3EWF0J77S3H", famBitcoin, "bitcoin", "bc1qm34lsc65zpw79lxes69zkqmk6ee3ewf0j77s3h"},
		{"bitcoin", addrBTCNamed, famBitcoin, "bitcoin", addrBTCNamed},
		{"", addrXRP, famXRP, "xrp", addrXRP},
		{"", addrTON, famTON, "ton", addrTON},
		{"", "0:83dfd552e63729b472fcbcc8c45ebcc6691702558b68ec7527e1ba403a0f31a8", famTON, "ton", "0:83dfd552e63729b472fcbcc8c45ebcc6691702558b68ec7527e1ba403a0f31a8"},
		{"", addrSolana, famSolana, "solana", addrSolana},
		{"", "LaMT348PWRnrqeeWArpwQPbuanpXDZGEUz", famUTXO, "litecoin", "LaMT348PWRnrqeeWArpwQPbuanpXDZGEUz"},
		{"", "DH5yaieqoZN36fDVciNyRueRGvGLR3mr7L", famUTXO, "dogecoin", "DH5yaieqoZN36fDVciNyRueRGvGLR3mr7L"},
		{"", "bitcoincash:qq3vlashthktqpeppuv7trmw070e3mydgq63zq348v", famUTXO, "bitcoin-cash", "qq3vlashthktqpeppuv7trmw070e3mydgq63zq348v"},
		{"", "t1LHesgnkapziGQCJtrfZWYXhyjfTVo1dvh", famUnknown, "", "t1LHesgnkapziGQCJtrfZWYXhyjfTVo1dvh"}, // Zcash, not a Solana key
		{"solana", "11111111111111111111111111111111", famSolana, "solana", "11111111111111111111111111111111"},
		{"", "not an address", famUnknown, "", "not an address"},
		{"tron", "0xzz", famUnknown, "", "0xzz"},
	}
	for _, tc := range cases {
		s := classify(tc.hint, tc.addr)
		if s.family != tc.family || s.chain != tc.chain || s.canon != tc.canonc {
			t.Errorf("classify(%q, %q) = family %q chain %q canon %q, want %q %q %q",
				tc.hint, tc.addr, s.family, s.chain, s.canon, tc.family, tc.chain, tc.canonc)
		}
		if s.input != tc.addr {
			t.Errorf("classify must keep the input verbatim: %q", s.input)
		}
	}
}

func TestTronHex20(t *testing.T) {
	vectors := map[string]string{
		"TA3941uFAvmVibSkQ6fMJXxmaSNovX86mz": "00be5e0c85be35948d97ad37f62d108243f89ae0",
		"TMuA6YqfCeX8EhbfYEg5y7S4DqzSJireY9": "82dd6b9966724ae2fdc79b416c7588da67ff1b35",
	}
	for addr, want := range vectors {
		got, err := tronHex20(addr)
		if err != nil || got != want {
			t.Errorf("tronHex20(%s) = %q, %v; want %q", addr, got, err, want)
		}
	}
	for _, bad := range []string{
		"TA3941uFAvmVibSkQ6fMJXxmaSNovX86mA", // checksum does not match
		"TA3941uFAvmVibSkQ6fMJXxmaSNovX86m0", // 0 is outside the alphabet
		addrBTCNamed,                         // valid base58check, wrong version byte
		"",
	} {
		if _, err := tronHex20(bad); err == nil {
			t.Errorf("tronHex20(%q) accepted a malformed address", bad)
		}
	}
}

func TestTonRaw(t *testing.T) {
	const raw = "0:83dfd552e63729b472fcbcc8c45ebcc6691702558b68ec7527e1ba403a0f31a8"
	for _, in := range []string{addrTON, strings.ToUpper(raw[:2]) + strings.ToUpper(raw[2:])} {
		got, err := tonRaw(in)
		if err != nil || got != raw {
			t.Errorf("tonRaw(%q) = %q, %v; want %q", in, got, err, raw)
		}
	}
	corrupted := addrTON[:20] + "A" + addrTON[21:]
	for _, bad := range []string{corrupted, "EQ!!", addrTronHot} {
		if _, err := tonRaw(bad); err == nil {
			t.Errorf("tonRaw(%q) accepted a malformed address", bad)
		}
	}
}
