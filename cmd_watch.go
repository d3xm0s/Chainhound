package main

import (
	"flag"
	"fmt"
	"time"

	"github.com/d3xm0s/chainhound/internal/watch"
)

// cmdWatch - poll recent address activity and print alerts
func cmdWatch(args []string) error {
	fs := flag.NewFlagSet("watch", flag.ExitOnError)
	interval := fs.Duration("interval", 60*time.Second, "positive poll interval")
	minAmount := fs.Float64("min", 0, "ignore movements below this amount")
	logFile := fs.String("log", "", "append alerts to this file")
	fs.Parse(reorderArgs(args))
	if fs.NArg() < 1 {
		return fmt.Errorf("usage: chainhound watch <address> [-interval 60s] [-min X] [-log file]")
	}
	addr, err := addressArg(fs.Arg(0), "")
	if err != nil {
		return err
	}
	if *minAmount < 0 {
		return fmt.Errorf("min must not be negative")
	}
	return watch.Run(addr, watch.Options{
		Interval:  *interval,
		MinAmount: *minAmount,
		LogFile:   *logFile,
	})
}
