package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"time"

	"github.com/d3xm0s/chainhound/internal/risk"
	"github.com/d3xm0s/chainhound/internal/store"
	"github.com/d3xm0s/chainhound/internal/walk"
)

// cmdRisk - illicit exposure score for an address
func cmdRisk(args []string) error {
	fs := flag.NewFlagSet("risk", flag.ExitOnError)
	depth := fs.Int("depth", 2, "hops to walk back through funding sources")
	jsonOut := fs.String("json", "", "write risk report JSON to file")
	budget := fs.Duration("timeout", 2*time.Minute, "time budget for the whole walk, what was read by then is scored")
	fs.Parse(reorderArgs(args))
	if fs.NArg() < 1 {
		return fmt.Errorf("usage: chainhound risk <address> [-depth 2] [-timeout 2m] [-json file]")
	}
	addr, err := addressArg(fs.Arg(0), "")
	if err != nil {
		return err
	}
	if *depth < 1 || *depth > 3 {
		return fmt.Errorf("depth must be from 1 to 3")
	}
	if *budget <= 0 {
		return fmt.Errorf("timeout must be positive")
	}

	printCLI("[risk] sampling on-chain exposure for %s (depth %d)...\n", addr, *depth)
	rep, err := risk.ScorePaced(context.Background(), addr, *depth, risk.Pace{
		Budget: *budget,
		OnHop: func(h risk.Hop) {
			if h.Number == 1 {
				return // the subject itself, announced above
			}
			line := fmt.Sprintf("[risk] hop %d: reading %d funding sources", h.Number, h.Sources)
			if h.SetAside > 0 {
				line += fmt.Sprintf(", %d shared services set aside", h.SetAside)
			}
			fmt.Fprintln(os.Stderr, line)
		},
	}, nil)
	if err != nil {
		return err
	}

	printCLI("\n========== RISK: %s ==========\n\n", addr)
	if !rep.HasScore() {
		printCLI("  score unavailable [%s]\n", rep.Level)
	} else if rep.Basis == "local-label" {
		printCLI("  local-label score: %d/100 [%s]\n", rep.Score, rep.Level)
	} else if rep.Level == "INCOMPLETE" {
		printCLI("  observed score:  %d/100 [%s]\n", rep.Score, rep.Level)
	} else {
		printCLI("  score:           %d/100 [%s]\n", rep.Score, rep.Level)
	}
	printReadLimits(rep.Coverage)
	if rep.Coverage.Attempted > 0 {
		fmt.Printf("  provider reads:  %d/%d succeeded\n", rep.Coverage.Succeeded, rep.Coverage.Attempted)
	}
	fmt.Printf("  sources scanned: %d\n", rep.Sources)
	if len(rep.Categories) > 0 {
		fmt.Println("\n-- EXPOSURE BY CATEGORY --")
		for cat, w := range rep.Categories {
			printCLI("  %-12s weight %.2f\n", cat, w)
		}
	}
	if len(rep.Exposures) > 0 {
		fmt.Println("\n-- TOP EXPOSURES --")
		for _, e := range rep.Exposures {
			printCLI("  hop %d %-4s %-12s %-38s %s\n", e.Hop, e.Direction, e.Category, short(e.Address), e.Label)
		}
	}
	printSourcesNotExamined(rep)
	fmt.Println()

	if *jsonOut != "" {
		data, err := json.MarshalIndent(rep, "", "  ")
		if err != nil {
			return err
		}
		if err := store.WriteFile(*jsonOut, data); err != nil {
			return err
		}
		printCLI("[risk] report saved to %s\n", *jsonOut)
	}
	if rep.Basis != "local-label" && rep.Coverage.Succeeded == 0 {
		return fmt.Errorf("no address history source responded")
	}
	return nil
}

// printSourcesNotExamined - funding sources whose own funders the walk did not look at, by reason
func printSourcesNotExamined(rep *risk.Report) {
	if len(rep.NotFollowed) == 0 {
		return
	}
	fmt.Println("\n-- SOURCES NOT EXAMINED --")
	for _, group := range []struct{ reason, title string }{
		{walk.Service, "shared services, funds of many users mix there and their funders are not the subject's"},
		{walk.Deadline, "history did not arrive in time, funders unknown"},
		{walk.Budget, "not read within the time budget, funders unknown"},
	} {
		titled := false
		for _, held := range rep.NotFollowed {
			if held.Reason != group.reason {
				continue
			}
			if !titled {
				printCLI("  %s:\n", group.title)
				titled = true
			}
			printCLI("    hop %d %-38s %s\n", held.Hop, short(held.Address), held.Why)
		}
	}
}
