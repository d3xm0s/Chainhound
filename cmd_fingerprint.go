package main

import (
	"encoding/json"
	"flag"
	"fmt"

	"github.com/d3xm0s/chainhound/internal/fingerprint"
	"github.com/d3xm0s/chainhound/internal/store"
)

// cmdFingerprint - behavioral signature of a wallet, optional comparison
func cmdFingerprint(args []string) error {
	fs := flag.NewFlagSet("fingerprint", flag.ExitOnError)
	compare := fs.String("compare", "", "second address to compare against")
	jsonOut := fs.String("json", "", "write fingerprint JSON to file")
	fs.Parse(reorderArgs(args))
	if fs.NArg() < 1 {
		return fmt.Errorf("usage: chainhound fingerprint <address> [-compare address] [-json file]")
	}
	addr, err := addressArg(fs.Arg(0), "")
	if err != nil {
		return err
	}
	if *compare != "" {
		if _, err := addressArg(*compare, ""); err != nil {
			return fmt.Errorf("compare: %w", err)
		}
	}

	printCLI("[fingerprint] extracting behavioral signature of %s...\n", addr)
	a, err := fingerprint.Build(addr)
	if err != nil {
		return err
	}

	printCLI("\n========== FINGERPRINT: %s ==========\n\n", addr)
	printCLI("  entity class:  %s\n", a.EntityClass)
	fmt.Printf("  transactions:  %d in window, %d with timestamps\n", a.TxCount, a.DatedTxCount)
	printFingerprintCoverage(a)
	fmt.Printf("  unique peers:  %d\n", a.UniquePeers)
	fmt.Printf("  in/out ratio:  %.2f\n", a.InOutRatio)
	if a.PeakHourUTC != nil {
		fmt.Printf("  peak hour:     %02d:00 UTC\n", *a.PeakHourUTC)
	}
	fmt.Printf("  active days:   %d\n", a.ActiveDays)
	fmt.Printf("  max per day:   %d tx\n", a.MaxPerDay)
	fmt.Println("\n-- TRANSACTIONS BY HOUR (UTC) --")
	for h := 0; h < 24; h += 6 {
		printCLI("  %02d:00 %s\n", h, hourCounts(a.Hours[h:h+6]))
	}

	var out interface{} = a
	if *compare != "" {
		printCLI("\n[fingerprint] comparing against %s...\n", *compare)
		b, err := fingerprint.Build(*compare)
		if err != nil {
			return err
		}
		printFingerprintCoverage(b)
		cmp := fingerprint.Compare(a, b)
		if cmp.Similarity == nil {
			printCLI("\n  similarity: %s\n", cmp.Verdict)
		} else {
			printCLI("\n  similarity: %.0f/100 - %s\n", *cmp.Similarity, cmp.Verdict)
		}
		out = cmp
	}
	fmt.Println()

	if *jsonOut != "" {
		data, err := json.MarshalIndent(out, "", "  ")
		if err != nil {
			return err
		}
		if err := store.WriteFile(*jsonOut, data); err != nil {
			return err
		}
		printCLI("[fingerprint] saved to %s\n", *jsonOut)
	}
	return nil
}

func printFingerprintCoverage(p *fingerprint.Print) {
	for _, failure := range p.Coverage.Failures {
		printCLI("  %s (%s) history read failed: %s\n", failure.Chain, failure.Source, failure.Error)
	}
	printReadLimits(p.Coverage)
}

// hourCounts - transactions seen in each hour of a six-hour row. The numbers
// are the counts themselves, so rows compare with each other and add up to the
// dated transactions of the sample.
func hourCounts(counts []int) string {
	line := ""
	for _, c := range counts {
		line += fmt.Sprintf("%4d", c)
	}
	return line
}
