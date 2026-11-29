package intel

import (
	"context"
	"errors"
	"strings"
	"sync"
	"time"

	"github.com/d3xm0s/chainhound/internal/netx"
	"github.com/d3xm0s/chainhound/internal/osint"
	"github.com/d3xm0s/chainhound/internal/safe"
)

// source keys, also the values of Tag.Source and Flag.Source
const (
	srcBuiltin        = "builtin"
	srcOFAC           = "ofac"
	srcBlockscout     = "blockscout"
	srcENS            = "ens"
	srcFreeze         = "issuer-freeze"
	srcScamSniffer    = "scamsniffer"
	srcMEWDarklist    = "mew-darklist"
	srcGoPlus         = "goplus"
	srcTronscan       = "tronscan"
	srcXRPScan        = "xrpscan"
	srcTonAPI         = "tonapi"
	srcWalletExplorer = "walletexplorer"
	srcUniswapTokens  = "uniswap-token-list"
)

// sourceInfos - what the interface shows about every source, in merge order
var sourceInfos = []SourceInfo{
	{Key: srcBuiltin, Name: "Built-in labels", URL: "",
		Covers: "curated attribution shipped with the engine: sanctioned actors, exploiters, mixers, exchange wallets", Batch: true},
	{Key: srcOFAC, Name: "OFAC SDN list", URL: "https://sanctionssearch.ofac.treas.gov/",
		Covers: "sanctioned digital currency addresses with the listed entity and program, every asset on the list", Batch: true},
	{Key: srcBlockscout, Name: "Blockscout public tags", URL: "https://www.blockscout.com/",
		Covers: "name tags, entity classes, sanction and freeze marks, notes for EVM addresses", Batch: true},
	{Key: srcENS, Name: "ENS primary names", URL: "https://app.ens.domains/",
		Covers: "forward-confirmed Ethereum primary name, chosen by the holder", Batch: true},
	{Key: srcFreeze, Name: "Stablecoin issuer blacklist", URL: "https://tether.to/",
		Covers: "on-chain freeze status: USDT and USDC on Ethereum, USDC on Base, Arbitrum, Polygon, Optimism, Avalanche, USDT on TRON for single lookups", Batch: true},
	{Key: srcScamSniffer, Name: "ScamSniffer blacklist", URL: "https://github.com/scamsniffer/scam-database",
		Covers: "wallet drainer and phishing addresses on EVM chains", Batch: true},
	{Key: srcMEWDarklist, Name: "MyEtherWallet darklist", URL: "https://github.com/MyEtherWallet/ethereum-lists",
		Covers: "reported scam, phishing and theft addresses with the report text", Batch: true},
	{Key: srcGoPlus, Name: "GoPlus address security", URL: "https://gopluslabs.io/",
		Covers: "risk indicators from security vendors for EVM chains and TRON", Deep: true},
	{Key: srcTronscan, Name: "TRONSCAN tags", URL: "https://tronscan.org/",
		Covers: "public, verified and risk tags of TRON accounts"},
	{Key: srcXRPScan, Name: "XRPSCAN well-known names", URL: "https://xrpscan.com/",
		Covers: "names of known XRP Ledger accounts", Batch: true},
	{Key: srcTonAPI, Name: "tonapi account names", URL: "https://tonapi.io/",
		Covers: "names and scam marks of TON accounts", Batch: true},
	{Key: srcWalletExplorer, Name: "WalletExplorer clusters", URL: "https://www.walletexplorer.com/",
		Covers: "entity names of Bitcoin wallet clusters"},
	{Key: srcUniswapTokens, Name: "Uniswap Default Token List", URL: "https://github.com/Uniswap/default-token-list",
		Covers: "listed token contract names and symbols matched by EVM network and address", Batch: true},
	{Key: srcMetaMaskList, Name: "MetaMask phishing list", URL: "https://github.com/MetaMask/eth-phishing-detect",
		Covers: "host names of phishing sites with an allowlist, used by CheckDomain", Batch: true},
	{Key: srcScamSnifferWeb, Name: "ScamSniffer domain blacklist", URL: "https://github.com/scamsniffer/scam-database",
		Covers: "host names of wallet drainer sites, used by CheckDomain", Batch: true},
}

// sourceOrder - position of a source in the merge order
var sourceOrder = func() map[string]int {
	m := make(map[string]int, len(sourceInfos))
	for i, s := range sourceInfos {
		m[s.Key] = i
	}
	return m
}()

