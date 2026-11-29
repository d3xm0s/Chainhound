package intel

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/d3xm0s/chainhound/internal/chainreg"
	"github.com/d3xm0s/chainhound/internal/chains"
	"github.com/d3xm0s/chainhound/internal/fanout"
	"github.com/d3xm0s/chainhound/internal/netx"
)

// Mention is an address-specific statement in a document the reader can open.
type Mention struct {
	Kind    string `json:"kind"`
	Source  string `json:"source"`
	Label   string `json:"label"`
	Address string `json:"address"`
	Excerpt string `json:"excerpt"`
	URL     string `json:"url"`
}

type MentionCheck struct {
	Source string `json:"source"`
	Status string `json:"status"`
}

type MentionReport struct {
	Address   string         `json:"address"`
	Chain     string         `json:"chain"`
	CheckedAt time.Time      `json:"checked_at"`
	Checks    []MentionCheck `json:"checks"`
	Mentions  []Mention      `json:"mentions"`
}

type mentionSource struct {
	name string
	read func(context.Context, subject) ([]Mention, error)
}

const (
	ensRecordBase = "https://api.ensideas.com/ens/resolve/"
	ofacBulletin  = "https://ofac.treasury.gov/recent-actions/20220422"
)

// WalletMentions checks the selected network. An address shared by two EVM
// networks does not transfer a label between those networks.
func WalletMentions(ctx context.Context, chain, address string) (*MentionReport, error) {
	chain = strings.ToLower(strings.TrimSpace(chain))
	if chain != "" {
		network, ok := chainreg.ByKey(chain)
		if !ok {
			return nil, errors.New("unknown network")
		}
		chain = network.Key
	}
	value := chains.UserAddressOnNetwork(address, chain)
	if value == "" {
		return nil, errors.New("invalid address encoding or incompatible network")
	}
	if chain == "" {
		chain = chains.Detect(value)
		if chain == "evm" {
			chain = "ethereum"
		}
	}
	network, ok := chainreg.ByKey(chain)
	if !ok {
		return nil, errors.New("unknown network")
	}
	// Public documents contain text. Search the spelling the investigator
	// supplied, including a legacy address or raw TON account representation.
	address = strings.TrimSpace(address)
	s := subject{input: address, addr: address, canon: value, family: familyOfChain(network), chain: chain}
	var sources []mentionSource
	if s.family == famEVM {
		sources = append(sources, mentionSource{"Blockscout", blockscoutMentions})
	}
	if s.chain == "ethereum" {
		sources = append(sources, mentionSource{"ENS Ideas", ensMentions},
			mentionSource{"OFAC · 2022-04-22", ofacBulletinMentions})
	}
	sources = append(sources, publicationSources(s)...)
	sources = append(sources, mentionSource{"GitHub", githubMentions})
	return collectMentions(ctx, s, sources)
}

