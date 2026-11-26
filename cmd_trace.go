// Chainhound - multi-chain investigation engine
// Author: d3xm0s <null0x1sec@proton.me>

package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"

	"github.com/d3xm0s/chainhound/internal/chains"
	"github.com/d3xm0s/chainhound/internal/heuristics"
	"github.com/d3xm0s/chainhound/internal/trace"
)

// cmdTrace - follow the money, print the flow graph and findings
func cmdTrace(args []string) error {
	fs := flag.NewFlagSet("trace", flag.ExitOnError)
	depth := fs.Int("depth", 2, "hops to follow")
	maxNodes := fs.Int("max", 60, "max addresses to visit")
	minAmount := fs.Float64("min", 0, "ignore flows below this amount")
	jsonOut := fs.String("json", "", "write raw graph JSON to file")
	fs.Parse(reorderArgs(args))
	if fs.NArg() < 1 {
		return fmt.Errorf("usage: chainhound trace <address> [-depth N] [-max N] [-min X] [-json file]")
	}
	addr := fs.Arg(0)
	if chains.Detect(addr) == "" {
		return fmt.Errorf("unrecognized address format: %s", addr)
	}
	if *depth <= 0 {
		*depth = 2
	}
	if *maxNodes <= 0 {
		*maxNodes = 60
	}

	fmt.Printf("[trace] following outflows from %s - depth %d, max %d nodes\n", addr, *depth, *maxNodes)

	g := trace.Trace(addr, trace.Options{
		Depth:     *depth,
		MaxNodes:  *maxNodes,
		MinAmount: *minAmount,
		TxLimit:   25,
	})

	fmt.Printf("[trace] graph complete: %d addresses, %d aggregated flows\n\n", len(g.Nodes), len(g.Edges))

	fmt.Println("fund flows (largest first):")
	for _, e := range g.Edges {
		tag := ""
		if n, ok := g.Nodes[e.To]; ok && n.Label != "" {
			tag = fmt.Sprintf("  << %s [%s]", n.Label, n.Category)
		}
		fmt.Printf("  %s -> %s  %.6f %s  (%s, %d tx)%s\n",
			short(e.From), short(e.To), e.Amount, e.Asset, e.Chain, e.Count, tag)
	}

	findings := heuristics.Analyze(g)
	if len(findings) > 0 {
		fmt.Println("\nfindings:")
		for _, f := range findings {
			fmt.Printf("  [%-6s] %s - %s\n", f.Severity, f.Type, f.Detail)
		}
	}

	if *jsonOut != "" {
		data, err := json.MarshalIndent(map[string]interface{}{
			"graph":    g,
			"findings": findings,
		}, "", "  ")
		if err != nil {
			return err
		}
		if err := os.WriteFile(*jsonOut, data, 0644); err != nil {
			return err
		}
		fmt.Printf("\n[trace] graph JSON saved to %s\n", *jsonOut)
	}
	return nil
}