// Sources - every source the package can consult
func Sources() []SourceInfo {
	out := make([]SourceInfo, len(sourceInfos))
	copy(out, sourceInfos)
	return out
}

// query - one batch of same-family addresses handed to a source
type query struct {
	chain    string // chainreg key
	family   string
	subjects []subject
}

// canons - canonical addresses of the batch
func (q *query) canons() []string {
	out := make([]string, len(q.subjects))
	for i, s := range q.subjects {
		out[i] = s.canon
	}
	return out
}

// source - how one origin of attribution is asked
type source struct {
	key        string
	families   map[string]bool // nil serves every family, unknown formats included
	local      bool            // answers from memory: no cache layer, no breaker
	deepOnly   bool            // skipped by batch lookups
	shallowCap int             // most uncached addresses asked per batch lookup, 0 asks all
	timeout    time.Duration
	run        func(ctx context.Context, q *query) (map[string]*facts, error)
}

func families(list ...string) map[string]bool {
	m := make(map[string]bool, len(list))
	for _, f := range list {
		m[f] = true
	}
	return m
}

// registry - sources in merge order; several entries may share a key when one
// source is reached differently per address family
var registry = []*source{
	{key: srcBuiltin, local: true, timeout: time.Second, run: queryBuiltin},
	{key: srcOFAC, local: true, timeout: 8 * time.Second, run: queryOFAC},
	{key: srcBlockscout, families: families(famEVM), timeout: 10 * time.Second, run: queryBlockscout},
	{key: srcENS, families: families(famEVM), timeout: 8 * time.Second, run: queryENS},
	{key: srcFreeze, families: families(famEVM), timeout: 10 * time.Second, run: queryFreezeEVM},
	{key: srcFreeze, families: families(famTron), deepOnly: true, timeout: 10 * time.Second, run: queryFreezeTron},
	{key: srcScamSniffer, families: families(famEVM), local: true, timeout: 8 * time.Second, run: queryScamSniffer},
	{key: srcMEWDarklist, families: families(famEVM), local: true, timeout: 8 * time.Second, run: queryMEWDarklist},
	{key: srcGoPlus, families: families(famEVM, famTron), deepOnly: true, timeout: 12 * time.Second, run: queryGoPlus},
	{key: srcTronscan, families: families(famTron), shallowCap: 40, timeout: 12 * time.Second, run: queryTronscan},
	{key: srcXRPScan, families: families(famXRP), local: true, timeout: 10 * time.Second, run: queryXRPScan},
	{key: srcTonAPI, families: families(famTON), timeout: 10 * time.Second, run: queryTonAPI},
	{key: srcWalletExplorer, families: families(famBitcoin), shallowCap: 20, timeout: 12 * time.Second, run: queryWalletExplorer},
	{key: srcUniswapTokens, families: families(famEVM), local: true, timeout: 8 * time.Second, run: queryUniswapTokens},
}

var (
	client = netx.Default
	cache  = newFactCache()
	trips  = newBreaker()

	// remoteRetries - extra attempts per request; lookups are interactive, one is enough
	remoteRetries = 1
)

func init() {
	// hosts without a published free-tier limit get a polite default gap
	client.SetPace("www.walletexplorer.com", 300*time.Millisecond)
	client.SetPace("apilist.tronscanapi.com", 120*time.Millisecond)
	client.SetPace("tonapi.io", 300*time.Millisecond)
}

// errNotAsked - a rate limited source was not asked for this address in a batch
var errNotAsked = errors.New("not asked in batch mode, look the address up on its own")

// errNotCovered - the source has nothing to say about this network at all;
// it is neither listed as answered nor reported as failed
var errNotCovered = errors.New("network not covered by the source")

// Lookup - everything the sources say about one address, rate limited sources included
// chain is a chainreg key; "evm" or empty lets the address format decide, Ethereum first
func Lookup(ctx context.Context, chain, address string) *Entity {
	res := LookupWith(ctx, chain, []string{address}, Options{Deep: true})
	if e := res[address]; e != nil {
		return e
	}
	return &Entity{Address: address}
}

// LookupMany - label a whole set of addresses, keyed exactly as passed in
// only sources with batch routes or small per-address cost are asked
func LookupMany(ctx context.Context, chain string, addresses []string) map[string]*Entity {
	return LookupWith(ctx, chain, addresses, Options{})
}

// group - addresses of one family on one chain
type group struct {
	family   string
	chain    string
	subjects []subject
	inputs   map[string][]string // canonical address -> inputs that map onto it
}