func collectMentions(ctx context.Context, s subject, sources []mentionSource) (*MentionReport, error) {
	type result struct {
		mentions []Mention
		err      error
	}
	jobs := make([]func(context.Context) result, len(sources))
	for i, item := range sources {
		read := item.read
		jobs[i] = func(ctx context.Context) result {
			rows, err := read(ctx, s)
			return result{rows, err}
		}
	}
	report := &MentionReport{Address: s.canon, Chain: s.chain, Checks: []MentionCheck{}, Mentions: []Mention{}}
	for i, outcome := range fanout.Run(ctx, len(jobs), 20*time.Second, jobs) {
		origin := sources[i].name
		rows := outcome.Value.mentions
		failed := outcome.State != fanout.Done || outcome.Value.err != nil
		status := "no_match"
		switch {
		case outcome.State == fanout.Done && outcome.Value.err == errGitHubWindow:
			status = "limited"
		case len(rows) > 0 && failed:
			status = "partial"
		case len(rows) > 0:
			status = "matched"
		case failed:
			status = "unavailable"
		}
		for _, row := range rows {
			row.Source = origin
			report.Mentions = append(report.Mentions, row)
		}
		report.Checks = append(report.Checks, MentionCheck{origin, status})
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	report.CheckedAt = time.Now().UTC()
	return report, nil
}

func blockscoutMentions(ctx context.Context, s subject) ([]Mention, error) {
	chain, ok := chainreg.ByKey(s.chain)
	if !ok || chain.EVMID <= 0 {
		return nil, errors.New("missing EVM network")
	}
	page := bsMetadataURL(chain.EVMID, s.canon)
	var doc bsMetadata
	if err := client.GetJSON(ctx, page, &doc, netx.WithTimeout(8*time.Second), netx.WithRetries(0)); err != nil {
		return nil, err
	}
	if doc.Addresses == nil {
		return nil, errors.New("missing address records")
	}
	var rows []Mention
	for addr, record := range doc.Addresses {
		if !strings.EqualFold(addr, s.canon) || record.Tags == nil {
			return nil, errors.New("unexpected address record")
		}
		for _, tag := range record.Tags {
			// Generic categories and unscoped metadata are not owner names.
			if tag.TagType != "name" || strings.TrimSpace(string(tag.Name)) == "" {
				continue
			}
			name := strings.TrimSpace(string(tag.Name))
			if cleanName(name) != name {
				continue
			}
			rows = append(rows, Mention{Kind: "public_label", Label: name, Address: addr, URL: page,
				Excerpt: fmt.Sprintf("addresses[%s] · name: %s", addr, name)})
		}
	}
	return rows, nil
}

func ensMentions(ctx context.Context, s subject) ([]Mention, error) {
	name, err := ResolveEthereumName(ctx, s.canon)
	if err != nil || name == "" {
		return nil, err
	}
	return []Mention{{Kind: "public_label", Label: name, Address: s.addr,
		Excerpt: fmt.Sprintf("name: %s · address: %s", name, s.addr), URL: ensRecordBase + url.PathEscape(name)}}, nil
}

// A historical designation bulletin is evidence of publication on its date.
// Only the replacement entry for the named group is read.
var (
	ofacArticle    = regexp.MustCompile(`(?is)<article\s+id="node-965541"\s[^>]*>.*?</article\s*>`)
	ofacETHAddress = regexp.MustCompile(`Digital Currency Address - ETH (0x[0-9a-fA-F]{40})(?:[;[:space:]]|$)`)
)

func ofacBulletinMentions(ctx context.Context, s subject) ([]Mention, error) {
	body, err := client.GetBytes(ctx, ofacBulletin, netx.WithTimeout(8*time.Second), netx.WithRetries(0))
	if err != nil {
		return nil, err
	}
	return parseOFACBulletin(body, s)
}

func parseOFACBulletin(body []byte, s subject) ([]Mention, error) {
	article := ofacArticle.Find(body)
	if !bytes.Contains(article, []byte("04/22/2022")) {
		return nil, errors.New("bulletin entry unavailable")
	}
	decoder := xml.NewDecoder(bytes.NewReader(article))
	decoder.Strict = false
	decoder.AutoClose = xml.HTMLAutoClose
	decoder.Entity = xml.HTMLEntity
	changes := false
	for {
		tok, err := decoder.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
		start, ok := tok.(xml.StartElement)
		if !ok {
			continue
		}
		switch start.Name.Local {
		case "script", "style", "template", "noscript":
			if err := decoder.Skip(); err != nil {
				return nil, err
			}
		case "h4":
			var heading string
			if err := decoder.DecodeElement(&heading, &start); err != nil {
				return nil, err
			}
			changes = strings.TrimSpace(heading) == "The following changes have been made to OFAC's SDN List:"
		case "p":
			if !changes {
				continue
			}
			var para string
			if err := decoder.DecodeElement(&para, &start); err != nil {
				return nil, err
			}
			before, after, ok := strings.Cut(para, " -to- ")
			if !ok || !strings.HasPrefix(before, "LAZARUS GROUP (") || !strings.HasPrefix(after, "LAZARUS GROUP (") {
				continue
			}
			fields := ofacETHAddress.FindAllStringSubmatch(after, -1)
			if len(fields) == 0 {
				return nil, errors.New("bulletin address list unavailable")
			}
			for _, field := range fields {
				if strings.EqualFold(field[1], s.canon) {
					return []Mention{{Kind: "mention", Label: "LAZARUS GROUP", Address: field[1],
						Excerpt: "LAZARUS GROUP · Digital Currency Address - ETH " + field[1], URL: ofacBulletin + "#:~:text=" + field[1]}}, nil
				}
			}
			return nil, nil
		}
	}
	return nil, errors.New("bulletin entry unavailable")
}
