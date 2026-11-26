// Chainhound - multi-chain investigation engine
// Author: d3xm0s <null0x1sec@proton.me>

package main

import (
	"flag"
	"fmt"
	"strings"
	"time"

	"github.com/d3xm0s/chainhound/internal/chains"
	"github.com/d3xm0s/chainhound/internal/osint"
)

// cmdScan - quick recon on a single address
func cmdScan(args []string) error {
	fs := flag.NewFlagSet("scan", flag.ExitOnError)
	fs.Parse(reorderArgs(args))
	if fs.NArg() < 1 {
		return fmt.Errorf("usage: chainhound scan <address>")
	}
	addr := fs.Arg(0)
	chain := chains.Detect(addr)
	if chain == "" {
		return fmt.Errorf("unrecognized address format: %s", addr)
	}

	fmt.Printf("[scan] %s\n", addr)
	fmt.Printf("[scan] detected chain: %s\n", chain)

	if l, ok := osint.Lookup(addr); ok {
		fmt.Printf("[scan] ATTRIBUTION: %s [%s]\n", l.Name, l.Category)
	}

	adapter := chains.AdapterFor(chain)
	if evm, ok := adapter.(*chains.EVM); ok {
		fmt.Println("[scan] probing all EVM networks in parallel...")
		nets := evm.NetworkActivity(addr)
		if len(nets) == 0 {
			fmt.Println("[scan] no activity found on any tracked EVM network")
		}
		var total float64
		for _, n := range nets {
			fmt.Printf("  %-10s balance: %-18.8f %-5s txs: %d\n", n.Chain, n.Balance, n.Asset, n.TxCount)
			total += n.Balance
		}
		if len(nets) > 1 {
			fmt.Printf("[scan] active on %d networks - cross-chain actor\n", len(nets))
		}
	} else {
		info, err := adapter.Info(addr)
		if err != nil {
			return fmt.Errorf("fetch failed: %w", err)
		}
		fmt.Printf("  balance: %.8f %s\n", info.Balance, info.Asset)
		fmt.Printf("  transactions: %d\n", info.TxCount)
	}

	transfers, err := adapter.Transfers(addr, 10)
	if err == nil && len(transfers) > 0 {
		fmt.Println("[scan] recent activity:")
		for _, t := range transfers {
			dir := "OUT"
			cp := t.To
			if strings.EqualFold(t.To, addr) {
				dir = "IN "
				cp = t.From
			}
			ts := time.Unix(t.Timestamp, 0).UTC().Format("2006-01-02 15:04")
			tag := ""
			if l, ok := osint.Lookup(cp); ok {
				tag = fmt.Sprintf(" [%s: %s]", l.Category, l.Name)
			}
			fmt.Printf("  %s %-8.6f %-6s %s %s%s  (%s)\n", dir, t.Amount, t.Asset, arrow(dir), short(cp), tag, ts)
		}
	}
	fmt.Printf("[scan] explorer: %s\n", osint.ExplorerURL(chain, addr))
	return nil
}

func arrow(dir string) string {
	if dir == "OUT" {
		return "->"
	}
	return "<-"
}

func short(a string) string {
	if len(a) <= 16 {
		return a
	}
	return a[:8] + "..." + a[len(a)-5:]
}
