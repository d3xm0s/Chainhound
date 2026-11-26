// Chainhound - multi-chain investigation engine
// Author: d3xm0s <null0x1sec@proton.me>

package main

import (
	"flag"
	"fmt"
	"time"

	"github.com/d3xm0s/chainhound/internal/profile"
)

// cmdProfile - identity signals about the wallet holder
func cmdProfile(args []string) error {
	fs := flag.NewFlagSet("profile", flag.ExitOnError)
	fs.Parse(reorderArgs(args))
	if fs.NArg() < 1 {
		return fmt.Errorf("usage: chainhound profile <address>")
	}
	addr := fs.Arg(0)

	fmt.Printf("[profile] building holder profile for %s...\n", addr)
	p, err := profile.Build(addr)
	if err != nil {
		return err
	}

	fmt.Printf("\n== HOLDER PROFILE ==\n\n")
	fmt.Printf("  address:      %s\n", p.Address)
	fmt.Printf("  chain:        %s\n", p.Chain)
	fmt.Printf("  balance:      %.6f %s\n", p.Balance, p.Asset)
	fmt.Printf("  transactions: %d\n", p.TxCount)
	if p.FirstSeen > 0 {
		fmt.Printf("  oldest tx in fetched window: %s\n", time.Unix(p.FirstSeen, 0).UTC().Format("2006-01-02"))
		fmt.Printf("  latest tx:                   %s\n", time.Unix(p.LastSeen, 0).UTC().Format("2006-01-02"))
	}
	fmt.Printf("  entity type:  %s\n", p.EntityType)
	if p.TimezoneHint != "" {
		fmt.Printf("  region hint:  %s\n", p.TimezoneHint)
	}
	if p.ENS != "" {
		fmt.Printf("  ENS name:     %s\n", p.ENS)
	}
	if p.FirstFunder != "" {
		fmt.Printf("  first funder: %s\n", p.FirstFunder)
		if p.FirstFunderName != "" {
			fmt.Printf("                (%s)\n", p.FirstFunderName)
		}
	}
	if len(p.Touchpoints) > 0 {
		fmt.Printf("\n== KNOWN TOUCHPOINTS ==\n\n")
		for _, tp := range p.Touchpoints {
			fmt.Printf("  [%-10s] %s - %s\n", tp.Category, tp.Name, tp.Address)
		}
	}
	if len(p.Signals) > 0 {
		fmt.Printf("\n== IDENTITY SIGNALS ==\n\n")
		for _, s := range p.Signals {
			fmt.Printf("  [%-6s] %s\n           %s\n", s.Confidence, s.Kind, s.Detail)
		}
	}
	fmt.Println()
	return nil
}
