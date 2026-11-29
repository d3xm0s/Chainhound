package main

import (
	"flag"
	"fmt"

	"github.com/d3xm0s/chainhound/internal/osint"
	"github.com/d3xm0s/chainhound/internal/webui"
)

// cmdServe - local web dashboard with the interactive graph
func cmdServe(args []string) error {
	fs := flag.NewFlagSet("serve", flag.ExitOnError)
	listen := fs.String("listen", "127.0.0.1:8080", "address to bind")
	fs.Parse(reorderArgs(args))
	return webui.Serve(*listen)
}

// cmdArchive - preserve web pages as investigation evidence
func cmdArchive(args []string) error {
	fs := flag.NewFlagSet("archive", flag.ExitOnError)
	lookup := fs.Bool("lookup", false, "look up existing Wayback snapshots without submitting a page")
	fs.Parse(reorderArgs(args))
	if fs.NArg() < 1 {
		return fmt.Errorf("usage: chainhound archive [-lookup] <url> [url2 ...]")
	}
	unconfirmed := 0
	for _, u := range fs.Args() {
		if *lookup {
			replay, err := osint.FindSnapshot(u)
			switch {
			case err != nil:
				unconfirmed++
				printCLI("[archive] lookup failed for %q: %v\n", u, err)
			case replay == "":
				printCLI("[archive] no existing snapshot found for %q\n", u)
			default:
				printCLI("[archive] existing snapshot for %q: %s\n", u, replay)
			}
			continue
		}
		ev := osint.Snapshot(u)
		if ev.Saved {
			printCLI("[archive] Wayback capture confirmed for %q\n", ev.Original)
			printCLI("  Wayback snapshot: %s\n", ev.Wayback)
		} else {
			unconfirmed++
			printCLI("[archive] Wayback capture unconfirmed for %q - %s\n", ev.Original, ev.CaptureError)
			if ev.Wayback != "" {
				printCLI("  Wayback lookup: %s\n", ev.Wayback)
			}
		}
		if ev.ArchiveToday != "" {
			printCLI("  Archive.today lookup: %s\n", ev.ArchiveToday)
		}
	}
	if *lookup && unconfirmed > 0 {
		return fmt.Errorf("%d Wayback lookup(s) failed", unconfirmed)
	}
	if unconfirmed > 0 {
		return fmt.Errorf("%d Wayback capture(s) unconfirmed", unconfirmed)
	}
	return nil
}
