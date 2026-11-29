package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/d3xm0s/chainhound/internal/arsenal"
	"github.com/d3xm0s/chainhound/internal/bridge"
	"github.com/d3xm0s/chainhound/internal/chains"
	"github.com/d3xm0s/chainhound/internal/evmx"
	"github.com/d3xm0s/chainhound/internal/intel"
	"github.com/d3xm0s/chainhound/internal/pricex"
	"github.com/d3xm0s/chainhound/internal/store"
	"github.com/d3xm0s/chainhound/internal/txscan"
)

// platformCommands - commands of the investigation hub, resolved by main after the core ones
var platformCommands = map[string]func([]string) error{
	"tx":     cmdTx,
	"bridge": cmdBridge,
	"intel":  cmdIntel,
	"tools":  cmdTools,
	"passwd": cmdPasswd,
}

const platformUsage = `
Hub commands:
  tx           decode a transaction on any network - parties, movements, fee, USD at that moment
  bridge       resolve a cross-chain transfer by hash, or list the bridge history of a wallet
  intel        attribution and risk flags of an address from public sources
  tools        investigation tool catalog with ready links for an address, transaction or page
  passwd       set a password for the dashboard, -clear removes it

  chainhound tx 0x5c50...a1f3
  chainhound bridge 0x12df...19a2
  chainhound intel 0x098B716B8Aaf21512996dC57EB0615e2383E2f96
  chainhound tools 0x098B716B8Aaf21512996dC57EB0615e2383E2f96

The web dashboard at /hub includes the inspector, bridges, watchlist and case files.
`

// hubTimeout - one command talks to many public sources, none of them may hold it forever
const hubTimeout = 60 * time.Second

func hubContext() (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), hubTimeout)
}

func hubWriteJSON(path string, v any) error {
	if path == "" {
		return nil
	}
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	if err := store.WriteFile(path, append(data, '\n')); err != nil {
		return err
	}
	printCLI("\nsaved to %s\n", path)
	return nil
}

func hubShort(s string) string {
	if len(s) <= 22 {
		return s
	}
	return s[:12] + "..." + s[len(s)-8:]
}

func hubAmount(v float64) string {
	return strconv.FormatFloat(v, 'f', -1, 64)
}

func hubUSD(v float64) string {
	if v < 0.01 {
		return ""
	}
	return fmt.Sprintf("  ($%.2f)", v)
}

func hubTime(unix int64) string {
	if unix <= 0 {
		return "-"
	}
	return time.Unix(unix, 0).UTC().Format("2006-01-02 15:04:05 UTC")
}

