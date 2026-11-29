package intel

import (
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/d3xm0s/chainhound/internal/netx"
	"github.com/d3xm0s/chainhound/internal/safe"
)

// OFAC publishes sanctioned digital currency addresses inside the remarks of
// the SDN list. The official export is the source of truth and carries the
// listed entity and program; a public nightly extract of bare addresses is
// used to get a working index within a second on a cold start.
const (
	ofacSDNURL      = "https://sanctionslistservice.ofac.treas.gov/api/PublicationPreview/exports/SDN.CSV"
	ofacCommentsURL = "https://sanctionslistservice.ofac.treas.gov/api/PublicationPreview/exports/SDN_COMMENTS.CSV"
	ofacMirrorURL   = "https://raw.githubusercontent.com/0xB10C/ofac-sanctioned-digital-currency-addresses/lists/sanctioned_addresses_%s.txt"

	originTreasury = "treasury"
	originMirror   = "mirror"

	ofacUpgradePause = time.Hour
)

// ofacMirrorAssets - tickers the extract publishes one file for
var ofacMirrorAssets = []string{
	"XBT", "ETH", "USDT", "TRX", "USDC", "XMR", "LTC", "BCH", "ZEC", "DASH",
	"SOL", "XRP", "ARB", "BSC", "ETC", "BSV", "BTG", "XVG",
}

// sdnMinRows - the real export has close to twenty thousand rows; far fewer
// means a cut download, and a short sanctions list must never pass as complete
var sdnMinRows = 1000

var reOFACAddress = regexp.MustCompile(`Digital Currency Address - ([A-Z0-9]{2,10}) ([^;\s]+)`)

// reListedAddress - shape every listed address has, guards against error pages
var reListedAddress = regexp.MustCompile(`^[A-Za-z0-9:]{20,110}$`)

// ofacEntry - one listed address
type ofacEntry struct {
	Address string `json:"a"`
	Asset   string `json:"t"`
	Name    string `json:"n,omitempty"` // SDN entity, empty in the bare extract
	Program string `json:"p,omitempty"` // sanctions programs of the entity
	Kind    string `json:"k,omitempty"` // individual, vessel, aircraft; empty for organizations
}

// ofacSnapshot - compact payload kept in memory and on disk
type ofacSnapshot struct {
	Origin  string      `json:"origin"`
	Entries []ofacEntry `json:"entries"`
}

// ofacHit - everything the list says about one address
type ofacHit struct {
	assets  []string
	name    string
	program string
	kind    string
}

var ofac = struct {
	mu          sync.RWMutex
	index       map[string]*ofacHit
	origin      string
	entries     int
	upgrading   bool
	lastUpgrade time.Time
	upgradeDone chan struct{}
}{}

var ofacData = &dataset{name: "ofac-sdn", ttl: 24 * time.Hour}

func init() {
	// wired here: the installer schedules upgrades that write back into the dataset
	ofacData.fetch = ofacFetch
	ofacData.install = ofacInstall
	ofacData.size = func() int {
		ofac.mu.RLock()
		defer ofac.mu.RUnlock()
		return ofac.entries
	}
}

// ofacFetch - quick route first, the full official export when it fails
func ofacFetch(ctx context.Context) ([]byte, error) {
	payload, mirrorErr := ofacFromMirror(ctx)
	if mirrorErr == nil {
		return payload, nil
	}
	payload, err := ofacFromTreasury(ctx)
	if err != nil {
		return nil, fmt.Errorf("treasury export: %v; public extract: %v", err, mirrorErr)
	}
	return payload, nil
}

// ofacInstall - build the address index from a snapshot
func ofacInstall(payload []byte) error {
	var snap ofacSnapshot
	if err := json.Unmarshal(payload, &snap); err != nil {
		return fmt.Errorf("sanctions snapshot: %w", err)
	}
	if len(snap.Entries) == 0 {
		return errors.New("sanctions snapshot is empty")
	}
	index := make(map[string]*ofacHit, len(snap.Entries))
	for _, en := range snap.Entries {
		key := canonical(en.Address)
		if key == "" {
			continue
		}
		hit := index[key]
		if hit == nil {
			hit = &ofacHit{}
			index[key] = hit
		}
		if !contains(hit.assets, en.Asset) {
			hit.assets = append(hit.assets, en.Asset)
		}
		if hit.name == "" {
			hit.name, hit.program, hit.kind = en.Name, en.Program, en.Kind
		}
	}
	ofac.mu.Lock()
	ofac.index, ofac.origin, ofac.entries = index, snap.Origin, len(snap.Entries)
	ofac.mu.Unlock()

	if snap.Origin != originTreasury {
		ofacUpgrade()
	}
	return nil
}

