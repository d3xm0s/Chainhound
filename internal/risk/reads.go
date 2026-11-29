package risk

import (
	"context"
	"fmt"
	"time"

	"github.com/d3xm0s/chainhound/internal/chains"
	"github.com/d3xm0s/chainhound/internal/fanout"
	"github.com/d3xm0s/chainhound/internal/safe"
	"github.com/d3xm0s/chainhound/internal/walk"
)

// The walk back through funding sources reads one history per source, and a
// busy source answers in a minute. Read one after another, two hops around an
// ordinary wallet did not finish. The sources of a hop are therefore read side
// by side, every read has its own deadline and the walk works inside a total
// time budget. Attributed shared services are set aside: who funded an exchange
// or a pool says nothing about the subject, and following them turns the money
// of strangers into exposure of the subject.

const (
	defaultBudget      = 90 * time.Second
	defaultReadTimeout = 30 * time.Second
	sampleSize         = 60 // transfers examined per history read
)

// Pace - how the walk spends its time. Zero values pick the defaults.
type Pace struct {
	Budget      time.Duration // wall time for the whole walk
	ReadTimeout time.Duration // longest wait for one history read of a funding source
	Workers     int           // sources read at once, zero lets the networks of the hop decide
	OnHop       func(Hop)     // optional observer, called before each hop is read

	labels walk.Labeler // public attribution used to recognize shared services
}

// Hop - what one hop of the walk is about to do
type Hop struct {
	Number   int // 1 is the subject, 2 its funding sources, and so on
	Sources  int // sources whose history is read
	SetAside int // attributed shared services left unexamined
}

// Held - a funding source whose own funders were not examined
type Held struct {
	Address string `json:"address"`
	Chain   string `json:"chain"`
	Hop     int    `json:"hop"`
	Reason  string `json:"reason"`        // walk.Service, walk.Deadline or walk.Budget
	Why     string `json:"why,omitempty"` // what the decision rests on
}

// incoming - a history source that lists what entered an address in one asset before a moment
type incoming interface {
	IncomingTransfers(ctx context.Context, address, asset string, before int64, limit int) ([]chains.Transfer, chains.Coverage)
}

// scope - one history read. The zero asset and moment mean the broad recent
// sample of the source, anything else what entered it in that asset before then.
type scope struct {
	walk.Target
	asset  string
	before int64
}

// request - a scope and the adapter that reads it
type request struct {
	scope
	scoped  bool
	adapter chains.Adapter
}

func (q request) read(ctx context.Context) ([]chains.Transfer, chains.Coverage) {
	if q.scoped {
		return q.adapter.(incoming).IncomingTransfers(ctx, q.Address, q.asset, q.before, sampleSize)
	}
	rows, coverage, _ := chains.ReadTransfersProgress(ctx, q.adapter, q.Address, sampleSize, nil)
	return rows, coverage
}

// answer - what one history read produced
type answer struct {
	transfers []chains.Transfer
	coverage  chains.Coverage
	held      string // walk.Deadline when the read was abandoned, walk.Budget when it was never made
	why       string
}

// reads - the history reads of one walk, a hop at a time
type reads struct {
	ctx    context.Context // ends with the time budget or with the caller
	cancel context.CancelFunc
	pace   Pace
	notify func(Progress) error
	cache  map[scope]*answer
	done   int // scopes fully read
	failed int // scopes with an unrecovered gap
	total  int // unique scopes scheduled so far
	unread int // reads the time budget left out
	held   []Held
	listed map[Held]bool
	blind  map[walk.Target]bool // sources public labels could not be asked about
}

func newReads(ctx context.Context, pace Pace, notify func(Progress) error) *reads {
	if pace.Budget <= 0 {
		pace.Budget = defaultBudget
	}
	if pace.ReadTimeout <= 0 {
		pace.ReadTimeout = defaultReadTimeout
	}
	budget, cancel := context.WithTimeout(ctx, pace.Budget)
	return &reads{ctx: budget, cancel: cancel, pace: pace, notify: notify,
		cache: map[scope]*answer{}, listed: map[Held]bool{}, blind: map[walk.Target]bool{}}
}

