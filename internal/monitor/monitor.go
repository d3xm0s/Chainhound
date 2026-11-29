// Package monitor keeps a watchlist of addresses under observation, polls
// them in the background and turns every new movement into an alert: stored
// on disk, streamed to the interface and pushed to Telegram, Discord or a
// webhook. The watchlist survives restarts and never alerts twice on one
// transfer.
package monitor

import (
	"context"
	"crypto/sha1"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/d3xm0s/chainhound/internal/chainreg"
	"github.com/d3xm0s/chainhound/internal/chains"
	"github.com/d3xm0s/chainhound/internal/safe"
	"github.com/d3xm0s/chainhound/internal/store"
)

// Direction filters
const (
	DirAny = "any"
	DirIn  = "in"
	DirOut = "out"
)

const (
	defaultInterval = 60 * time.Second
	minInterval     = 20 * time.Second
	maxSeen         = 600  // transfer keys remembered per watch
	maxAlerts       = 2000 // alerts kept in memory
	fetchLimit      = 30
	pollWorkers     = 3
	maxWatches      = 200
)

// Watch - one address under observation
type Watch struct {
	ID        string  `json:"id"`
	Address   string  `json:"address"`
	Chain     string  `json:"chain"`      // address family as detected: evm, bitcoin, solana, ...
	Label     string  `json:"label"`      // investigator's name for the address
	Direction string  `json:"direction"`  // any, in, out
	MinAmount float64 `json:"min_amount"` // movements below this size are ignored
	Interval  int     `json:"interval"`   // seconds between polls
	Paused    bool    `json:"paused"`
	Created   int64   `json:"created"`

	LastCheck  int64    `json:"last_check"`            // unix seconds of the last completed poll
	LastError  string   `json:"last_error,omitempty"`  // failure of the last poll, empty when it succeeded
	LastGap    string   `json:"last_gap,omitempty"`    // sources the last poll could not read: movements there may be missed
	BaselineAt int64    `json:"baseline_at,omitempty"` // first successful poll, or creation time for older watches
	Primed     bool     `json:"primed"`                // baseline taken, history before it never alerts
	Alerts     int      `json:"alerts"`                // alerts raised so far
	Seen       []string `json:"seen,omitempty"`        // keys of transfers already processed
}

// Alert - one detected movement
type Alert struct {
	ID                   string  `json:"id"` // sortable, later alerts compare greater
	Time                 int64   `json:"time"`
	WatchID              string  `json:"watch_id"`
	Address              string  `json:"address"`
	Label                string  `json:"label,omitempty"`
	Chain                string  `json:"chain"` // network the transfer happened on
	ChainName            string  `json:"chain_name"`
	Direction            string  `json:"direction"` // in or out, relative to the watched address
	Counterparty         string  `json:"counterparty"`
	CounterpartyLabel    string  `json:"counterparty_label,omitempty"`
	CounterpartyCategory string  `json:"counterparty_category,omitempty"`
	Amount               float64 `json:"amount"`
	Asset                string  `json:"asset"`
	TxID                 string  `json:"tx_id"`
	EventID              string  `json:"event_id,omitempty"`
	TxTime               int64   `json:"tx_time,omitempty"`
	TxURL                string  `json:"tx_url,omitempty"`
}

// Fetcher - source of recent transfers for an address
type Fetcher func(ctx context.Context, chain, address string, limit int) ([]chains.Transfer, error)

// Labeler - attribution lookup for a counterparty, empty strings when unknown
type Labeler func(chain, address string) (name, category string)

// Options - wiring of a Service, zero values pick the production defaults
type Options struct {
	Dir     string  // data directory, empty keeps everything in memory
	Fetch   Fetcher // defaults to the chain adapters
	Label   Labeler // defaults to no attribution
	Now     func() time.Time
	Deliver func(ctx context.Context, cfg Channels, a Alert) []DeliveryError
}

// Service - watchlist, poller and alert log
type Service struct {
	mu                sync.Mutex
	watches           map[string]*Watch
	alerts            []Alert
	lastMs            int64 // millisecond part of the newest alert id
	lastSeq           int   // sequence part of the newest alert id
	subs              map[chan Alert]struct{}
	notify            Channels
	lastDeliveryError map[string]string
	lastDeliveryOK    map[string]int64
	busy              map[string]*Watch

	dir     string
	fetch   Fetcher
	label   Labeler
	now     func() time.Time
	deliver func(ctx context.Context, cfg Channels, a Alert) []DeliveryError
}