// cmdTx - decode a transaction wherever it lives
func cmdTx(args []string) error {
	fs := flag.NewFlagSet("tx", flag.ExitOnError)
	chain := fs.String("chain", "", "limit the search to one network")
	jsonOut := fs.String("json", "", "write the decoded transaction to a JSON file")
	fs.Parse(reorderArgs(args))
	if fs.NArg() < 1 {
		return fmt.Errorf("usage: chainhound tx <hash> [-chain name] [-json file]")
	}
	ctx, cancel := hubContext()
	defer cancel()

	printCLI("[tx] searching for %s\n", fs.Arg(0))
	res, err := txscan.Inspect(ctx, fs.Arg(0), *chain)
	if err != nil {
		return err
	}
	if len(res.Txs) == 0 {
		var answered []string
		for _, network := range res.Tried {
			if _, failed := res.Errors[network]; !failed {
				answered = append(answered, network)
			}
		}
		if len(answered) > 0 {
			printCLI("[tx] not found on %d responding networks: %s\n", len(answered), strings.Join(answered, ", "))
		}
	}
	for chainKey, msg := range res.Errors {
		printCLI("[tx] %s did not answer, the transaction may still be there: %s\n", chainKey, msg)
	}
	for i := range res.Txs {
		tx := &res.Txs[i]
		hubPriceTx(ctx, tx)
		printCLI("\n========== %s ==========\n\n", tx.ChainName)
		printCLI("  hash:    %s\n", tx.Hash)
		printCLI("  status:  %s\n", tx.Status)
		printCLI("  time:    %s\n", hubTime(tx.Timestamp))
		if tx.Block > 0 {
			fmt.Printf("  block:   %d\n", tx.Block)
		}
		if tx.From != "" {
			printCLI("  from:    %s%s\n", tx.From, hubLabel(tx.Chain, tx.From))
		}
		if tx.To != "" {
			printCLI("  to:      %s%s\n", tx.To, hubLabel(tx.Chain, tx.To))
		}
		if tx.Method != "" {
			printCLI("  method:  %s\n", tx.Method)
		}
		printCLI("  fee:     %s %s\n", hubAmount(tx.Fee), tx.FeeAsset)
		for _, n := range tx.Notes {
			printCLI("  note:    %s\n", n)
		}
		fmt.Printf("\n-- VALUE MOVEMENTS (%d) --\n", len(tx.Movements))
		for _, m := range tx.Movements {
			from := hubShort(m.From)
			if from == "" {
				from = "(several inputs)"
			}
			amount := hubAmount(m.Amount) + " " + m.Asset
			if m.Amount == 0 && m.AmountRaw != "" {
				amount = m.AmountRaw + " " + m.Asset + " (base units)"
			}
			printCLI("  %-8s %s -> %s  %s%s\n", m.Kind, from, hubShort(m.To), amount, hubUSD(m.AmountUSD))
		}
		if tx.ExplorerURL != "" {
			printCLI("\n  explorer: %s\n", tx.ExplorerURL)
		}
	}
	if err := hubWriteJSON(*jsonOut, res); err != nil {
		return err
	}
	if len(res.Txs) == 0 && len(res.Tried) > 0 && len(res.Errors) == len(res.Tried) {
		return errors.New("no transaction source answered")
	}
	return nil
}

// hubPriceTx - value the movements at the rate of the moment the transaction settled
func hubPriceTx(ctx context.Context, tx *txscan.Tx) {
	key := func(m txscan.Movement) string {
		switch {
		case m.Kind == txscan.KindNFT:
			return ""
		case m.AssetAddr == "":
			return pricex.NativeKey(tx.Chain)
		}
		return pricex.TokenKey(tx.Chain, m.AssetAddr)
	}
	var keys []string
	for _, m := range tx.Movements {
		keys = append(keys, key(m))
	}
	rates, _ := pricex.At(ctx, tx.Timestamp, keys)
	for i := range tx.Movements {
		if rate, ok := rates[key(tx.Movements[i])]; ok {
			tx.Movements[i].AmountUSD = tx.Movements[i].Amount * rate
		}
	}
}

// hubLabel - built-in attribution suffix for terminal output
func hubLabel(chain, addr string) string {
	e := intel.Lookup(context.Background(), chain, addr)
	if e == nil || e.Name == "" {
		return ""
	}
	if e.Category != "" {
		return "  << " + e.Name + " [" + e.Category + "]"
	}
	return "  << " + e.Name
}

