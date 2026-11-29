package walk

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/d3xm0s/chainhound/internal/osint"
)

func TestSharedServicePolicy(t *testing.T) {
	for label, want := range map[osint.Label]bool{
		{Name: "Binance 14", Category: "exchange"}:               true,
		{Name: "Tornado Cash 0.1 ETH", Category: "mixer"}:        true,
		{Name: "Uniswap V4: Pool Manager", Category: "defi"}:     true,
		{Name: "MEV Bot: 0xeff6...167", Category: "service"}:     true,
		{Name: "PulseChain: Omnibridge Proxy"}:                   true,
		{Name: "UniswapV3Pool"}:                                  true,
		{Name: "Aggregation Router V5"}:                          true,
		{Name: "Ronin Bridge Exploiter", Category: "sanctioned"}: false,
		{Name: "Ronin Bridge Exploiter"}:                         false,
		{Name: "Fake_Phishing66021"}:                             false,
		{Name: "Poly Network Exploiter 1", Category: "exploit"}:  false,
		{Name: "GnosisSafeProxy"}:                                false,
		{Name: "vitalik.eth"}:                                    false,
		{Name: "Binance: Hot Wallet 20"}:                         true,
		{Name: "Market Maker: 0xbee...000"}:                      true,
		{Name: "Moon Token: Deployer"}:                           false, // one party, the first place to look after a rug pull
		{Name: "Moon DAO: Treasury"}:                             false,
		{Name: "Presale Wallet"}:                                 false,
		{Name: "Uniswap: Team Multisig"}:                         false,
		{}:                                                       false,
	} {
		if got := SharedService(label); got != want {
			t.Errorf("SharedService(%+v) = %v, want %v", label, got, want)
		}
	}
}

func TestServicesAsksCatalogFirstThenOneBatchPerNetwork(t *testing.T) {
	const tornado = "0x12d66f87a04a9e220743712ce6d9bb1b5616b8fc" // built-in mixer label on ethereum
	const lazarus = "0x098b716b8aaf21512996dc57eb0615e2383e2f96" // built-in attacker: known, not a service
	const pool = "0x000000000004444c5dc75cb358380d2e3de08a90"
	const person = "0x00000000000000000000000000000000000000aa"
	const onBase = "0x00000000000000000000000000000000000000bb"

	var mu sync.Mutex
	batches := map[string][]string{}
	labels := func(_ context.Context, network string, addresses []string) Answer {
		mu.Lock()
		batches[network] = addresses
		mu.Unlock()
		return Answer{Labels: map[string]osint.Label{
			pool:    {Name: "Uniswap V4: Pool Manager", Category: "defi"},
			lazarus: {Name: "must not be consulted for a catalogued address", Category: "exchange"},
			onBase:  {Name: "Aerodrome: Router"},
		}}
	}
	targets := []Target{{tornado, "ethereum"}, {lazarus, "ethereum"}, {pool, "ethereum"}, {person, "ethereum"}, {onBase, "base"}}
	got, blind := Services(context.Background(), labels, targets)
	if len(blind) != 0 {
		t.Errorf("every address was answered for, yet %v is reported as unknown", blind)
	}

	if got[Target{tornado, "ethereum"}] == "" || got[Target{pool, "ethereum"}] != "Uniswap V4: Pool Manager" || got[Target{onBase, "base"}] != "Aerodrome: Router" {
		t.Errorf("services: %v", got)
	}
	if _, ok := got[Target{lazarus, "ethereum"}]; ok {
		t.Error("an address attributed to theft was treated as a service")
	}
	if _, ok := got[Target{person, "ethereum"}]; ok {
		t.Error("an unnamed address was treated as a service")
	}
	if len(batches) != 2 || len(batches["ethereum"]) != 2 || len(batches["base"]) != 1 {
		t.Errorf("public labels must be asked once per network and only for addresses the catalog does not know: %v", batches)
	}

	// without a label source the catalog alone decides
	if alone, blind := Services(context.Background(), nil, targets); len(alone) != 1 || alone[Target{tornado, "ethereum"}] == "" || len(blind) != 0 {
		t.Errorf("catalog only: %v, unknown %v", alone, blind)
	}
}

func TestAddressesNobodyCouldBeAskedAboutAreReported(t *testing.T) {
	const person = "0x00000000000000000000000000000000000000aa"
	const other = "0x00000000000000000000000000000000000000bb"
	const pool = "0x00000000000000000000000000000000000000cc"
	targets := []Target{{person, "ethereum"}, {other, "ethereum"}, {pool, "ethereum"}}

	// a source that never answers costs its deadline and leaves every address unknown
	stuck := func(ctx context.Context, _ string, _ []string) Answer {
		<-ctx.Done()
		return Answer{}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Millisecond)
	defer cancel()
	start := time.Now()
	shared, blind := Services(ctx, stuck, targets)
	if len(shared) != 0 || len(blind) != 3 || blind[0] != targets[0] || blind[2] != targets[2] || time.Since(start) > time.Second {
		t.Errorf("silent source: shared %v, unknown %v after %v", shared, blind, time.Since(start))
	}

	// a source that answers in part says which addresses it could not ask about
	partial := func(_ context.Context, _ string, _ []string) Answer {
		return Answer{
			Labels:  map[string]osint.Label{pool: {Name: "Curve: 3pool", Category: "defi"}},
			Unasked: []string{other, pool, "0x00000000000000000000000000000000000000ff"},
		}
	}
	shared, blind = Services(context.Background(), partial, targets)
	if len(shared) != 1 || len(blind) != 1 || blind[0] != (Target{other, "ethereum"}) {
		t.Errorf("partial answer: shared %v, unknown %v", shared, blind)
	}
}

func TestOnlyTheEVMIndexersAreReadSideBySide(t *testing.T) {
	for _, tc := range []struct {
		networks []string
		want     int
	}{
		{[]string{"ethereum", "base", "evm"}, evmReaders},
		{[]string{"bitcoin"}, 1},
		{[]string{"ethereum", "tron"}, 1},
		{nil, evmReaders},
	} {
		if got := Readers(tc.networks...); got != tc.want {
			t.Errorf("Readers(%v) = %d, want %d", tc.networks, got, tc.want)
		}
	}
}
