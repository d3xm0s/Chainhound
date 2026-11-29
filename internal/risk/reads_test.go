package risk

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/d3xm0s/chainhound/internal/chains"
	"github.com/d3xm0s/chainhound/internal/osint"
	"github.com/d3xm0s/chainhound/internal/walk"
)

const (
	tornado = "0x12d66f87a04a9e220743712ce6d9bb1b5616b8fc" // built-in mixer label
	lazarus = "0x098b716b8aaf21512996dc57eb0615e2383e2f96" // built-in sanctioned label
)

// ledger - scripted histories: who paid whom and when, how long an address
// takes to answer, and how often it was read
type ledger struct {
	mu       sync.Mutex
	network  string // network the payments are recorded on
	rows     map[string][]chains.Transfer
	delay    map[string]time.Duration
	reads    map[string]int
	inFlight int
	peak     int             // most reads in flight at once
	broken   map[string]bool // addresses whose history makes the reader panic
}

func newLedger() *ledger {
	return &ledger{network: "ethereum", rows: map[string][]chains.Transfer{}, delay: map[string]time.Duration{}, reads: map[string]int{}}
}

// pay - a native transfer seen in the histories of both sides
func (l *ledger) pay(from, to string, at int64) {
	tr := chains.Transfer{
		Chain: l.network, AssetID: "native", Asset: "ETH", From: from, To: to, Amount: 1, Timestamp: at,
		TxID: fmt.Sprintf("%s>%s@%d", from[len(from)-4:], to[len(to)-4:], at), EventID: "native",
	}
	l.rows[from] = append(l.rows[from], tr)
	l.rows[to] = append(l.rows[to], tr)
}

func (l *ledger) readsOf(address string) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.reads[address]
}

func (l *ledger) totalReads() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	total := 0
	for _, n := range l.reads {
		total += n
	}
	return total
}

func (l *ledger) Chain() string                            { return "ethereum" }
func (l *ledger) Info(string) (*chains.AddressInfo, error) { return nil, nil }
func (l *ledger) Transfers(address string, _ int) ([]chains.Transfer, error) {
	l.mu.Lock()
	l.reads[address]++
	l.inFlight++
	l.peak = max(l.peak, l.inFlight)
	wait, rows := l.delay[address], l.rows[address]
	l.mu.Unlock()
	time.Sleep(wait)
	l.mu.Lock()
	l.inFlight--
	broken := l.broken[address]
	l.mu.Unlock()
	if broken {
		var page []chains.Transfer
		return page[:1], nil // a parser trusting the shape of a foreign document
	}
	return rows, nil
}

func (l *ledger) adapter(string) chains.Adapter { return l }

func party(n int) string { return fmt.Sprintf("0x%040x", 0xb000+n) }

// funded - a subject paid by n sources, every source paid earlier by its own funder
func funded(n int, readTime time.Duration, funder func(i int) string) (*ledger, string, []string) {
	l := newLedger()
	subject := party(0)
	var sources []string
	for i := 1; i <= n; i++ {
		source := party(i)
		l.pay(source, subject, int64(1000+i))
		l.pay(funder(i), source, int64(500+i))
		l.delay[source] = readTime
		sources = append(sources, source)
	}
	return l, subject, sources
}

func stranger(i int) string { return party(500 + i) }

func limitFrom(rep *Report, source string) string {
	for _, limit := range rep.Coverage.Limits {
		if limit.Source == source {
			return limit.Detail
		}
	}
	return ""
}

func TestSourcesOfAHopAreReadSideBySide(t *testing.T) {
	const each = 120 * time.Millisecond
	l, subject, sources := funded(6, each, func(int) string { return tornado })
	var hops []Hop
	start := time.Now()
	rep, err := scorePaced(context.Background(), subject, 2, Pace{OnHop: func(h Hop) { hops = append(hops, h) }}, l.adapter, nil)
	took := time.Since(start)
	if err != nil {
		t.Fatal(err)
	}
	if took > 3*each {
		t.Errorf("six reads of %v took %v: they did not run side by side", each, took)
	}
	for _, source := range sources {
		if l.readsOf(source) != 1 {
			t.Errorf("%s was read %d times", source, l.readsOf(source))
		}
	}
	if rep.Sources != 7 || rep.Level == "INCOMPLETE" || len(rep.NotFollowed) != 0 {
		t.Errorf("sources %d, level %s, not followed %+v", rep.Sources, rep.Level, rep.NotFollowed)
	}
	if len(rep.Exposures) != 1 || rep.Exposures[0].Address != tornado || rep.Exposures[0].Hop != 2 || rep.Exposures[0].Amount != 6 {
		t.Errorf("the mixer behind every source must be one exposure at hop 2 with all six payments: %+v", rep.Exposures)
	}
	if len(hops) != 2 || hops[0] != (Hop{Number: 1, Sources: 1}) || hops[1] != (Hop{Number: 2, Sources: 6}) {
		t.Errorf("hops: %+v", hops)
	}
}

