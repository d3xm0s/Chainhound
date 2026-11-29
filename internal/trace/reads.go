package trace

import (
	"context"
	"fmt"
	"sort"
	"sync"
	"time"

	"github.com/d3xm0s/chainhound/internal/chains"
	"github.com/d3xm0s/chainhound/internal/fanout"
	"github.com/d3xm0s/chainhound/internal/walk"
)

// One address history arrives in a few seconds for a quiet wallet and takes a
// minute for a busy contract. Read one after another, two hops around an
// ordinary wallet took longer than anyone waits. A trace therefore reads a
// whole hop side by side, gives every read its own deadline, works inside a
// total time budget, and does not walk into shared services at all.

const (
	defaultBudget      = 90 * time.Second
	defaultReadTimeout = 30 * time.Second
)

// Reasons a node was left unexpanded, reported in Hold.NotFollowed
const (
	SharedService = walk.Service  // an attributed service where funds of many users mix
	ReadTimedOut  = walk.Deadline // its history did not arrive within the read deadline
	OutOfBudget   = walk.Budget   // the trace ran out of time before reading it
)

// Pace - how a trace spends its time. Zero values pick the defaults.
type Pace struct {
	Budget      time.Duration  // wall time for the whole trace
	ReadTimeout time.Duration  // longest wait for the history of one address
	Workers     int            // history reads in flight at once, zero lets the networks of the hop decide
	Progress    func(Progress) // optional observer, called before each hop is read

	labels walk.Labeler // public attribution used to recognize shared services
}

// Progress - where a running trace stands
type Progress struct {
	Depth   int // hop about to be read, the starting address is hop 0
	Reading int // history reads started for this hop
	Skipped int // addresses of this hop left unexpanded as shared services
	Read    int // history reads finished before this hop
}

// Hold - set on a node whose outflows were not traced
type Hold struct {
	NotFollowed    string `json:"not_followed,omitempty"`     // one of the reasons above
	NotFollowedWhy string `json:"not_followed_why,omitempty"` // what the decision rests on
}

type target struct{ address, network string }

// entry - what is known about one queued address
type entry struct {
	transfers []chains.Transfer
	coverage  chains.Coverage
	held      string // set when the address was not read
	why       string
	timedOut  bool
}

// reads - history reads of one trace, a hop at a time
type reads struct {
	ctx        context.Context
	cancel     context.CancelFunc
	pace       Pace
	limit      int
	adapterFor func(string) chains.Adapter
	cache      map[target]*entry
	done       int
	unstarted  int
	blind      map[target]bool // addresses public labels could not be asked about
}

func newReads(parent context.Context, pace Pace, limit int, adapterFor func(string) chains.Adapter) *reads {
	if pace.Budget <= 0 {
		pace.Budget = defaultBudget
	}
	if pace.ReadTimeout <= 0 {
		pace.ReadTimeout = defaultReadTimeout
	}
	ctx, cancel := context.WithTimeout(parent, pace.Budget)
	return &reads{ctx: ctx, cancel: cancel, pace: pace, limit: limit, adapterFor: adapterFor,
		cache: map[target]*entry{}, blind: map[target]bool{}}
}

// take - the history of one queued address. The first request of a hop reads
// the rest of the hop side by side, the later ones are answered from memory.
// held is true when the address was deliberately not read.
func (r *reads) take(t target, depth, room int, hop []target) (transfers []chains.Transfer, coverage chains.Coverage, held bool) {
	e := r.cache[t]
	if e == nil {
		r.load(t, depth, room, hop)
		e = r.cache[t]
	}
	if e == nil || e.held != "" {
		return nil, chains.Coverage{}, true
	}
	return e.transfers, e.coverage, false
}

// load - decide which addresses of the hop are read, then read them together
func (r *reads) load(first target, depth, room int, hop []target) {
	batch := []target{first}
	for _, t := range hop {
		if t != first && r.cache[t] == nil {
			batch = append(batch, t)
		}
	}
	if r.ctx.Err() != nil {
		for _, t := range batch {
			r.cache[t] = &entry{held: OutOfBudget}
		}
		r.unstarted += len(batch)
		return
	}

	follow, skipped := batch, 0
	if depth > 0 { // the starting address is the subject: it is read whatever it is
		shared := r.sharedServices(batch)
		follow = make([]target, 0, len(batch))
		for _, t := range batch {
			if why, ok := shared[t]; ok {
				r.cache[t] = &entry{held: SharedService, why: why}
				skipped++
				continue
			}
			follow = append(follow, t)
		}
	}
	if room < len(follow) {
		follow = follow[:max(room, 0)] // the rest stays for the node limit of the caller
	}
	if r.pace.Progress != nil {
		r.pace.Progress(Progress{Depth: depth, Reading: len(follow), Skipped: skipped, Read: r.done})
	}

	type history struct {
		transfers []chains.Transfer
		coverage  chains.Coverage
	}
	jobs := make([]func(context.Context) history, len(follow))
	for i, t := range follow {
		t, adapter := t, r.adapterFor(t.network)
		jobs[i] = func(ctx context.Context) history {
			transfers, coverage, _ := chains.ReadTransfersProgress(ctx, adapter, t.address, r.limit, nil)
			return history{transfers, coverage}
		}
	}
	each := r.pace.ReadTimeout
	if depth == 0 {
		each = 0 // without the history of the subject there is no trace: it may take the whole budget
	}
	workers := r.pace.Workers
	if workers <= 0 {
		networks := make([]string, len(follow))
		for i, t := range follow {
			networks[i] = t.network
		}
		workers = walk.Readers(networks...)
	}
	for i, o := range fanout.Run(r.ctx, workers, each, jobs) {
		t := follow[i]
		switch {
		case o.State == fanout.Done:
			r.cache[t] = &entry{transfers: o.Value.transfers, coverage: o.Value.coverage}
			r.done++
		case o.State == fanout.Failed:
			// the reader broke down on what a source sent: a gap in the data, reported as one
			r.cache[t] = &entry{coverage: unread(t, "trace read", "address history could not be read: "+o.Err.Error())}
			r.done++
		case r.ctx.Err() != nil || o.State == fanout.NotStarted:
			r.cache[t] = &entry{held: OutOfBudget}
			r.unstarted++
		default:
			r.cache[t] = &entry{timedOut: true, coverage: unread(t, "trace read deadline",
				fmt.Sprintf("address history did not arrive within %s and was left out", r.pace.ReadTimeout))}
			r.done++
		}
	}
}

