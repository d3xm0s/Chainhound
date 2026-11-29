package report

import (
	"crypto/sha256"
	"fmt"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/d3xm0s/chainhound/internal/heuristics"
	"github.com/d3xm0s/chainhound/internal/osint"
	"github.com/d3xm0s/chainhound/internal/store"
	"github.com/d3xm0s/chainhound/internal/trace"
)

// Generate writes a sampled case report and the supporting evidence references.
func Generate(caseName string, g *trace.Graph, findings []heuristics.Finding, evidence []osint.Evidence, outPath string) error {
	var b strings.Builder

	b.WriteString(fmt.Sprintf("# Investigation Report: %s\n\n", mdCell(caseName)))
	b.WriteString(fmt.Sprintf("- Date: %s\n", time.Now().UTC().Format("2006-01-02 15:04 UTC")))
	b.WriteString(fmt.Sprintf("- Root address: `%s`\n", mdCell(g.Root)))
	b.WriteString(fmt.Sprintf("- Scope: %d addresses, %d aggregated flows\n", len(g.Nodes), len(g.Edges)))
	b.WriteString(fmt.Sprintf("- Provider reads: %d/%d succeeded\n", g.Coverage.Succeeded, g.Coverage.Attempted))
	for _, sample := range g.Coverage.Samples {
		fmt.Fprintf(&b, "- Requested sample (%s, %s) - %s\n", mdCell(sample.Chain), mdCell(sample.Address), mdCell(sample.Detail))
	}
	for _, limit := range g.Coverage.Limits {
		fmt.Fprintf(&b, "- %s / %s: %s\n", mdCell(limit.Chain), mdCell(limit.Source), mdCell(limit.Detail))
	}
	if g.Coverage.Incomplete() {
		b.WriteString("- Coverage: incomplete\n")
		for _, failure := range g.Coverage.Failures {
			if failure.Recovered {
				continue
			}
			fmt.Fprintf(&b, "  - %s / %s for %s: %s\n",
				mdCell(failure.Chain), mdCell(failure.Source), mdCell(failure.Address), mdCell(failure.Error))
		}
	}
	b.WriteString("- Findings are heuristics from the fetched transfer history.\n\n")

	// key findings first - what matters in the first 30 seconds
	b.WriteString("## Key Findings\n\n")
	if len(findings) == 0 {
		switch {
		case g.Coverage.Succeeded == 0:
			b.WriteString("No provider returned a usable transfer sample.\n\n")
		default:
			b.WriteString("No automated patterns detected in the retrieved sample.\n\n")
		}
	} else {
		order := map[string]int{"high": 0, "medium": 1, "low": 2}
		sort.SliceStable(findings, func(i, j int) bool {
			return order[findings[i].Severity] < order[findings[j].Severity]
		})
		for _, f := range findings {
			b.WriteString(fmt.Sprintf("- **[%-6s]** `%s` - %s\n", mdCell(strings.ToUpper(f.Severity)), mdCell(f.Type), mdCell(f.Detail)))
		}
		b.WriteString("\n")
	}

	// attributed addresses
	b.WriteString("## Attributed Addresses\n\n")
	addresses := make([]string, 0, len(g.Nodes))
	for address := range g.Nodes {
		addresses = append(addresses, address)
	}
	sort.Strings(addresses)
	hasAttribution := false
	for _, address := range addresses {
		node := g.Nodes[address]
		if node.Label == "" {
			continue
		}
		if !hasAttribution {
			b.WriteString("| Address | Local label | Category | Chain |\n")
			b.WriteString("|---|---|---|---|\n")
			hasAttribution = true
		}
		fmt.Fprintf(&b, "| `%s` | %s | %s | %s |\n",
			mdCell(node.Address), mdCell(node.Label), mdCell(node.Category), mdCell(node.Chain))
	}
	if !hasAttribution {
		b.WriteString("No known attributions in the traced graph.\n")
	}
	b.WriteString("\n")

	// fund flow table
	b.WriteString("## Fund Flows\n\n")
	b.WriteString("| From | To | Amount | Asset | Asset ID | Chain | Events | Sample transaction IDs |\n")
	b.WriteString("|---|---|---|---|---|---|---|---|\n")
	for _, e := range g.Edges {
		fmt.Fprintf(&b, "| `%s` | `%s` | %s | %s | %s | %s | %d | %s |\n",
			mdCell(e.From), mdCell(e.To), mdCell(edgeAmount(e)),
			mdCell(e.Asset), mdCell(e.AssetID), mdCell(e.Chain), e.Count, mdCell(strings.Join(e.TxIDs, ", ")))
	}
	b.WriteString("\n")

	if len(g.Unattributed) > 0 {
		b.WriteString("## Outputs with unknown source\n\n")
		b.WriteString("| Recipient | Amount | Asset | Network | Transaction ID | Output |\n|---|---|---|---|---|---|\n")
		for _, movement := range g.Unattributed {
			amount := movement.AmountExact
			if amount == "" {
				amount = strconv.FormatFloat(movement.Amount, 'f', -1, 64)
			}
			fmt.Fprintf(&b, "| `%s` | %s | %s | %s | `%s` | %s |\n", mdCell(movement.To), mdCell(amount),
				mdCell(movement.Asset), mdCell(movement.Chain), mdCell(movement.TxID), mdCell(movement.EventID))
		}
		b.WriteString("\n")
	}

	// visual graph
	b.WriteString("## Flow Graph\n\n```mermaid\ngraph LR\n")
	for _, e := range g.Edges {
		from := nodeID(e.From)
		to := nodeID(e.To)
		b.WriteString(fmt.Sprintf("  %s[\"%s\"] -->|\"%s %s\"| %s[\"%s\"]\n",
			from, chartText(labelFor(g, e.From)), chartText(edgeAmount(e)), chartText(e.Asset+" / "+e.Chain), to, chartText(labelFor(g, e.To))))
	}
	b.WriteString("```\n\n")

	// evidence section
	if len(evidence) > 0 {
		b.WriteString("## Archived Evidence\n\n")
		for _, ev := range evidence {
			fmt.Fprintf(&b, "- Original: %s\n", mdCell(ev.Original))
			if ev.Saved {
				fmt.Fprintf(&b, "  - Wayback capture: %s\n", mdCell(ev.Wayback))
			} else {
				fmt.Fprintf(&b, "  - Wayback capture unconfirmed: %s\n", mdCell(ev.CaptureError))
				if ev.Wayback != "" {
					fmt.Fprintf(&b, "  - Wayback lookup: %s\n", mdCell(ev.Wayback))
				}
			}
			if ev.ArchiveToday != "" {
				fmt.Fprintf(&b, "  - Archive.today lookup: %s\n", mdCell(ev.ArchiveToday))
			}
		}
		b.WriteString("\n")
	}

	// explorer links for every node
	b.WriteString("## Explorer Links\n\n")
	for _, address := range addresses {
		node := g.Nodes[address]
		fmt.Fprintf(&b, "- [%s](%s) - %s\n", mdCell(trim(node.Address)), osint.ExplorerURL(node.Chain, url.PathEscape(node.Address)), mdCell(node.Chain))
	}

	return store.WriteFile(outPath, []byte(b.String()))
}