type watchFile struct {
	Version int      `json:"version"`
	Watches []*Watch `json:"watches"`
}

// ErrNotFound - no watch with the requested id
var ErrNotFound = errors.New("watch not found")

// ErrPolling reports a check already running for this watch.
var ErrPolling = errors.New("watch check already in progress")

// Open - load the watchlist, the alert log and notification settings
func Open(o Options) (*Service, error) {
	s := &Service{
		watches:           map[string]*Watch{},
		lastDeliveryError: make(map[string]string),
		lastDeliveryOK:    make(map[string]int64),
		subs:              map[chan Alert]struct{}{},
		busy:              map[string]*Watch{},
		fetch:             o.Fetch,
		label:             o.Label,
		now:               o.Now,
		deliver:           o.Deliver,
	}
	if s.fetch == nil {
		s.fetch = adapterFetch
	}
	if s.label == nil {
		s.label = func(string, string) (string, string) { return "", "" }
	}
	if s.now == nil {
		s.now = time.Now
	}
	if s.deliver == nil {
		s.deliver = Deliver
	}
	if o.Dir == "" {
		return s, nil
	}
	dir, err := store.Sub(o.Dir, "monitor")
	if err != nil {
		return nil, err
	}
	s.dir = dir

	var wf watchFile
	if _, err := store.ReadJSON(s.path("watchlist.json"), &wf); err != nil {
		return nil, err
	}
	for _, w := range wf.Watches {
		if w != nil && w.ID != "" && w.Address != "" {
			if w.Primed && w.BaselineAt == 0 {
				w.BaselineAt = w.Created
			}
			s.watches[w.ID] = w
		}
	}
	if _, err := store.ReadJSON(s.path("notify.json"), &s.notify); err != nil {
		return nil, err
	}
	if err := s.loadAlerts(); err != nil {
		return nil, err
	}
	return s, nil
}

func (s *Service) path(name string) string { return filepath.Join(s.dir, name) }

// Partial - a fetch that produced transfers while some history sources did not
// answer. The transfers are processed as usual; the watch then says where it
// was blind, because silence from an unread source is not the same as no movement.
type Partial struct {
	Transfers []chains.Transfer
	Detail    string
}

func (p *Partial) Error() string { return p.Detail }

// adapterFetch - production fetcher over the chain adapters
func adapterFetch(_ context.Context, chain, address string, limit int) ([]chains.Transfer, error) {
	adapter := chains.AdapterFor(chain)
	if adapter == nil {
		return nil, fmt.Errorf("no adapter for chain %q", chain)
	}
	transfers, coverage := chains.ReadTransfers(adapter, address, limit)
	gaps, blind := unread(coverage)
	switch {
	case blind == 0:
		return transfers, nil
	case coverage.Succeeded == 0:
		return nil, fmt.Errorf("no history source answered (%s)", strings.Join(gaps, ", "))
	}
	return nil, &Partial{
		Transfers: transfers,
		Detail:    fmt.Sprintf("%d of %d history reads failed (%s)", blind, coverage.Attempted, strings.Join(gaps, ", ")),
	}
}

// unread - the reads of a poll that failed and were not recovered by a fallback.
// Limits on how deep old history goes are not counted: a watcher looks forward.
func unread(c chains.Coverage) (names []string, count int) {
	seen := map[string]bool{}
	for _, f := range c.Failures {
		if f.Recovered {
			continue
		}
		count++
		name := strings.TrimSpace(f.Chain + " " + f.Source)
		if name != "" && !seen[name] && len(names) < 4 {
			seen[name] = true
			names = append(names, name)
		}
	}
	if extra := c.Failed - len(c.Failures); extra > 0 {
		count += extra
	}
	if count > 0 && len(names) == 0 {
		names = append(names, "source not named")
	}
	return names, count
}

// WatchID - stable identifier of an address on the watchlist
func WatchID(chain, address string) string {
	sum := sha1.Sum([]byte(chain + "|" + chains.CanonicalAddress(address)))
	return hex.EncodeToString(sum[:6])
}

