package connection

import (
	"context"
	"fmt"
	"math/rand"
	"reflect"
	"strings"
	"testing"
)

type testLedger struct {
	events []Event
	gaps   map[string][]string
	reads  map[string]blockRange
}

func (l *testLedger) History(_ context.Context, address string, from, to int64) History {
	if l.reads == nil {
		l.reads = map[string]blockRange{}
	}
	l.reads[address] = blockRange{from, to}
	h := History{Gaps: l.gaps[address]}
	for _, e := range l.events {
		if (e.From == address || e.To == address) && e.Block >= from && e.Block <= to {
			h.Events = append(h.Events, e)
		}
	}
	return h
}

func transfer(from, to string, block int64) Event {
	return Event{From: from, To: to, Asset: "ETH", AssetID: "native", Kind: "native", AmountExact: "1",
		TxID: fmt.Sprintf("tx-%s-%s-%d", from, to, block), Block: block, TxIndex: -1, LogIndex: -1}
}

func collectible(from, to string, block, logIndex int64, token string) Event {
	e := transfer(from, to, block)
	e.Asset, e.AssetID, e.TokenID, e.Kind, e.LogIndex = "Art", "art-contract", token, "erc721", logIndex
	return e
}

func pairSearch(l *testLedger, hops int, filter bool) Result {
	return Search(context.Background(), l, "a", "b", Options{MaxIntermediaries: hops, ToBlock: 100, ExcludeServices: filter})
}

func TestNFTThreeLegsUsesSameContractAndIDInEitherDirection(t *testing.T) {
	chain := []Event{collectible("b", "x", 10, 0, "0"), collectible("x", "y", 11, 3, "0"), collectible("y", "a", 12, 7, "0")}
	ledger := &testLedger{events: chain}
	found := pairSearch(ledger, 2, true)
	if found.Status != "found" || !found.Complete || len(found.Paths) != 1 || len(found.Paths[0]) != 3 || found.Paths[0][0].From != "b" {
		t.Fatalf("valid chain: %+v", found)
	}
	if r, ok := ledger.reads["y"]; !ok || r != (blockRange{10, 12}) || found.Checked != 3 {
		t.Fatalf("middle range: %+v", ledger.reads)
	}
	if got := pairSearch(ledger, 1, true); got.Status != "not_found" {
		t.Fatalf("too many edges: %+v", got)
	}
	chain[1].Kind = "erc1155"
	if got := pairSearch(ledger, 2, true); got.Status != "not_found" {
		t.Fatalf("crossed NFT standards: %+v", got)
	}
	chain[1].Kind = "erc721"
	chain[1].TokenID = "1"
	if got := pairSearch(ledger, 2, true); got.Status != "not_found" || !got.Complete {
		t.Fatalf("crossed token IDs: %+v", got)
	}
	chain[1].TokenID, chain[1].AssetID = "0", "other-contract"
	if got := pairSearch(ledger, 2, true); got.Status != "not_found" {
		t.Fatalf("crossed token contracts: %+v", got)
	}
}

func TestNoHistoryReadForImpossibleTimeOrRepeatedMiddle(t *testing.T) {
	ledger := &testLedger{events: []Event{transfer("a", "x", 90), transfer("y", "b", 15)}}
	if got := pairSearch(ledger, 2, false); got.Status != "not_found" || got.Checked != 2 {
		t.Fatalf("reversed time: %+v", got)
	}
	ledger.events = []Event{transfer("a", "x", 10), transfer("x", "b", 20)}
	got := pairSearch(ledger, 2, false)
	if got.Status != "found" || got.Checked != 2 || len(got.Paths) != 1 || len(got.Paths[0]) != 2 {
		t.Fatalf("repeated intermediate: %+v", got)
	}
}

func TestSameBlockEvidenceAndUncertainOrder(t *testing.T) {
	a, b := collectible("a", "x", 10, 41, "8"), collectible("x", "b", 10, 42, "8")
	a.TxID, b.TxID = "same", "same"
	ledger := &testLedger{events: []Event{b, a}}
	if got := pairSearch(ledger, 1, false); got.Status != "found" {
		t.Fatalf("logs sorted by event: %+v", got)
	}
	ledger.events[0].LogIndex = 40
	if got := pairSearch(ledger, 1, false); got.Status != "not_found" {
		t.Fatalf("reversed logs: %+v", got)
	}
	ledger.events[0].LogIndex = -1
	if got := pairSearch(ledger, 1, false); got.Status != "incomplete" || got.Complete {
		t.Fatalf("order absent: %+v", got)
	}
	a, b = transfer("a", "x", 10), transfer("x", "b", 10)
	a.TxID, b.TxID, b.Kind = "same", "same", "internal"
	ledger.events = []Event{a, b}
	if got := pairSearch(ledger, 1, false); got.Status != "found" {
		t.Fatalf("root before internal call: %+v", got)
	}
	a.TxID, b.TxID, b.Kind, a.TxIndex, b.TxIndex = "one", "two", "native", 7, 8
	ledger.events = []Event{a, b}
	if got := pairSearch(ledger, 1, false); got.Status != "found" {
		t.Fatalf("transaction indices: %+v", got)
	}
}

