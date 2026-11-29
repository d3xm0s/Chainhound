// Package bridge resolves cross-chain transfers: given a transaction hash or
// a wallet it asks every supported bridge indexer and returns both sides of
// the movement, so a trace can continue on the destination network.
package bridge

// Status values of a cross-chain transfer
const (
	StatusCompleted = "completed"
	StatusPending   = "pending"
	StatusRefunded  = "refunded"
	StatusFailed    = "failed"
	StatusUnknown   = "unknown"
)

// Leg - one side of a cross-chain transfer
type Leg struct {
	Chain     string  `json:"chain"`                   // chainreg key when known, provider naming otherwise
	ChainName string  `json:"chain_name"`              // display name
	TxHash    string  `json:"tx_hash,omitempty"`       // transaction on this side
	Address   string  `json:"address,omitempty"`       // sender on the source side, recipient on the destination side
	Token     string  `json:"token,omitempty"`         // asset symbol
	TokenAddr string  `json:"token_address,omitempty"` // asset contract or mint
	Amount    float64 `json:"amount,omitempty"`        // human units, zero when decimals are unknown
	AmountRaw string  `json:"amount_raw,omitempty"`    // base units exactly as the provider reports them
	AmountUSD float64 `json:"amount_usd,omitempty"`    // provider supplied valuation, zero when absent
	Timestamp int64   `json:"timestamp,omitempty"`     // unix seconds
	TxURL     string  `json:"tx_url,omitempty"`        // explorer link for the transaction
	AddrURL   string  `json:"address_url,omitempty"`   // explorer link for the address
}

// Transfer - one resolved cross-chain movement
type Transfer struct {
	Provider            string   `json:"provider"`               // stable provider key
	ProviderName        string   `json:"provider_name"`          // display name
	Protocol            string   `json:"protocol,omitempty"`     // application on top of the messaging layer
	Status              string   `json:"status"`                 // one of the Status constants
	Source              Leg      `json:"source"`                 // where the funds left
	Dest                Leg      `json:"destination"`            // where the funds arrived
	ExplorerURL         string   `json:"explorer_url,omitempty"` // provider page for this transfer
	Note                string   `json:"note,omitempty"`         // caveat worth showing to the investigator
	PayoutProof         string   `json:"payout_proof,omitempty"` // verification method for the destination transaction
	AlsoSeen            []string `json:"also_seen,omitempty"`    // other providers that reported the same movement
	additionalRecipient string   // exact ancillary recipient from a wallet search record
}

// Attempt - outcome of asking one provider, kept so a miss is never silent
type Attempt struct {
	Provider string `json:"provider"`
	Name     string `json:"name"`
	Found    bool   `json:"found"`
	Skipped  bool   `json:"skipped,omitempty"` // provider does not handle this input format
	Error    string `json:"error,omitempty"`   // transport or API failure, empty on a clean miss
	Note     string `json:"note,omitempty"`    // limit of this provider that qualifies a miss
	Millis   int64  `json:"ms"`
}

// Result - everything bridge indexers know about a hash or a wallet
type Result struct {
	Query     string     `json:"query"`
	Kind      string     `json:"kind"` // tx or wallet
	Transfers []Transfer `json:"transfers"`
	Attempts  []Attempt  `json:"attempts"`
}

// ProviderInfo - static description of a provider for the interface
type ProviderInfo struct {
	Key      string `json:"key"`
	Name     string `json:"name"`
	URL      string `json:"url"`            // public explorer of the provider
	ByTx     bool   `json:"by_tx"`          // resolves a source or destination transaction hash
	ByWallet bool   `json:"by_wallet"`      // lists transfers of a wallet
	Note     string `json:"note,omitempty"` // coverage limit worth showing next to the provider
}
