package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"strings"
	"time"

	"github.com/d3xm0s/chainhound/internal/chains"
	"github.com/d3xm0s/chainhound/internal/demix"
	"github.com/d3xm0s/chainhound/internal/store"
)

// cmdDemix summarizes observed Tornado Cash activity and timing weights.
func cmdDemix(args []string) error {
	fs := flag.NewFlagSet("demix", flag.ExitOnError)
	jsonOut := fs.String("json", "", "write demix report JSON to file")
	fs.Parse(reorderArgs(args))
	if fs.NArg() < 1 {
		return fmt.Errorf("usage: chainhound demix <0x address> [-json file]")
	}
	addr := chains.UserAddressOnNetwork(fs.Arg(0), "ethereum")
	if addr == "" {
		return fmt.Errorf("demix requires a valid Ethereum address: %s", clipArg(strings.TrimSpace(fs.Arg(0))))
	}

	printCLI("[demix] reading pool activity for %s...\n", addr)
	rep, err := demix.Build(addr)
	if err != nil {
		return err
	}

	printCLI("\n========== DEMIX: %s ==========\n\n", addr)

	for _, warning := range rep.Warnings {
		printCLI("  coverage warning: %s\n", warning)
	}
	if p := rep.Pool; p != nil {
		printCLI("  %s: %d deposits, %s ETH balance at block %d\n", p.Name, p.DepositCount, p.BalanceETH, p.Block)
	} else if len(rep.Withdrawals) == 0 && len(rep.Deposits) == 0 {
		fmt.Println("  no matching Tornado Cash flows in retrieved data")
	}

	for _, w := range rep.Withdrawals {
		printCLI("-- WITHDRAWAL %s ETH from %s at %s\n   tx: %s\n",
			w.AmountExact, w.PoolName, demixTimestamp(w.Timestamp), w.TxID)
		fmt.Printf("   observed candidate depositors: %d\n", w.AnonSet)
		for _, c := range w.Candidates {
			printCLI("   timing weight: %.3f  %s  deposited %.1fh earlier\n",
				c.TimingWeight, c.Address, c.DeltaH)
		}
		fmt.Println()
	}

	for _, d := range rep.Deposits {
		printCLI("-- DEPOSIT %s ETH into %s at %s\n   tx: %s\n\n",
			d.AmountExact, d.PoolName, demixTimestamp(d.Timestamp), d.TxID)
	}

	if len(rep.Withdrawals) > 0 {
		printCLI("note: %s\n", rep.Note)
		fmt.Println()
	}

	if *jsonOut != "" {
		data, err := json.MarshalIndent(rep, "", "  ")
		if err != nil {
			return err
		}
		if err := store.WriteFile(*jsonOut, data); err != nil {
			return err
		}
		printCLI("[demix] report saved to %s\n", *jsonOut)
	}
	return nil
}

func demixTimestamp(ts int64) string {
	if ts <= 0 {
		return "unknown time"
	}
	return time.Unix(ts, 0).UTC().Format("2006-01-02 15:04 UTC")
}
