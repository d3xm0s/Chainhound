package chains

import (
	"regexp"
	"strings"

	"github.com/d3xm0s/chainhound/internal/evmx"
	"github.com/d3xm0s/chainhound/internal/tonaddr"
)

// Transfer - single movement of funds between two addresses
type Transfer struct {
	TxID        string  `json:"tx_id"`
	Chain       string  `json:"chain"`
	From        string  `json:"from"`
	To          string  `json:"to"`
	Amount      float64 `json:"amount"`
	AmountExact string  `json:"amount_exact,omitempty"`
	Asset       string  `json:"asset"`
	Timestamp   int64   `json:"timestamp"`
	AssetID     string  `json:"asset_id,omitempty"`
	EventID     string  `json:"event_id,omitempty"`
}

// AddressInfo - balance and activity snapshot of an address
type AddressInfo struct {
	Address            string  `json:"address"`
	Chain              string  `json:"chain"`
	Balance            float64 `json:"balance"`
	BalanceUnavailable bool    `json:"balance_unavailable,omitempty"`
	Asset              string  `json:"asset"`
	TxCount            int     `json:"tx_count"`
	TxCountUnavailable bool    `json:"tx_count_unavailable,omitempty"`
}

// Adapter - unified interface every chain implements
type Adapter interface {
	Chain() string
	Info(addr string) (*AddressInfo, error)
	Transfers(addr string, limit int) ([]Transfer, error)
}

var reEVM = regexp.MustCompile(`^0x[0-9a-fA-F]{40}$`)

// Detect identifies the family of an address, allowing provider-supplied EVM casing.
func Detect(addr string) string {
	addr = strings.TrimSpace(addr)
	if evmx.IsAddress(addr) {
		return "evm"
	}
	_, family := nonEVMAddress(addr, "")
	return family
}

// CanonicalAddress maps supported aliases to one account identity.
func CanonicalAddress(addr string) string {
	addr = strings.TrimSpace(addr)
	if evmx.IsAddress(addr) {
		return strings.ToLower(addr)
	}
	if strings.HasPrefix(addr, "BC1") && validWitness(addr, "bc") || strings.HasPrefix(addr, "LTC1") && validWitness(addr, "ltc") {
		return strings.ToLower(addr)
	}
	if len(addr) <= 128 {
		if cash, ok := cashAddress(addr); ok {
			return cash
		}
	}
	if canonical, ok := tonaddr.Canonical(addr); ok {
		return canonical
	}
	return addr
}

// AdapterFor - build the adapter for a detected chain
func AdapterFor(chain string) Adapter {
	switch chain {
	case "bitcoin":
		return &BTC{}
	case "evm":
		return NewEVM()
	case "ethereum", "bsc", "polygon", "arbitrum", "optimism", "base":
		for _, network := range NewEVM().Networks {
			if network.Name == chain {
				return &EVM{Networks: []evmNetwork{network}}
			}
		}
	case "solana":
		return &Solana{}
	case "tron":
		return &Tron{}
	case "xrp":
		return &XRP{}
	case "ton":
		return &TON{}
	case "litecoin":
		return newBlockCypher("litecoin", "LTC", "ltc")
	case "dogecoin":
		return newDogecoin()
	case "bitcoin-cash":
		return newHaskoinBCH()
	}
	return nil
}
