package intel

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/d3xm0s/chainhound/internal/netx"
	"github.com/d3xm0s/chainhound/internal/safe"
)

const (
	tronTagURL       = "https://apilist.tronscanapi.com/api/account/tag?address="
	xrpNamesURL      = "https://api.xrpscan.com/api/v1/names/well-known"
	tonBulkURL       = "https://tonapi.io/v2/accounts/_bulk"
	walletLookupURL  = "https://www.walletexplorer.com/api/1/address-lookup"
	walletCallerName = "chainhound"
	tonChunk         = 100
)

// partialError - a batch that failed for some of its addresses only
type partialError struct {
	failed map[string]bool // canonical addresses left without an answer
	err    error           // first failure, shown to the user
}

func (e *partialError) Error() string { return e.err.Error() }
func (e *partialError) Unwrap() error { return e.err }

// perAddress - run fn for every subject with bounded parallelism
// answers are kept when some requests fail, the error names which ones did
func perAddress(ctx context.Context, subjects []subject, workers int, fn func(context.Context, subject) (*facts, error)) (map[string]*facts, error) {
	out := map[string]*facts{}
	failed := map[string]bool{}
	var (
		mu       sync.Mutex
		wg       sync.WaitGroup
		firstErr error
	)
	sem := make(chan struct{}, workers)
	for _, s := range subjects {
		wg.Add(1)
		go func(s subject) {
			defer wg.Done()
			defer safe.Recover(func(fault error) {
				mu.Lock()
				defer mu.Unlock()
				failed[s.canon] = true
				if firstErr == nil {
					firstErr = fault
				}
			})
			sem <- struct{}{}
			defer func() { <-sem }()
			var f *facts
			err := ctx.Err()
			if err == nil {
				f, err = fn(ctx, s)
			}
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				failed[s.canon] = true
				if firstErr == nil {
					firstErr = err
				}
				return
			}
			if !f.empty() {
				out[s.canon] = f
			}
		}(s)
	}
	wg.Wait()
	if firstErr != nil {
		return out, &partialError{failed: failed, err: firstErr}
	}
	return out, nil
}

// queryTronscan - public tags TRONSCAN shows next to an account
func queryTronscan(ctx context.Context, q *query) (map[string]*facts, error) {
	return perAddress(ctx, q.subjects, 5, func(ctx context.Context, s subject) (*facts, error) {
		var resp struct {
			Public looseString `json:"publicTag"`
			Blue   looseString `json:"blueTag"`
			Grey   looseString `json:"greyTag"`
			Red    looseString `json:"redTag"`
		}
		err := client.GetJSON(ctx, tronTagURL+url.QueryEscape(s.addr), &resp,
			netx.WithTimeout(6*time.Second), netx.WithRetries(remoteRetries))
		if err != nil {
			return nil, err
		}
		f := &facts{}
		f.named(string(resp.Blue), weightVerified, srcTronscan, "verified tag on TRONSCAN")
		f.named(string(resp.Public), weightPublic, srcTronscan, "public tag on TRONSCAN")
		if grey := cleanName(string(resp.Grey)); grey != "" {
			f.tag(TagNote, grey, srcTronscan, "community tag on TRONSCAN")
		}
		if red := cleanName(string(resp.Red)); red != "" {
			f.flag(FlagScam, SeverityHigh, srcTronscan, "risk tag on TRONSCAN: "+red)
			f.category(CatScam)
		}
		return f, nil
	})
}

// xrpName - one well-known XRP Ledger account
type xrpName struct {
	name     string
	domain   string
	verified bool
}

var xrpNames = struct {
	mu    sync.RWMutex
	index map[string]xrpName
}{}

var xrpNamesData = &dataset{
	name:  "xrp-well-known",
	ttl:   24 * time.Hour,
	fetch: rawList(xrpNamesURL),
	size: func() int {
		xrpNames.mu.RLock()
		defer xrpNames.mu.RUnlock()
		return len(xrpNames.index)
	},
	install: func(payload []byte) error {
		var list []struct {
			Name     looseString `json:"name"`
			Desc     looseString `json:"desc"`
			Account  looseString `json:"account"`
			Domain   looseString `json:"domain"`
			Verified bool        `json:"verified"`
		}
		if err := json.Unmarshal(payload, &list); err != nil {
			return err
		}
		index := make(map[string]xrpName, len(list))
		for _, it := range list {
			account := strings.TrimSpace(string(it.Account))
			name := cleanName(string(it.Name))
			if !reXRP.MatchString(account) || name == "" {
				continue
			}
			if desc := cleanName(string(it.Desc)); desc != "" {
				name = cleanName(name + " " + desc)
			}
			index[account] = xrpName{name: name, domain: cleanName(string(it.Domain)), verified: it.Verified}
		}
		if len(index) == 0 {
			return errors.New("name list is empty")
		}
		xrpNames.mu.Lock()
		xrpNames.index = index
		xrpNames.mu.Unlock()
		return nil
	},
}