// begin - prepare a hop: set the attributed shared services among its sources
// aside and read the histories of the others side by side. Only as many new
// sources are started as room allows, the source limit of the walk; counted
// tells which sources that limit has already paid for. The sources set aside
// are returned and must not be asked for.
func (r *reads) begin(hop int, batch []request, room int, counted func(walk.Target) bool) (map[walk.Target]bool, error) {
	aside := map[walk.Target]bool{}
	if hop > 1 { // the subject is read whatever it is
		targets := make([]walk.Target, len(batch))
		for i, q := range batch {
			targets[i] = q.Target
		}
		if r.notify != nil && r.pace.labels != nil && len(targets) > 0 {
			if err := r.notify(Progress{Stage: "attribution", Hop: hop, Completed: r.done, Failed: r.failed, Total: r.total}); err != nil {
				return nil, err
			}
		}
		shared, blind := walk.Services(r.ctx, r.pace.labels, targets)
		for _, target := range blind {
			r.blind[target] = true
		}
		for _, target := range targets { // in queue order, so the report reads the same on every run
			if name, service := shared[target]; service && !aside[target] {
				aside[target] = true
				r.hold(target, hop, walk.Service, name)
			}
		}
	}
	fresh := map[walk.Target]bool{}
	sources := map[walk.Target]bool{}
	var plan []request
	for _, q := range batch {
		if aside[q.Target] {
			continue
		}
		if !counted(q.Target) && !fresh[q.Target] {
			if room <= 0 {
				break // the walk reports its source limit when it gets here
			}
			fresh[q.Target] = true
			room--
		}
		sources[q.Target] = true
		plan = append(plan, q)
	}
	if r.pace.OnHop != nil {
		r.pace.OnHop(Hop{Number: hop, Sources: len(sources), SetAside: len(aside)})
	}
	return aside, r.load(hop, plan)
}

// take - the answer to one history read: from the hop read ahead, or made now
func (r *reads) take(hop int, q request) (*answer, error) {
	if a := r.cache[q.scope]; a != nil {
		return a, nil
	}
	if err := r.load(hop, []request{q}); err != nil {
		return nil, err
	}
	return r.cache[q.scope], nil
}

// load - make the reads not made yet. Every source is one job: its scopes are
// read one after another in the order they were asked, different sources side
// by side. The observer is told about a source right before its reads begin,
// and an error from it ends the walk before they do.
func (r *reads) load(hop int, batch []request) error {
	var groups [][]request
	position := map[walk.Target]int{}
	planned := map[scope]bool{}
	for _, q := range batch {
		if r.cache[q.scope] != nil || planned[q.scope] {
			continue
		}
		planned[q.scope] = true
		i, known := position[q.Target]
		if !known {
			i = len(groups)
			position[q.Target] = i
			groups = append(groups, nil)
		}
		groups[i] = append(groups[i], q)
	}
	if len(groups) == 0 {
		return nil
	}

	each := r.pace.ReadTimeout
	if hop == 1 {
		each = 0 // without the history of the subject there is no report: it may take the whole budget
	}
	workers := r.pace.Workers
	if workers <= 0 {
		networks := make([]string, len(groups))
		for i, group := range groups {
			networks[i] = group[0].Network
		}
		workers = walk.Readers(networks...)
	}
	r.total += len(planned)
	notify := func(stage string, q request) error {
		if r.notify == nil {
			return nil
		}
		return r.notify(Progress{Stage: stage, Hop: hop, Network: q.Network, Address: q.Address,
			Completed: r.done, Failed: r.failed, Total: r.total})
	}

	// The scheduler alone updates counters and writes to the progress stream.
	// Each worker returns once per group, even when the client disconnects.
	type result struct {
		index   int
		answers []answer
	}
	results := make(chan result, len(groups))
	outcomes := make([][]answer, len(groups))
	next, active := 0, 0
	for {
		for next < len(groups) && active < workers && r.ctx.Err() == nil {
			group := groups[next]
			if err := notify("reading", group[0]); err != nil {
				r.cancel()
				return err
			}
			go func(index int, group []request) {
				defer safe.Recover(func(err error) {
					answers := make([]answer, len(group))
					for i, q := range group {
						answers[i].coverage = unread(q, "risk read", "address history could not be read: "+err.Error())
					}
					results <- result{index, answers}
				})
				results <- result{index, readSource(r.ctx, group, each)}
			}(next, group)
			next++
			active++
		}
		if active == 0 {
			break
		}
		result := <-results
		active--
		outcomes[result.index] = result.answers
		for _, a := range result.answers {
			switch {
			case a.held == walk.Budget:
				// The scope was never read to completion. It remains outstanding.
			case a.held != "" || a.coverage.Incomplete():
				r.failed++
			default:
				r.done++
			}
		}
		if err := notify("settled", groups[result.index][0]); err != nil {
			r.cancel()
			return err
		}
	}
	for i, group := range groups {
		for k, q := range group {
			a := &answer{held: walk.Budget}
			if outcomes[i] != nil {
				a = &outcomes[i][k]
			}
			r.cache[q.scope] = a
			if a.held == walk.Budget {
				r.unread++
			}
			if a.held != "" {
				r.hold(q.Target, hop, a.held, a.why)
			}
		}
	}
	return nil
}

