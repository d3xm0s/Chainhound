package main

import (
	"flag"
	"fmt"
	"slices"

	"github.com/d3xm0s/chainhound/internal/chains"
	"github.com/d3xm0s/chainhound/internal/osint"
)

// cmdCluster lists Bitcoin addresses observed as co-inputs with the subject.
func cmdCluster(args []string) error {
	fs := flag.NewFlagSet("cluster", flag.ExitOnError)
	maxTx := fs.Int("tx", 25, "transactions to analyze")
	fs.Parse(reorderArgs(args))
	if fs.NArg() < 1 {
		return fmt.Errorf("usage: chainhound cluster <btc address> [-tx N]")
	}
	addr := chains.UserAddress(fs.Arg(0))
	if chains.Detect(addr) != "bitcoin" {
		return fmt.Errorf("cluster works on bitcoin addresses (common-input heuristic)")
	}

	btc := &chains.BTC{}
	if *maxTx < 1 {
		return fmt.Errorf("tx must be positive")
	}
	ids, coverage := btc.TransactionIDs(addr, *maxTx)
	if coverage.Failed > 0 {
		if len(ids) == 0 {
			return fmt.Errorf("fetch failed: %s", coverage.Failures[0].Error)
		}
		printCLI("[cluster] partial transaction history: %s\n", coverage.Failures[0].Error)
	}
	printReadLimits(coverage)
	if len(ids) == 0 {
		fmt.Println("[cluster] no transactions found for this address")
		return nil
	}

	members, analyzed, failed := clusterMembers(addr, ids, btc.TxInputs)
	fmt.Printf("[cluster] checked inputs for %d transactions\n", analyzed)
	if failed > 0 {
		fmt.Printf("[cluster] partial results: inputs unavailable for %d transactions\n", failed)
	}
	fmt.Printf("[cluster] common-input heuristic: %d co-spent addresses\n\n", len(members)-1)
	for _, m := range members {
		tag := ""
		if l, ok := osint.Lookup(m); ok {
			tag = fmt.Sprintf("  << %s [%s]", l.Name, l.Category)
		}
		mark := "  "
		if m == addr {
			mark = "* "
		}
		printCLI("  %s%s%s\n", mark, m, tag)
	}
	return nil
}

func clusterMembers(addr string, ids []string, fetchInputs func(string) ([]string, error)) (members []string, analyzed, failed int) {
	seenTx := map[string]bool{}
	coInputs := map[string]bool{}
	for _, id := range ids {
		if id == "" || seenTx[id] {
			continue
		}
		seenTx[id] = true
		inputs, err := fetchInputs(id)
		if err != nil {
			failed++
			continue
		}
		analyzed++
		if !slices.Contains(inputs, addr) {
			continue
		}
		for _, input := range inputs {
			if input != "" && input != addr {
				coInputs[input] = true
			}
		}
	}

	members = []string{addr}
	for input := range coInputs {
		members = append(members, input)
	}
	slices.Sort(members[1:])
	return members, analyzed, failed
}