// queryXRPScan - names of well-known XRP Ledger accounts
func queryXRPScan(ctx context.Context, q *query) (map[string]*facts, error) {
	if err := xrpNamesData.ensure(ctx); err != nil {
		return nil, err
	}
	out := map[string]*facts{}
	xrpNames.mu.RLock()
	defer xrpNames.mu.RUnlock()
	for _, s := range q.subjects {
		entry, hit := xrpNames.index[s.canon]
		if !hit {
			continue
		}
		weight, detail := weightUnverified, "well-known account on XRPSCAN, not verified"
		if entry.verified {
			weight, detail = weightVerified, "well-known account on XRPSCAN, verified"
		}
		if entry.domain != "" {
			detail += ", domain " + entry.domain
		}
		f := &facts{}
		f.named(entry.name, weight, srcXRPScan, detail)
		out[s.canon] = f
	}
	return out, nil
}

// queryTonAPI - account names and scam marks kept by tonapi, one bulk call
func queryTonAPI(ctx context.Context, q *query) (map[string]*facts, error) {
	byRaw := map[string][]string{} // raw form -> canonical inputs
	var ids []string
	for _, s := range q.subjects {
		raw, err := tonRaw(s.addr)
		if err != nil {
			continue
		}
		if _, seen := byRaw[raw]; !seen {
			ids = append(ids, raw)
		}
		byRaw[raw] = append(byRaw[raw], s.canon)
	}
	out := map[string]*facts{}
	var firstErr error
	for start := 0; start < len(ids); start += tonChunk {
		end := start + tonChunk
		if end > len(ids) {
			end = len(ids)
		}
		var resp struct {
			Accounts []struct {
				Address looseString `json:"address"`
				Name    looseString `json:"name"`
				IsScam  bool        `json:"is_scam"`
			} `json:"accounts"`
		}
		err := client.PostJSON(ctx, tonBulkURL, map[string][]string{"account_ids": ids[start:end]}, &resp,
			netx.WithTimeout(8*time.Second), netx.WithRetries(remoteRetries))
		if err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		for _, acc := range resp.Accounts {
			f := &facts{}
			f.named(string(acc.Name), weightPublic, srcTonAPI, "account name on tonapi")
			if acc.IsScam {
				f.flag(FlagScam, SeverityHigh, srcTonAPI, "marked as scam by tonapi")
				f.category(CatScam)
			}
			if f.empty() {
				continue
			}
			for _, canon := range byRaw[strings.ToLower(string(acc.Address))] {
				out[canon] = f
			}
		}
	}
	return out, firstErr
}

// reClusterID - WalletExplorer names unknown clusters by a bare hex id
var reClusterID = regexp.MustCompile(`^\[?[0-9a-f]{8,20}\]?$`)

// queryWalletExplorer - entity names of Bitcoin wallet clusters
func queryWalletExplorer(ctx context.Context, q *query) (map[string]*facts, error) {
	return perAddress(ctx, q.subjects, 3, func(ctx context.Context, s subject) (*facts, error) {
		v := url.Values{}
		v.Set("address", s.canon) // bech32 is sent in its lowercase form
		v.Set("caller", walletCallerName)
		var resp struct {
			Found    bool        `json:"found"`
			Label    looseString `json:"label"`
			WalletID looseString `json:"wallet_id"`
		}
		err := client.GetJSON(ctx, walletLookupURL+"?"+v.Encode(), &resp,
			netx.WithTimeout(8*time.Second), netx.WithRetries(remoteRetries))
		if err != nil {
			return nil, err
		}
		label := cleanName(string(resp.Label))
		if !resp.Found || label == "" || reClusterID.MatchString(label) {
			return nil, nil
		}
		f := &facts{}
		detail := "wallet cluster on WalletExplorer"
		if id := cleanName(string(resp.WalletID)); id != "" {
			detail += ", id " + id
		}
		f.named(label, weightPublic, srcWalletExplorer, detail)
		return f, nil
	})
}
