// Package evmx talks to EVM networks through public JSON-RPC endpoints with
// failover. It answers the questions an indexer is not needed for: where an
// address is active, what it holds and what a transaction moved.
package evmx

// Holding - balance of one asset on one chain
type Holding struct {
	Asset     string  `json:"asset"`
	AssetAddr string  `json:"asset_address,omitempty"`
	Amount    float64 `json:"amount"`
}

// ChainPresence - how an address looks on one EVM network
type ChainPresence struct {
	Chain       string    `json:"chain"` // chainreg key
	ChainName   string    `json:"chain_name"`
	Active      bool      `json:"active"`             // any balance, nonce, tracked token or contract code
	Native      float64   `json:"native"`             // native balance in human units
	NativeAsset string    `json:"native_asset"`       // native symbol
	Nonce       uint64    `json:"nonce"`              // outgoing transaction count
	IsContract  bool      `json:"is_contract"`        // code deployed at the address
	Delegate    string    `json:"delegate,omitempty"` // EIP-7702 delegation target of an externally owned account
	Tokens      []Holding `json:"tokens,omitempty"`   // tracked stablecoins and wrapped assets with a balance
	ExplorerURL string    `json:"explorer_url,omitempty"`
	Warning     string    `json:"warning,omitempty"` // partial read: the listed token balances are unknown
	Error       string    `json:"error,omitempty"`   // set when the chain could not be queried: unknown is not empty
}

// Movement kinds, the same vocabulary the transaction inspector uses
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
	StatusUnknown = "unknown" // mined, but no public endpoint serves the receipt
)

// Transfer - one value movement inside an EVM transaction
type Transfer struct {
	Kind      string  `json:"kind"`
	From      string  `json:"from"`
	To        string  `json:"to"`
	Asset     string  `json:"asset"`                   // sanitized symbol
	AssetAddr string  `json:"asset_address,omitempty"` // token contract, empty for the native asset
	Amount    float64 `json:"amount"`                  // human units, zero when decimals are unknown
	AmountRaw string  `json:"amount_raw,omitempty"`    // base units, set when decimals are unknown
	TokenID   string  `json:"token_id,omitempty"`      // NFT identifier
}

// Tx - a decoded EVM transaction
type Tx struct {
	Hash      string     `json:"hash"`
	Chain     string     `json:"chain"` // chainreg key
	ChainName string     `json:"chain_name"`
	Status    string     `json:"status"`
	Block     int64      `json:"block,omitempty"`
	Timestamp int64      `json:"timestamp,omitempty"` // unix seconds
	From      string     `json:"from"`
	To        string     `json:"to,omitempty"`        // call target, the new contract for a creation
	Created   string     `json:"created,omitempty"`   // contract deployed by this transaction
	Nonce     uint64     `json:"nonce"`               // sender nonce
	Value     float64    `json:"value"`               // native value attached to the call
	Method    string     `json:"method,omitempty"`    // function name when the selector is known
	Signature string     `json:"signature,omitempty"` // canonical signature behind the selector
	Selector  string     `json:"selector,omitempty"`  // raw 4-byte selector, empty for a plain transfer
	Fee       float64    `json:"fee"`
	FeeAsset  string     `json:"fee_asset"`
	Transfers []Transfer `json:"transfers"`
	Notes     []string   `json:"notes,omitempty"`
}
