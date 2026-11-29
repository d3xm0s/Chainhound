// Package arsenal resolves links in a user-supplied investigation catalog.
package arsenal

import (
	"net"
	"net/url"
	"regexp"
	"strings"

	"github.com/d3xm0s/chainhound/internal/chainreg"
)

// Text - one string in both interface languages
type Text struct {
	EN string `json:"en"`
	RU string `json:"ru"`
}

// Native module keys - the part of the platform that does the same job locally
const (
	ModGraph     = "graph"
	ModInspector = "inspector"
	ModBridges   = "bridges"
	ModMonitor   = "monitor"
	ModCases     = "cases"
	ModIntel     = "intel"
)

// Link kinds
const (
	KindAddress = "address"
	KindTx      = "tx"
	KindURL     = "url"
	KindQuery   = "query"
)

// Catalog contains a private collection in presentation order.
type Catalog struct {
	Version    int    `json:"version"`
	Categories []Info `json:"categories"`
	Tools      []Tool `json:"tools"`
}

// Tool describes a catalog entry in both interface languages.
type Tool struct {
	ID        string     `json:"id"`
	Badge     string     `json:"badge,omitempty"`
	Name      string     `json:"name"`
	Alias     Text       `json:"alias,omitempty"`
	Category  string     `json:"category"`
	URL       string     `json:"url,omitempty"`
	Summary   Text       `json:"summary"`
	Details   Text       `json:"details,omitempty"`
	Caveat    Text       `json:"caveat,omitempty"`
	Native    string     `json:"native,omitempty"`
	Templates []Template `json:"templates,omitempty"`
}

// Template expands a subject into a link. A nil Slugs map allows every chain.
type Template struct {
	Kind     string            `json:"kind"`
	Pattern  string            `json:"pattern,omitempty"`
	Slugs    map[string]string `json:"slugs"`
	Explorer bool              `json:"explorer,omitempty"`
	Selector string            `json:"selector,omitempty"`
}

// Info - localized name and usage note for a catalog category
type Info struct {
	Key    string `json:"key"`
	Name   Text   `json:"name"`
	Notice Text   `json:"notice"` // handling note shown above the group, may be empty
}

// Context - the subject the investigator is looking at
type Context struct {
	Address string `json:"address,omitempty"`
	Chain   string `json:"chain,omitempty"` // registry key, "evm" for an unresolved 0x address
	Tx      string `json:"tx,omitempty"`
	URL     string `json:"url,omitempty"`
	Query   string `json:"query,omitempty"`
}

// Link - a ready-to-open deep link for the current subject
type Link struct {
	Kind string `json:"kind"`
	URL  string `json:"url"`
}

// Entry - a catalog card together with the links that fit the subject
type Entry struct {
	Tool
	Links []Link `json:"links"`
}

// Step - one stage of the investigation playbook
type Step struct {
	Title  Text   `json:"title"`
	Action Text   `json:"action"`
	Module string `json:"module"` // platform module that performs the stage
}

var (
	reAddress   = regexp.MustCompile(`^[A-Za-z0-9:_-]{24,110}$`)
	reTx        = regexp.MustCompile(`^(0x)?[A-Za-z0-9+/=_-]{32,128}$`)
	reNumericID = regexp.MustCompile(`^[0-9]{17,20}$`)
)

// Clean - validate a context and drop anything that must not reach a URL
func (c Context) Clean() Context {
	out := Context{Chain: strings.ToLower(strings.TrimSpace(c.Chain))}
	if a := strings.TrimSpace(c.Address); reAddress.MatchString(a) {
		out.Address = a
	}
	if t := strings.TrimSpace(c.Tx); reTx.MatchString(t) {
		out.Tx = t
	}
	if u := NormalizeURL(c.URL); u != "" {
		out.URL = u
	}
	if q := strings.TrimSpace(c.Query); q != "" && len(q) <= 200 && !strings.ContainsAny(q, "\r\n\t") {
		out.Query = q
	}
	return out
}

// NormalizeURL - accept only absolute http(s) URLs, a bare domain gets https
func NormalizeURL(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" || len(raw) > 2000 || strings.ContainsAny(raw, " \r\n\t<>\"'`") {
		return ""
	}
	if !strings.Contains(raw, "://") {
		raw = "https://" + raw
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil {
		return ""
	}
	if !strings.Contains(u.Hostname(), ".") {
		return ""
	}
	return u.String()
}

// Playbook - the working sequence of an investigation
func Playbook() []Step { return append([]Step(nil), playbook...) }

// Resolve - the whole catalog with links that match the subject
func (c *Catalog) Resolve(ctx Context) []Entry {
	ctx = ctx.Clean()
	out := make([]Entry, 0, len(c.Tools))
	for _, t := range c.Tools {
		out = append(out, Entry{Tool: t, Links: linksFor(t, ctx)})
	}
	return out
}

// linksFor - expand every template of a tool that the subject satisfies
func linksFor(t Tool, ctx Context) []Link {
	links := []Link{}
	seen := map[string]bool{}
	add := func(kind, u string) {
		if u == "" || seen[u] {
			return
		}
		seen[u] = true
		links = append(links, Link{Kind: kind, URL: u})
	}
	for _, tp := range t.Templates {
		switch tp.Kind {
		case KindAddress:
			if ctx.Address != "" {
				add(KindAddress, tp.expand(ctx.Address, ctx.Chain, false))
			}
		case KindTx:
			if ctx.Tx != "" {
				add(KindTx, tp.expand(ctx.Tx, ctx.Chain, true))
			}
		case KindURL:
			if ctx.URL != "" {
				add(KindURL, strings.NewReplacer(
					"{url}", ctx.URL,
					"{q}", url.QueryEscape(ctx.URL),
				).Replace(tp.Pattern))
			}
		case KindQuery:
			for _, q := range []string{ctx.Query, ctx.Address, ctx.Tx} {
				if q == "" || !tp.acceptsQuery(q) {
					continue
				}
				add(KindQuery, strings.ReplaceAll(tp.Pattern, "{q}", url.QueryEscape(q)))
				break
			}
		}
	}
	return links
}

// expand - build an address or transaction link, empty when the chain does not fit
func (tp Template) expand(subject, chain string, isTx bool) string {
	key := chain
	if key == "" || key == "evm" {
		if strings.HasPrefix(subject, "0x") {
			key = "ethereum"
		}
	}
	if tp.Explorer {
		if isTx {
			return chainreg.TxURL(key, subject)
		}
		return chainreg.AddressURL(key, subject)
	}
	slug := ""
	if tp.Slugs != nil {
		s, ok := tp.Slugs[key]
		if !ok {
			return ""
		}
		slug = s
	}
	return strings.NewReplacer(
		"{address}", subject,
		"{tx}", subject,
		"{slug}", slug,
		"{q}", url.QueryEscape(subject),
	).Replace(tp.Pattern)
}

func (tp Template) acceptsQuery(q string) bool {
	switch tp.Selector {
	case "":
		return true
	case "ip":
		return net.ParseIP(q) != nil
	case "numeric_id":
		return reNumericID.MatchString(q)
	default:
		return false
	}
}