// canonical - comparison form: lowercase for hex addresses, untouched otherwise
func canonical(addr string) string {
	if strings.HasPrefix(addr, "0x") || strings.HasPrefix(addr, "0X") {
		return strings.ToLower(addr)
	}
	return addr
}

// checkThresholds - a negative amount or interval is a mistake of the caller.
// Replacing it quietly would leave a watch that alerts on something else than
// the investigator asked for.
func checkThresholds(minAmount float64, interval int) error {
	if minAmount < 0 || math.IsNaN(minAmount) || math.IsInf(minAmount, 0) {
		return errors.New("minimum amount must be a finite nonnegative number")
	}
	if interval < 0 {
		return errors.New("interval must not be negative")
	}
	return nil
}

// Add - put an address on the watchlist; adding it again updates its settings
func (s *Service) Add(address, label, direction string, minAmount float64, interval int) (Watch, error) {
	address = strings.TrimSpace(address)
	normalized := chains.UserAddress(address)
	chain := chains.Detect(normalized)
	if chain == "" {
		return Watch{}, fmt.Errorf("unrecognized address format")
	}
	if chains.Detect(address) == "" {
		address = normalized
	}
	if chains.AdapterFor(chain) == nil {
		return Watch{}, fmt.Errorf("monitoring is not available for %s", chain)
	}
	direction, err := normDirection(direction)
	if err != nil {
		return Watch{}, err
	}
	if err := checkThresholds(minAmount, interval); err != nil {
		return Watch{}, err
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	id := WatchID(chain, address)
	w, ok := s.watches[id]
	if !ok && (chain == "ton" || chain == "bitcoin-cash") {
		// Older watchlists hashed the spelling supplied by the user.
		target := chains.CanonicalAddress(address)
		for _, existing := range s.watches {
			if existing.Chain == chain && chains.CanonicalAddress(existing.Address) == target {
				id, w, ok = existing.ID, existing, true
				break
			}
		}
	}
	if !ok {
		if len(s.watches) >= maxWatches {
			return Watch{}, fmt.Errorf("watchlist is full (%d addresses)", maxWatches)
		}
		w = &Watch{ID: id, Address: address, Chain: chain, Created: s.now().Unix()}
		s.watches[id] = w
	}
	previous := *w
	w.Label = cleanLabel(label)
	w.Direction = direction
	w.MinAmount = minAmount
	w.Interval = normInterval(interval)
	if err := s.saveLocked(); err != nil {
		if ok {
			*w = previous
		} else {
			delete(s.watches, id)
		}
		return Watch{}, err
	}
	return w.public(), nil
}

// Patch - partial update of a watch, nil fields stay as they are
type Patch struct {
	Label     *string  `json:"label"`
	Direction *string  `json:"direction"`
	MinAmount *float64 `json:"min_amount"`
	Interval  *int     `json:"interval"`
	Paused    *bool    `json:"paused"`
}

// Update - apply a patch to one watch
func (s *Service) Update(id string, p Patch) (Watch, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	w, ok := s.watches[id]
	if !ok {
		return Watch{}, ErrNotFound
	}
	// everything is checked before anything is changed: a rejected patch leaves the watch as it was
	amount, interval := 0.0, 0
	if p.MinAmount != nil {
		amount = *p.MinAmount
	}
	if p.Interval != nil {
		interval = *p.Interval
	}
	if err := checkThresholds(amount, interval); err != nil {
		return Watch{}, err
	}
	previous := *w
	if p.Direction != nil {
		d, err := normDirection(*p.Direction)
		if err != nil {
			return Watch{}, err
		}
		w.Direction = d
	}
	if p.Label != nil {
		w.Label = cleanLabel(*p.Label)
	}
	if p.MinAmount != nil {
		w.MinAmount = *p.MinAmount
	}
	if p.Interval != nil {
		w.Interval = normInterval(*p.Interval)
	}
	if p.Paused != nil {
		w.Paused = *p.Paused
	}
	if err := s.saveLocked(); err != nil {
		*w = previous
		return Watch{}, err
	}
	return w.public(), nil
}

// Remove - take an address off the watchlist
func (s *Service) Remove(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	w, ok := s.watches[id]
	if !ok {
		return ErrNotFound
	}
	delete(s.watches, id)
	if err := s.saveLocked(); err != nil {
		s.watches[id] = w
		return err
	}
	return nil
}

// List - the watchlist, newest entries first
func (s *Service) List() []Watch {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]Watch, 0, len(s.watches))
	for _, w := range s.watches {
		out = append(out, w.public())
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Created != out[j].Created {
			return out[i].Created > out[j].Created
		}
		return out[i].ID < out[j].ID
	})
	return out
}

