package bridge

import (
	"context"
	"encoding/json"
	"net/url"
	"strings"

	"github.com/d3xm0s/chainhound/internal/netx"
)

const chainflipAPI = "https://chainflip-swap.chainflip.io/v2/swaps/"

// chainflip - native asset swap network with deposit channels
// the status service resolves a swap by its deposit transaction, not by the payout
type chainflip struct{ base }

func newChainflip() *chainflip {
	return &chainflip{base{
		key: "chainflip", name: "Chainflip", url: "https://scan.chainflip.io",
		note: "indexed by the deposit transaction, a payout hash alone does not match",
		tx:   []hashKind{hashEVM, hashHex64, hashSolana},
	}}
}

type cfLeg struct {
	Amount      flexString `json:"amount"`
	TxRef       string     `json:"txRef"`
	WitnessedAt flexInt    `json:"witnessedAt"` // unix milliseconds
}

type cfSwap struct {
	State        string `json:"state"`
	SwapID       string `json:"swapId"`
	SrcAsset     string `json:"srcAsset"`
	SrcChain     string `json:"srcChain"`
	DestAsset    string `json:"destAsset"`
	DestChain    string `json:"destChain"`
	DestAddress  string `json:"destAddress"`
	Deposit      *cfLeg `json:"deposit"`
	SwapEgress   *cfLeg `json:"swapEgress"`
	RefundEgress *cfLeg `json:"refundEgress"`
	FillOrKill   *struct {
		RefundAddress string `json:"refundAddress"`
	} `json:"fillOrKillParams"`
}

func (c *chainflip) byTx(ctx context.Context, hash string, _ hashKind) ([]Transfer, error) {
	// a throttled request is reported as it is, retrying only deepens the throttle
	body, err := fetch(ctx, chainflipAPI+url.PathEscape(hash), netx.WithRetries(0))
	if err != nil {
		if absent(err) {
			return nil, nil
		}
		return nil, err
	}
	return parseChainflip(body)
}

// parseChainflip - decode one swap status document
func parseChainflip(body []byte) ([]Transfer, error) {
	var s cfSwap
	if err := json.Unmarshal(body, &s); err != nil {
		return nil, err
	}
	if s.Deposit == nil || s.Deposit.TxRef == "" {
		return nil, nil
	}
	var t Transfer
	t.Source.setChain(chainByName(s.SrcChain))
	t.Source.TxHash = s.Deposit.TxRef
	t.Source.Token = s.SrcAsset
	t.Source.AmountRaw = string(s.Deposit.Amount)
	t.Source.Timestamp = unixSeconds(int64(s.Deposit.WitnessedAt))
	if d, ok := cfDecimals(s.SrcChain, s.SrcAsset); ok {
		t.Source.Amount = scale(t.Source.AmountRaw, d)
	}

	t.Dest.setChain(chainByName(s.DestChain))
	t.Dest.Address = s.DestAddress
	t.Dest.Token = s.DestAsset

	state := strings.ToUpper(s.State)
	switch {
	case s.SwapEgress != nil:
		t.Dest.TxHash = s.SwapEgress.TxRef
		t.Dest.AmountRaw = string(s.SwapEgress.Amount)
		t.Dest.Timestamp = unixSeconds(int64(s.SwapEgress.WitnessedAt))
		if d, ok := cfDecimals(s.DestChain, s.DestAsset); ok {
			t.Dest.Amount = scale(t.Dest.AmountRaw, d)
		}
		t.Status = StatusPending
		if state == "COMPLETED" {
			t.Status = StatusCompleted
		}
	case s.RefundEgress != nil:
		// a refund returns the source asset on the source chain
		t.Dest = Leg{}
		t.Dest.setChain(chainByName(s.SrcChain))
		t.Dest.TxHash = s.RefundEgress.TxRef
		t.Dest.Token = s.SrcAsset
		t.Dest.AmountRaw = string(s.RefundEgress.Amount)
		t.Dest.Timestamp = unixSeconds(int64(s.RefundEgress.WitnessedAt))
		if d, ok := cfDecimals(s.SrcChain, s.SrcAsset); ok {
			t.Dest.Amount = scale(t.Dest.AmountRaw, d)
		}
		if s.FillOrKill != nil {
			t.Dest.Address = s.FillOrKill.RefundAddress
		}
		t.Status = StatusRefunded
	case state == "FAILED":
		t.Status = StatusFailed
	default:
		t.Status = StatusPending
	}
	if s.FillOrKill != nil && s.FillOrKill.RefundAddress != "" && t.Status != StatusRefunded {
		t.Note = "refund address set by the depositor: " + cleanRef(s.FillOrKill.RefundAddress)
	}
	if id := s.SwapID; id != "" && isDigits(id) {
		t.ExplorerURL = "https://scan.chainflip.io/swaps/" + id
	}
	return []Transfer{t}, nil
}

// cfDecimals - base unit precision of the assets the network trades
// amounts are raw on-chain units, so precision follows the token contract of each chain
func cfDecimals(chain, asset string) (int, bool) {
	c, a := strings.ToLower(chain), strings.ToUpper(asset)
	switch a {
	case "BTC", "WBTC":
		return 8, true
	case "ETH", "FLIP":
		return 18, true
	case "SOL":
		return 9, true
	case "DOT":
		return 10, true
	case "USDC", "USDT":
		switch c {
		case "bsc":
			return 18, true
		case "ethereum", "arbitrum", "solana", "tron", "assethub":
			return 6, true
		}
	}
	return 0, false
}

func isDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}