// ofacUpgrade - replace the bare extract with the official export in the background
func ofacUpgrade() {
	ofac.mu.Lock()
	if ofac.upgrading || now().Sub(ofac.lastUpgrade) < ofacUpgradePause {
		ofac.mu.Unlock()
		return
	}
	ofac.upgrading, ofac.lastUpgrade = true, now()
	done := make(chan struct{})
	ofac.upgradeDone = done
	ofac.mu.Unlock()

	go func() {
		defer safe.Recover(nil) // the copy already loaded stays in use
		defer func() {
			ofac.mu.Lock()
			ofac.upgrading = false
			ofac.mu.Unlock()
			close(done)
		}()
		ctx, cancel := context.WithTimeout(context.Background(), datasetBudget)
		defer cancel()
		if payload, err := ofacFromTreasury(ctx); err == nil {
			_ = ofacData.replace(payload)
		}
	}()
}

// ofacSettle - wait for a running upgrade, used by tests and by Warm
func ofacSettle(ctx context.Context) {
	ofac.mu.RLock()
	done := ofac.upgradeDone
	ofac.mu.RUnlock()
	if done == nil {
		return
	}
	select {
	case <-done:
	case <-ctx.Done():
	}
}

// ofacLookup - the listing for an address, nil when it is not on the list
func ofacLookup(canon string) *ofacHit {
	ofac.mu.RLock()
	defer ofac.mu.RUnlock()
	return ofac.index[canon]
}

// ofacFromTreasury - download and parse the official SDN export
func ofacFromTreasury(ctx context.Context) ([]byte, error) {
	opts := []netx.Option{netx.WithTimeout(60 * time.Second), netx.WithRetries(remoteRetries)}
	sdn, err := client.GetBytes(ctx, ofacSDNURL, opts...)
	if err != nil {
		return nil, err
	}
	// long remarks continue in the comments file, sometimes in the middle of an
	// address: without it the list would be silently short, so it is required
	comments, err := client.GetBytes(ctx, ofacCommentsURL, opts...)
	if err != nil {
		return nil, err
	}
	entries, err := parseSDN(sdn, comments)
	if err != nil {
		return nil, err
	}
	return json.Marshal(ofacSnapshot{Origin: originTreasury, Entries: entries})
}

// parseSDN - extract digital currency addresses from the SDN export
// remarks are cut at 1000 characters, the rest of a long remark continues in
// the comments file under the same entity number, sometimes mid-address
func parseSDN(sdn, comments []byte) ([]ofacEntry, error) {
	overflow := map[string]string{}
	if len(comments) > 0 {
		rd := newSDNReader(comments)
		for {
			row, err := rd.Read()
			if err == io.EOF {
				break
			}
			if err != nil || len(row) < 2 {
				continue
			}
			overflow[strings.TrimSpace(row[0])] += row[1]
		}
	}

	var out []ofacEntry
	seen := map[string]bool{}
	rd := newSDNReader(sdn)
	rows := 0
	for {
		row, err := rd.Read()
		if err == io.EOF {
			break
		}
		if err != nil || len(row) < 12 {
			continue
		}
		rows++
		id := strings.TrimSpace(row[0])
		remarks := row[11] + overflow[id]
		if !strings.Contains(remarks, "Digital Currency Address") {
			continue
		}
		name := cleanName(sdnField(row[1]))
		kind := cleanName(sdnField(row[2]))
		program := cleanName(strings.ReplaceAll(sdnField(row[3]), "] [", ", "))
		for _, m := range reOFACAddress.FindAllStringSubmatch(remarks, -1) {
			addr := strings.TrimRight(m[2], ".,")
			if !reListedAddress.MatchString(addr) {
				continue
			}
			key := m[1] + "|" + addr
			if seen[key] {
				continue
			}
			seen[key] = true
			out = append(out, ofacEntry{Address: addr, Asset: m[1], Name: name, Program: program, Kind: kind})
		}
	}
	if rows < sdnMinRows {
		return nil, fmt.Errorf("sanctions export looks truncated: %d rows", rows)
	}
	if len(out) == 0 {
		return nil, errors.New("sanctions export holds no digital currency addresses")
	}
	return out, nil
}

