package connection

import (
	"context"
	"fmt"
	"sort"
	"strings"
)

const (
	maxMiddleReads = 12
	maxPaths       = 12
	maxJoinChecks  = 250000
	zeroAddress    = "0x0000000000000000000000000000000000000000"
)

type assetKey struct{ contract, token, kind string }

func identity(e Event) assetKey {
	kind := e.Kind
	if kind == "internal" {
		kind = "native"
	}
	return assetKey{e.AssetID, e.TokenID, kind}
}

func (k assetKey) pathPrefix() string {
	return k.kind + "|" + k.contract + "|" + k.token + "|"
}

// order returns -1 for known order a < b, 1 for a >= b and 0 for ambiguous.
// Ethereum log indices are block-wide. A transaction's top-level value move
// occurs before any successful internal call or log within that transaction.
func order(a, b Event) int {
	compare := func(x, y int64) int {
		if x < y {
			return -1
		}
		return 1
	}
	if a.Block != b.Block {
		return compare(a.Block, b.Block)
	}
	sameTx := a.TxID != "" && a.TxID == b.TxID
	if !sameTx && a.TxIndex >= 0 && b.TxIndex >= 0 && a.TxIndex != b.TxIndex {
		return compare(a.TxIndex, b.TxIndex)
	}
	if a.LogIndex >= 0 && b.LogIndex >= 0 {
		return compare(a.LogIndex, b.LogIndex)
	}
	if sameTx {
		if a.Kind == "native" && b.Kind != "native" {
			return -1
		}
		if b.Kind == "native" {
			return 1
		}
	}
	return 0
}

type peerEvents map[string][]Event

type legs struct {
	first peerEvents // start -> X
	last  peerEvents // Y -> finish
}

type blockRange struct{ lo, hi int64 }

type middleTask struct {
	address string
	blocks  blockRange
	joins   map[assetKey][]*legs
}

type searchState struct {
	ctx       context.Context
	reader    Reader
	options   Options
	result    Result
	gaps      map[string]bool
	witnesses map[string]bool
	tasks     map[string]*middleTask
	checks    int
	stopped   bool
}

func (s *searchState) gap(msg string) {
	if !s.gaps[msg] {
		s.gaps[msg] = true
		s.result.Gaps = append(s.result.Gaps, msg)
	}
}

func (s *searchState) read(address string, blocks blockRange) []Event {
	if s.ctx.Err() != nil {
		s.gap("Search cancelled or deadline reached")
		return nil
	}
	s.result.Checked++
	h := s.reader.History(s.ctx, address, blocks.lo, blocks.hi)
	for _, gap := range h.Gaps {
		if !strings.Contains(gap, address) {
			gap = address + ": " + gap
		}
		s.gap(gap)
	}
	valid := make([]Event, 0, len(h.Events))
	for _, e := range h.Events {
		e.From, e.To = strings.ToLower(e.From), strings.ToLower(e.To)
		if e.Block < blocks.lo || e.Block > blocks.hi || e.From == e.To ||
			e.From == "" || e.To == "" || e.From == zeroAddress || e.To == zeroAddress ||
			(e.From != address && e.To != address) {
			continue
		}
		e.AssetID = strings.ToLower(e.AssetID)
		if e.TxID == "" || e.AssetID == "" || ((e.Kind == "erc721" || e.Kind == "erc1155") && e.TokenID == "") {
			s.gap(address + ": incomplete asset or transaction identifier")
			continue
		}
		valid = append(valid, e)
	}
	return valid
}

func (s *searchState) excluded(peer string) bool {
	if !s.options.ExcludeServices {
		return false
	}
	if label := serviceLabel(peer); label != "" {
		s.result.Excluded[peer] = label
		return true
	}
	return false
}

func (s *searchState) usable() bool {
	s.checks++
	if s.stopped {
		return false
	}
	if s.checks > maxJoinChecks {
		s.gap("Transfer comparison limit reached")
		s.stopped = true
	}
	if s.ctx.Err() != nil {
		s.gap("Search cancelled or deadline reached")
		s.stopped = true
	}
	return !s.stopped
}

