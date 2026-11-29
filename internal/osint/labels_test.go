package osint

import (
	"strings"
	"testing"
)

func TestLookupUsesAddressEncodingCaseRules(t *testing.T) {
	genesis := "1A1zP1eP5QGefi2DMPTfTL5SLmv7DivfNa"
	tron := "TR7NHqjeKQxGTCi8q8ZY4pL8otSzgjLj6t"
	bech32 := "bc1qm34lsc65zpw79lxes69zkqmk6ee3ewf0j77s3h"

	cases := map[string]string{
		genesis:                 "Satoshi Nakamoto (Genesis)",
		tron:                    "Tether USDT Contract (Tron)",
		strings.ToUpper(bech32): "Binance Cold Wallet",
		"0x3F5CE5FBFE3E9AF3971DD833D26BA9B5C936F0BE": "Binance 1",
		strings.ToLower(genesis):                     "",
		"T" + strings.ToLower(tron[1:]):              "",
		"BC1" + bech32[3:]:                           "",
		"3lyjfcfuhxhzdhhqmfze3jhqxw7tdms8ra":         "",
	}
	for addr, want := range cases {
		label, ok := Lookup(addr)
		if ok != (want != "") || label.Name != want {
			t.Errorf("Lookup(%q) = %+v, %t. Want %q", addr, label, ok, want)
		}
	}
}

func TestTornadoLabelsMatchEthereumDeployments(t *testing.T) {
	cases := map[string]Label{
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
		"0x8589427373d6d84e98730d7795d8f6f8731fda16": {"Tornado Cash Donation Address", "service"},
	}
	for address, want := range cases {
		for _, chain := range []string{"ethereum", "evm", ""} {
			if got, ok := LookupOnChain(strings.ToUpper(address), chain); !ok || got != want {
				t.Errorf("LookupOnChain(%q, %q) = %+v, %t. Want %+v", address, chain, got, ok, want)
			}
		}
		if _, ok := LookupOnChain(address, "base"); ok {
			t.Errorf("Ethereum deployment %q must not label the same address on Base", address)
		}
	}

	for _, address := range []string{
		"0x07687e702b410fa43f4cb4afef82d4e415be0d38",
		"0x094769ee3c2486e8ec67dc5e6a86cfda9b6a69ac",
		"0xd692fd2d0b2fbd2e52cfa5b5b9424bc981c30696",
	} {
		if label, ok := LookupOnChain(address, "ethereum"); ok {
			t.Errorf("address %q unexpectedly labeled as Ethereum deployment %+v", address, label)
		}
	}
}