func newSDNReader(data []byte) *csv.Reader {
	rd := csv.NewReader(bytes.NewReader(data))
	rd.FieldsPerRecord = -1
	rd.LazyQuotes = true
	rd.ReuseRecord = true
	return rd
}

// sdnField - the export writes -0- for an empty field
func sdnField(s string) string {
	s = strings.TrimSpace(s)
	if s == "-0-" {
		return ""
	}
	return s
}

// ofacFromMirror - bare address lists, one small file per asset
func ofacFromMirror(ctx context.Context) ([]byte, error) {
	type part struct {
		asset string
		addrs []string
		err   error
	}
	parts := make([]part, len(ofacMirrorAssets))
	sem := make(chan struct{}, 6)
	var wg sync.WaitGroup
	for i, asset := range ofacMirrorAssets {
		wg.Add(1)
		go func(i int, asset string) {
			defer wg.Done()
			defer safe.Recover(func(f error) { parts[i] = part{asset: asset, err: f} })
			sem <- struct{}{}
			defer func() { <-sem }()
			body, err := client.GetBytes(ctx, fmt.Sprintf(ofacMirrorURL, asset),
				netx.WithTimeout(6*time.Second), netx.WithRetries(remoteRetries))
			parts[i] = part{asset: asset, addrs: parseAddressList(body), err: err}
		}(i, asset)
	}
	wg.Wait()

	var entries []ofacEntry
	var firstErr error
	for _, p := range parts {
		if p.err != nil {
			if !netx.NotFound(p.err) && firstErr == nil {
				firstErr = p.err
			}
			continue
		}
		for _, a := range p.addrs {
			entries = append(entries, ofacEntry{Address: a, Asset: p.asset})
		}
	}
	// the two large lists must be there, otherwise the extract is not trustworthy
	if firstErr != nil {
		return nil, firstErr
	}
	if len(parts[0].addrs) == 0 || len(parts[1].addrs) == 0 {
		return nil, errors.New("public extract is incomplete")
	}
	return json.Marshal(ofacSnapshot{Origin: originMirror, Entries: entries})
}

// parseAddressList - one address per line, anything else is ignored
func parseAddressList(body []byte) []string {
	var out []string
	for _, line := range strings.Split(string(body), "\n") {
		a := strings.TrimSpace(line)
		if reListedAddress.MatchString(a) {
			out = append(out, a)
		}
	}
	return out
}

// queryOFAC - sanctions listing for every subject
func queryOFAC(ctx context.Context, q *query) (map[string]*facts, error) {
	if err := ofacData.ensure(ctx); err != nil {
		return nil, err
	}
	out := map[string]*facts{}
	for _, s := range q.subjects {
		hit := ofacLookup(s.canon)
		if hit == nil {
			continue
		}
		f := &facts{listed: true}
		assets := append([]string(nil), hit.assets...)
		sort.Strings(assets)
		detail := "OFAC SDN list"
		if hit.name != "" {
			detail += ": " + hit.name
			if hit.kind != "" {
				detail += " (" + hit.kind + ")"
			}
			if hit.program != "" {
				detail += ", program " + hit.program
			}
			f.name(hit.name, weightSanction, srcOFAC, "entity on the OFAC SDN list")
		}
		detail += ", listed as " + strings.Join(assets, ", ") + " address"
		f.flag(FlagSanctioned, SeverityHigh, srcOFAC, detail)
		f.category(CatSanctioned)
		out[s.canon] = f
	}
	return out, nil
}

func contains(list []string, v string) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}