// unread - coverage of a history read that produced nothing
func unread(t target, source, why string) chains.Coverage {
	return chains.Coverage{Attempted: 1, Failed: 1, Failures: []chains.ReadFailure{{
		Address: t.address, Chain: t.network, Source: source, Error: why,
	}}}
}

// sharedServices - addresses of a hop that are attributed services, with the name the decision rests on
func (r *reads) sharedServices(batch []target) map[target]string {
	targets := make([]walk.Target, len(batch))
	for i, t := range batch {
		targets[i] = walk.Target{Address: t.address, Network: t.network}
	}
	found, blind := walk.Services(r.ctx, r.pace.labels, targets)
	for _, t := range blind {
		r.blind[target{t.Address, t.Network}] = true
	}
	shared := make(map[target]string, len(found))
	for t, name := range found {
		shared[target{t.Address, t.Network}] = name
	}
	return shared
}

// finish - release the budget, mark the nodes that were not expanded and say
// how much the time budget left out
func (r *reads) finish(g *Graph, root, rootChain string) {
	r.cancel()
	if e := r.cache[target{root, rootChain}]; e != nil && e.held != "" && g.Nodes[root] == nil {
		g.Nodes[root] = &Node{Address: root, Chain: rootChain} // the subject stays on the graph even unread
	}
	targets := make([]target, 0, len(r.cache))
	expanded := make(map[string]bool)
	for t, e := range r.cache {
		targets = append(targets, t)
		if e.held == "" && !e.timedOut {
			expanded[t.address] = true
		}
	}
	sort.Slice(targets, func(i, j int) bool {
		if targets[i].address != targets[j].address {
			return targets[i].address < targets[j].address
		}
		return targets[i].network < targets[j].network
	})
	for _, t := range targets {
		e := r.cache[t]
		reason, why := e.held, e.why
		if e.timedOut {
			reason, why = ReadTimedOut, fmt.Sprintf("no answer within %s", r.pace.ReadTimeout)
		}
		node := g.Nodes[t.address]
		if reason == "" || node == nil || expanded[t.address] || node.NotFollowed != "" {
			continue
		}
		node.Hold = Hold{NotFollowed: reason, NotFollowedWhy: why}
	}
	if len(r.blind) > 0 {
		// the data is whole, the walk was only wider than it had to be
		g.Coverage.Samples = append(g.Coverage.Samples, chains.ReadLimit{
			Address: root, Chain: rootChain, Source: "trace attribution",
			Detail: fmt.Sprintf("public labels were not available for %d addresses: shared services among them could not be recognized and were followed like wallets", len(r.blind)),
		})
	}
	if r.unstarted > 0 {
		g.Coverage.Limits = append(g.Coverage.Limits, chains.ReadLimit{
			Address: root, Chain: rootChain, Source: "trace time budget",
			Detail: fmt.Sprintf("%d queued address-network history reads were not made within the %s time budget", r.unstarted, r.pace.Budget),
		})
	}
}

// adapters - hands every history read its own adapter while asking the factory
// no more often than a strictly sequential trace would: the instance made to
// learn whether a network is supported is given to the first read of it
type adapters struct {
	build func(string) chains.Adapter
	mu    sync.Mutex
	probe map[string]chains.Adapter // first instance per network, nil when unsupported
	spare map[string]bool           // the probe has not served a read yet
}

func newAdapters(build func(string) chains.Adapter) *adapters {
	return &adapters{build: build, probe: map[string]chains.Adapter{}, spare: map[string]bool{}}
}

// peek - an adapter of the network for a support check only, nil when there is none
func (a *adapters) peek(network string) chains.Adapter {
	a.mu.Lock()
	defer a.mu.Unlock()
	adapter, seen := a.probe[network]
	if !seen {
		adapter = a.build(network)
		a.probe[network] = adapter
		a.spare[network] = adapter != nil
	}
	return adapter
}

// lease - an adapter that belongs to one read alone
func (a *adapters) lease(network string) chains.Adapter {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.spare[network] {
		a.spare[network] = false
		return a.probe[network]
	}
	return a.build(network)
}