// outcome - what one source produced for one group
type outcome struct {
	skipped  bool // the source does not cover the group, nothing to report
	facts    map[string]*facts
	notAsked map[string]bool // canonical addresses left out by the batch cap
	failed   map[string]bool // canonical addresses the failure applies to
	err      error
}

// LookupWith - lookup with explicit depth; the map has one entity per distinct input
func LookupWith(ctx context.Context, chain string, addresses []string, opt Options) map[string]*Entity {
	if ctx == nil {
		ctx = context.Background()
	}
	builders := make(map[string]*builder, len(addresses))
	groups := map[string]*group{}
	var order []string

	for _, in := range addresses {
		if _, dup := builders[in]; dup {
			continue
		}
		s := classify(chain, in)
		b := newBuilder(in, s.chain)
		builders[in] = b
		if s.addr == "" {
			b.fail("input", "empty address")
			continue
		}
		gk := s.family + "|" + s.chain
		g := groups[gk]
		if g == nil {
			g = &group{family: s.family, chain: s.chain, inputs: map[string][]string{}}
			groups[gk] = g
			order = append(order, gk)
		}
		if _, seen := g.inputs[s.canon]; !seen {
			g.subjects = append(g.subjects, s)
		}
		g.inputs[s.canon] = append(g.inputs[s.canon], in)
	}

	// every applicable source of every group runs concurrently
	type slot struct {
		gk  string
		idx int
	}
	results := map[slot]*outcome{}
	var (
		mu sync.Mutex
		wg sync.WaitGroup
	)
	for _, gk := range order {
		g := groups[gk]
		for idx, src := range registry {
			if !src.serves(g.family) || (src.deepOnly && !opt.Deep) || (opt.Attribution && notAttribution[src.key]) {
				continue
			}
			wg.Add(1)
			go func(gk string, idx int, src *source, g *group) {
				defer wg.Done()
				defer safe.Recover(func(f error) {
					mu.Lock()
					results[slot{gk, idx}] = &outcome{facts: map[string]*facts{}, err: f, failed: canonSet(g.subjects)}
					mu.Unlock()
				})
				oc := src.ask(ctx, g, opt.Deep)
				mu.Lock()
				results[slot{gk, idx}] = oc
				mu.Unlock()
			}(gk, idx, src, g)
		}
	}
	wg.Wait()

	// merging follows the registry order, so the outcome never depends on timing
	for _, gk := range order {
		g := groups[gk]
		for idx, src := range registry {
			oc := results[slot{gk, idx}]
			if oc == nil || oc.skipped {
				continue
			}
			for _, s := range g.subjects {
				for _, in := range g.inputs[s.canon] {
					b := builders[in]
					switch {
					case oc.notAsked[s.canon]:
						b.fail(src.key, errNotAsked.Error())
					case oc.err != nil && oc.failed[s.canon]:
						b.fail(src.key, describe(oc.err))
					default:
						b.ok(src.key)
					}
					if f := oc.facts[s.canon]; f != nil {
						b.absorb(src.key, f)
					}
				}
			}
		}
	}

	out := make(map[string]*Entity, len(builders))
	for in, b := range builders {
		e := b.finish()
		if e.Chain == "" && len(e.Tags) == 0 && len(e.Flags) == 0 && e.Errors["input"] == "" {
			b.fail("input", "address format not recognized, only local lists were checked")
		}
		out[in] = e
	}
	return out
}

func (s *source) serves(family string) bool {
	return s.families == nil || s.families[family]
}

