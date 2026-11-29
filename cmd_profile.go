package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"time"

	"github.com/d3xm0s/chainhound/internal/profile"
	"github.com/d3xm0s/chainhound/internal/store"
)

// cmdProfile prints observations from an address history sample.
func cmdProfile(args []string) error {
	fs := flag.NewFlagSet("profile", flag.ExitOnError)
	jsonOut := fs.String("json", "", "write sampled address profile JSON to file")
	fs.Parse(reorderArgs(args))
	if fs.NArg() < 1 {
		return fmt.Errorf("usage: chainhound profile <address> [-json file]")
	}
	addr, err := addressArg(fs.Arg(0), "")
	if err != nil {
		return err
	}

	printCLI("[profile] sampling address history for %s...\n", addr)
	p, err := profile.Build(addr)
	if err != nil {
		return err
	}

	fmt.Printf("\n== ADDRESS PROFILE ==\n\n")
	printCLI("  address:      %s\n", p.Address)
	printCLI("  chain:        %s\n", p.Chain)
	if p.Asset != "" {
		printCLI("  balance:      %s %s\n", hubAmount(p.Balance), p.Asset)
	}
	if p.BalanceError != "" {
		printCLI("  balance read: %s\n", p.BalanceError)
	}
	if p.TxCountUnavailable {
		fmt.Println("  transactions: unknown")
	} else {
		fmt.Printf("  transactions: %d\n", p.TxCount)
	}
	printReadLimits(p.Coverage)
	fmt.Printf("  history reads: %d succeeded, %d failed\n", p.Coverage.Succeeded, p.Coverage.Failed)
	fmt.Printf("  sample:      %d transfers, %d dated transactions\n", p.SampledTransfers, p.DatedTransactions)
	fmt.Printf("  observed directions: %d inbound, %d outbound\n", p.SampledInbound, p.SampledOutbound)
	if p.FirstSeen > 0 {
		printCLI("  oldest tx in fetched window: %s\n", time.Unix(p.FirstSeen, 0).UTC().Format("2006-01-02"))
		printCLI("  latest tx:                   %s\n", time.Unix(p.LastSeen, 0).UTC().Format("2006-01-02"))
	}
	printCLI("  sampled activity: %s\n", p.EntityType)
	if p.TimezoneHint != "" {
		printCLI("  quiet window: %s\n", p.TimezoneHint)
	}
	if p.ENS != "" {
		printCLI("  ENS name:     %s\n", p.ENS)
	}
	if p.FirstFunder != "" {
		printCLI("  observed funding source: %s (%s)\n", p.FirstFunder, p.FirstFunderChain)
		if p.FirstFunderName != "" {
			printCLI("                (%s)\n", p.FirstFunderName)
		}
		if transfer := p.FirstFundingTransfer; transfer != nil {
			printCLI("  funding observation: %s UTC, tx %s\n", time.Unix(transfer.Timestamp, 0).UTC().Format("2006-01-02 15:04:05"), transfer.TxID)
		}
	}
	if len(p.Touchpoints) > 0 {
		fmt.Printf("\n== KNOWN TOUCHPOINTS ==\n\n")
		for _, tp := range p.Touchpoints {
			printCLI("  [%-10s] %s - %s\n", tp.Category, tp.Name, tp.Address)
		}
	}
	if len(p.Signals) > 0 {
		fmt.Printf("\n== OBSERVATIONS ==\n\n")
		for _, s := range p.Signals {
			printCLI("  [%-6s] %s\n           %s\n", s.Confidence, s.Kind, s.Detail)
		}
	}
	fmt.Println()
	if *jsonOut != "" {
		data, err := json.MarshalIndent(p, "", "  ")
		if err != nil {
			return err
		}
		if err := store.WriteFile(*jsonOut, data); err != nil {
			return err
		}
		printCLI("[profile] profile saved to %s\n", *jsonOut)
	}
	return nil
}
