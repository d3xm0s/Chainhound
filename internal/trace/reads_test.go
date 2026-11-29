package trace

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/d3xm0s/chainhound/internal/chains"
	"github.com/d3xm0s/chainhound/internal/osint"
	"github.com/d3xm0s/chainhound/internal/walk"
)

// script - per-address histories with an optional delay, and a count of reads
type script struct {
	mu     sync.Mutex
	rows   map[string][]chains.Transfer
	delay  map[string]time.Duration
	reads  map[string]int
	broken map[string]bool // addresses whose history makes the reader panic
}

func newScript() *script {
	return &script{rows: map[string][]chains.Transfer{}, delay: map[string]time.Duration{}, reads: map[string]int{}}
}

func (s *script) send(from, to string) {
	s.rows[from] = append(s.rows[from], chains.Transfer{
		Chain: "ethereum", From: from, To: to, Asset: "ETH", Amount: 1, TxID: from[:6] + ">" + to[:6],
	})
}

func (s *script) readsOf(addr string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.reads[addr]
}

func (s *script) adapter(chain string) chains.Adapter { return scripted{chain, s} }

type scripted struct {
	chain string
	book  *script
}

func (a scripted) Chain() string                            { return a.chain }
func (a scripted) Info(string) (*chains.AddressInfo, error) { return nil, nil }
func (a scripted) Transfers(addr string, _ int) ([]chains.Transfer, error) {
	a.book.mu.Lock()
	a.book.reads[addr]++
	wait, rows, broken := a.book.delay[addr], a.book.rows[addr], a.book.broken[addr]
	a.book.mu.Unlock()
	time.Sleep(wait)
	if broken {
		var page []chains.Transfer
		return page[:1], nil // a parser trusting the shape of a foreign document
	}
	return rows, nil
}

func wallet(n int) string { return fmt.Sprintf("0x%040x", 0xa000+n) }

// star - a root paying n neighbours, each paying its own leaf
func star(n int, readTime time.Duration) (*script, string, []string) {
	s := newScript()
	root := wallet(0)
	var neighbours []string
	for i := 1; i <= n; i++ {
		neighbour, leaf := wallet(i), wallet(100+i)
		s.send(root, neighbour)
		s.send(neighbour, leaf)
		s.delay[neighbour] = readTime
		neighbours = append(neighbours, neighbour)
	}
	return s, root, neighbours
}

func TestHopIsReadSideBySide(t *testing.T) {
	const each = 120 * time.Millisecond
	s, root, neighbours := star(6, each)
	start := time.Now()
	g := trace(context.Background(), root, Options{Depth: 2, Network: "ethereum"}, s.adapter)
	took := time.Since(start)

	if len(g.Edges) != 12 {
		t.Fatalf("got %d flows, want the 6 payments of the root and the 6 of its neighbours", len(g.Edges))
	}
	if took > 3*each {
		t.Errorf("six reads of %v took %v: they did not run side by side", each, took)
	}
	for _, n := range neighbours {
		if s.readsOf(n) != 1 || g.Nodes[n].NotFollowed != "" {
			t.Errorf("%s: %d reads, hold %q", n, s.readsOf(n), g.Nodes[n].NotFollowed)
		}
	}
	if g.Coverage.Incomplete() {
		t.Errorf("a complete trace reported a gap: %+v", g.Coverage)
	}
}

func TestSharedServicesAreNotWalkedInto(t *testing.T) {
	s, root, neighbours := star(3, 0)
	pool, bridge, person := neighbours[0], neighbours[1], neighbours[2]
	asked := 0
	labels := func(_ context.Context, network string, addresses []string) walk.Answer {
		asked++
		if network != "ethereum" || len(addresses) != 3 {
			t.Errorf("label batch for %q with %d addresses, want the whole hop at once", network, len(addresses))
		}
		return walk.Answer{Labels: map[string]osint.Label{
			pool:   {Name: "Uniswap V4: Pool Manager", Category: "defi"},
			bridge: {Name: "PulseChain: Omnibridge Proxy"},
		}}
	}
	g := trace(context.Background(), root, Options{Depth: 2, Network: "ethereum", Pace: Pace{labels: labels}}, s.adapter)

	if asked != 1 {
		t.Errorf("public labels were asked %d times for one hop", asked)
	}
	for _, service := range []string{pool, bridge} {
		node := g.Nodes[service]
		if s.readsOf(service) != 0 || node.NotFollowed != SharedService || !strings.Contains(node.NotFollowedWhy, ":") {
			t.Errorf("%s: %d reads, hold %q because %q", service, s.readsOf(service), node.NotFollowed, node.NotFollowedWhy)
		}
	}
	if s.readsOf(person) != 1 || g.Nodes[person].NotFollowed != "" {
		t.Errorf("an ordinary wallet must be followed: %d reads, hold %q", s.readsOf(person), g.Nodes[person].NotFollowed)
	}
	if len(g.Edges) != 4 {
		t.Errorf("got %d flows, want 3 from the root and 1 from the wallet that was followed", len(g.Edges))
	}
	// stopping at a service is a decision, not a hole in the data
	if g.Coverage.Incomplete() || len(g.Coverage.Samples) != 0 {
		t.Errorf("a deliberate stop was reported as missing data: %+v", g.Coverage)
	}

	// the subject itself is read whatever it is
	s.send(pool, wallet(900))
	if got := trace(context.Background(), pool, Options{Depth: 1, Network: "ethereum", Pace: Pace{labels: labels}}, s.adapter); len(got.Edges) == 0 {
		t.Error("a service chosen as the subject was not read")
	}
}