// ask - answer a group from cache where possible and from the source otherwise
func (s *source) ask(ctx context.Context, g *group, deep bool) *outcome {
	oc := &outcome{facts: map[string]*facts{}}
	ctx, cancel := context.WithTimeout(ctx, s.timeout)
	defer cancel()

	if s.local {
		got, err := s.run(ctx, &query{chain: g.chain, family: g.family, subjects: g.subjects})
		if errors.Is(err, errNotCovered) {
			oc.skipped = true
			return oc
		}
		oc.facts, oc.err = orEmpty(got), err
		if err != nil {
			oc.failed = canonSet(g.subjects)
		}
		return oc
	}

	var pending []subject
	for _, sub := range g.subjects {
		if f, hit := cache.get(cacheKey(s.key, g.chain, sub.canon)); hit {
			if f != nil {
				oc.facts[sub.canon] = f
			}
			continue
		}
		pending = append(pending, sub)
	}
	if len(pending) == 0 {
		return oc
	}
	if !deep && s.shallowCap > 0 && len(pending) > s.shallowCap {
		oc.notAsked = canonSet(pending[s.shallowCap:])
		pending = pending[:s.shallowCap]
	}
	if reason, down := trips.blocked(s.key + "|" + g.family); down {
		oc.err = errors.New("skipped after a recent failure: " + reason)
		oc.failed = canonSet(pending)
		return oc
	}

	got, err := s.run(ctx, &query{chain: g.chain, family: g.family, subjects: pending})
	if errors.Is(err, errNotCovered) {
		oc.skipped = len(oc.facts) == 0
		return oc
	}
	var partial *partialError
	if err != nil {
		oc.err = err
		oc.failed = map[string]bool{}
		// a batch that mostly worked does not put the whole source on pause
		if !errors.As(err, &partial) || 2*len(partial.failed) > len(pending) {
			trips.trip(s.key+"|"+g.family, describe(err))
		}
	}
	for _, sub := range pending {
		f := got[sub.canon]
		answered := err == nil || (partial != nil && !partial.failed[sub.canon])
		if f != nil {
			oc.facts[sub.canon] = f
		}
		if answered {
			cache.put(cacheKey(s.key, g.chain, sub.canon), f)
		} else {
			oc.failed[sub.canon] = true // unknown, not empty: never cached
		}
	}
	return oc
}

func orEmpty(m map[string]*facts) map[string]*facts {
	if m == nil {
		return map[string]*facts{}
	}
	return m
}

func canonSet(subjects []subject) map[string]bool {
	set := make(map[string]bool, len(subjects))
	for _, s := range subjects {
		set[s.canon] = true
	}
	return set
}

// describe - short, renderable reason of a failure
func describe(err error) string {
	switch {
	case err == nil:
		return ""
	case errors.Is(err, context.DeadlineExceeded):
		return "timed out"
	case errors.Is(err, context.Canceled):
		return "canceled"
	}
	return cleanDetail(err.Error())
}

// queryBuiltin - the curated labels shipped with the engine
func queryBuiltin(_ context.Context, q *query) (map[string]*facts, error) {
	out := map[string]*facts{}
	for _, s := range q.subjects {
		label, ok := osint.LookupOnChain(s.addr, s.chain)
		if !ok {
			continue
		}
		f := &facts{}
		f.name(label.Name, weightBuiltin, srcBuiltin, "curated label")
		cat := strings.ToLower(strings.TrimSpace(label.Category))
		f.category(cat)
		switch cat {
		case CatSanctioned:
			f.flag(FlagSanctioned, SeverityHigh, srcBuiltin, "curated label: "+label.Name)
		case CatExploit:
			f.flag(FlagExploit, SeverityHigh, srcBuiltin, "curated label: "+label.Name)
		case CatMixer:
			f.flag(FlagMixer, SeverityMedium, srcBuiltin, "curated label: "+label.Name)
		}
		out[s.canon] = f
	}
	return out, nil
}

// Warm - load the downloadable lists ahead of the first lookup
// a server calls it once at start, the error names the lists that failed
func Warm(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	sets := []*dataset{ofacData, scamSnifferData, mewDarklistData, xrpNamesData, uniswapTokenData}
	errs := make([]error, len(sets))
	var wg sync.WaitGroup
	for i, d := range sets {
		wg.Add(1)
		go func(i int, d *dataset) {
			defer wg.Done()
			defer safe.Recover(func(f error) { errs[i] = errors.New(d.name + ": " + describe(f)) })
			if err := d.ensure(ctx); err != nil {
				errs[i] = errors.New(d.name + ": " + describe(err))
			}
		}(i, d)
	}
	wg.Wait()
	ofacSettle(ctx)
	return errors.Join(errs...)
}

// datasets - every downloadable list of the package
func datasets() []*dataset {
	return []*dataset{ofacData, scamSnifferData, mewDarklistData, xrpNamesData, uniswapTokenData, metamaskDomains, snifferDomains}
}

// busy - a list is being downloaded or upgraded right now
func busy() bool {
	for _, d := range datasets() {
		d.mu.Lock()
		loading := d.inflight != nil
		d.mu.Unlock()
		if loading {
			return true
		}
	}
	ofac.mu.RLock()
	defer ofac.mu.RUnlock()
	return ofac.upgrading
}

// resetState - forget every cached answer and loaded list, tests start clean with it
func resetState() {
	cache.reset()
	trips.reset()
	for _, d := range datasets() {
		d.forget()
	}
	ofac.mu.Lock()
	ofac.index, ofac.origin, ofac.entries, ofac.lastUpgrade = nil, "", 0, time.Time{}
	ofac.mu.Unlock()
}
