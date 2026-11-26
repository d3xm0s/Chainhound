// Chainhound - multi-chain investigation engine
// Author: d3xm0s <null0x1sec@proton.me>

package chains

import (
	"regexp"
	"strings"
)

// Transfer - single movement of funds between two addresses
type Transfer struct {
	TxID      string  `json:"tx_id"`
	Chain     string  `json:"chain"`
	From      string  `json:"from"`
	To        string  `json:"to"`
	Amount    float64 `json:"amount"`
	Asset     string  `json:"asset"`
	Timestamp int64   `json:"timestamp"`
}

// AddressInfo - balance and activity snapshot of an address
type AddressInfo struct {
	Address string  `json:"address"`
	Chain   string  `json:"chain"`
	Balance float64 `json:"balance"`
	Asset   string  `json:"asset"`
	TxCount int     `json:"tx_count"`
}

// Adapter - unified interface every chain implements
type Adapter interface {
	Chain() string
	Info(addr string) (*AddressInfo, error)
	Transfers(addr string, limit int) ([]Transfer, error)
}

var (
	reEVM  = regexp.MustCompile(`^0x[0-9a-fA-F]{40}$`)
	reBTC  = regexp.MustCompile(`^(bc1[a-z0-9]{25,90}|[13][1-9A-HJ-NP-Za-km-z]{25,34})$`)
	reTron = regexp.MustCompile(`^T[1-9A-HJ-NP-Za-km-z]{33}$`)
	reSol  = regexp.MustCompile(`^[1-9A-HJ-NP-Za-km-z]{32,44}$`)
	reXRP  = regexp.MustCompile(`^r[1-9A-HJ-NP-Za-km-z]{24,34}$`)
	reTON  = regexp.MustCompile(`^[EU]Q[A-Za-z0-9_-]{46}$`)
	reLTC  = regexp.MustCompile(`^(ltc1[a-z0-9]{25,90}|[LM][1-9A-HJ-NP-Za-km-z]{25,34})$`)
	reDOGE = regexp.MustCompile(`^D[1-9A-HJ-NP-Za-km-z]{25,34}$`)
	reBCH  = regexp.MustCompile(`^(bitcoincash:)?[qp][a-z0-9]{38,45}$`)
)

// Detect - guess the chain from address format
func Detect(addr string) string {
	addr = strings.TrimSpace(addr)
	switch {
	case reEVM.MatchString(addr):
		return "evm"
	case reBTC.MatchString(addr):
		return "bitcoin"
	case reTron.MatchString(addr):
		return "tron"
	case reXRP.MatchString(addr):
		return "xrp"
	case reTON.MatchString(addr):
		return "ton"
	case reLTC.MatchString(addr):
		return "litecoin"
	case reDOGE.MatchString(addr):
		return "dogecoin"
	case reBCH.MatchString(addr):
		return "bitcoin-cash"
	case reSol.MatchString(addr):
		return "solana"
	}
	return ""
}

// AdapterFor - build the adapter for a detected chain
func AdapterFor(chain string) Adapter {
	switch chain {
	case "bitcoin":
		return &BTC{}
	case "evm":
		return NewEVM()
	case "solana":
		return &Solana{}
	case "tron":
		return &Tron{}
	case "xrp":
		return &XRP{}
	case "ton":
		return &TON{}
	case "litecoin":
		return &Blockchair{Network: "litecoin", Symbol: "LTC"}
	case "dogecoin":
		return &Blockchair{Network: "dogecoin", Symbol: "DOGE"}
	case "bitcoin-cash":
		return &Blockchair{Network: "bitcoin-cash", Symbol: "BCH"}
	}
	return nil
}