// cmdBridge - both sides of a cross-chain transfer, or the bridge history of a wallet
func cmdBridge(args []string) error {
	fs := flag.NewFlagSet("bridge", flag.ExitOnError)
	limit := fs.Int("limit", 25, "transfers to list for a wallet")
	jsonOut := fs.String("json", "", "write the result to a JSON file")
	fs.Parse(reorderArgs(args))
	if fs.NArg() < 1 {
		return fmt.Errorf("usage: chainhound bridge <tx hash | wallet address> [-limit N] [-json file]")
	}
	q := fs.Arg(0)
	if *limit < 1 || *limit > 200 {
		return fmt.Errorf("limit must be from 1 to 200")
	}
	ctx, cancel := hubContext()
	defer cancel()

	var (
		res *bridge.Result
		err error
	)
	if addr := chains.UserAddress(q); addr != "" {
		q = addr
		printCLI("[bridge] listing cross-chain transfers of %s\n", q)
		res, err = bridge.Wallet(ctx, q, *limit)
	} else {
		printCLI("[bridge] asking bridge indexers about %s\n", q)
		res, err = bridge.Resolve(ctx, q)
	}
	if err != nil {
		return err
	}

	asked, failed := 0, []string{}
	for _, a := range res.Attempts {
		if a.Skipped {
			continue
		}
		asked++
		if a.Error != "" {
			failed = append(failed, a.Name+" ("+a.Error+")")
		}
	}
	if answered := asked - len(failed); len(res.Transfers) == 0 && answered > 0 {
		fmt.Printf("[bridge] no match from %d responding indexers\n", answered)
	}
	for _, t := range res.Transfers {
		head := t.ProviderName
		if t.Protocol != "" {
			head += " / " + t.Protocol
		}
		printCLI("\n-- %s [%s] --\n", head, t.Status)
		hubLeg("source     ", t.Source)
		hubLeg("destination", t.Dest)
		if t.Note != "" {
			printCLI("  note: %s\n", t.Note)
		}
		if t.ExplorerURL != "" {
			printCLI("  page: %s\n", t.ExplorerURL)
		}
	}
	if len(failed) > 0 {
		sort.Strings(failed)
		fmt.Printf("\n[bridge] sources checked %d/%d\n", asked-len(failed), asked)
		for _, detail := range failed {
			printCLI("  %s\n", detail)
		}
	}
	if err := hubWriteJSON(*jsonOut, res); err != nil {
		return err
	}
	if asked == 0 {
		fmt.Println("[bridge] no indexer supports this query")
	}
	if len(res.Transfers) == 0 && asked > 0 && len(failed) == asked {
		return errors.New("no bridge indexer answered")
	}
	return nil
}

func hubLeg(side string, l bridge.Leg) {
	amount := ""
	switch {
	case l.Amount > 0:
		amount = hubAmount(l.Amount) + " " + l.Token + hubUSD(l.AmountUSD)
	case l.AmountRaw != "":
		amount = l.AmountRaw + " " + l.Token + " (base units)"
	}
	printCLI("  %s  %-18s %s\n", side, l.ChainName, amount)
	if l.Address != "" {
		printCLI("               address: %s\n", l.Address)
	}
	if l.TxHash != "" {
		printCLI("               tx:      %s  %s\n", l.TxHash, hubTime(l.Timestamp))
	}
}

