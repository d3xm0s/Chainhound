// Package txscan decodes a transaction on any supported network into one
// shape: who initiated it, what moved, between whom and at what cost.
package txscan

// Movement kinds
const (
	KindNative   = "native"
	KindToken    = "token"
	KindInternal = "internal"
	KindNFT      = "nft"
)

// Transaction status values
const (
	StatusSuccess = "success"
	StatusFailed  = "failed"
	StatusPending = "pending"
	StatusUnknown = "unknown" // mined, but the outcome is not served by any public source
)

// Movement - one value transfer inside a transaction
type Movement struct {
	Kind      string  `json:"kind"`
	From      string  `json:"from"`
	To        string  `json:"to"`
	Asset     string  `json:"asset"`                   // sanitized symbol
	AssetAddr string  `json:"asset_address,omitempty"` // contract or mint, empty for the native asset
	Amount    float64 `json:"amount"`                  // human units
	AmountRaw string  `json:"amount_raw,omitempty"`    // base units when decimals are unknown
	TokenID   string  `json:"token_id,omitempty"`      // set for NFT movements
	AmountUSD float64 `json:"amount_usd,omitempty"`    // filled by the caller when pricing is available
}

// Tx - a decoded transaction, identical in shape for every chain
type Tx struct {
	// Structured attribution evidence used by the first activity view.
	InputsIncomplete bool       `json:"-"`
	InputAddresses   []string   `json:"-"`
	FeePayer         string     `json:"-"`
	Hash             string     `json:"hash"`
	Chain            string     `json:"chain"` // chainreg key
	ChainName        string     `json:"chain_name"`
	Status           string     `json:"status"`
	Block            int64      `json:"block,omitempty"`
	Timestamp        int64      `json:"timestamp,omitempty"` // unix seconds
	From             string     `json:"from,omitempty"`      // initiator
	To               string     `json:"to,omitempty"`        // direct target of the call
	Method           string     `json:"method,omitempty"`    // decoded call name when known
	Selector         string     `json:"selector,omitempty"`  // raw 4-byte selector on EVM
	Fee              float64    `json:"fee"`
	FeeAsset         string     `json:"fee_asset"`
	Movements        []Movement `json:"movements"`
	ExplorerURL      string     `json:"explorer_url,omitempty"`
	Notes            []string   `json:"notes,omitempty"` // caveats: failed call, contract creation, partial decode
}

// Result - every chain where the hash resolved, plus what was tried
type Result struct {
	Query  string            `json:"query"`
	Txs    []Tx              `json:"txs"`
	Tried  []string          `json:"tried"`            // chain keys that were queried
	Errors map[string]string `json:"errors,omitempty"` // chain key -> failure, a clean miss is not an error
}
