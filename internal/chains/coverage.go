package chains

import (
	"net/url"
	"slices"
	"strings"
	"time"
)

type ReadFailure struct {
	Recovered bool   `json:"recovered"`
	Address   string `json:"address"`
	Chain     string `json:"chain"`
	Source    string `json:"source"`
	Error     string `json:"error"`
}

type ReadLimit struct {
	Address string      `json:"address"`
	Chain   string      `json:"chain"`
	Source  string      `json:"source"`
	Detail  string      `json:"detail"`
	Unread  *BlockRange `json:"unread_blocks,omitempty"`
}

// BlockRange holds inclusive block heights on the named network.
type BlockRange struct {
	From uint64 `json:"from"`
	To   uint64 `json:"to"`
}

// ReadSource describes observed lookups, including cached rate-limit decisions.
type ReadSource struct {
	Chain         string     `json:"chain"`
	Provider      string     `json:"provider"`
	FallbackFor   string     `json:"fallback_for,omitempty"`
	Succeeded     int        `json:"succeeded"`
	Failed        int        `json:"failed"`
	CheckedAt     time.Time  `json:"checked_at"`
	LastSuccessAt *time.Time `json:"last_success_at,omitempty"`
	LastFailureAt *time.Time `json:"last_failure_at,omitempty"`
	Issue         string     `json:"issue,omitempty"`
}

// BackfilledRange records a contiguous interval confirmed by a reserve index.
type BackfilledRange struct {
	Address  string `json:"address"`
	Chain    string `json:"chain"`
	Provider string `json:"provider"`
	BlockRange
}

func (c *Coverage) backfill(addr, chain, provider string, lo, hi uint64) {
	for i := range c.Backfilled {
		r := &c.Backfilled[i]
		if r.Address == addr && r.Chain == chain && r.Provider == provider && lo <= r.To+1 && r.From <= hi+1 {
			r.From, r.To = min(r.From, lo), max(r.To, hi)
			return
		}
	}
	c.Backfilled = append(c.Backfilled, BackfilledRange{addr, chain, provider, BlockRange{lo, hi}})
}

// Coverage describes the outcome of the reads used for a sampled result.
type Coverage struct {
	Backfilled []BackfilledRange `json:"backfilled,omitempty"`
	Sources    []ReadSource      `json:"sources,omitempty"`
	Attempted  int               `json:"attempted"`
	Succeeded  int               `json:"succeeded"`
	Failed     int               `json:"failed"`
	Samples    []ReadLimit       `json:"samples,omitempty"`
	Limits     []ReadLimit       `json:"limits,omitempty"`
	Failures   []ReadFailure     `json:"failures,omitempty"`
}

// RecordRead adds one external lookup performed as part of a report.
func (c *Coverage) RecordRead(address, chain, provider, source string, err error) {
	c.record(address, chain, provider, source, err)
}

func (c *Coverage) record(address, chain, provider, source string, err error) {
	now := time.Now().UTC()
	result := ReadSource{Chain: chain, Provider: provider, CheckedAt: now}
	if err == nil {
		result.Succeeded, result.LastSuccessAt = 1, &now
	} else {
		result.Failed, result.LastFailureAt = 1, &now
		result.Issue = sourceIssue(err)
	}
	c.mergeSource(result)
	c.Attempted++
	if err == nil {
		c.Succeeded++
		return
	}
	c.Failed++
	c.Failures = append(c.Failures, ReadFailure{Address: address, Chain: chain, Source: source, Error: err.Error()})
}

// recoverFailures marks earlier reads whose requested data was obtained from an equivalent source.
func (c *Coverage) recoverFailures(address, chain string, sources ...string) {
	for i := range c.Failures {
		f := &c.Failures[i]
		if f.Address == address && f.Chain == chain && slices.Contains(sources, f.Source) {
			f.Recovered = true
		}
	}
}

// Incomplete reports a gap in the requested data, including failures from older saved reports.
func (c Coverage) Incomplete() bool {
	if len(c.Limits) > 0 || c.Failed > len(c.Failures) {
		return true
	}
	return slices.ContainsFunc(c.Failures, func(f ReadFailure) bool { return !f.Recovered })
}

func sourceIssue(err error) string {
	msg := strings.ToLower(err.Error())
	switch {
	case strings.Contains(msg, "http 529"):
		return "overloaded"
	case strings.Contains(msg, "rate limit"), strings.Contains(msg, "too many requests"), strings.Contains(msg, "http 429"), strings.Contains(msg, "http 430"):
		return "rate_limited"
	case strings.Contains(msg, "deadline exceeded"), strings.Contains(msg, "timeout"):
		return "timeout"
	case strings.Contains(msg, "http 5"), strings.Contains(msg, "returned 5"):
		return "server_error"
	default:
		return "read_error"
	}
}

func providerHost(endpoint string) string {
	if parsed, err := url.Parse(endpoint); err == nil && parsed.Hostname() != "" {
		return parsed.Hostname()
	}
	return "RPC"
}

func (c *Coverage) mergeSource(next ReadSource) {
	for i := range c.Sources {
		s := &c.Sources[i]
		if s.Chain != next.Chain || s.Provider != next.Provider || s.FallbackFor != next.FallbackFor {
			continue
		}
		s.Succeeded += next.Succeeded
		s.Failed += next.Failed
		if next.CheckedAt.After(s.CheckedAt) {
			s.CheckedAt = next.CheckedAt
		}
		if next.LastSuccessAt != nil && (s.LastSuccessAt == nil || next.LastSuccessAt.After(*s.LastSuccessAt)) {
			s.LastSuccessAt = next.LastSuccessAt
		}
		if next.LastFailureAt != nil && (s.LastFailureAt == nil || !next.LastFailureAt.Before(*s.LastFailureAt)) {
			s.LastFailureAt, s.Issue = next.LastFailureAt, next.Issue
		}
		return
	}
	c.Sources = append(c.Sources, next)
}

func (c *Coverage) Merge(other Coverage) { c.mergeFallback(other, "") }

func (c *Coverage) mergeFallback(other Coverage, primary string) {
	for _, row := range other.Sources {
		if primary != "" && row.FallbackFor == "" {
			row.FallbackFor = primary
		}
		c.mergeSource(row)
	}
	for _, r := range other.Backfilled {
		c.backfill(r.Address, r.Chain, r.Provider, r.From, r.To)
	}
	c.Attempted += other.Attempted
	c.Succeeded += other.Succeeded
	c.Failed += other.Failed
	c.Failures = append(c.Failures, other.Failures...)
	c.Limits = append(c.Limits, other.Limits...)
	c.Samples = append(c.Samples, other.Samples...)
}

// ReadTransfers propagates provider coverage alongside usable transfers.
func ReadTransfers(adapter Adapter, addr string, limit int) ([]Transfer, Coverage) {
	addr = CanonicalAddress(addr)
	if provider, ok := adapter.(interface {
		readTransfers(string, int) ([]Transfer, Coverage)
	}); ok {
		return provider.readTransfers(addr, limit)
	}
	transfers, err := adapter.Transfers(addr, limit)
	var coverage Coverage
	var provider string
	switch adapter.(type) {
	case *XRP:
		provider = "s1.ripple.com"
	case *TON:
		provider = "TON Center"
	}
	coverage.record(addr, adapter.Chain(), provider, "transfers", err)
	return transfers, coverage
}