// public - copy without the internal dedupe state
func (w *Watch) public() Watch {
	c := *w
	c.Seen = nil
	return c
}

func normDirection(d string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(d)) {
	case "", DirAny:
		return DirAny, nil
	case DirIn:
		return DirIn, nil
	case DirOut:
		return DirOut, nil
	}
	return "", fmt.Errorf("direction must be any, in or out")
}

func normInterval(seconds int) int {
	if seconds <= 0 {
		return int(defaultInterval / time.Second)
	}
	if d := time.Duration(seconds) * time.Second; d < minInterval {
		return int(minInterval / time.Second)
	}
	if seconds > 86400 {
		return 86400
	}
	return seconds
}

// cleanLabel - investigator text is stored plain: no control characters, bounded length
func cleanLabel(s string) string {
	s = strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return ' '
		}
		return r
	}, s)
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > 80 {
		s = string(r[:80])
	}
	return s
}

// saveLocked - persist the watchlist, the caller holds the lock
func (s *Service) saveLocked() error {
	if s.dir == "" {
		return nil
	}
	wf := watchFile{Version: 1, Watches: make([]*Watch, 0, len(s.watches))}
	for _, w := range s.watches {
		wf.Watches = append(wf.Watches, w)
	}
	sort.Slice(wf.Watches, func(i, j int) bool { return wf.Watches[i].ID < wf.Watches[j].ID })
	return store.WriteJSON(s.path("watchlist.json"), wf)
}

