// Chainhound - multi-chain investigation engine
// Author: d3xm0s <null0x1sec@proton.me>

package watch

import (
	"fmt"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/d3xm0s/chainhound/internal/chains"
	"github.com/d3xm0s/chainhound/internal/osint"
)

// Options - watcher behaviour
type Options struct {
	Interval  time.Duration
	MinAmount float64
	LogFile   string
}

// Alert - one detected movement
type Alert struct {
	Time    time.Time
	Address string
	Message string
}

// Run - poll the address and fire alerts on any new movement
func Run(addr string, opts Options) error {
	chain := chains.Detect(addr)
	if chain == "" {
		return fmt.Errorf("unrecognized address format: %s", addr)
	}
	adapter := chains.AdapterFor(chain)
	if adapter == nil {
		return fmt.Errorf("no adapter for chain: %s", chain)
	}

	if l, ok := osint.Lookup(addr); ok {
		fmt.Printf("[watch] address is attributed: %s [%s]\n", l.Name, l.Category)
	}

	var logf *os.File
	if opts.LogFile != "" {
		f, err := os.OpenFile(opts.LogFile, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0644)
		if err != nil {
			return err
		}
		logf = f
		defer logf.Close()
	}

	emit := func(msg string) {
		line := fmt.Sprintf("[%s] %s", time.Now().Format("2006-01-02 15:04:05"), msg)
		fmt.Println(line)
		if logf != nil {
			fmt.Fprintln(logf, line)
		}
	}

	info, err := adapter.Info(addr)
	if err != nil {
		return fmt.Errorf("initial fetch failed: %w", err)
	}
	lastTxCount := info.TxCount
	lastBalance := info.Balance
	seenTx := map[string]bool{}
	initial, _ := adapter.Transfers(addr, 25)
	for _, t := range initial {
		seenTx[t.TxID] = true
	}
	emit(fmt.Sprintf("watching %s on %s - balance %.6f %s, %d txs, interval %s",
		addr, chain, info.Balance, info.Asset, info.TxCount, opts.Interval))

	stop := make(chan os.Signal, 1)
	signal.Notify(stop, os.Interrupt, syscall.SIGTERM)
	ticker := time.NewTicker(opts.Interval)
	defer ticker.Stop()

	for {
		select {
		case <-stop:
			emit("watcher stopped")
			return nil
		case <-ticker.C:
		}

		info, err := adapter.Info(addr)
		if err != nil {
			emit(fmt.Sprintf("fetch error: %v", err))
			continue
		}
		if info.TxCount != lastTxCount {
			emit(fmt.Sprintf("ALERT: tx count changed %d -> %d", lastTxCount, info.TxCount))
			lastTxCount = info.TxCount
		}
		if info.Balance != lastBalance {
			emit(fmt.Sprintf("ALERT: balance changed %.6f -> %.6f %s", lastBalance, info.Balance, info.Asset))
			lastBalance = info.Balance
		}

		transfers, err := adapter.Transfers(addr, 25)
		if err != nil {
			continue
		}
		for _, t := range transfers {
			if seenTx[t.TxID] {
				continue
			}
			seenTx[t.TxID] = true
			if t.Amount < opts.MinAmount {
				continue
			}
			dir := "OUT"
			counterparty := t.To
			if t.To == addr {
				dir = "IN "
				counterparty = t.From
			}
			tag := ""
			if l, ok := osint.Lookup(counterparty); ok {
				tag = fmt.Sprintf(" [%s: %s]", l.Category, l.Name)
			}
			emit(fmt.Sprintf("ALERT: %s %.6f %s %s %s%s (tx %s)",
				dir, t.Amount, t.Asset, directionWord(dir), counterparty, tag, t.TxID))
		}
	}
}

func directionWord(dir string) string {
	if dir == "OUT" {
		return "->"
	}
	return "<-"
}
