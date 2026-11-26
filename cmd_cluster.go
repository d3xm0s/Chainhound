// Chainhound - multi-chain investigation engine
// Author: d3xm0s <null0x1sec@proton.me>

package main

import (
	"flag"
	"fmt"

	"github.com/d3xm0s/chainhound/internal/chains"
	"github.com/d3xm0s/chainhound/internal/osint"
)

// cmdCluster - common-input heuristic on BTC
// addresses spent together as inputs of one transaction share one private key holder
func cmdCluster(args []string) error {
	fs := flag.NewFlagSet("cluster", flag.ExitOnError)
	maxTx := fs.Int("tx", 25, "transactions to analyze")
	fs.Parse(reorderArgs(args))
	if fs.NArg() < 1 {
		return fmt.Errorf("usage: chainhound cluster <btc address> [-tx N]")
	}
	addr := fs.Arg(0)
	if chains.Detect(addr) != "bitcoin" {
		return fmt.Errorf("cluster works on bitcoin addresses (common-input heuristic)")
	}

	btc := &chains.BTC{}
	transfers, err := btc.Transfers(addr, *maxTx)
	if err != nil {
		return fmt.Errorf("fetch failed: %w", err)
	}
	if len(transfers) == 0 {
		fmt.Println("[cluster] no transactions found for this address")
		return nil
	}

	// union-find over co-spent inputs
	parent := map[string]string{}
	var find func(string) string
	find = func(a string) string {
		if parent[a] != a {
			parent[a] = find(parent[a])
		}
		return parent[a]
	}
	union := func(a, b string) {
		ra, rb := find(a), find(b)
		if ra != rb {
			parent[rb] = ra
		}
	}
	parent[addr] = addr

	seenTx := map[string]bool{}
	for _, t := range transfers {
		if seenTx[t.TxID] {
			continue
		}
		seenTx[t.TxID] = true
		inputs, err := btc.TxInputs(t.TxID)
		if err != nil {
			continue
		}
		if len(inputs) < 2 {
			continue
		}
		for _, in := range inputs {
			if _, ok := parent[in]; !ok {
				parent[in] = in
			}
			union(addr, in)
		}
	}

	root := find(addr)
	var members []string
	for a := range parent {
		if find(a) == root {
			members = append(members, a)
		}
	}

	fmt.Printf("[cluster] analyzed %d transactions\n", len(seenTx))
	fmt.Printf("[cluster] entity cluster: %d addresses controlled by the same key holder\n\n", len(members))
	for _, m := range members {
		tag := ""
		if l, ok := osint.Lookup(m); ok {
			tag = fmt.Sprintf("  << %s [%s]", l.Name, l.Category)
		}
		mark := "  "
		if m == addr {
			mark = "* "
		}
		fmt.Printf("  %s%s%s\n", mark, m, tag)
	}
	return nil
}
