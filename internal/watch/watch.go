package watch

import (
	"fmt"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/d3xm0s/chainhound/internal/chains"
	"github.com/d3xm0s/chainhound/internal/osint"
	"github.com/d3xm0s/chainhound/internal/safe"
	"github.com/d3xm0s/chainhound/internal/store"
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

// transferKey identifies a movement without relying on a single transaction ID.
// The adapter contract does not expose a stable event index for every chain.
type transferKey struct {
	chain   string
	txID    string
	eventID string
	from    string
	to      string
	asset   string
	amount  float64
}

type transferTracker map[transferKey]int

func (seen transferTracker) observe(transfers []chains.Transfer) []chains.Transfer {
	batch := make(map[transferKey]int, len(transfers))
	var fresh []chains.Transfer
	for _, transfer := range transfers {
		key := transferKey{chain: transfer.Chain, txID: transfer.TxID, eventID: transfer.EventID}
		if key.eventID == "" {
			key.from = chains.CanonicalAddress(transfer.From)
			key.to = chains.CanonicalAddress(transfer.To)
			key.asset = transfer.AssetID
			if key.asset == "" {
				key.asset = transfer.Asset
			}
			key.amount = transfer.Amount
			batch[key]++
		} else {
			batch[key] = 1
		}
		if batch[key] > seen[key] {
			fresh = append(fresh, transfer)
			seen[key] = batch[key]
		}
	}
	return fresh
}

// Run - poll recent activity and report changes observed during this session.
func Run(addr string, opts Options) error {
	if opts.Interval <= 0 {
		return fmt.Errorf("watch interval must be positive")
	}
	typed := strings.TrimSpace(addr)
	addr = chains.UserAddress(addr)
	chain := chains.Detect(addr)
	if chain == "" {
		return fmt.Errorf("unrecognized address format: %s", typed)
	}
	adapter := chains.AdapterFor(chain)
	if adapter == nil {
		return fmt.Errorf("no adapter for chain: %s", chain)
	}

	if l, ok := osint.LookupOnChain(addr, chain); ok {
		fmt.Printf("[watch] address is attributed: %s [%s]\n", l.Name, l.Category)
	}

	var logf *os.File
	if opts.LogFile != "" {
		f, err := store.OpenPrivateAppend(opts.LogFile)
		if err != nil {
			return err
		}
		logf = f
		defer logf.Close()
	}

	emit := func(msg string) {
		line := fmt.Sprintf("[%s] %s", time.Now().Format("2006-01-02 15:04:05"), safe.TerminalText(msg))
		fmt.Println(line)
		if logf != nil {
			fmt.Fprintln(logf, line)
		}
	}

	stop := make(chan os.Signal, 1)
	signal.Notify(stop, os.Interrupt, syscall.SIGTERM)
	defer signal.Stop(stop)
	ticker := time.NewTicker(opts.Interval)
	defer ticker.Stop()

	const transferWindow = 25
	readTransfers := func() ([]chains.Transfer, bool) {
		transfers, coverage := chains.ReadTransfers(adapter, addr, transferWindow)
		if coverage.Failed > 0 {
			firstFailure := coverage.Failures[0]
			emit(fmt.Sprintf("transfer sources available %d/%d, %s %s: %s",
				coverage.Succeeded, coverage.Attempted, firstFailure.Chain, firstFailure.Source, firstFailure.Error))
		}
		return transfers, coverage.Succeeded > 0
	}
	seen := make(transferTracker)
	initialHistory := false
	var lastInfo *chains.AddressInfo
	emit(fmt.Sprintf("watching %s on %s, interval %s", addr, chain, opts.Interval))
	for {
		info, err := adapter.Info(addr)
		if err != nil {
			emit(fmt.Sprintf("address info fetch error: %v", err))
		} else if lastInfo == nil {
			lastInfo = info
			if info.Asset != "" {
				emit(fmt.Sprintf("initial balance %.6f %s", info.Balance, info.Asset))
			}
		} else {
			if !info.TxCountUnavailable && !lastInfo.TxCountUnavailable && info.TxCount != lastInfo.TxCount {
				emit(fmt.Sprintf("ALERT: tx count changed %d -> %d", lastInfo.TxCount, info.TxCount))
			}
			if info.Asset != "" && info.Asset == lastInfo.Asset && info.Chain == lastInfo.Chain && info.Balance != lastInfo.Balance {
				emit(fmt.Sprintf("ALERT: balance changed %.6f -> %.6f %s", lastInfo.Balance, info.Balance, info.Asset))
			}
			lastInfo = info
		}

		transfers, available := readTransfers()
		var fresh []chains.Transfer
		if available {
			fresh = seen.observe(transfers)
			if !initialHistory {
				fresh = nil
				initialHistory = true
				emit("initial transfer history loaded")
			}
		}
		for _, t := range fresh {
			if t.Amount < opts.MinAmount {
				continue
			}
			dir := "OUT"
			counterparty := t.To
			if chains.CanonicalAddress(t.To) == addr {
				dir = "IN "
				counterparty = t.From
			}
			tag := ""
			if l, ok := osint.LookupOnChain(counterparty, t.Chain); ok {
				tag = fmt.Sprintf(" [%s: %s]", l.Category, l.Name)
			}
			amount := t.AmountExact
			if amount == "" {
				amount = strconv.FormatFloat(t.Amount, 'f', -1, 64)
			}
			if counterparty == "" {
				counterparty = "unknown"
			}
			emit(fmt.Sprintf("ALERT: %s %s %s %s %s%s (%s tx %s)",
				dir, amount, t.Asset, directionWord(dir), counterparty, tag, t.Chain, t.TxID))
		}
		select {
		case <-stop:
			emit("watcher stopped")
			return nil
		case <-ticker.C:
		}
	}
}

func directionWord(dir string) string {
	if dir == "OUT" {
		return "->"
	}
	return "<-"
}