func TestTraceSaysWhenAttributionWasNotAvailable(t *testing.T) {
	s, root, neighbours := star(3, 0)
	down := func(_ context.Context, _ string, addresses []string) walk.Answer {
		return walk.Answer{Unasked: addresses}
	}
	g := trace(context.Background(), root, Options{Depth: 2, Network: "ethereum", Pace: Pace{labels: down}}, s.adapter)
	for _, n := range neighbours {
		if s.readsOf(n) != 1 {
			t.Errorf("%s: an address nobody could be asked about is followed like a wallet, got %d reads", n, s.readsOf(n))
		}
	}
	if len(g.Coverage.Samples) != 1 || g.Coverage.Samples[0].Source != "trace attribution" || !strings.Contains(g.Coverage.Samples[0].Detail, "for 3 addresses") {
		t.Errorf("the trace must say that it walked without labels: %+v", g.Coverage.Samples)
	}
	if g.Coverage.Incomplete() {
		t.Errorf("missing labels widen the walk, they are not missing data: %+v", g.Coverage)
	}
}

func TestBuiltInCatalogStopsTheWalkWithoutPublicLabels(t *testing.T) {
	const tornado = "0x12d66f87a04a9e220743712ce6d9bb1b5616b8fc" // Tornado Cash 0.1 ETH
	s := newScript()
	root := wallet(0)
	s.send(root, tornado)
	s.send(tornado, wallet(1))
	g := trace(context.Background(), root, Options{Depth: 2, Network: "ethereum"}, s.adapter)
	if s.readsOf(tornado) != 0 || g.Nodes[tornado].NotFollowed != SharedService {
		t.Errorf("a mixer pool was walked into: %d reads, hold %q", s.readsOf(tornado), g.Nodes[tornado].NotFollowed)
	}
}

func TestSlowAddressIsLeftOutAndReported(t *testing.T) {
	s, root, neighbours := star(3, 0)
	slow := neighbours[1]
	s.delay[slow] = 600 * time.Millisecond
	start := time.Now()
	g := trace(context.Background(), root, Options{Depth: 2, Network: "ethereum", Pace: Pace{ReadTimeout: 60 * time.Millisecond}}, s.adapter)
	if took := time.Since(start); took > 400*time.Millisecond {
		t.Errorf("one slow address held the trace for %v", took)
	}
	node := g.Nodes[slow]
	if node.NotFollowed != ReadTimedOut || node.NotFollowedWhy == "" {
		t.Errorf("the slow address must say why it was not followed: %+v", node.Hold)
	}
	if !g.Coverage.Incomplete() || g.Coverage.Failed != 1 || len(g.Coverage.Failures) != 1 || g.Coverage.Failures[0].Address != slow {
		t.Errorf("a read that was left out is a gap and must be reported: %+v", g.Coverage)
	}
	if len(g.Edges) != 5 {
		t.Errorf("got %d flows, want 3 from the root and 2 from the neighbours that answered", len(g.Edges))
	}
}

func TestReaderThatBreaksDownCostsOneAddressNotTheTrace(t *testing.T) {
	s, root, neighbours := star(3, 0)
	bad := neighbours[1]
	s.broken = map[string]bool{bad: true}
	g := trace(context.Background(), root, Options{Depth: 2, Network: "ethereum"}, s.adapter)
	if len(g.Edges) != 5 {
		t.Errorf("got %d flows, want 3 from the root and 2 from the neighbours that were read", len(g.Edges))
	}
	if !g.Coverage.Incomplete() || len(g.Coverage.Failures) != 1 || g.Coverage.Failures[0].Address != bad ||
		g.Coverage.Failures[0].Source != "trace read" || !strings.Contains(g.Coverage.Failures[0].Error, "could not be read") {
		t.Errorf("the broken read must be reported as a gap: %+v", g.Coverage)
	}
}

