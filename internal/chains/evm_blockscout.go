package chains

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/url"
	"slices"
	"strconv"
	"time"
)

func blockscoutHistory(ctx context.Context, addr string, network evmNetwork, limit int) ([]Transfer, Coverage) {
	base := network.Host + "/api/v2/addresses/" + addr
	native, natErr := blockscoutPages(ctx, base+"/transactions", limit, addr, func(tx bsTx) (Transfer, error) {
		if tx.Status == "error" || tx.Value == "0" {
			return Transfer{}, nil
		}
		if tx.Status != "ok" || tx.Hash == "" {
			return Transfer{}, errors.New("unverified native transaction")
		}
		target := tx.To.Hash
		if target == "" {
			target = tx.CreatedContract.Hash
		}
		return bsMovement(network.Name, tx.Hash, tx.From.Hash, target, tx.Value, "18", network.Native, "native", "native", tx.Timestamp)
	})
	tokens, tokErr := blockscoutPages(ctx, base+"/token-transfers?type=ERC-20", limit, addr, func(t bsTransfer) (Transfer, error) {
		if (t.Token.Type != "" && t.Token.Type != "ERC-20") || t.Total.Value == "0" {
			return Transfer{}, nil
		}
		contract := CanonicalAddress(t.Token.AddressHash)
		if contract == "" {
			contract = CanonicalAddress(t.Token.Address)
		}
		hash := t.TxHash
		if hash == "" {
			hash = t.TransactionHash
		}
		if !reEVM.MatchString(contract) || hash == "" || t.LogIndex == nil || *t.LogIndex < 0 {
			return Transfer{}, errors.New("unverified ERC-20 event")
		}
		scale, symbol := t.Total.Decimals, t.Token.Symbol
		if scale == "" {
			scale = t.Token.Decimals
		}
		if symbol == "" {
			symbol = "TOKEN"
		}
		return bsMovement(network.Name, hash, t.From.Hash, t.To.Hash, t.Total.Value, scale, symbol, contract, "log:"+strconv.Itoa(*t.LogIndex), t.Timestamp)
	})
	var c Coverage
	c.record(addr, network.Name, "Blockscout", "transactions", natErr)
	c.record(addr, network.Name, "Blockscout", "token-transfers", tokErr)
	out := append(native, tokens...)
	var reserveRows []Transfer
	if network.RoutescanFallback && (natErr != nil || tokErr != nil) {
		backup, reads := readEthereumRoutescanFallback(ctx, addr, limit, natErr != nil, tokErr != nil)
		reserveRows = append(reserveRows, backup...)
		c.mergeFallback(reads, "Blockscout")
		for _, op := range []struct {
			needed           bool
			primary, reserve string
		}{
			{natErr != nil, "transactions", "Routescan transactions"},
			{tokErr != nil, "token-transfers", "Routescan ERC-20 transfers"},
		} {
			if !op.needed {
				continue
			}
			complete := true
			for _, failure := range reads.Failures {
				if failure.Source == op.reserve {
					complete = false
				}
			}
			if complete {
				c.recoverFailures(addr, network.Name, op.primary)
			}
		}
	}
	if network.ChainID == 1 || network.ChainID == 10 {
		for _, op := range []struct{ feed, primary, reserve string }{
			{"native", "transactions", "Routescan transactions"},
			{"erc20", "token-transfers", "Routescan ERC-20 transfers"},
		} {
			missing := slices.ContainsFunc(c.Failures, func(f ReadFailure) bool {
				return f.Source == op.primary && !f.Recovered
			})
			if !missing {
				continue
			}
			rows, head, err := finalizedHistorySample(ctx, addr, network.Name, op.feed, limit)
			var reads Coverage
			reads.record(addr, network.Name, ledgerHistoryProvider, ledgerHistoryProvider+" "+op.feed, err)
			c.mergeFallback(reads, "Blockscout")
			reserveRows = append(reserveRows, rows...)
			if err == nil {
				c.recoverFailures(addr, network.Name, op.primary, op.reserve)
				c.Samples = append(c.Samples, ReadLimit{Address: addr, Chain: network.Name, Source: ledgerHistoryProvider,
					Detail: fmt.Sprintf("%s history verified to finalized block %d", op.feed, head)})
			}
		}
	}
	// A primary read can fail after yielding one or more pages of valid events.
	if len(reserveRows) > 0 {
		keys := make(map[string]bool, len(out))
		for _, t := range out {
			keys[t.TxID+"|"+t.EventID] = true
		}
		for _, t := range reserveRows {
			key := t.TxID + "|" + t.EventID
			if !keys[key] {
				out = append(out, t)
				keys[key] = true
			}
		}
	}
	return out, c
}

