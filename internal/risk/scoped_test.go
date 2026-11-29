package risk

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/d3xm0s/chainhound/internal/chains"
)

type testedIncoming struct {
	walletHistory
	calls []string
}

func (r *testedIncoming) IncomingTransfers(ctx context.Context, address, asset string, before int64, limit int) ([]chains.Transfer, chains.Coverage) {
	r.calls = append(r.calls, fmt.Sprintf("%s/%d/%d", asset, before, limit))
	return nil, chains.Coverage{Attempted: 1, Succeeded: 1}
}

func TestRiskSeparatesScopesForTwoAssetsAtOneWallet(t *testing.T) {
	const root = "0x1111111111111111111111111111111111111111"
	const peer = "0x2222222222222222222222222222222222222222"
	f := &testedIncoming{walletHistory: walletHistory{root: {
		{From: peer, To: root, Amount: 1, AssetID: "one", Chain: "ethereum", Timestamp: 100},
		{From: peer, To: root, Amount: 1, AssetID: "two", Chain: "ethereum", Timestamp: 110},
		{From: peer, To: root, Amount: 1, AssetID: "one", Chain: "ethereum", Timestamp: 120},
	}}}
	report, err := score(context.Background(), root, 2, func(string) chains.Adapter { return f }, nil)
	if err != nil || report.Sources != 2 || strings.Join(f.calls, ",") != "one/100/60,two/110/60,one/120/60" {
		t.Fatal(f.calls, report, err)
	}
	f.calls = nil
	if _, err = score(context.Background(), root, 1, func(string) chains.Adapter { return f }, nil); err != nil || len(f.calls) != 0 {
		t.Fatal(err, f.calls)
	}
}
