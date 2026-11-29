package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"sort"
	"strconv"
	"time"

	"github.com/d3xm0s/chainhound/internal/heuristics"
	"github.com/d3xm0s/chainhound/internal/store"
	"github.com/d3xm0s/chainhound/internal/trace"
)

// cmdTrace - follow the money, print the flow graph and findings
func cmdTrace(args []string) error {
	fs := flag.NewFlagSet("trace", flag.ExitOnError)
	depth := fs.Int("depth", 2, "hops to follow")
	maxNodes := fs.Int("max", 60, "max addresses to visit")
	minAmount := fs.Float64("min", 0, "ignore flows below this amount")
	jsonOut := fs.String("json", "", "write raw graph JSON to file")
	budget := fs.Duration("timeout", 2*time.Minute, "time budget for the whole trace, what was read by then is reported")
	fs.Parse(reorderArgs(args))
	if fs.NArg() < 1 {
		return fmt.Errorf("usage: chainhound trace <address> [-depth N] [-max N] [-min X] [-timeout 2m] [-json file]")
	}
	addr, err := addressArg(fs.Arg(0), "")
	if err != nil {
		return err
	}
	if err := traceLimits(*depth, *maxNodes, *minAmount); err != nil {
		return err
	}
	if *budget <= 0 {
		return fmt.Errorf("timeout must be positive")
	}

	printCLI("[trace] sampling address flows for %s - depth %d, up to %d history reads\n", addr, *depth, *maxNodes)

	g := trace.Trace(addr, trace.Options{
		Depth:     *depth,
		MaxNodes:  *maxNodes,
		MinAmount: *minAmount,
		TxLimit:   25,
		Pace: trace.Pace{
			Budget: *budget,
			Progress: func(p trace.Progress) {
				line := fmt.Sprintf("[trace] hop %d: reading %d address histories", p.Depth, p.Reading)
				if p.Skipped > 0 {
					line += fmt.Sprintf(", %d shared services not walked into", p.Skipped)
				}
				fmt.Fprintln(os.Stderr, line)
			},
		},
	})

	fmt.Printf("[trace] sampled graph: %d addresses, %d aggregated flows\n\n", len(g.Nodes), len(g.Edges))

	printReadLimits(g.Coverage)
	printNotFollowed(g)
	if g.Coverage.Failed > 0 {
		fmt.Printf("[trace] provider reads: %d/%d succeeded\n", g.Coverage.Succeeded, g.Coverage.Attempted)
		for _, fail := range g.Coverage.Failures {
			printCLI("  %s %s %s: %s\n", fail.Chain, short(fail.Address), fail.Source, fail.Error)
		}
	}
	fmt.Println("fund flows (largest first):")
	for _, e := range g.Edges {
		tag := ""
		if n, ok := g.Nodes[e.To]; ok && n.Label != "" {
			tag = fmt.Sprintf("  << %s [%s]", n.Label, n.Category)
		}
		amount := e.AmountExact
		if amount == "" {
			amount = strconv.FormatFloat(e.Amount, 'f', -1, 64)
		}
		printCLI("  %s -> %s  %s %s  (%s, %d transfers)%s\n",
			short(e.From), short(e.To), amount, e.Asset, e.Chain, e.Count, tag)
	}
	if len(g.Unattributed) > 0 {
		fmt.Printf("\nobserved inbound transfers with unknown sources (%d):\n", len(g.Unattributed))
		for _, t := range g.Unattributed {
			amount := t.AmountExact
			if amount == "" {
				amount = strconv.FormatFloat(t.Amount, 'f', -1, 64)
			}
			printCLI("  %s %s (%s, tx %s, event %s)\n", amount, t.Asset, t.Chain, t.TxID, t.EventID)
		}
	}

	findings := heuristics.Analyze(g)
	if len(findings) > 0 {
		fmt.Println("\nfindings:")
		for _, f := range findings {
			printCLI("  [%-6s] %s - %s\n", f.Severity, f.Type, f.Detail)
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
		if err := store.WriteFile(*jsonOut, data); err != nil {
			return err
		}
		printCLI("\n[trace] graph JSON saved to %s\n", *jsonOut)
	}
	if g.Coverage.Succeeded == 0 {
		return fmt.Errorf("no address history source responded")
	}
	return nil
}

// printNotFollowed - where the trace stopped on purpose or ran out of time,
// so an address without outflows is not mistaken for a dead end
func printNotFollowed(g *trace.Graph) {
	titles := map[string]string{
		trace.SharedService: "shared services, outflows not followed (funds of many users mix there)",
		trace.ReadTimedOut:  "history did not arrive in time, outflows unknown",
		trace.OutOfBudget:   "not read within the time budget, outflows unknown",
	}
	held := map[string][]*trace.Node{}
	for _, node := range g.Nodes {
		if node.NotFollowed != "" {
			held[node.NotFollowed] = append(held[node.NotFollowed], node)
		}
	}
	for _, reason := range []string{trace.SharedService, trace.ReadTimedOut, trace.OutOfBudget} {
		nodes := held[reason]
		if len(nodes) == 0 {
			continue
		}
		sort.Slice(nodes, func(i, j int) bool { return nodes[i].Address < nodes[j].Address })
		printCLI("[trace] %s:\n", titles[reason])
		for _, node := range nodes {
			line := "  " + short(node.Address)
			if node.NotFollowedWhy != "" {
				line += "  " + node.NotFollowedWhy
			}
			printCLI("%s\n", line)
		}
	}
}