func finalizedHistorySample(ctx context.Context, addr, chain, feed string, limit int) ([]Transfer, uint64, error) {
	ctx, cancel := context.WithTimeout(ctx, 35*time.Second)
	defer cancel()
	var out []Transfer
	var head uint64
	cursor := ""
	for {
		page, err := ReadEVMHistoryPage(ctx, chain, addr, feed, cursor, head)
		if err != nil {
			return out, page.Head, err
		}
		out = append(out, page.Transfers...)
		if limit > 0 && len(out) >= limit {
			return out[:limit], page.Head, nil
		}
		if page.Done {
			return out, page.Head, nil
		}
		head, cursor = page.Head, page.Next
	}
}

func bsMovement(chain, hash, from, to, raw, decimals, asset, assetID, eventID, timestamp string) (Transfer, error) {
	amount, err := strconv.ParseFloat(raw, 64)
	scale, scaleErr := strconv.Atoi(decimals)
	if err != nil || amount <= 0 || math.IsNaN(amount) || math.IsInf(amount, 0) || scaleErr != nil || scale < 0 || scale > 255 ||
		!reEVM.MatchString(from) || !reEVM.MatchString(to) {
		return Transfer{}, errors.New("invalid value transfer")
	}
	return Transfer{Chain: chain, TxID: hash, From: CanonicalAddress(from), To: CanonicalAddress(to), Amount: amount / math.Pow10(scale),
		AmountExact: decimalUnits(raw, scale), Asset: asset, AssetID: assetID, EventID: eventID, Timestamp: parseTime(timestamp)}, nil
}

func blockscoutPages[T any](ctx context.Context, endpoint string, limit int, address string, movement func(T) (Transfer, error)) ([]Transfer, error) {
	ctx, cancel := context.WithTimeout(ctx, ethereumBlockscoutTimeout)
	defer cancel()
	var transfers []Transfer
	next := endpoint
	visited := make(map[string]bool)
	seen := make(map[string]bool)
	var invalid int
	for next != "" {
		if visited[next] {
			return transfers, errors.New("Blockscout history cursor repeated")
		}
		visited[next] = true
		var page struct {
			Items []T                        `json:"items"`
			Next  map[string]json.RawMessage `json:"next_page_params"`
		}
		if err := readEthereumHistoryJSON(ctx, next, &page); err != nil {
			return transfers, err
		}
		if page.Items == nil {
			return transfers, errors.New("missing Blockscout history items")
		}
		for _, item := range page.Items {
			t, err := movement(item)
			if err != nil {
				invalid++
				continue
			}
			if t.TxID == "" {
				continue
			}
			if t.From != address && t.To != address {
				invalid++
				continue
			}
			key := t.TxID + "|" + t.EventID
			if !seen[key] {
				seen[key] = true
				transfers = append(transfers, t)
			}
			if limit > 0 && len(transfers) >= limit {
				break
			}
		}
		if limit > 0 && len(transfers) >= limit || len(page.Next) == 0 {
			break
		}
		if len(page.Items) == 0 {
			return transfers, errors.New("empty Blockscout page with a continuation")
		}
		u, err := url.Parse(endpoint)
		if err != nil {
			return transfers, err
		}
		q := u.Query()
		for key, raw := range page.Next {
			value := string(raw)
			if len(raw) > 0 && raw[0] == '"' {
				if err := json.Unmarshal(raw, &value); err != nil {
					return transfers, err
				}
			}
			if key == "" || value == "" || value == "null" || len(raw) == 0 || raw[0] == '{' || raw[0] == '[' || (q.Has(key) && q.Get(key) != value) {
				return transfers, errors.New("invalid Blockscout history cursor")
			}
			q.Set(key, value)
		}
		u.RawQuery = q.Encode()
		next = u.String()
	}
	if invalid > 0 {
		return transfers, fmt.Errorf("%d Blockscout history rows could not be verified", invalid)
	}
	return transfers, nil
}
