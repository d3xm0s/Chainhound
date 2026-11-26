// Chainhound - multi-chain investigation engine
// Author: d3xm0s <null0x1sec@proton.me>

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
	fs.Parse(reorderArgs(args))
	if fs.NArg() < 1 {
		return fmt.Errorf("usage: chainhound archive <url> [url2 ...]")
	}
	for _, u := range fs.Args() {
		fmt.Printf("[archive] preserving %s\n", u)
		ev := osint.Snapshot(u)
		status := "saved"
		if !ev.Saved {
			status = "submission failed - links below still resolve the latest snapshot"
		}
		fmt.Printf("[archive] %s\n", status)
		fmt.Printf("  wayback:       %s\n", ev.Wayback)
		fmt.Printf("  archive.today: %s\n", ev.ArchiveToday)
	}
	return nil
}