func TestSingleAPINetworksAreReadOneAtATime(t *testing.T) {
	const each = 20 * time.Millisecond
	l := newLedger()
	l.network = "tron" // one public API behind the whole network
	subject := party(0)
	for i := 1; i <= 4; i++ {
		l.pay(party(i), subject, int64(1000+i))
		l.delay[party(i)] = each
	}
	rep, err := scorePaced(context.Background(), subject, 2, Pace{}, l.adapter, nil)
	if err != nil || rep.Sources != 5 {
		t.Fatalf("%+v, %v", rep, err)
	}
	if l.peak != 1 {
		t.Errorf("%d reads of a single-API network ran at once", l.peak)
	}

	// the caller may still ask for more
	l.peak = 0
	if _, err := scorePaced(context.Background(), subject, 2, Pace{Workers: 4}, l.adapter, nil); err != nil || l.peak < 2 {
		t.Errorf("an explicit worker count must be honoured: peak %d, %v", l.peak, err)
	}
}

func TestSharedServicesAreSetAsideNotExamined(t *testing.T) {
	l := newLedger()
	subject, exchange, person := party(0), party(1), party(2)
	l.pay(exchange, subject, 1000)
	l.pay(person, subject, 1001)
	l.pay(tornado, subject, 1002)
	l.pay(lazarus, exchange, 500) // a criminal deposit of a stranger into the exchange
	l.pay(stranger(1), person, 501)

	asked := 0
	labels := func(_ context.Context, network string, addresses []string) walk.Answer {
		asked++
		if network != "ethereum" || len(addresses) != 2 {
			t.Errorf("label batch for %q with %d addresses, want the two the catalog does not know", network, len(addresses))
		}
		return walk.Answer{Labels: map[string]osint.Label{exchange: {Name: "Binance 99", Category: "exchange"}}}
	}
	rep, err := scorePaced(context.Background(), subject, 2, Pace{labels: labels}, l.adapter, nil)
	if err != nil {
		t.Fatal(err)
	}
	if asked != 1 {
		t.Errorf("public labels were asked %d times for one hop", asked)
	}
	if l.readsOf(exchange) != 0 || l.readsOf(tornado) != 0 || l.readsOf(person) != 1 {
		t.Errorf("reads: exchange %d, mixer %d, wallet %d", l.readsOf(exchange), l.readsOf(tornado), l.readsOf(person))
	}
	want := []Held{
		{Address: exchange, Chain: "ethereum", Hop: 2, Reason: walk.Service, Why: "Binance 99"},
		{Address: tornado, Chain: "ethereum", Hop: 2, Reason: walk.Service, Why: "Tornado Cash 0.1 ETH"},
	}
	if len(rep.NotFollowed) != 2 || rep.NotFollowed[0] != want[0] || rep.NotFollowed[1] != want[1] {
		t.Errorf("not followed: %+v", rep.NotFollowed)
	}
	// the mixer paid the subject directly, the deposit of a stranger into the exchange is not the subject's
	if len(rep.Exposures) != 1 || rep.Exposures[0].Address != tornado || rep.Exposures[0].Hop != 1 {
		t.Errorf("exposures: %+v", rep.Exposures)
	}
	// stopping at a service is a decision, not a hole in the data
	if rep.Level == "INCOMPLETE" || rep.Coverage.Incomplete() || len(rep.Coverage.Samples) != 0 {
		t.Errorf("a deliberate stop was reported as missing data: level %s, coverage %+v", rep.Level, rep.Coverage)
	}

	// when nobody can be asked the walk goes on without labels and says so
	down := func(_ context.Context, _ string, addresses []string) walk.Answer {
		return walk.Answer{Unasked: addresses}
	}
	blind, err := scorePaced(context.Background(), subject, 2, Pace{labels: down}, l.adapter, nil)
	if err != nil || len(blind.Exposures) != 2 || blind.Level == "INCOMPLETE" {
		t.Fatalf("without labels the exchange is walked into: %+v, %v", blind, err)
	}
	if len(blind.Coverage.Samples) != 1 || blind.Coverage.Samples[0].Source != "risk attribution" || !strings.Contains(blind.Coverage.Samples[0].Detail, "for 2 funding sources") {
		t.Errorf("the report must say that it walked without labels: %+v", blind.Coverage.Samples)
	}

	// walked into, the exchange would hand the subject the exposure of its other customers
	naive, err := scorePaced(context.Background(), subject, 2, Pace{}, l.adapter, nil)
	if err != nil || len(naive.Exposures) != 2 {
		t.Fatalf("without attribution the exchange is an ordinary wallet: %+v, %v", naive, err)
	}

	// the subject itself is read whatever it is
	if _, err := scorePaced(context.Background(), exchange, 1, Pace{labels: labels}, l.adapter, nil); err != nil || l.readsOf(exchange) != 3 {
		t.Errorf("a service chosen as the subject must be read: %d reads, %v", l.readsOf(exchange), err)
	}
}