// One chain of transaction receipts is enough to demonstrate a given route
// for a given asset. Alternate combinations of the same addresses are omitted.
func (s *searchState) join(first, last []Event, middle *Event) {
	if len(first) == 0 || len(last) == 0 || s.stopped {
		return
	}
	key := identity(first[0]).pathPrefix() + first[0].From + "|" + first[0].To + "|"
	if middle != nil {
		key += middle.To + "|"
	}
	key += last[0].To
	if s.witnesses[key] {
		return
	}
	if middle != nil {
		s.joinMiddle(key, first, *middle, last)
		return
	}

	// The earliest first block and latest last block settle the order unless
	// they coincide. In that one block the transaction or log indices decide.
	f, l := extreme(first, true), extreme(last, false)
	if f.Block < l.Block {
		s.record(key, []Event{f, l})
		return
	}
	if f.Block > l.Block {
		return
	}
	uncertain := false
	for _, a := range first {
		if a.Block != f.Block {
			continue
		}
		for _, b := range last {
			if b.Block != f.Block {
				continue
			}
			if !s.usable() {
				return
			}
			switch order(a, b) {
			case -1:
				s.record(key, []Event{a, b})
				return
			case 0:
				uncertain = true
			}
		}
	}
	if uncertain {
		s.orderGap(f.Block)
	}
}

func (s *searchState) orderGap(block int64) {
	s.gap(fmt.Sprintf("Event order unavailable in block %d", block))
}

func extreme(events []Event, earliest bool) Event {
	best := events[0]
	for _, e := range events[1:] {
		if (earliest && e.Block < best.Block) || (!earliest && e.Block > best.Block) {
			best = e
		}
	}
	return best
}

// Find a witness on each side of a middle transfer independently. Only
// unresolved same-block order needs a pairwise check for contradictions.
func (s *searchState) joinMiddle(key string, first []Event, m Event, last []Event) {
	side := func(events []Event, before bool) (known *Event, uncertain bool) {
		for i := range events {
			e := &events[i]
			if !s.usable() {
				return
			}
			d := order(*e, m)
			if !before {
				d = order(m, *e)
			}
			if d < 0 {
				return e, uncertain
			}
			uncertain = uncertain || d == 0
		}
		return
	}
	f, maybeFirst := side(first, true)
	if (f == nil && !maybeFirst) || s.stopped {
		return
	}
	l, maybeLast := side(last, false)
	if f != nil && l != nil {
		s.record(key, []Event{*f, m, *l})
		return
	}
	if (l == nil && !maybeLast) || s.stopped {
		return
	}
	for _, a := range first {
		if order(a, m) > 0 {
			continue
		}
		for _, b := range last {
			if !s.usable() {
				return
			}
			if order(m, b) <= 0 && order(a, b) <= 0 {
				s.orderGap(m.Block)
				return
			}
		}
	}
}

func (s *searchState) record(key string, path []Event) {
	if s.witnesses[key] || s.stopped {
		return
	}
	if len(s.result.Paths) == maxPaths {
		s.gap("Distinct path limit reached")
		s.stopped = true
		return
	}
	s.witnesses[key] = true
	s.result.Paths = append(s.result.Paths, path)
}

func (s *searchState) direction(src, dst string, outgoing, incoming []Event) {
	grouped := map[assetKey]*legs{}
	add := func(peer string, e Event, first bool) {
		if s.excluded(peer) {
			return
		}
		key := identity(e)
		g := grouped[key]
		if g == nil {
			g = &legs{first: peerEvents{}, last: peerEvents{}}
			grouped[key] = g
		}
		if first {
			g.first[peer] = append(g.first[peer], e)
		} else {
			g.last[peer] = append(g.last[peer], e)
		}
	}
	// Read direct evidence from either end, including partial histories.
	for _, batch := range [][]Event{outgoing, incoming} {
		for _, e := range batch {
			if e.From == src && e.To == dst {
				s.record("direct|"+identity(e).pathPrefix()+src+"|"+dst, []Event{e})
			}
		}
	}
	if s.options.MaxIntermediaries == 0 || s.stopped {
		return
	}
	for _, e := range outgoing {
		if e.From == src && e.To != dst {
			add(e.To, e, true)
		}
	}
	for _, e := range incoming {
		if e.To == dst && e.From != src {
			add(e.From, e, false)
		}
	}
	keys := make([]assetKey, 0, len(grouped))
	for k, g := range grouped {
		if len(g.first) != 0 && len(g.last) != 0 {
			keys = append(keys, k)
		}
	}
	sort.Slice(keys, func(i, j int) bool {
		if keys[i].contract != keys[j].contract {
			return keys[i].contract < keys[j].contract
		}
		if keys[i].token != keys[j].token {
			return keys[i].token < keys[j].token
		}
		return keys[i].kind < keys[j].kind
	})
	for _, k := range keys {
		g := grouped[k]
		for _, x := range sortedKeys(g.first) {
			s.join(g.first[x], g.last[x], nil)
		}
		if s.options.MaxIntermediaries != 2 || s.stopped {
			continue
		}
		left := candidates(g.first, g.last, true)
		right := candidates(g.last, g.first, false)
		side := right
		if len(left) < len(right) {
			side = left
		}
		for addr, r := range side {
			task := s.tasks[addr]
			if task == nil {
				task = &middleTask{address: addr, blocks: r, joins: map[assetKey][]*legs{}}
				s.tasks[addr] = task
			}
			task.blocks.lo = min(task.blocks.lo, r.lo)
			task.blocks.hi = max(task.blocks.hi, r.hi)
			task.joins[k] = append(task.joins[k], g)
		}
	}
}