func TestTimeBudgetReturnsWhatWasRead(t *testing.T) {
	s, root, _ := star(8, 500*time.Millisecond)
	var hops []Progress
	start := time.Now()
	g := trace(context.Background(), root, Options{Depth: 2, Network: "ethereum", Pace: Pace{
		Budget: 120 * time.Millisecond, ReadTimeout: 5 * time.Second, Workers: 3,
		Progress: func(p Progress) { hops = append(hops, p) },
	}}, s.adapter)
	if took := time.Since(start); took > 450*time.Millisecond {
		t.Errorf("a 120ms budget ran for %v", took)
	}
	if len(g.Edges) != 8 {
		t.Errorf("got %d flows, want the 8 payments of the root that were read in time", len(g.Edges))
	}
	var note string
	for _, l := range g.Coverage.Limits {
		if l.Source == "trace time budget" {
			note = l.Detail
		}
	}
	if !strings.HasPrefix(note, "8 queued") {
		t.Errorf("the budget note must count every read it left out: %q", note)
	}
	held := 0
	for _, n := range g.Nodes {
		if n.NotFollowed == OutOfBudget {
			held++
		}
	}
	if held != 8 || !g.Coverage.Incomplete() {
		t.Errorf("%d nodes marked as out of budget, incomplete=%v", held, g.Coverage.Incomplete())
	}
	if len(hops) != 2 || hops[0].Depth != 0 || hops[0].Reading != 1 || hops[1].Depth != 1 || hops[1].Reading != 8 || hops[1].Read != 1 {
		t.Errorf("progress: %+v", hops)
	}
}

func TestSubjectMayTakeTheWholeBudget(t *testing.T) {
	s, root, _ := star(2, 0)
	s.delay[root] = 150 * time.Millisecond
	g := trace(context.Background(), root, Options{Depth: 1, Network: "ethereum", Pace: Pace{ReadTimeout: 30 * time.Millisecond, Budget: 5 * time.Second}}, s.adapter)
	if len(g.Edges) != 2 || g.Coverage.Incomplete() {
		t.Fatalf("a busy subject must be waited for within the budget: %d flows, coverage %+v", len(g.Edges), g.Coverage)
	}

	// a subject that outlasts the budget is still on the graph and says why it is empty
	g = trace(context.Background(), root, Options{Depth: 1, Network: "ethereum", Pace: Pace{Budget: 40 * time.Millisecond}}, s.adapter)
	node := g.Nodes[root]
	if node == nil || node.NotFollowed != OutOfBudget || len(g.Edges) != 0 || !g.Coverage.Incomplete() {
		t.Fatalf("unread subject: node %+v, %d flows, coverage %+v", node, len(g.Edges), g.Coverage)
	}
}

func TestNodeLimitStillCounts(t *testing.T) {
	s, root, _ := star(5, 0)
	g := trace(context.Background(), root, Options{Depth: 2, Network: "ethereum", MaxNodes: 3}, s.adapter)
	total := 0
	for _, n := range s.reads {
		total += n
	}
	if total != 3 {
		t.Errorf("%d history reads with a limit of 3", total)
	}
	var note string
	for _, l := range g.Coverage.Limits {
		if l.Source == "trace node limit" {
			note = l.Detail
		}
	}
	if !strings.Contains(note, "3-node budget") {
		t.Errorf("the node limit must be reported as before: %q", note)
	}
}

func TestAdaptersAreNotBuiltMoreOftenThanReadsNeed(t *testing.T) {
	built := map[string]int{}
	pool := newAdapters(func(network string) chains.Adapter {
		built[network]++
		if network == "nowhere" {
			return nil
		}
		return scripted{chain: network}
	})
	if pool.peek("nowhere") != nil || pool.peek("nowhere") != nil || built["nowhere"] != 1 {
		t.Errorf("an unsupported network was asked %d times", built["nowhere"])
	}
	first := pool.peek("ethereum")
	if pool.peek("ethereum") != first || built["ethereum"] != 1 {
		t.Errorf("support checks built %d adapters", built["ethereum"])
	}
	if pool.lease("ethereum") != first || built["ethereum"] != 1 {
		t.Error("the first read must reuse the adapter of the support check")
	}
	pool.lease("ethereum")
	if built["ethereum"] != 2 {
		t.Errorf("a second read needs its own adapter, built %d", built["ethereum"])
	}
	if pool.peek("ethereum") == nil || built["ethereum"] != 2 {
		t.Errorf("a later support check must not build again, built %d", built["ethereum"])
	}
}

func TestCancelledTraceDoesNotStartProviderReads(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	s, root, _ := star(2, 0)
	g := trace(ctx, root, Options{Depth: 2, Network: "ethereum"}, s.adapter)
	if s.readsOf(root) != 0 || len(g.Edges) != 0 || len(g.Coverage.Limits) == 0 {
		t.Fatalf("cancelled trace performed work or omitted coverage: %+v", g)
	}
}