func TestGapsPreservePositiveEvidenceAndServiceToggle(t *testing.T) {
	const router = "0x7a250d5630b4cf539739df2c5dacb4c659f2488d"
	ledger := &testLedger{events: []Event{transfer("a", router, 8), transfer(router, "b", 9)}, gaps: map[string][]string{"a": {"provider unavailable"}}}
	if got := pairSearch(ledger, 2, true); got.Status != "incomplete" || got.Excluded[router] == "" || len(got.Paths) != 0 {
		t.Fatalf("excluded public router: %+v", got)
	}
	if got := pairSearch(ledger, 2, false); got.Status != "found" || got.Complete || len(got.Gaps) == 0 {
		t.Fatalf("lost path on partial history: %+v", got)
	}
	ledger.events = append(ledger.events, transfer("b", "a", 55), transfer("a", "b", 56))
	got := pairSearch(ledger, 0, true)
	if len(got.Paths) != 2 || len(got.Paths[0]) != 1 || len(got.Paths[1]) != 1 {
		t.Fatalf("direct transfers in both directions: %+v", got)
	}
}

func TestChooseCheaperSideAndReportBudget(t *testing.T) {
	ledger := &testLedger{events: []Event{transfer("y", "b", 90), transfer("x7", "y", 50)}}
	for i := 0; i < 20; i++ {
		ledger.events = append(ledger.events, transfer("a", fmt.Sprintf("x%d", i), 10))
	}
	got := pairSearch(ledger, 2, true)
	if got.Status != "found" || !got.Complete || got.Checked != 3 || len(got.Paths[0]) != 3 {
		t.Fatalf("joining by smaller frontier: %+v", got)
	}
	for i := 0; i < 20; i++ {
		ledger.events = append(ledger.events, transfer(fmt.Sprintf("y%d", i), "b", 90))
	}
	got = pairSearch(ledger, 2, true)
	if got.Complete || got.Checked != maxMiddleReads+2 || len(got.Gaps) == 0 {
		t.Fatalf("missing budget signal: %+v", got)
	}
}

// Compare the bounded join with a literal walk on small generated ledgers.
// This exercises the time-window and smaller-frontier optimizations in either direction.
func TestMeetInMiddleAgainstChronologicalWalk(t *testing.T) {
	random := rand.New(rand.NewSource(572))
	names := []string{"a", "b", "x", "y", "z"}
	for n := 0; n < 100; n++ {
		ledger := &testLedger{}
		for block := 1; block <= 11; block++ {
			i, j := random.Intn(len(names)), random.Intn(len(names)-1)
			if j >= i {
				j++
			}
			e := transfer(names[i], names[j], int64(block))
			if random.Intn(2) == 0 {
				e = collectible(names[i], names[j], int64(block), 0, "0")
			}
			ledger.events = append(ledger.events, e)
		}
		want := map[string]bool{}
		var walk func(route []string, dst string, asset assetKey, after int64)
		walk = func(route []string, dst string, asset assetKey, after int64) {
			for _, e := range ledger.events {
				if e.From != route[len(route)-1] || e.Block <= after || (after > 0 && identity(e) != asset) {
					continue
				}
				seen := false
				for _, v := range route {
					seen = seen || v == e.To
				}
				if seen {
					continue
				}
				next := append(append([]string{}, route...), e.To)
				if e.To == dst {
					want[identity(e).pathPrefix()+strings.Join(next, "-")] = true
				} else if len(next) < 4 {
					walk(next, dst, identity(e), e.Block)
				}
			}
		}
		walk([]string{"a"}, "b", assetKey{}, 0)
		walk([]string{"b"}, "a", assetKey{}, 0)
		got := pairSearch(ledger, 2, false)
		have := map[string]bool{}
		for _, path := range got.Paths {
			route := []string{path[0].From}
			for _, e := range path {
				route = append(route, e.To)
			}
			have[identity(path[0]).pathPrefix()+strings.Join(route, "-")] = true
		}
		if !got.Complete || !reflect.DeepEqual(want, have) {
			t.Fatalf("ledger %d: want %v; got %v; gaps %v", n, want, have, got.Gaps)
		}
	}
}