func TestSlowSourceIsLeftOutAndReported(t *testing.T) {
	l, subject, sources := funded(3, 0, stranger)
	slow := sources[1]
	l.delay[slow] = 600 * time.Millisecond
	start := time.Now()
	rep, err := scorePaced(context.Background(), subject, 2, Pace{ReadTimeout: 60 * time.Millisecond}, l.adapter, nil)
	if err != nil {
		t.Fatal(err)
	}
	if took := time.Since(start); took > 400*time.Millisecond {
		t.Errorf("one slow source held the walk for %v", took)
	}
	if rep.Level != "INCOMPLETE" || rep.Sources != 3 {
		t.Errorf("level %s with %d sources read, want an incomplete report over the three that answered", rep.Level, rep.Sources)
	}
	if rep.Coverage.Failed != 1 || len(rep.Coverage.Failures) != 1 || rep.Coverage.Failures[0].Address != slow ||
		rep.Coverage.Failures[0].Source != "risk read deadline" || rep.Coverage.Failures[0].Recovered {
		t.Errorf("a read that was left out is a gap and must be reported: %+v", rep.Coverage)
	}
	if len(rep.NotFollowed) != 1 || rep.NotFollowed[0].Address != slow || rep.NotFollowed[0].Reason != walk.Deadline || rep.NotFollowed[0].Why == "" {
		t.Errorf("not followed: %+v", rep.NotFollowed)
	}
}

func TestReaderThatBreaksDownCostsOneSourceNotTheWalk(t *testing.T) {
	l, subject, sources := funded(3, 0, stranger)
	bad := sources[1]
	l.broken = map[string]bool{bad: true}
	rep, err := scorePaced(context.Background(), subject, 2, Pace{}, l.adapter, nil)
	if err != nil {
		t.Fatal(err)
	}
	if rep.Level != "INCOMPLETE" || rep.Sources != 3 {
		t.Errorf("level %s with %d sources read, want an incomplete report over the three that were read", rep.Level, rep.Sources)
	}
	if len(rep.Coverage.Failures) != 1 || rep.Coverage.Failures[0].Address != bad || rep.Coverage.Failures[0].Source != "risk read" {
		t.Errorf("the broken read must be reported as a gap: %+v", rep.Coverage)
	}
}

func TestSubjectMayTakeTheWholeBudget(t *testing.T) {
	l, subject, _ := funded(2, 0, stranger)
	l.delay[subject] = 150 * time.Millisecond
	rep, err := scorePaced(context.Background(), subject, 2, Pace{ReadTimeout: 30 * time.Millisecond, Budget: 5 * time.Second}, l.adapter, nil)
	if err != nil || rep.Sources != 3 || rep.Level == "INCOMPLETE" {
		t.Fatalf("a busy subject must be waited for within the budget: %+v, %v", rep, err)
	}
}

