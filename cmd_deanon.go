package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"sort"
	"strconv"
	"time"

	"github.com/d3xm0s/chainhound/internal/deanon"
	"github.com/d3xm0s/chainhound/internal/store"
)

// cmdDeanon prints the sampled public address dossier.
func cmdDeanon(args []string) error {
	fs := flag.NewFlagSet("deanon", flag.ExitOnError)
	jsonOut := fs.String("json", "", "write dossier JSON to file")
	fs.Parse(reorderArgs(args))
	if fs.NArg() < 1 {
		return fmt.Errorf("usage: chainhound deanon <address> [-json file]")
	}
	addr, err := addressArg(fs.Arg(0), "")
	if err != nil {
		return err
	}

	printCLI("[deanon] sampling public address data for %s...\n", addr)
	r, err := deanon.Build(addr)
	if err != nil {
		return err
	}
	p := r.Base

	printCLI("\n========== DOSSIER: %s ==========\n\n", addr)

	fmt.Println("-- SUBJECT --")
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
	printReadLimits(r.Coverage)
	fmt.Printf("  history reads: %d succeeded, %d failed\n", r.Coverage.Succeeded, r.Coverage.Failed)
	if p.FirstSeen > 0 {
		printCLI("  sampled period: %s -> %s\n",
			time.Unix(p.FirstSeen, 0).UTC().Format("2006-01-02"),
			time.Unix(p.LastSeen, 0).UTC().Format("2006-01-02"))
	}
	printCLI("  sampled activity: %s\n", p.EntityType)
	if p.TimezoneHint != "" {
		printCLI("  quiet window: %s\n", p.TimezoneHint)
	}
	if p.ENS != "" {
		printCLI("  ENS record:   %s\n", p.ENS)
	}

	fmt.Println("\n-- OBSERVED INBOUND FLOWS --")
	if len(r.TopSources) == 0 && len(r.UnattributedIn) == 0 {
		fmt.Println("  no inbound flows in fetched window")
	}
	for _, f := range r.TopSources {
		tag := ""
		if f.Label != "" {
			tag = "  << " + f.Label
		}
		printCLI("  %-44s %14s %-6s (%s, %d transfers)%s\n", short(f.Counterparty), totalText(f.Total, f.TotalExact), f.Asset, f.Chain, f.Count, tag)
	}
	for _, f := range r.UnattributedIn {
		printCLI("  unknown source: %s %s (%s, %d transfers)\n", totalText(f.Total, f.TotalExact), f.Asset, f.Chain, f.Count)
	}
	fmt.Println("  volumes in:")
	for _, asset := range sortedKeys(r.VolumeIn) {
		printCLI("    +%s %s\n", totalText(r.VolumeIn[asset], r.VolumeInExact[asset]), asset)
	}

	fmt.Println("\n-- OBSERVED OUTBOUND FLOWS --")
	if len(r.TopDests) == 0 && len(r.UnattributedOut) == 0 {
		fmt.Println("  no outbound flows in fetched window")
	}
	for _, f := range r.TopDests {
		tag := ""
		if f.Label != "" {
			tag = "  << " + f.Label
		}
		printCLI("  %-44s %14s %-6s (%s, %d transfers)%s\n", short(f.Counterparty), totalText(f.Total, f.TotalExact), f.Asset, f.Chain, f.Count, tag)
	}
	for _, f := range r.UnattributedOut {
		printCLI("  unknown destination: %s %s (%s, %d transfers)\n", totalText(f.Total, f.TotalExact), f.Asset, f.Chain, f.Count)
	}
	fmt.Println("  volumes out:")
	for _, asset := range sortedKeys(r.VolumeOut) {
		printCLI("    -%s %s\n", totalText(r.VolumeOut[asset], r.VolumeOutExact[asset]), asset)
	}

	if len(r.MixerFindings) > 0 {
		fmt.Println("\n-- LABELED COUNTERPARTIES AND REPEATED AMOUNTS --")
		for _, m := range r.MixerFindings {
			printCLI("  * %s\n", m)
		}
	}

	if len(r.FundingChain) > 0 {
		fmt.Println("\n-- SAMPLED FUNDING HOPS --")
		for _, h := range r.FundingChain {
			tag := ""
			if h.Label != "" {
				tag = fmt.Sprintf("  << %s [%s]", h.Label, h.Category)
			}
			printCLI("  hop %d: %s -> %s (%s, %s UTC, tx %s)%s\n",
				h.Hop, h.Address, h.Recipient, h.Chain,
				time.Unix(h.Timestamp, 0).UTC().Format("2006-01-02 15:04:05"), h.TxID, tag)
		}
	}

	if len(p.Signals) > 0 {
		fmt.Println("\n-- OBSERVATIONS --")
		for _, s := range p.Signals {
			printCLI("  [%-6s] %s\n", s.Confidence, s.Detail)
		}
	}

	if len(r.SocialPivots) > 0 {
		fmt.Println("\n-- EXTERNAL SEARCH LINKS --")
		for _, pv := range r.SocialPivots {
			printCLI("  %-24s %s\n", pv.Name, pv.URL)
		}
	}

	if *jsonOut != "" {
		data, err := json.MarshalIndent(r, "", "  ")
		if err != nil {
			return err
		}
		if err := store.WriteFile(*jsonOut, data); err != nil {
			return err
		}
		printCLI("\n[deanon] dossier saved to %s\n", *jsonOut)
	}
	fmt.Println()
	return nil
}

// totalText - a total as the exact decimal when every transfer behind it had
// exact units, as the nearest float otherwise
func totalText(total float64, exact string) string {
	if exact != "" {
		return exact
	}
	return strconv.FormatFloat(total, 'f', -1, 64)
}

// sortedKeys - map keys in a stable order, so two runs print the same report
func sortedKeys(m map[string]float64) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