// cmdIntel - what public sources say about an address, each statement with its source
func cmdIntel(args []string) error {
	fs := flag.NewFlagSet("intel", flag.ExitOnError)
	chain := fs.String("chain", "", "network to resolve against, detected from the address when empty")
	jsonOut := fs.String("json", "", "write the result to a JSON file")
	fs.Parse(reorderArgs(args))
	if fs.NArg() < 1 {
		return fmt.Errorf("usage: chainhound intel <address> [-chain name] [-json file]")
	}
	addr, err := addressArg(fs.Arg(0), *chain)
	if err != nil {
		return err
	}
	if *chain == "" {
		*chain = chains.Detect(addr)
	}
	ctx, cancel := hubContext()
	defer cancel()

	printCLI("[intel] collecting public attribution for %s\n", addr)
	e := intel.Lookup(ctx, *chain, addr)

	printCLI("\n========== INTEL: %s ==========\n\n", addr)
	name := e.Name
	if name == "" {
		name = "no public attribution"
	}
	printCLI("  name:     %s\n", name)
	if e.Category != "" {
		printCLI("  category: %s\n", e.Category)
	}
	printCLI("  sources:  %s\n", strings.Join(e.Sources, ", "))

	if len(e.Flags) > 0 {
		fmt.Println("\n-- RISK FLAGS --")
		for _, f := range e.Flags {
			line := fmt.Sprintf("  [%-6s] %-26s source: %s", f.Severity, f.Code, f.Source)
			if f.Detail != "" {
				line += " - " + f.Detail
			}
			printCLI("%s\n", line)
		}
	} else {
		fmt.Println("\n  no risk flags - public lists do not mention the address, which is not the same as clean")
	}
	if len(e.Tags) > 0 {
		fmt.Println("\n-- STATEMENTS --")
		for _, t := range e.Tags {
			line := fmt.Sprintf("  %-9s %-40s source: %s", t.Kind, t.Value, t.Source)
			if t.Detail != "" {
				line += " - " + t.Detail
			}
			printCLI("%s\n", line)
		}
	}
	for src, msg := range e.Errors {
		printCLI("\n  %s did not answer: %s", src, msg)
	}

	out := map[string]any{"entity": e}
	if chains.Detect(addr) == "evm" {
		fmt.Println("\n\n-- PRESENCE ACROSS EVM NETWORKS --")
		rows := evmx.Presence(ctx, addr)
		out["presence"] = rows
		var unchecked []string
		quiet := 0
		for _, p := range rows {
			switch {
			case p.Error != "":
				unchecked = append(unchecked, p.ChainName)
			case !p.Active:
				quiet++
			default:
				tokens := ""
				for _, tk := range p.Tokens {
					tokens += "  " + hubAmount(tk.Amount) + " " + tk.Asset
				}
				kind := ""
				if p.IsContract {
					kind = " [contract]"
				}
				printCLI("  %-18s %s %s  sent txs: %d%s%s\n", p.ChainName, hubAmount(p.Native), p.NativeAsset, p.Nonce, kind, tokens)
			}
		}
		fmt.Printf("  %d more networks checked without balance or outgoing transactions\n", quiet)
		if len(unchecked) > 0 {
			printCLI("  could not be checked, activity there is unknown: %s\n", strings.Join(unchecked, ", "))
		}
	}
	fmt.Println()
	return hubWriteJSON(*jsonOut, out)
}

// cmdTools - the tool catalog, with links prepared for a subject when one is given
func cmdTools(args []string) error {
	fs := flag.NewFlagSet("tools", flag.ExitOnError)
	ru := fs.Bool("ru", false, "print descriptions in Russian")
	fs.Parse(reorderArgs(args))

	dir, err := store.Dir("")
	if err != nil {
		return err
	}
	path := filepath.Join(dir, "arsenal.json")
	catalog, err := arsenal.Load(path)
	if errors.Is(err, os.ErrNotExist) {
		if *ru {
			return fmt.Errorf("личный каталог не найден: %s", path)
		}
		return fmt.Errorf("private catalog not found: %s", path)
	}
	if err != nil {
		return err
	}

	ctx := arsenal.Context{}
	if fs.NArg() > 0 {
		q := fs.Arg(0)
		switch {
		case chains.Detect(q) != "":
			ctx.Address, ctx.Chain = q, chains.Detect(q)
		case arsenal.Context{Tx: q}.Clean().Tx != "" && !strings.Contains(q, "."):
			ctx.Tx = q
		case arsenal.NormalizeURL(q) != "" && strings.Contains(q, "."):
			ctx.URL = q
		default:
			ctx.Query = q
		}
	}
	pick := func(t arsenal.Text) string {
		if *ru && t.RU != "" {
			return t.RU
		}
		return t.EN
	}

	entries := catalog.Resolve(ctx)
	for _, cat := range catalog.Categories {
		printed := false
		for _, e := range entries {
			if e.Category != cat.Key {
				continue
			}
			if !printed {
				printCLI("\n== %s ==\n", strings.ToUpper(pick(cat.Name)))
				printed = true
			}
			printCLI("\n  %s - %s\n", e.Name, pick(e.Summary))
			if c := pick(e.Caveat); c != "" {
				printCLI("    note: %s\n", c)
			}
			for _, l := range e.Links {
				printCLI("    open: %s\n", l.URL)
			}
			if len(e.Links) == 0 && e.URL != "" {
				printCLI("    site: %s\n", e.URL)
			}
		}
	}
	fmt.Println()
	return nil
}
