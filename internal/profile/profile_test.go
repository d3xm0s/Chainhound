package profile

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"testing"

	"github.com/d3xm0s/chainhound/internal/chains"
	"github.com/d3xm0s/chainhound/internal/workprogress"
)

type fixtureAdapter struct {
	reads     int
	transfers []chains.Transfer
	readErr   error
}

func (f *fixtureAdapter) Chain() string { return "bitcoin" }

func (f *fixtureAdapter) Info(string) (*chains.AddressInfo, error) {
	return &chains.AddressInfo{Asset: "BTC"}, nil
}

func (f *fixtureAdapter) Transfers(string, int) ([]chains.Transfer, error) {
	f.reads++
	return f.transfers, f.readErr
}

func TestBuildProfileSharesSampleAndReportsCoverage(t *testing.T) {
	f := &fixtureAdapter{transfers: []chains.Transfer{
		{TxID: "funding", Chain: "bitcoin", From: "sender", To: "subject", Asset: "BTC", Amount: 1, Timestamp: 1},
	}}
	p, transfers, err := buildProfileProgress(context.Background(), "subject", "bitcoin", f, workprogress.New(context.Background(), WorkUnits(f), nil))
	if err != nil || len(transfers) != 1 || f.reads != 1 || p.Coverage.Succeeded != 1 || p.FirstFunder != "sender" || p.FirstFunderChain != "bitcoin" {
		t.Fatalf("unexpected sample profile %+v, transfers %v, reads %d, err %v", p, transfers, f.reads, err)
	}

	f.readErr = errors.New("provider unavailable")
	p, transfers, err = buildProfileProgress(context.Background(), "subject", "bitcoin", f, workprogress.New(context.Background(), WorkUnits(f), nil))
	if err == nil || len(transfers) != 0 || p.Coverage.Failed != 1 || len(p.Coverage.Failures) != 1 {
		t.Fatalf("expected unavailable history, got profile %+v, transfers %v, err %v", p, transfers, err)
	}
}

func TestQuietWindowDescribesSampleCounts(t *testing.T) {
	en, ru := quietWindow(map[int]int{12: 8})
	if !strings.Contains(en, "00:00-06:00 UTC (0 of 8 dated sample transactions)") || !strings.Contains(ru, "0 из 8") {
		t.Fatalf("unexpected quiet window %q / %q", en, ru)
	}
}

func TestProfileUsesDistinctDatedTransactionsAndKeepsUndatedDirections(t *testing.T) {
	f := &fixtureAdapter{}
	for i := 0; i < 8; i++ {
		f.transfers = append(f.transfers, chains.Transfer{
			TxID: "many-outputs", EventID: strconv.Itoa(i), Chain: "bitcoin",
			From: "sender", To: "subject", Amount: 1, Asset: "BTC", Timestamp: 1,
		})
	}
	f.transfers = append(f.transfers, chains.Transfer{
		TxID: "undated-outbound", Chain: "bitcoin", From: "subject", To: "receiver", Amount: 1, Asset: "BTC",
	})
	p, rows, err := buildProfileProgress(context.Background(), "subject", "bitcoin", f, workprogress.New(context.Background(), WorkUnits(f), nil))
	if err != nil || len(rows) != 9 || p.SampledTransfers != 9 || p.DatedTransactions != 1 ||
		p.TimezoneHint != "" || p.EntityType != "mixed activity" || p.FirstFundingTransfer.TxID != "many-outputs" {
		t.Fatalf("unexpected observed profile %+v, %v", p, err)
	}
}