// readSource - the reads of one source, one after another. A job shares no
// state with the walk: it may be abandoned and finish long after its answer
// stopped mattering.
func readSource(ctx context.Context, group []request, each time.Duration) []answer {
	answers := make([]answer, len(group))
	stalled := false
	for k, q := range group {
		if ctx.Err() != nil {
			answers[k] = answer{held: walk.Budget}
			continue
		}
		if stalled {
			answers[k] = abandoned(q, "an earlier read of this address did not answer in time")
			continue
		}
		q := q
		outcome := fanout.Run(ctx, 1, each, []func(context.Context) answer{func(ctx context.Context) answer {
			transfers, coverage := q.read(ctx)
			return answer{transfers: transfers, coverage: coverage}
		}})[0]
		switch {
		case outcome.State == fanout.Done:
			answers[k] = outcome.Value
		case outcome.State == fanout.Failed:
			// the reader broke down on what a source sent: a gap in the data, reported as one
			answers[k] = answer{coverage: unread(q, "risk read", "address history could not be read: "+outcome.Err.Error())}
		case ctx.Err() != nil:
			answers[k] = answer{held: walk.Budget}
			continue
		default:
			stalled = true
			answers[k] = abandoned(q, fmt.Sprintf("no answer within %s", each))
		}
	}
	return answers
}

// abandoned - a read that was left out. It is a gap in the data and is reported as one.
func abandoned(q request, why string) answer {
	return answer{held: walk.Deadline, why: why, coverage: unread(q, "risk read deadline", "address history was left out: "+why)}
}

// unread - coverage of a history read that produced nothing
func unread(q request, source, why string) chains.Coverage {
	return chains.Coverage{Attempted: 1, Failed: 1, Failures: []chains.ReadFailure{{
		Address: q.Address, Chain: q.Network, Source: source, Error: why,
	}}}
}

// hold - remember a source whose own funders were not examined, once per reason
func (r *reads) hold(target walk.Target, hop int, reason, why string) {
	key := Held{Address: target.Address, Chain: target.Network, Reason: reason}
	if r.listed[key] {
		return
	}
	r.listed[key] = true
	r.held = append(r.held, Held{Address: target.Address, Chain: target.Network, Hop: hop, Reason: reason, Why: why})
}

// finish - release the budget and say what the walk left unexamined
func (r *reads) finish(rep *Report, root, rootChain string) {
	r.cancel()
	rep.NotFollowed = r.held
	if len(r.blind) > 0 {
		// the data is whole, but a service among these sources passes for a wallet
		rep.Coverage.Samples = append(rep.Coverage.Samples, chains.ReadLimit{
			Address: root, Chain: rootChain, Source: "risk attribution",
			Detail: fmt.Sprintf("public labels were not available for %d funding sources: shared services among them could not be recognized, so exposure found behind them may belong to other users of a service", len(r.blind)),
		})
	}
	if r.unread > 0 {
		rep.Coverage.Limits = append(rep.Coverage.Limits, chains.ReadLimit{
			Address: root, Chain: rootChain, Source: "risk time budget",
			Detail: fmt.Sprintf("%d queued history reads were not made within the %s time budget", r.unread, r.pace.Budget),
		})
	}
}
