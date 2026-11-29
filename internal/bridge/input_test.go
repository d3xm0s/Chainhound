package bridge

import "testing"

func TestClassifyHash(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want hashKind
	}{
		{"evm", "0x12dff6b69e63cfc9f4b79c0007af44cb738507c0409b5d5685e71feadc3819a2", hashEVM},
		{"evm upper prefix", "0X12DFF6B69E63CFC9F4B79C0007AF44CB738507C0409B5D5685E71FEADC3819A2", hashEVM},
		{"bare hex", "116FAEC560A982D76D75AD9AD6772A294FEB86867631C9896CB463A47F94A8B3", hashHex64},
		{"solana signature", "3UTFrchGQ1FrdEuyL8D8JraAvxgoyLZRwbMTBLTJP5wugpPsKZFpzvzzQFVwcho2of1BnEj8MBRDYE666BpweDXB", hashSolana},
		{"base58 digest", "8qbHbw2BbbTHBW1sbeqakYXVKRQM8Ne7pLK7m6CVfeR5", hashDigest},
		{"short evm", "0x1234", hashInvalid},
		{"evm with junk", "0x12dff6b69e63cfc9f4b79c0007af44cb738507c0409b5d5685e71feadc3819zz", hashInvalid},
		{"address", "0x144c5fb302dbAa789FC59bbeC301169EaA56c5FC", hashInvalid},
		{"words", "hello world", hashInvalid},
		{"empty", "", hashInvalid},
		{"base58 with zero", "0UTFrchGQ1FrdEuyL8D8JraAvxgoyLZRwbMTBLTJP5wugpPsKZFpzvzzQFVwcho2of1BnEj8MBRDYE666BpweDXB", hashInvalid},
	}
	for _, c := range cases {
		if got := classifyHash(c.in); got != c.want {
			t.Errorf("%s: classifyHash(%q) = %d, want %d", c.name, c.in, got, c.want)
		}
	}
}

func TestClassifyAddr(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want addrKind
	}{
		{"evm", "0x144c5fb302dbAa789FC59bbeC301169EaA56c5FC", addrEVM},
		{"solana", "DEtd3yEsfpd1m6PHfsCzaGdeU6sNYmXHBvXKZeMt3rdn", addrSolana},
		{"tron", "TYrq163JUbzpfgDFWemSx1mzYPcGqLVLvi", addrTron},
		{"bitcoin bech32", "bc1q9amh7krnwetx5yfw9rmcenve54l094lnl7sd7x", addrBitcoin},
		{"bitcoin legacy", "1A1zP1eP5QGefi2DMPTfTL5SLmv7DivfNa", addrBitcoin},
		{"bitcoin script", "34xp4vRoCGJym3xR7yCVPFHoCNxv4Twseo", addrBitcoin},
		{"thorchain", "thor1g3mlm0r5xtv8e4z2yu66gpuefpslfyn799e8ya", addrOther},
		{"osmosis contract", "osmo1n6ney9tsf55etz9nrmzyd8wa7e64qd3s06a74fqs30ka8pps6cvqtsycr6", addrOther},
		{"xrp", "rEb8TK3gBgk5auZkwc6sHnwrGVJH8DuaLh", addrOther},
		{"aptos style", "0x12dff6b69e63cfc9f4b79c0007af44cb738507c0409b5d5685e71feadc3819a2", addrOther},
		{"too short", "0x1234", addrInvalid},
		{"spaces", "not an address", addrInvalid},
		{"empty", "", addrInvalid},
	}
	for _, c := range cases {
		if got := classifyAddr(c.in); got != c.want {
			t.Errorf("%s: classifyAddr(%q) = %d, want %d", c.name, c.in, got, c.want)
		}
	}
}

func TestSameHash(t *testing.T) {
	const lower = "0x12dff6b69e63cfc9f4b79c0007af44cb738507c0409b5d5685e71feadc3819a2"
	const bareUpper = "12DFF6B69E63CFC9F4B79C0007AF44CB738507C0409B5D5685E71FEADC3819A2"
	const sig = "3UTFrchGQ1FrdEuyL8D8JraAvxgoyLZRwbMTBLTJP5wugpPsKZFpzvzzQFVwcho2of1BnEj8MBRDYE666BpweDXB"
	if !sameHash(lower, bareUpper) {
		t.Error("hex hashes must match regardless of prefix and case")
	}
	if sameHash(sig, "3utfrchgq1frdeuyl8d8jraavxgoylzrwbmtbltjp5wugppskzfpzvzzqfvwcho2of1bnej8mbrdye666bpwedxb") {
		t.Error("base58 signatures are case-sensitive")
	}
	if sameHash("", "") || sameHash(lower, "") {
		t.Error("an empty reference never matches")
	}
	if got := bareHex(lower); got != bareUpper {
		t.Errorf("bareHex = %q, want %q", got, bareUpper)
	}
}

func TestSameAddr(t *testing.T) {
	if !sameAddr("0x144c5fb302dbAa789FC59bbeC301169EaA56c5FC", "0x144C5FB302DBAA789FC59BBEC301169EAA56C5FC") {
		t.Error("EVM addresses compare case-insensitively")
	}
	if sameAddr("TYrq163JUbzpfgDFWemSx1mzYPcGqLVLvi", "tyrq163jubzpfgdfwemsx1mzypcgqlvlvi") {
		t.Error("base58 addresses are case-sensitive")
	}
}
