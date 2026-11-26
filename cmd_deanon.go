// Chainhound - multi-chain investigation engine
// Author: d3xm0s <null0x1sec@proton.me>

package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"time"

	"github.com/d3xm0s/chainhound/internal/deanon"
)

// cmdDeanon - the full deanonymization dossier
func cmdDeanon(args []string) error {
	fs := flag.NewFlagSet("deanon", flag.ExitOnError)
	jsonOut := fs.String("json", "", "write dossier JSON to file")
	fs.Parse(reorderArgs(args))
	if fs.NArg() < 1 {
		return fmt.Errorf("usage: chainhound deanon <address> [-json file]")
	}
	addr := fs.Arg(0)

	fmt.Printf("[deanon] building full dossier on %s...\n", addr)
	fmt.Println("[deanon] profiling, walking funding chain, identifying mixers, generating pivots...")
	r, err := deanon.Build(addr)
	if err != nil {
		return err
	}
	p := r.Base

	fmt.Printf("\n========== DOSSIER: %s ==========\n\n", addr)

	fmt.Println("-- SUBJECT --")
	fmt.Printf("  chain:        %s\n", p.Chain)
	fmt.Printf("  balance:      %.6f %s\n", p.Balance, p.Asset)
	fmt.Printf("  transactions: %d\n", p.TxCount)
	if p.FirstSeen > 0 {
		fmt.Printf("  active:       %s -> %s\n",
			time.Unix(p.FirstSeen, 0).UTC().Format("2006-01-02"),
			time.Unix(p.LastSeen, 0).UTC().Format("2006-01-02"))
	}
	fmt.Printf("  entity type:  %s\n", p.EntityType)
	if p.TimezoneHint != "" {
		fmt.Printf("  region:       %s\n", p.TimezoneHint)
	}
	if p.ENS != "" {
		fmt.Printf("  ENS identity: %s\n", p.ENS)
	}

	fmt.Println("\n-- MONEY ORIGIN (how funds were received) --")
	if len(r.TopSources) == 0 {
		fmt.Println("  no inbound flows in fetched window")
	}
	for _, f := range r.TopSources {
		tag := ""
		if f.Label != "" {
			tag = "  << " + f.Label
		}
		fmt.Printf("  %-44s %14.6f %-6s (%d tx)%s\n", short(f.Counterparty), f.Total, f.Asset, f.Count, tag)
	}
	fmt.Println("  volumes in:")
	for asset, v := range r.VolumeIn {
		if v < 0.0001 {
			continue
		}
		fmt.Printf("    +%.6f %s\n", v, asset)
	}

	fmt.Println("\n-- MONEY DESTINATION (where funds went) --")
	if len(r.TopDests) == 0 {
		fmt.Println("  no outbound flows in fetched window")
	}
	for _, f := range r.TopDests {
		tag := ""
		if f.Label != "" {
			tag = "  << " + f.Label
		}
		fmt.Printf("  %-44s %14.6f %-6s (%d tx)%s\n", short(f.Counterparty), f.Total, f.Asset, f.Count, tag)
	}
	fmt.Println("  volumes out:")
	for asset, v := range r.VolumeOut {
		if v < 0.0001 {
			continue
		}
		fmt.Printf("    -%.6f %s\n", v, asset)
	}

	if len(r.MixerFindings) > 0 {
		fmt.Println("\n-- LAUNDERING ANALYSIS (which mixer) --")
		for _, m := range r.MixerFindings {
			fmt.Printf("  * %s\n", m)
		}
	}

	if len(r.FundingChain) > 0 {
		fmt.Println("\n-- FUNDING CHAIN (follow to the identity) --")
		for _, h := range r.FundingChain {
			tag := ""
			if h.Label != "" {
				tag = fmt.Sprintf("  << %s [%s] - IDENTIFIABLE VIA LEGAL REQUEST", h.Label, h.Category)
			}
			fmt.Printf("  hop %d: %s%s\n", h.Hop, h.Address, tag)
		}
	}

	if len(p.Signals) > 0 {
		fmt.Println("\n-- IDENTITY SIGNALS --")
		for _, s := range p.Signals {
			fmt.Printf("  [%-6s] %s\n", s.Confidence, s.Detail)
		}
	}

	if len(r.SocialPivots) > 0 {
		fmt.Println("\n-- OSINT PIVOTS (find the human) --")
		for _, pv := range r.SocialPivots {
			fmt.Printf("  %-24s %s\n", pv.Name, pv.URL)
		}
	}

	if *jsonOut != "" {
		data, err := json.MarshalIndent(r, "", "  ")
		if err != nil {
			return err
		}
		if err := os.WriteFile(*jsonOut, data, 0644); err != nil {
			return err
		}
		fmt.Printf("\n[deanon] dossier saved to %s\n", *jsonOut)
	}
	fmt.Println()
	return nil
}