func TestProfileDoesNotClassifySparseInboundSampleAsCollector(t *testing.T) {
	f := &fixtureAdapter{transfers: []chains.Transfer{
		{TxID: "single", Chain: "bitcoin", From: "peer", To: "subject", Amount: 0.58, Timestamp: 1},
	}}
	p, _, err := buildProfileProgress(context.Background(), "subject", "bitcoin", f, workprogress.New(context.Background(), WorkUnits(f), nil))
	if err != nil || p.EntityType != "unknown" || p.SampledInbound != 1 || p.SampledOutbound != 0 {
		t.Fatalf("single inbound observation is not a directional classification: %+v, %v", p, err)
	}
	for _, signal := range p.Signals {
		if signal.Kind == "collector" {
			t.Fatalf("unsupported collector signal %+v", signal)
		}
	}
	p.DatedTransactions = 15
	p.Coverage.Limits = []chains.ReadLimit{{Source: "UTXO attribution"}}
	if hasDirectionalEvidence(p) {
		t.Fatal("partial directional visibility does not support an exclusive activity label")
	}
}

func TestProfileKeepsMissingNameSeparateFromFailedENSLookup(t *testing.T) {
	original := resolveEthereumName
	t.Cleanup(func() { resolveEthereumName = original })
	for _, tc := range []struct {
		name         string
		verifiedName string
		resolverErr  error
	}{
		{"no verified name", "", nil},
		{"resolver unavailable", "", errors.New("unavailable")},
		{"verified primary record", "example.eth", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			resolveEthereumName = func(context.Context, string) (string, error) {
				return tc.verifiedName, tc.resolverErr
			}
			ctx := context.Background()
			p, _, err := buildProfileProgress(ctx, "subject", "evm", &fixtureAdapter{}, workprogress.New(ctx, 4, nil))
			if err != nil || p.ENS != tc.verifiedName || p.Coverage.Incomplete() != (tc.resolverErr != nil) || p.Coverage.Attempted != 3 {
				t.Fatalf("wrong ENS result %q or coverage %+v: %v", p.ENS, p.Coverage, err)
			}
			if len(p.Signals) != 0 && (tc.verifiedName == "" || len(p.Signals) != 1 || p.Signals[0].Kind != "ens-record") {
				t.Fatalf("unsupported signal in empty history: %+v", p.Signals)
			}
			if tc.verifiedName != "" && len(p.Signals) != 1 {
				t.Fatalf("missing verified ENS signal: %+v", p.Signals)
			}
		})
	}
}

func TestFirstFunderIsOnlyAsCertainAsTheWindowIsComplete(t *testing.T) {
	funder := func(p *Profile) Signal {
		for _, s := range buildSignals(p, 1, 0) {
			if s.Kind == "first-funder" {
				return s
			}
		}
		t.Fatalf("no funding signal for %+v", p)
		return Signal{}
	}
	whole := &Profile{FirstFunder: "sender", TxCount: 12, DatedTransactions: 12}
	if s := funder(whole); s.Confidence != "medium" || !strings.Contains(s.Detail, "observed funding source") {
		t.Errorf("a window that covers the whole history: %+v", s)
	}
	for name, partial := range map[string]*Profile{
		"history longer than the sample": {FirstFunder: "sender", TxCount: 2_366_554, DatedTransactions: 99},
		"a failed read":                  {FirstFunder: "sender", TxCount: 12, DatedTransactions: 12, Coverage: chains.Coverage{Attempted: 3, Succeeded: 2, Failed: 1}},
		"a sample cut by its size limit": {FirstFunder: "sender", TxCount: 54, DatedTransactions: 75, Coverage: chains.Coverage{Samples: []chains.ReadLimit{{Detail: "Requested the latest 100 transfers"}}}},
	} {
		if s := funder(partial); s.Confidence != "low" || !strings.Contains(s.Detail, "older history was not read") || !strings.Contains(s.DetailRU, "не прочитана") {
			t.Errorf("%s: an earlier funder may exist, the claim must say so: %+v", name, s)
		}
	}
	// an unknown transaction count is not evidence of a partial window
	if s := funder(&Profile{FirstFunder: "sender", TxCountUnavailable: true, DatedTransactions: 3}); s.Confidence != "medium" {
		t.Errorf("unknown count: %+v", s)
	}
}