func TestTimeBudgetScoresWhatWasRead(t *testing.T) {
	l, subject, _ := funded(8, 500*time.Millisecond, stranger)
	l.pay(subject, tornado, 2000) // a direct contact, known from the history of the subject alone
	start := time.Now()
	rep, err := scorePaced(context.Background(), subject, 2, Pace{Budget: 120 * time.Millisecond, ReadTimeout: 5 * time.Second, Workers: 3}, l.adapter, nil)
	if err != nil {
		t.Fatalf("an exhausted budget is a partial report, not an error: %v", err)
	}
	if took := time.Since(start); took > 450*time.Millisecond {
		t.Errorf("a 120ms budget ran for %v", took)
	}
	if rep.Level != "INCOMPLETE" || rep.Score == 0 || len(rep.Exposures) != 1 || rep.Exposures[0].Direction != "out" {
		t.Errorf("what was read in time must be scored and marked incomplete: %+v", rep)
	}
	if note := limitFrom(rep, "risk time budget"); !strings.HasPrefix(note, "8 queued") {
		t.Errorf("the budget note must count every read it left out: %q", note)
	}
	if len(rep.NotFollowed) != 8 || rep.NotFollowed[0].Reason != walk.Budget {
		t.Errorf("not followed: %+v", rep.NotFollowed)
	}
}

func TestObserverSeesEverySourceBeforeItIsRead(t *testing.T) {
	l, subject, sources := funded(3, 0, stranger)
	var stages []Progress
	rep, err := scorePaced(context.Background(), subject, 2, Pace{Workers: 1}, l.adapter, func(p Progress) error {
		if p.Stage == "reading" {
			if l.readsOf(p.Address) != 0 {
				t.Errorf("%s was reported after its read began", p.Address)
			}
			stages = append(stages, p)
		}
		return nil
	})
	if err != nil || rep.Sources != 4 {
		t.Fatalf("%+v, %v", rep, err)
	}
	order := append([]string{subject}, sources...)
	if len(stages) != len(order) {
		t.Fatalf("stages: %+v", stages)
	}
	for i, stage := range stages {
		network := "ethereum"
		if i == 0 {
			network = chains.Detect(subject) // the subject is known by its address family until its history names the network
		}
		if stage.Address != order[i] || stage.Completed != i || stage.Network != network || stage.Hop != min(i, 1)+1 {
			t.Errorf("stage %d: %+v", i, stage)
		}
	}

	// an observer that gives up ends the walk before the next source is read
	l, subject, sources = funded(3, 0, stranger)
	gone := errors.New("the client went away")
	_, err = scorePaced(context.Background(), subject, 2, Pace{Workers: 1}, l.adapter, func(p Progress) error {
		if p.Address == sources[1] {
			return gone
		}
		return nil
	})
	if !errors.Is(err, gone) || l.readsOf(sources[0]) != 1 || l.readsOf(sources[1]) != 0 || l.readsOf(sources[2]) != 0 {
		t.Errorf("err %v, reads %d %d %d", err, l.readsOf(sources[0]), l.readsOf(sources[1]), l.readsOf(sources[2]))
	}
}

func TestProgressKeepsFailuresAndUnfinishedReadsSeparate(t *testing.T) {
	for _, tc := range []struct {
		name                 string
		budget               bool
		wantDone, wantFailed int
	}{{"one source failed", false, 2, 1}, {"budget left two unfinished", true, 1, 0}} {
		t.Run(tc.name, func(t *testing.T) {
			l, subject, sources := funded(2, 0, stranger)
			pace := Pace{Workers: 1}
			if tc.budget {
				pace.Budget = 80 * time.Millisecond
				l.delay[sources[0]] = 300 * time.Millisecond
			} else {
				l.broken = map[string]bool{sources[0]: true}
			}
			var events []Progress
			rep, err := scorePaced(context.Background(), subject, 2, pace, l.adapter, func(p Progress) error {
				events = append(events, p)
				return nil
			})
			if err != nil || rep == nil || len(events) < 4 {
				t.Fatalf("report %+v, events %+v, err %v", rep, events, err)
			}
			last := events[len(events)-1]
			if events[0].Total != 1 || events[1].Stage != "settled" || events[1].Completed != 1 ||
				events[2].Total != 3 || !last.Finished || last.Completed != tc.wantDone || last.Failed != tc.wantFailed || last.Total != 3 {
				t.Fatalf("unexpected progress %+v", events)
			}
		})
	}
}

