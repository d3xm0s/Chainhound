package intel

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"time"

	"github.com/d3xm0s/chainhound/internal/netx"
)

const (
	scamSnifferURL = "https://raw.githubusercontent.com/scamsniffer/scam-database/main/blacklist/address.json"
	mewDarklistURL = "https://raw.githubusercontent.com/MyEtherWallet/ethereum-lists/master/src/addresses/addresses-darklist.json"
)

// rawList - downloader for a JSON list published as a plain file
func rawList(endpoint string) func(ctx context.Context) ([]byte, error) {
	return func(ctx context.Context) ([]byte, error) {
		body, err := client.GetBytes(ctx, endpoint, netx.WithTimeout(30*time.Second), netx.WithRetries(remoteRetries))
		if err != nil {
			return nil, err
		}
		if !json.Valid(body) {
			return nil, errors.New("list is not valid JSON")
		}
		return body, nil
	}
}

// scamSniffer - addresses of wallet drainers and phishing operations
var scamSniffer = struct {
	mu  sync.RWMutex
	set map[string]struct{}
}{}

var scamSnifferData = &dataset{
	name:  "scamsniffer-addresses",
	ttl:   24 * time.Hour,
	fetch: rawList(scamSnifferURL),
	size: func() int {
		scamSniffer.mu.RLock()
		defer scamSniffer.mu.RUnlock()
		return len(scamSniffer.set)
	},
	install: func(payload []byte) error {
		var list []looseString
		if err := json.Unmarshal(payload, &list); err != nil {
			return err
		}
		set := make(map[string]struct{}, len(list))
		for _, a := range list {
			if addr := string(a); reEVM.MatchString(addr) {
				set[strings.ToLower(addr)] = struct{}{}
			}
		}
		if len(set) == 0 {
			return errors.New("blacklist is empty")
		}
		scamSniffer.mu.Lock()
		scamSniffer.set = set
		scamSniffer.mu.Unlock()
		return nil
	},
}

func queryScamSniffer(ctx context.Context, q *query) (map[string]*facts, error) {
	if err := scamSnifferData.ensure(ctx); err != nil {
		return nil, err
	}
	out := map[string]*facts{}
	scamSniffer.mu.RLock()
	defer scamSniffer.mu.RUnlock()
	for _, s := range q.subjects {
		if _, hit := scamSniffer.set[s.canon]; !hit {
			continue
		}
		f := &facts{}
		f.flag(FlagPhishing, SeverityHigh, srcScamSniffer, "on the ScamSniffer blacklist of wallet drainer and phishing addresses")
		f.category(CatScam)
		out[s.canon] = f
	}
	return out, nil
}

// darkEntry - one reported address of the MyEtherWallet darklist
type darkEntry struct {
	comment string
	date    string
}

var mewDarklist = struct {
	mu    sync.RWMutex
	index map[string]darkEntry
}{}

var mewDarklistData = &dataset{
	name:  "mew-darklist",
	ttl:   24 * time.Hour,
	fetch: rawList(mewDarklistURL),
	size: func() int {
		mewDarklist.mu.RLock()
		defer mewDarklist.mu.RUnlock()
		return len(mewDarklist.index)
	},
	install: func(payload []byte) error {
		var list []struct {
			Address looseString `json:"address"`
			Comment looseString `json:"comment"`
			Date    looseString `json:"date"`
		}
		if err := json.Unmarshal(payload, &list); err != nil {
			return err
		}
		index := make(map[string]darkEntry, len(list))
		for _, it := range list {
			if addr := strings.TrimSpace(string(it.Address)); reEVM.MatchString(addr) {
				index[strings.ToLower(addr)] = darkEntry{
					comment: cleanDetail(string(it.Comment)),
					date:    cleanName(string(it.Date)),
				}
			}
		}
		if len(index) == 0 {
			return errors.New("darklist is empty")
		}
		mewDarklist.mu.Lock()
		mewDarklist.index = index
		mewDarklist.mu.Unlock()
		return nil
	},
}

func queryMEWDarklist(ctx context.Context, q *query) (map[string]*facts, error) {
	if err := mewDarklistData.ensure(ctx); err != nil {
		return nil, err
	}
	out := map[string]*facts{}
	mewDarklist.mu.RLock()
	defer mewDarklist.mu.RUnlock()
	for _, s := range q.subjects {
		entry, hit := mewDarklist.index[s.canon]
		if !hit {
			continue
		}
		code, cat := darklistClass(entry.comment)
		detail := entry.comment
		if detail == "" {
			detail = "reported to the MyEtherWallet darklist"
		}
		if entry.date != "" {
			detail += " (reported " + entry.date + ")"
		}
		f := &facts{}
		f.flag(code, SeverityHigh, srcMEWDarklist, detail)
		f.category(cat)
		out[s.canon] = f
	}
	return out, nil
}

// darklistClass - read the report comment: theft, phishing or a generic scam
func darklistClass(comment string) (code, category string) {
	c := strings.ToLower(comment)
	switch {
	case strings.Contains(c, "hack") || strings.Contains(c, "exploit") || strings.Contains(c, "stole") || strings.Contains(c, "theft"):
		return FlagStolenFunds, CatExploit
	case strings.Contains(c, "phish"):
		return FlagPhishing, CatScam
	}
	return FlagScam, CatScam
}
