package main

import (
	"flag"
	"fmt"
	"strconv"
	"time"

	"github.com/d3xm0s/chainhound/internal/chains"
	"github.com/d3xm0s/chainhound/internal/osint"
)

// cmdScan - quick recon on a single address
func cmdScan(args []string) error {
	fs := flag.NewFlagSet("scan", flag.ExitOnError)
	network := fs.String("chain", "", "restrict an EVM address to a named network")
	limit := fs.Int("limit", 10, "recent transfer sample size (1-100)")
	fs.Parse(reorderArgs(args))
	if fs.NArg() < 1 {
		return fmt.Errorf("usage: chainhound scan <address> [-chain name] [-limit N]")
	}
	addr, err := addressArg(fs.Arg(0), *network)
	if err != nil {
		return err
	}
	chain := chains.Detect(addr)

	if *limit < 1 || *limit > 100 {
		return fmt.Errorf("limit must be between 1 and 100")
	}
	if *network != "" && *network != chain {
		_, evm := chains.AdapterFor(*network).(*chains.EVM)
		if chain != "evm" || !evm {
			return fmt.Errorf("network %q does not match this address", *network)
		}
		chain = *network
	}
	printCLI("[scan] %s\n", addr)
	printCLI("[scan] detected chain: %s\n", chain)

	if l, ok := osint.LookupOnChain(addr, chain); ok {
		printCLI("[scan] ATTRIBUTION: %s [%s]\n", l.Name, l.Category)
	}

	adapter := chains.AdapterFor(chain)
	if evm, ok := adapter.(*chains.EVM); ok {
		fmt.Println("[scan] reading EVM balances...")
		nets, coverage := evm.NetworkActivity(addr)
		if coverage.Failed > 0 {
			fmt.Printf("[scan] balance and counter reads: %d/%d succeeded\n", coverage.Succeeded, coverage.Attempted)
		}
		printReadLimits(coverage)
		if len(nets) == 0 && !coverage.Incomplete() {
			fmt.Println("[scan] no activity found on any tracked EVM network")
		}
		for _, n := range nets {
			count := strconv.Itoa(n.TxCount)
			if n.TxCountUnavailable {
				count = "unknown"
			}
			balance := "unknown"
			if !n.BalanceUnavailable {
				balance = hubAmount(n.Balance) + " " + n.Asset
			}
			printCLI("  %-10s balance: %-24s txs: %s\n", n.Chain, balance, count)
		}
		if len(nets) > 1 {
			fmt.Printf("[scan] address active on %d networks\n", len(nets))
		}
	} else {
		info, err := adapter.Info(addr)
		if err != nil {
			printCLI("[scan] address information unavailable: %v\n", err)
		} else {
			printCLI("  balance: %s %s\n", hubAmount(info.Balance), info.Asset)
			if info.TxCountUnavailable {
				fmt.Println("  transactions: unknown")
			} else {
				fmt.Printf("  transactions: %d\n", info.TxCount)
			}
		}
	}

	transfers, coverage := chains.ReadTransfers(adapter, addr, *limit)
	printReadLimits(coverage)
	if coverage.Failed > 0 {
		fmt.Printf("[scan] transfer reads: %d/%d succeeded\n", coverage.Succeeded, coverage.Attempted)
		for _, failure := range coverage.Failures {
			printCLI("  %s (%s): %s\n", failure.Chain, failure.Source, failure.Error)
		}
	}
	if coverage.Succeeded == 0 {
		return fmt.Errorf("no transfer source responded")
	}
	if len(transfers) > 0 {
		fmt.Println("[scan] recent activity:")
		for _, t := range transfers {
			dir := "OUT"
			cp := t.To
			if chains.CanonicalAddress(t.To) == addr {
				dir = "IN "
				cp = t.From
			}
			if cp == "" {
				cp = "unknown"
			}
			ts := time.Unix(t.Timestamp, 0).UTC().Format("2006-01-02 15:04")
			tag := ""
			if l, ok := osint.LookupOnChain(cp, t.Chain); ok {
				tag = fmt.Sprintf(" [%s: %s]", l.Category, l.Name)
			}
			amount := t.AmountExact
			if amount == "" {
				amount = strconv.FormatFloat(t.Amount, 'f', -1, 64)
			}
			printCLI("  %s %s %s %s %s%s  (%s, %s, tx %s)\n", dir, amount, t.Asset, arrow(dir), short(cp), tag, ts, t.Chain, t.TxID)
		}
	}
	printCLI("[scan] explorer: %s\n", osint.ExplorerURL(chain, addr))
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

func printReadLimits(coverage chains.Coverage) {
	for _, limit := range coverage.Limits {
		printCLI("  %s (%s): %s\n", limit.Chain, limit.Source, limit.Detail)
	}
}
