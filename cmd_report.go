package main

import (
	"flag"
	"fmt"

	"github.com/d3xm0s/chainhound/internal/heuristics"
	"github.com/d3xm0s/chainhound/internal/osint"
	"github.com/d3xm0s/chainhound/internal/report"
	"github.com/d3xm0s/chainhound/internal/trace"
)

// cmdReport - full case report: trace, findings, evidence, graph
func cmdReport(args []string) error {
	fs := flag.NewFlagSet("report", flag.ExitOnError)
	name := fs.String("name", "case", "case name for the report")
	depth := fs.Int("depth", 2, "hops to follow")
	maxNodes := fs.Int("max", 60, "max addresses to visit")
	out := fs.String("out", "", "output markdown file")
	evidenceURLs := fs.String("evidence", "", "comma separated URLs to archive as evidence")
	fs.Parse(reorderArgs(args))
	if fs.NArg() < 1 {
		return fmt.Errorf("usage: chainhound report <address> [-name case] [-depth N] [-max N] [-out file] [-evidence url1,url2]")
	}
	addr, err := addressArg(fs.Arg(0), "")
	if err != nil {
		return err
	}
	if err := traceLimits(*depth, *maxNodes, 0); err != nil {
		return err
	}
	if *out == "" {
		*out = fileSlug(*name) + "-report.md"
	}

	printCLI("[report] tracing %s...\n", addr)
	g := trace.Trace(addr, trace.Options{Depth: *depth, MaxNodes: *maxNodes, TxLimit: 25})
	findings := heuristics.Analyze(g)
	fmt.Printf("[report] graph: %d addresses, %d flows, %d findings\n", len(g.Nodes), len(g.Edges), len(findings))

	var evidence []osint.Evidence
	if *evidenceURLs != "" {
		for _, u := range splitComma(*evidenceURLs) {
			printCLI("[report] archiving evidence: %s\n", u)
			evidence = append(evidence, osint.Snapshot(u))
		}
	}

	if err := report.Generate(*name, g, findings, evidence, *out); err != nil {
		return err
	}
	printCLI("[report] case file written to %s\n", *out)
	if g.Coverage.Succeeded == 0 {
		return fmt.Errorf("no transfer history could be read; see the coverage section in %s", *out)
	}
	return nil
}

func splitComma(s string) []string {
	var out []string
	cur := ""
	for _, c := range s {
		if c == ',' {
			if cur != "" {
				out = append(out, cur)
			}
			cur = ""
			continue
		}
		cur += string(c)
	}
	if cur != "" {
		out = append(out, cur)
	}
	return out
}