func TestReadingAheadKeepsTheSourceLimit(t *testing.T) {
	l, subject, _ := funded(30, 0, stranger)
	rep, err := scorePaced(context.Background(), subject, 2, Pace{}, l.adapter, nil)
	if err != nil {
		t.Fatal(err)
	}
	if l.totalReads() != 22 || rep.Sources != 22 {
		t.Errorf("%d history reads and %d sources with a limit of 22", l.totalReads(), rep.Sources)
	}
	if limitFrom(rep, "risk source limit") == "" || rep.Level != "INCOMPLETE" {
		t.Errorf("the source limit must be reported as before: level %s, limits %+v", rep.Level, rep.Coverage.Limits)
	}

	// services that are set aside do not use the limit up
	l, subject, sources := funded(30, 0, stranger)
	labels := func(_ context.Context, _ string, _ []string) walk.Answer {
		named := map[string]osint.Label{}
		for _, source := range sources[:10] {
			named[source] = osint.Label{Name: "Uniswap V3: Router", Category: "defi"}
		}
		return walk.Answer{Labels: named}
	}
	rep, err = scorePaced(context.Background(), subject, 2, Pace{labels: labels}, l.adapter, nil)
	if err != nil {
		t.Fatal(err)
	}
	if l.totalReads() != 21 || rep.Sources != 21 || len(rep.NotFollowed) != 10 || rep.Level == "INCOMPLETE" {
		t.Errorf("%d reads, %d sources, %d set aside, level %s", l.totalReads(), rep.Sources, len(rep.NotFollowed), rep.Level)
	}
}

// vault - a source that answers scoped questions: what entered an address in
// one asset before a moment. An address listed in stuck never answers.
type vault struct {
	*ledger
	stuck map[string]bool
	asked map[string][]string
}

// questions - what was asked about an address so far; a read that was
// abandoned may still be running, so the list is copied under the lock
func (v *vault) questions(address string) []string {
	v.mu.Lock()
	defer v.mu.Unlock()
	return append([]string(nil), v.asked[address]...)
}

func (v *vault) IncomingTransfers(ctx context.Context, address, asset string, before int64, limit int) ([]chains.Transfer, chains.Coverage) {
	v.mu.Lock()
	v.asked[address] = append(v.asked[address], fmt.Sprintf("%s/%d/%d", asset, before, limit))
	stuck := v.stuck[address]
	v.mu.Unlock()
	if stuck {
		<-ctx.Done()
		return nil, chains.Coverage{Attempted: 1, Failed: 1}
	}
	return nil, chains.Coverage{Attempted: 1, Succeeded: 1}
}

func TestScopedReadsKeepTheirOrderAndStopAtTheDeadline(t *testing.T) {
	l := newLedger()
	subject, quick, heavy := party(0), party(1), party(2)
	for i, source := range []string{quick, heavy} {
		for k, asset := range []string{"0x00000000000000000000000000000000000000a1", "0x00000000000000000000000000000000000000a2"} {
			l.rows[subject] = append(l.rows[subject], chains.Transfer{
				Chain: "ethereum", AssetID: asset, Asset: "TKN", From: source, To: subject, Amount: 1, Timestamp: int64(1000 + 10*i + k),
			})
		}
	}
	v := &vault{ledger: l, stuck: map[string]bool{heavy: true}, asked: map[string][]string{}}
	start := time.Now()
	rep, err := scorePaced(context.Background(), subject, 2, Pace{ReadTimeout: 80 * time.Millisecond}, func(string) chains.Adapter { return v }, nil)
	if err != nil {
		t.Fatal(err)
	}
	if took := time.Since(start); took > 400*time.Millisecond {
		t.Errorf("a source that never answers held the walk for %v", took)
	}
	if got := strings.Join(v.questions(quick), ","); got != "0x00000000000000000000000000000000000000a1/1000/60,0x00000000000000000000000000000000000000a2/1001/60" {
		t.Errorf("scopes of one source must be read in the order they were queued: %s", got)
	}
	// after one read that did not answer the rest of that source is not tried
	if asked := v.questions(heavy); len(asked) != 1 {
		t.Errorf("the stuck source was asked %d times", len(asked))
	}
	if rep.Level != "INCOMPLETE" || rep.Sources != 2 || rep.Coverage.Failed != 2 || len(rep.Coverage.Failures) != 2 {
		t.Errorf("level %s, sources %d, coverage %+v", rep.Level, rep.Sources, rep.Coverage)
	}
	if len(rep.NotFollowed) != 1 || rep.NotFollowed[0].Address != heavy || rep.NotFollowed[0].Reason != walk.Deadline {
		t.Errorf("not followed: %+v", rep.NotFollowed)
	}
}
