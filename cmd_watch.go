// Chainhound - multi-chain investigation engine
// Author: d3xm0s <null0x1sec@proton.me>

package main

import (
	"flag"
	"fmt"
	"time"

	"github.com/d3xm0s/chainhound/internal/watch"
)

// cmdWatch - 24/7 address monitoring with movement alerts
func cmdWatch(args []string) error {
	fs := flag.NewFlagSet("watch", flag.ExitOnError)
	interval := fs.Duration("interval", 60*time.Second, "poll interval")
	minAmount := fs.Float64("min", 0, "ignore movements below this amount")
	logFile := fs.String("log", "", "append alerts to this file")
	fs.Parse(reorderArgs(args))
	if fs.NArg() < 1 {
		return fmt.Errorf("usage: chainhound watch <address> [-interval 60s] [-min X] [-log file]")
	}
	return watch.Run(fs.Arg(0), watch.Options{
		Interval:  *interval,
		MinAmount: *minAmount,
		LogFile:   *logFile,
	})
}
