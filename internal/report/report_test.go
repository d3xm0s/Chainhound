package report

import (
	"github.com/d3xm0s/chainhound/internal/chains"
	"github.com/d3xm0s/chainhound/internal/heuristics"
	"github.com/d3xm0s/chainhound/internal/trace"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestReportPreservesSmallAndUnattributedOutputs(t *testing.T) {
	const target = "recipient"
	g := &trace.Graph{Root: target, Nodes: map[string]*trace.Node{}, Edges: []*trace.Edge{
		{From: "payer", To: target, Asset: "BTC", Chain: "bitcoin", Amount: 0.00000546, Count: 1, TxIDs: []string{"known-tx"}},
		{From: "sender", To: target, Asset: "ETH", Chain: "ethereum", Amount: 1, AmountExact: "1.000000000000000001", Count: 1},
	}, Unattributed: []chains.Transfer{{To: target, Asset: "BTC", Chain: "bitcoin", Amount: 0.00001, EventID: "vout:0", TxID: "mixed-input-tx"}}, Coverage: chains.Coverage{Succeeded: 1, Attempted: 1, Limits: []chains.ReadLimit{{Chain: "bitcoin", Source: "UTXO attribution"}}}}
	output := filepath.Join(t.TempDir(), "case.md")
	if err := Generate("sample", g, nil, nil, output); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(output)
	if err != nil {
		t.Fatal(err)
	}
	for _, part := range []string{"0.00000546 BTC / bitcoin", "1.000000000000000001 ETH / ethereum", "Coverage: incomplete", "mixed-input-tx", "vout:0"} {
		if !strings.Contains(string(b), part) {
			t.Fatalf("missing %q", part)
		}
	}
}

func TestForeignNamesCannotEmbedAnythingInTheReport(t *testing.T) {
	got := mdCell("![airdrop](https://tracker.example/p.png) [claim](https://evil.example) <img src=x> a|b `c`")
	for _, active := range []string{"![", "](", "<img", "|", "`"} {
		if strings.Contains(got, active) {
			t.Errorf("%q survived in %q", active, got)
		}
	}
	if !strings.Contains(got, "airdrop") || !strings.Contains(got, "claim") {
		t.Errorf("the name itself must stay readable: %q", got)
	}
}

func TestReportEscapesFindingText(t *testing.T) {
	g := &trace.Graph{Root: "recipient", Nodes: map[string]*trace.Node{}}
	facts := []heuristics.Finding{{Severity: "low", Type: "equal-amounts", Detail: "Asset [symbol] <label>"}}
	path := filepath.Join(t.TempDir(), "report.md")
	if err := Generate("Case [example]", g, facts, nil, path); err != nil {
		t.Fatal(err)
	}
	report, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"Case &#91;example&#93;", "Asset &#91;symbol&#93; &lt;label&gt;"} {
		if !strings.Contains(string(report), want) {
			t.Fatalf("missing safe text %q", want)
		}
	}
}
