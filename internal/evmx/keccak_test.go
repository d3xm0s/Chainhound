package evmx

import (
	"encoding/hex"
	"strings"
	"testing"
)

func TestKeccak256KnownVectors(t *testing.T) {
	cases := map[string]string{
		"":    "c5d2460186f7233c927e7db2dcc703c0e500b653ca82273b7bfad8045d85a470",
		"abc": "4e03657aea45a94fc7d47ba826c8d667c0d1e6e33a64a036ec44f58fa12d6c45",
		// longer than one 136-byte block: exercises the absorb loop
		strings.Repeat("a", 200): "",
	}
	for in, want := range cases {
		got := keccak256([]byte(in))
		if want != "" && hex.EncodeToString(got[:]) != want {
			t.Errorf("keccak256(%q) = %x, want %s", in, got, want)
		}
	}
	// a multi-block input must differ from its one-block prefix and be stable
	a, b := keccak256([]byte(strings.Repeat("a", 200))), keccak256([]byte(strings.Repeat("a", 136)))
	if a == b || a != keccak256([]byte(strings.Repeat("a", 200))) {
		t.Errorf("multi-block hashing is broken")
	}
}

func TestSelectorsAndTopicsMatchPublishedValues(t *testing.T) {
	selectors := map[string]string{
		"transfer(address,uint256)":                       "0xa9059cbb",
		"transferFrom(address,address,uint256)":           "0x23b872dd",
		"approve(address,uint256)":                        "0x095ea7b3",
		"balanceOf(address)":                              "0x70a08231",
		"symbol()":                                        "0x95d89b41",
		"decimals()":                                      "0x313ce567",
		"name()":                                          "0x06fdde03",
		"totalSupply()":                                   "0x18160ddd",
		"deposit()":                                       "0xd0e30db0",
		"withdraw(uint256)":                               "0x2e1a7d4d",
		"multicall(bytes[])":                              "0xac9650d8",
		"multicall(uint256,bytes[])":                      "0x5ae401dc",
		"setApprovalForAll(address,bool)":                 "0xa22cb465",
		"safeTransferFrom(address,address,uint256)":       "0x42842e0e",
		"safeTransferFrom(address,address,uint256,bytes)": "0xb88d4fde",
		"safeTransferFrom(address,address,uint256,uint256,bytes)":       "0xf242432a",
		"permit(address,address,uint256,uint256,uint8,bytes32,bytes32)": "0xd505accf",
		"mint(address,uint256)":              "0x40c10f19",
		"burn(uint256)":                      "0x42966c68",
		"increaseAllowance(address,uint256)": "0x39509351",
		"decreaseAllowance(address,uint256)": "0xa457c2d7",
		"swapExactTokensForTokens(uint256,uint256,address[],address,uint256)":                        "0x38ed1739",
		"swapExactETHForTokens(uint256,address[],address,uint256)":                                   "0x7ff36ab5",
		"swapExactTokensForETH(uint256,uint256,address[],address,uint256)":                           "0x18cbafe5",
		"swapETHForExactTokens(uint256,address[],address,uint256)":                                   "0xfb3bdb41",
		"execute(bytes,bytes[],uint256)":                                                             "0x3593564c",
		"execTransaction(address,uint256,bytes,uint8,uint256,uint256,uint256,address,address,bytes)": "0x6a761202",
		"exactInputSingle((address,address,uint24,address,uint256,uint256,uint256,uint160))":         "0x414bf389",
		"exactInputSingle((address,address,uint24,address,uint256,uint256,uint160))":                 "0x04e45aaf",
		"aggregate3((address,bool,bytes)[])":                                                         "0x82ad56cb",
		"deposit(bytes32)":                                                                           "0xb214faa5",
		"withdraw(bytes,bytes32,bytes32,address,address,uint256,uint256)":                            "0x21a0adb6",
		"deposit(address,bytes32,bytes)":                                                             "0x13d98d13",
		"withdraw(address,bytes,bytes32,bytes32,address,address,uint256,uint256)":                    "0xb438689f",
		"depositForBurn(uint256,uint32,bytes32,address)":                                             "0x6fd3504e",
		"depositTransaction(address,uint256,uint64,bool,bytes)":                                      "0xe9e05c42",
		"depositETH(uint32,bytes)":                                                                   "0xb1a1a882",
		"transferTokens(address,uint256,uint16,bytes32,uint256,uint32)":                              "0x0f5287b0",
		"disperseEther(address[],uint256[])":                                                         "0xe63d38ed",
	}
	for sig, want := range selectors {
		if got := selectorOf(sig); got != want {
			t.Errorf("selectorOf(%s) = %s, want %s", sig, got, want)
		}
	}
	topics := map[string]string{
		"Transfer(address,address,uint256)":                          "0xddf252ad1be2c89b69c2b068fc378daa952ba7f163c4a11628f55a4df523b3ef",
		"Approval(address,address,uint256)":                          "0x8c5be1e5ebec7d5bd14f71427d1e84f3dd0314c0f7b2291e5b200ac8c7c3b925",
		"TransferSingle(address,address,address,uint256,uint256)":    "0xc3d58168c5ae7397731d063d5bbf3d657854427343f4c083240f7aacaa2d0f62",
		"TransferBatch(address,address,address,uint256[],uint256[])": "0x4a39dc06d4c0dbc64b70af90fd698a233a518aa5d07e595d983b8c0526c8f7fb",
		"Deposit(address,uint256)":                                   "0xe1fffcc4923d04b559f4d29a8bfc6cda04eb5b0d3c460751c2402c5c5cc9109c",
		"Withdrawal(address,uint256)":                                "0x7fcf532c15f0a6db0bd6d0e038bea71d30d808c7d98cb3bf7268a95bf5081b65",
	}
	for sig, want := range topics {
		if got := topicOf(sig); got != want {
			t.Errorf("topicOf(%s) = %s, want %s", sig, got, want)
		}
	}
}

