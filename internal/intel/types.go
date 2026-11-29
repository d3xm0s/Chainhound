// Package intel gathers what public sources say about an address: names,
// categories and risk flags. Every statement keeps its source, so the
// investigator can weigh it instead of trusting a bare label.
package intel

// Tag kinds
const (
	TagName     = "name"
	TagCategory = "category"
	TagNote     = "note"
)

// Severity levels of a risk flag
const (
	SeverityHigh   = "high"
	SeverityMedium = "medium"
	SeverityLow    = "low"
)

// Categories - the closed vocabulary an entity is filed under
const (
	CatSanctioned = "sanctioned"
	CatExploit    = "exploit"
	CatScam       = "scam"
	CatMixer      = "mixer"
	CatExchange   = "exchange"
	CatBridge     = "bridge"
	CatDeFi       = "defi"
	CatService    = "service"
)

// Flag codes - stable identifiers of risk indicators
const (
	FlagSanctioned       = "sanctioned"
	FlagStolenFunds      = "stolen-funds"
	FlagExploit          = "exploit"
	FlagPhishing         = "phishing"
	FlagScam             = "scam"
	FlagCybercrime       = "cybercrime"
	FlagMoneyLaundering  = "money-laundering"
	FlagDarkweb          = "darkweb"
	FlagBlackmail        = "blackmail"
	FlagBlockedByIssuer  = "blocked-by-issuer"
	FlagMixer            = "mixer"
	FlagBlacklistDoubt   = "blacklist-doubt"
	FlagFinancialCrime   = "financial-crime"
	FlagFakeKYC          = "fake-kyc"
	FlagHoneypot         = "honeypot-related"
	FlagMaliciousCreator = "malicious-contract-creator"
	FlagMaliciousMining  = "malicious-mining"
	FlagFakeToken        = "fake-token"
	FlagFakeInterface    = "fake-standard-interface"
	FlagGasAbuse         = "gas-abuse"
	FlagReinit           = "reinitializable-contract"
)

// Tag - one attribution statement with its origin
type Tag struct {
	Kind   string `json:"kind"`
	Value  string `json:"value"`
	Source string `json:"source"`           // builtin, blockscout, goplus, ofac, ...
	Detail string `json:"detail,omitempty"` // context the source attaches
}

// Flag - one risk indicator with its origin
type Flag struct {
	Code     string `json:"code"`     // sanctioned, stolen-funds, phishing, mixer, ...
	Severity string `json:"severity"` // high, medium, low
	Source   string `json:"source"`
	Detail   string `json:"detail,omitempty"`
}

// Entity - everything public sources say about one address
type Entity struct {
	Address  string            `json:"address"`
	Chain    string            `json:"chain"`              // chainreg key the lookup ran against
	Name     string            `json:"name,omitempty"`     // best display name
	Category string            `json:"category,omitempty"` // exchange, mixer, sanctioned, exploit, bridge, defi, service, scam
	ENS      string            `json:"ens,omitempty"`      // self-assigned primary ENS name
	Flags    []Flag            `json:"flags,omitempty"`
	Tags     []Tag             `json:"tags,omitempty"`
	Sources  []string          `json:"sources,omitempty"` // sources that answered
	Errors   map[string]string `json:"errors,omitempty"`  // source -> failure, absence of data is not an error
}

// SourceInfo - static description of one intelligence source
type SourceInfo struct {
	Key    string `json:"key"`
	Name   string `json:"name"`
	URL    string `json:"url"`
	Covers string `json:"covers"` // what the source knows and for which networks
	Batch  bool   `json:"batch"`  // answers a whole address set in one round trip
	Deep   bool   `json:"deep"`   // asked only by single address lookups
}

// Options - how far a lookup may go
type Options struct {
	Deep bool // also ask rate limited per-address sources
	// Attribution keeps the lookup to sources that say whose address it is.
	// A name the holder chose and the state of the address are left out:
	// neither tells a service from a wallet, and they are the slow part of a batch.
	Attribution bool
}

// DomainReport - what phishing blocklists say about a host name
type DomainReport struct {
	Domain      string            `json:"domain"`            // normalized host that was checked
	Listed      bool              `json:"listed"`            // present on at least one blocklist
	Matches     []DomainMatch     `json:"matches,omitempty"` // every list entry that covers the host
	Allowlisted bool              `json:"allowlisted"`       // explicitly trusted by a list maintainer
	Sources     []string          `json:"sources,omitempty"` // lists that answered
	Errors      map[string]string `json:"errors,omitempty"`  // list -> failure
}

// DomainMatch - one blocklist entry covering the checked host
type DomainMatch struct {
	Source string `json:"source"`
	Entry  string `json:"entry"` // the listed domain, equal to the host or one of its parents
}