func sortedKeys[T any](data map[string]T) []string {
	keys := make([]string, 0, len(data))
	for k := range data {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// Constrain middle reads to block intervals compatible with both endpoints
// and four different addresses. Retain the two most extreme opposite peers
// so ignoring the current peer still leaves the best possible opposite end.
func candidates(peers, opposite peerEvents, left bool) map[string]blockRange {
	type bound struct {
		peer  string
		block int64
	}
	var best, second bound
	better := func(n int64, b bound) bool {
		return b.peer == "" || (left && n > b.block) || (!left && n < b.block)
	}
	for p, events := range opposite {
		b := bound{p, extreme(events, !left).Block}
		if better(b.block, best) {
			second, best = best, b
		} else if better(b.block, second) {
			second = b
		}
	}
	result := make(map[string]blockRange)
	for p, events := range peers {
		b := best
		if b.peer == p {
			b = second
		}
		if b.peer == "" {
			continue
		}
		lo, hi := extreme(events, left).Block, b.block
		if !left {
			lo, hi = hi, lo
		}
		if lo <= hi {
			result[p] = blockRange{lo, hi}
		}
	}
	return result
}

// Search looks for direct transfers and chronological paths in both directions.
// Endpoint histories come from a single block range. Intermediate reads are
// limited to times, addresses and assets that can connect both ends.
func Search(ctx context.Context, reader Reader, a, b string, o Options) Result {
	s := &searchState{ctx: ctx, reader: reader, options: o,
		result: Result{FromBlock: o.FromBlock, ToBlock: o.ToBlock, Excluded: map[string]string{}, Paths: [][]Event{}, Gaps: []string{}},
		gaps:   map[string]bool{}, witnesses: map[string]bool{}, tasks: map[string]*middleTask{}}
	a, b = strings.ToLower(a), strings.ToLower(b)
	if a == b || o.MaxIntermediaries < 0 || o.MaxIntermediaries > 2 || o.FromBlock < 0 || o.ToBlock < o.FromBlock {
		s.gap("Invalid search range, depth or endpoints")
	} else {
		r := blockRange{o.FromBlock, o.ToBlock}
		left, right := s.read(a, r), s.read(b, r)
		s.direction(a, b, left, right)
		s.direction(b, a, right, left)
		s.scanMiddle()
	}
	if ctx.Err() != nil {
		s.gap("Search cancelled or deadline reached")
	}
	s.result.Complete = len(s.result.Gaps) == 0
	switch {
	case len(s.result.Paths) > 0:
		s.result.Status = "found"
	case s.result.Complete:
		s.result.Status = "not_found"
	default:
		s.result.Status = "incomplete"
	}
	return s.result
}

func (s *searchState) scanMiddle() {
	for i, p := range sortedKeys(s.tasks) {
		if s.stopped {
			break
		}
		if i >= maxMiddleReads {
			s.gap("Intermediate address limit reached")
			break
		}
		if s.ctx.Err() != nil {
			s.gap("Search cancelled or deadline reached")
			break
		}
		task := s.tasks[p]
		for _, m := range s.read(p, task.blocks) {
			for _, g := range task.joins[identity(m)] {
				if m.From != m.To {
					s.join(g.first[m.From], g.last[m.To], &m)
				}
			}
		}
	}
}