func TestMethodTable(t *testing.T) {
	seen := map[string]string{}
	for _, sig := range signatures {
		if strings.ContainsAny(sig, " \t") || !strings.HasSuffix(sig, ")") || strings.Count(sig, "(") != strings.Count(sig, ")") {
			t.Errorf("signature %q is not canonical", sig)
		}
		sel := selectorOf(sig)
		if prev, dup := seen[sel]; dup {
			t.Errorf("selector %s is claimed by %q and %q", sel, prev, sig)
		}
		seen[sel] = sig
	}
	cases := []struct{ selector, name, signature string }{
		{"0xa9059cbb", "transfer", "transfer(address,uint256)"},
		{"0xA9059CBB", "transfer", "transfer(address,uint256)"},
		{"0x21a0adb6", "withdraw", "withdraw(bytes,bytes32,bytes32,address,address,uint256,uint256)"},
		{"0xdeadbeef", "", ""},
		{"", "", ""},
	}
	for _, c := range cases {
		if got := MethodName(c.selector); got != c.name {
			t.Errorf("MethodName(%q) = %q, want %q", c.selector, got, c.name)
		}
		if got := MethodSignature(c.selector); got != c.signature {
			t.Errorf("MethodSignature(%q) = %q, want %q", c.selector, got, c.signature)
		}
	}
}

func TestSelectorOf(t *testing.T) {
	cases := map[string]string{
		"0xa9059cbb000000000000000000000000ab": "0xa9059cbb",
		"0xA9059CBB":                           "0xa9059cbb",
		"a9059cbb":                             "0xa9059cbb",
		"0x":                                   "",
		"":                                     "",
		"0xa905":                               "",
		"0xzz059cbb":                           "",
	}
	for in, want := range cases {
		if got := SelectorOf(in); got != want {
			t.Errorf("SelectorOf(%q) = %q, want %q", in, got, want)
		}
	}
}
