package main

import (
	"fmt"
	"os"

	"github.com/d3xm0s/chainhound/internal/safe"
)

const banner = `
   ________              _       __                          __
  / ____/ /_  ____ _    (_)___  / /_  ____  __  ______  ____/ /
 / /   / __ \/ __  /   / / __ \/ __ \/ __ \/ / / / __ \/ __  /
/ /___/ / / / /_/ /   / / / / / / / / /_/ / /_/ / / / / /_/ /
\____/_/ /_/\__,_/   /_/_/ /_/_/ /_/\____/\__,_/_/ /_/\__,_/

  multi-chain investigation engine - v` + version + `
  by d3xm0s <null0x1sec@proton.me>
`

// version - release of the command line engine
const version = "1.0"

func usage() {
	fmt.Print(banner)
	fmt.Print(`Usage: chainhound <command> [flags]

Commands:
  scan         address recon - balances across chains, attribution, risk tags
  trace        follow the money - builds the fund flow graph hop by hop
  cluster      find BTC addresses observed spending together (common-input)
  profile      sampled address profile - observed funding, activity and ENS
  deanon       sampled dossier - flows, funding chain, labels and OSINT pivots
  risk         illicit exposure score - sanctioned/mixer/exploit proximity, 0-100
  demix        Tornado Cash candidate ranking - observed amount and timing
  fingerprint  compare observed wallet activity patterns
  watch        poll recent transfers and report newly observed movements
  report       full case report in markdown with graph and findings
  serve        web dashboard with interactive graph
  archive      submit to Wayback or find an existing snapshot with -lookup

Examples:
  chainhound scan 0x098B716B8Aaf21512996dC57EB0615e2383E2f96
  chainhound trace bc1qxy... -depth 2 -max 60
  chainhound risk 0x7549... -depth 2
  chainhound demix 0x098B...
  chainhound fingerprint 0xaaa... -compare 0xbbb...
  chainhound watch 0x3cff... -interval 30s
  chainhound report 0x098B... -name lazarus-case -depth 2
  chainhound serve -listen 127.0.0.1:8080
`)
	fmt.Print(platformUsage)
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
	case "risk":
		err = cmdRisk(os.Args[2:])
	case "demix":
		err = cmdDemix(os.Args[2:])
	case "fingerprint":
		err = cmdFingerprint(os.Args[2:])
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
	case "version", "-v", "-version", "--version":
		fmt.Printf("chainhound v%s\n", version)
	default:
		if run, ok := platformCommands[os.Args[1]]; ok {
			err = run(os.Args[2:])
			break
		}
		fmt.Fprintf(os.Stderr, "unknown command: %s\n\n", safe.TerminalText(os.Args[1]))
		usage()
		os.Exit(1)
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %s\n", safe.TerminalText(err.Error()))
		os.Exit(1)
	}
}