// Run - poll loop, returns when the context is cancelled
func (s *Service) Run(ctx context.Context) {
	sem := make(chan struct{}, pollWorkers)
	tick := time.NewTicker(3 * time.Second)
	defer tick.Stop()
	for {
		for _, id := range s.due() {
			id := id
			select {
			case sem <- struct{}{}:
			case <-ctx.Done():
				return
			}
			go func() {
				defer safe.Recover(nil)
				defer func() { <-sem }()
				s.Poll(ctx, id)
			}()
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

// due - watches whose interval has elapsed and that are not being polled now
func (s *Service) due() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now().Unix()
	var ids []string
	for id, w := range s.watches {
		if w.Paused || s.busy[id] == w {
			continue
		}
		if now-w.LastCheck >= int64(w.Interval) {
			ids = append(ids, id)
		}
	}
	sort.Strings(ids)
	return ids
}

// Poll - check one watch now and return the alerts it raised
func (s *Service) Poll(ctx context.Context, id string) []Alert {
	alerts, _ := s.PollNow(ctx, id)
	return alerts
}

// PollNow checks a single watch and distinguishes an unavailable watch from an empty result.
func (s *Service) PollNow(ctx context.Context, id string) ([]Alert, error) {
	s.mu.Lock()
	w, ok := s.watches[id]
	if !ok {
		s.mu.Unlock()
		return nil, ErrNotFound
	}
	if s.busy[id] == w {
		s.mu.Unlock()
		return nil, ErrPolling
	}
	s.busy[id] = w
	snapshot := *w
	s.mu.Unlock()

	// a reader that breaks down on what a source sent must not leave the watch
	// marked as busy forever: the fault is one failed check like any other
	var transfers []chains.Transfer
	err := safe.Call(func() (err error) {
		transfers, err = s.fetch(ctx, snapshot.Chain, snapshot.Address, fetchLimit)
		return err
	})
	gap := ""
	var partial *Partial
	if errors.As(err, &partial) {
		transfers, gap, err = partial.Transfers, shortErr(partial), nil
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if s.busy[id] == w {
		delete(s.busy, id)
	}
	if s.watches[id] != w {
		return nil, ErrNotFound
	}
	w.LastCheck = s.now().Unix()
	if err != nil {
		w.LastError = shortErr(err)
		w.LastGap = ""
		_ = s.saveLocked()
		return nil, nil
	}
	w.LastError = ""
	w.LastGap = gap
	if !w.Primed {
		w.BaselineAt = w.LastCheck
	}

	seen := make(map[string]bool, len(w.Seen))
	for _, k := range w.Seen {
		seen[k] = true
	}
	// oldest first, so alerts come out in the order things happened
	sort.SliceStable(transfers, func(i, j int) bool { return transfers[i].Timestamp < transfers[j].Timestamp })

	var raised []Alert
	migrated := make(map[string]bool)
	for _, t := range transfers {
		// A recovered source may return older history absent from the first read.
		// EVM needs a block timestamp. Other adapters can report undated movements.
		if w.Primed && t.Timestamp < w.BaselineAt && (t.Timestamp != 0 || w.Chain == "evm") {
			continue
		}
		key := transferKey(t)
		if seen[key] {
			continue
		}
		seen[key] = true
		w.Seen = append(w.Seen, key)
		if t.EventID != "" {
			if old := legacyTransferKey(t); old != key && seen[old] {
				migrated[old] = true
				continue
			}
		}
		if !w.Primed {
			continue // first poll only records the baseline
		}
		a, ok := s.alertFor(w, t)
		if !ok {
			continue
		}
		raised = append(raised, a)
	}
	if len(migrated) > 0 {
		w.Seen = slices.DeleteFunc(w.Seen, func(key string) bool { return migrated[key] })
	}
	if len(w.Seen) > maxSeen {
		w.Seen = append([]string(nil), w.Seen[len(w.Seen)-maxSeen:]...)
	}
	w.Primed = true
	w.Alerts += len(raised)
	_ = s.saveLocked()

	for _, a := range raised {
		s.publishLocked(ctx, a)
	}
	return raised, nil
}

// alertFor - build an alert when the transfer passes the watch filters
func (s *Service) alertFor(w *Watch, t chains.Transfer) (Alert, bool) {
	self := chains.CanonicalAddress(w.Address)
	from, to := chains.CanonicalAddress(t.From), chains.CanonicalAddress(t.To)
	var dir, cp string
	switch {
	case from == self && to == self:
		return Alert{}, false
	case from == self:
		dir, cp = DirOut, t.To
	case to == self:
		dir, cp = DirIn, t.From
	default:
		return Alert{}, false
	}
	if w.Direction != DirAny && w.Direction != dir {
		return Alert{}, false
	}
	if t.Amount <= 0 || t.Amount < w.MinAmount {
		return Alert{}, false
	}
	name, category := s.label(t.Chain, cp)
	now := s.now()
	return Alert{
		ID:                   s.nextIDLocked(now),
		Time:                 now.Unix(),
		WatchID:              w.ID,
		Address:              w.Address,
		Label:                w.Label,
		Chain:                t.Chain,
		ChainName:            chainreg.Name(t.Chain),
		Direction:            dir,
		Counterparty:         cp,
		CounterpartyLabel:    name,
		CounterpartyCategory: category,
		Amount:               t.Amount,
		Asset:                t.Asset,
		TxID:                 t.TxID,
		EventID:              t.EventID,
		TxTime:               t.Timestamp,
		TxURL:                chainreg.TxURL(t.Chain, t.TxID),
	}, true
}

// nextIDLocked - alert ids sort in creation order, across restarts and clock steps
func (s *Service) nextIDLocked(now time.Time) string {
	ms := now.UnixMilli()
	if ms > s.lastMs {
		s.lastMs, s.lastSeq = ms, 0
	} else {
		s.lastSeq++
	}
	return fmt.Sprintf("%013d-%06d", s.lastMs, s.lastSeq)
}

// transferKey - identity of one movement; a transaction can carry several
func transferKey(t chains.Transfer) string {
	if t.EventID != "" && t.TxID != "" {
		return strings.Join([]string{t.Chain, t.TxID, t.EventID}, "|")
	}
	return legacyTransferKey(t)
}

func legacyTransferKey(t chains.Transfer) string {
	if t.Chain == "ethereum" && strings.HasPrefix(t.EventID, "trace:") {
		return strings.Join([]string{t.Chain, t.TxID, t.EventID}, "|")
	}
	return strings.Join([]string{
		t.TxID, canonical(t.From), canonical(t.To), t.Asset, fmt.Sprintf("%.10g", t.Amount),
	}, "|")
}

func shortErr(err error) string {
	msg := err.Error()
	if len(msg) > 200 {
		msg = msg[:200] + "..."
	}
	return msg
}
