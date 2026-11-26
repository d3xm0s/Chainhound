// Chainhound - multi-chain investigation engine
// Author: d3xm0s <null0x1sec@proton.me>

package main

import (
	"fmt"
	"os"
)

const banner = `
   ________              _       __                          __
  / ____/ /_  ____ _    (_)___  / /_  ____  __  ______  ____/ /
 / /   / __ \/ __  /   / / __ \/ __ \/ __ \/ / / / __ \/ __  /
/ /___/ / / / /_/ /   / / / / / / / / /_/ / /_/ / / / / /_/ /
\____/_/ /_/\__,_/   /_/_/ /_/_/ /_/\____/\__,_/_/ /_/\__,_/

  multi-chain investigation engine - v1.0
  by d3xm0s <null0x1sec@proton.me>
`

func usage() {
	fmt.Print(banner)
	fmt.Print(`Usage: chainhound <command> [flags]

Commands:
  scan     address recon - balances across chains, attribution, risk tags
  trace    follow the money - builds the fund flow graph hop by hop
  cluster  group BTC addresses controlled by one entity (common-input)
  profile  holder identification - funding source, KYC levers, timezone, ENS
  deanon   full dossier - money origin/destination, mixer ID, funding chain, OSINT pivots
  watch    monitor an address 24/7, alert on any movement
  report   full case report in markdown with graph and findings
  serve    web dashboard with interactive graph
  archive  preserve web evidence on Wayback and Archive.today

Examples:
  chainhound scan 0x098B716B8Aaf21512996dC57EB0615e2383E2f96
  chainhound trace bc1qxy... -depth 2 -max 60
  chainhound watch 0x3cff... -interval 30s
  chainhound report 0x098B... -name lazarus-case -depth 2
  chainhound serve -listen 127.0.0.1:8080
`)
}

func main() {
	if len(os.Args) < 2 {
		usage()
		os.Exit(1)
	}
	var err error
	switch os.Args[1] {
	case "scan":
		err = cmdScan(os.Args[2:])
	case "trace":
		err = cmdTrace(os.Args[2:])
	case "cluster":
		err = cmdCluster(os.Args[2:])
	case "profile":
		err = cmdProfile(os.Args[2:])
	case "deanon":
		err = cmdDeanon(os.Args[2:])
	case "watch":
		err = cmdWatch(os.Args[2:])
	case "report":
		err = cmdReport(os.Args[2:])
	case "serve":
		err = cmdServe(os.Args[2:])
	case "archive":
		err = cmdArchive(os.Args[2:])
	case "-h", "--help", "help":
		usage()
	default:
		fmt.Fprintf(os.Stderr, "unknown command: %s\n\n", os.Args[1])
		usage()
		os.Exit(1)
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
}