func edgeAmount(edge *trace.Edge) string {
	if edge.AmountExact != "" {
		return edge.AmountExact
	}
	return strconv.FormatFloat(edge.Amount, 'f', -1, 64)
}

func trim(a string) string {
	if len(a) <= 16 {
		return a
	}
	return a[:8] + "..." + a[len(a)-5:]
}

func nodeID(address string) string {
	sum := sha256.Sum256([]byte(address))
	return fmt.Sprintf("n%x", sum[:8])
}

// mdCell - a value from the chain or from a public tag as plain characters.
// Brackets and the exclamation mark are neutralized as well: a token named
// like an image would be fetched from its host when the report is opened.
func mdCell(value string) string {
	return strings.NewReplacer("\n", " ", "\r", " ", "|", "&#124;", "<", "&lt;", ">", "&gt;", "`", "&#96;",
		"[", "&#91;", "]", "&#93;", "!", "&#33;").Replace(value)
}

func chartText(value string) string {
	return strings.Map(func(r rune) rune {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
			return r
		case strings.ContainsRune(" .:/_+()-", r):
			return r
		default:
			return ' '
		}
	}, value)
}

func labelFor(g *trace.Graph, addr string) string {
	if n, ok := g.Nodes[addr]; ok && n.Label != "" {
		return n.Label
	}
	return trim(addr)
}
