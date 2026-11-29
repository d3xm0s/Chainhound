package webui

import (
	"context"
	"github.com/d3xm0s/chainhound/internal/chainreg"
	"github.com/d3xm0s/chainhound/internal/chains"
	"github.com/d3xm0s/chainhound/internal/intel"
	"github.com/d3xm0s/chainhound/internal/osint"
	"github.com/d3xm0s/chainhound/internal/trace"
	"strings"
)

// EnrichGraphExchanges batches unknown addresses by observed network. Label
// availability is independent of transaction coverage. Only web traces opt in.
func enrichGraphExchanges(ctx context.Context, g *trace.Graph) {
	byChain := make(map[string]map[string]bool)
	for _, n := range g.Nodes {
		if chains.Detect(n.Address) != "evm" {
			continue
		}
		observe := func(network string) {
			chain, ok := chainreg.ByKey(network)
			if !ok || chain.EVMID == 0 || chain.Key != network {
				return
			}
			if _, known := n.Attributions[network]; known {
				return
			}
			if _, known := osint.GraphAttributionOnChain(n.Address, network); known {
				return
			}
			if _, known := osint.LookupOnChain(n.Address, network); known {
				return
			}
			if byChain[network] == nil {
				byChain[network] = map[string]bool{}
			}
			byChain[network][strings.ToLower(n.Address)] = true
		}
		observe(n.Chain)
		for _, v := range n.Volumes {
			observe(v.Chain)
		}
	}
	for network, labels := range intel.GraphExchangeLabels(ctx, byChain) {
		for address, fact := range labels {
			n := g.Nodes[address]
			if n == nil {
				continue
			}
			if n.Attributions == nil {
				n.Attributions = map[string]osint.GraphAttribution{}
			}
			n.Attributions[network] = fact
		}
	}
}
