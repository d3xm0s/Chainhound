package intel

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/d3xm0s/chainhound/internal/safe"
)

const (
	metamaskListURL      = "https://raw.githubusercontent.com/MetaMask/eth-phishing-detect/main/src/config.json"
	scamSnifferDomainURL = "https://raw.githubusercontent.com/scamsniffer/scam-database/main/blacklist/domains.json"

	srcMetaMaskList   = "metamask-phishing"
	srcScamSnifferWeb = "scamsniffer-domains"
)

// domainSet - sorted host names, compact enough to hold several hundred thousand entries
type domainSet struct {
	mu    sync.RWMutex
	hosts []string
}

func (s *domainSet) load(list []looseString) int {
	hosts := make([]string, 0, len(list))
	for _, raw := range list {
		if h := normalizeHost(string(raw)); h != "" {
			hosts = append(hosts, h)
		}
	}
	sort.Strings(hosts)
	s.mu.Lock()
	s.hosts = hosts
	s.mu.Unlock()
	return len(hosts)
}

func (s *domainSet) len() int {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return len(s.hosts)
}

func (s *domainSet) has(host string) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	i := sort.SearchStrings(s.hosts, host)
	return i < len(s.hosts) && s.hosts[i] == host
}

var (
	metamaskBlock = &domainSet{}
	metamaskAllow = &domainSet{}
	snifferBlock  = &domainSet{}
)

var metamaskDomains = &dataset{
	name:  "metamask-phishing",
	ttl:   12 * time.Hour,
	fetch: rawList(metamaskListURL),
	size:  func() int { return metamaskBlock.len() },
	install: func(payload []byte) error {
		var cfg struct {
			Blacklist []looseString `json:"blacklist"`
			Whitelist []looseString `json:"whitelist"`
		}
		if err := json.Unmarshal(payload, &cfg); err != nil {
			return err
		}
		if metamaskBlock.load(cfg.Blacklist) == 0 {
			return errors.New("blocklist is empty")
		}
		metamaskAllow.load(cfg.Whitelist)
		return nil
	},
}

var snifferDomains = &dataset{
	name:  "scamsniffer-domains",
	ttl:   12 * time.Hour,
	fetch: rawList(scamSnifferDomainURL),
	size:  func() int { return snifferBlock.len() },
	install: func(payload []byte) error {
		var list []looseString
		if err := json.Unmarshal(payload, &list); err != nil {
			return err
		}
		if snifferBlock.load(list) == 0 {
			return errors.New("blocklist is empty")
		}
		return nil
	},
}

// CheckDomain - look a host name up in public phishing blocklists
// accepts a bare host or a full URL; a parent domain on a list covers its subdomains.
// The lists are large and load on first use, so the first call takes a few seconds.
func CheckDomain(ctx context.Context, domain string) *DomainReport {
	if ctx == nil {
		ctx = context.Background()
	}
	rep := &DomainReport{Domain: normalizeHost(domain)}
	if rep.Domain == "" {
		rep.Errors = map[string]string{"input": "not a host name"}
		return rep
	}

	type list struct {
		key   string
		data  *dataset
		block *domainSet
	}
	lists := []list{
		{srcMetaMaskList, metamaskDomains, metamaskBlock},
		{srcScamSnifferWeb, snifferDomains, snifferBlock},
	}
	errs := make([]error, len(lists))
	var wg sync.WaitGroup
	for i, l := range lists {
		wg.Add(1)
		go func(i int, d *dataset) {
			defer wg.Done()
			defer safe.Recover(func(f error) { errs[i] = f })
			errs[i] = d.ensure(ctx)
		}(i, l.data)
	}
	wg.Wait()

	candidates := hostChain(rep.Domain)
	for i, l := range lists {
		if errs[i] != nil {
			if rep.Errors == nil {
				rep.Errors = map[string]string{}
			}
			rep.Errors[l.key] = describe(errs[i])
			continue
		}
		rep.Sources = append(rep.Sources, l.key)
		for _, host := range candidates {
			if l.block.has(host) {
				rep.Matches = append(rep.Matches, DomainMatch{Source: l.key, Entry: host})
				break
			}
		}
	}
	if errs[0] == nil {
		for _, host := range candidates {
			if metamaskAllow.has(host) {
				rep.Allowlisted = true
				break
			}
		}
	}
	rep.Listed = len(rep.Matches) > 0
	return rep
}

// normalizeHost - lowercase host without scheme, credentials, port, path or a leading www
func normalizeHost(raw string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	if s == "" {
		return ""
	}
	if !strings.Contains(s, "://") {
		s = "http://" + s
	}
	u, err := url.Parse(s)
	if err != nil {
		return ""
	}
	host := strings.TrimSuffix(u.Hostname(), ".")
	host = strings.TrimPrefix(host, "www.")
	if host == "" || len(host) > 253 || !strings.Contains(host, ".") {
		return ""
	}
	for _, r := range host {
		ok := r == '.' || r == '-' || r == '_' || (r >= '0' && r <= '9') || (r >= 'a' && r <= 'z') || r > 127
		if !ok {
			return ""
		}
	}
	return host
}

// hostChain - the host followed by its parent domains, the bare suffix excluded
func hostChain(host string) []string {
	out := []string{host}
	rest := host
	for {
		i := strings.IndexByte(rest, '.')
		if i < 0 {
			break
		}
		rest = rest[i+1:]
		if !strings.Contains(rest, ".") {
			break
		}
		out = append(out, rest)
	}
	return out
}
