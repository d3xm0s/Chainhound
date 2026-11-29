package intel

import (
	"context"
	"sort"
	"strings"
	"time"
	"unicode"

	"github.com/d3xm0s/chainhound/internal/chainreg"
	"github.com/d3xm0s/chainhound/internal/netx"
	"github.com/d3xm0s/chainhound/internal/osint"
	"github.com/d3xm0s/chainhound/internal/safe"
)

// GraphExchangeLabels resolves explicit public exchange labels on each requested
// EVM network. Each response is keyed by the source network and canonical address.
func GraphExchangeLabels(ctx context.Context, byChain map[string]map[string]bool) map[string]map[string]osint.GraphAttribution {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	type batch struct {
		chain string
		rows  map[string]osint.GraphAttribution
	}
	results := make(chan batch, len(byChain))
	for network, set := range byChain {
		go func(network string, wanted map[string]bool) {
			defer safe.Recover(func(error) { results <- batch{network, nil} })
			chain, ok := chainreg.ByKey(network)
			if !ok || chain.Key != network || chain.EVMID == 0 {
				results <- batch{network, nil}
				return
			}
			chainID := chain.EVMID
			addresses := make([]string, 0, len(wanted))
			for addr := range wanted {
				if reEVM.MatchString(addr) {
					addresses = append(addresses, addr)
				}
			}
			sort.Strings(addresses)
			tags, _ := fetchBsTags(ctx, chainID, addresses, netx.WithCache(10*time.Minute), netx.WithRetries(0))
			rows := map[string]osint.GraphAttribution{}
			for addr, labels := range tags {
				if !wanted[addr] {
					continue
				}
				if exchange := namedExchange(labels); exchange != "" {
					rows[addr] = osint.GraphAttribution{Kind: "exchange", Name: exchange, Source: "Blockscout", SourceURL: bsMetadataURL(chainID, addr)}
				}
			}
			results <- batch{network, rows}
		}(network, set)
	}
	out := make(map[string]map[string]osint.GraphAttribution)
	for range byChain {
		b := <-results
		if len(b.rows) > 0 {
			out[b.chain] = b.rows
		}
	}
	return out
}

// namedExchange requires the provider's explicit CEX classification and a
// single, consistent organization name. Names alone never classify an address.
func namedExchange(tags []bsTag) string {
	var entity string
	var names []string
	cex := false
	for _, t := range tags {
		kind := strings.ToLower(string(t.TagType))
		name := strings.TrimSpace(string(t.Name))
		slug := strings.ToLower(strings.TrimSpace(string(t.Slug)))
		switch kind {
		case "name", "protocol", "generic":
			for _, raw := range []string{slug, name} {
				c := classifyTag("", raw)
				if c.flag != "" || c.category != "" && c.category != CatExchange && !strings.EqualFold(raw, "wallet") {
					return ""
				}
				for _, word := range strings.Fields(entityWords(raw)) {
					switch word {
					case "victim", "victims", "person", "human", "individual", "decentralised":
						return ""
					}
				}
			}
		default:
			continue
		}
		if kind == "generic" {
			switch slug {
			case "cex", "exchange", "centralized-exchange":
				cex = true
			}
			continue
		}
		if name != "" {
			names = append(names, name)
		}
		if kind != "name" || name == "" {
			continue
		}
		meta := parseBsMeta(t.Meta)
		cex = cex || meta.cexDeposit
		if candidate := strings.TrimSpace(meta.mainEntity); candidate != "" {
			if cleanName(candidate) != candidate || strings.ContainsAny(candidate, "|/;") {
				return ""
			}
			if entity != "" && !strings.EqualFold(entity, candidate) {
				return ""
			}
			entity = candidate
		}
	}
	if !cex || entity == "" {
		return ""
	}
	key := entityWords(entity)
	if key == "" {
		return ""
	}
	for _, name := range names {
		label := entityWords(name)
		if label != key && !strings.HasPrefix(label, key+" ") {
			return ""
		}
	}
	return entity
}

func entityWords(name string) string {
	return strings.Join(strings.FieldsFunc(strings.ToLower(name), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	}), " ")
}
