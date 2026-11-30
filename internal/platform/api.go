package platform

import (
	"context"
	"net"
	"net/http"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/d3xm0s/chainhound/internal/arsenal"
	"github.com/d3xm0s/chainhound/internal/bridge"
	"github.com/d3xm0s/chainhound/internal/casefile"
	"github.com/d3xm0s/chainhound/internal/chainreg"
	"github.com/d3xm0s/chainhound/internal/chains"
	"github.com/d3xm0s/chainhound/internal/evmx"
	"github.com/d3xm0s/chainhound/internal/intel"
	"github.com/d3xm0s/chainhound/internal/osint"
	"github.com/d3xm0s/chainhound/internal/pricex"
	"github.com/d3xm0s/chainhound/internal/safe"
	"github.com/d3xm0s/chainhound/internal/txscan"
)

// register - the API surface of the hub
func (h *Hub) register() {
	h.handle("GET", "/api/v1/meta", h.apiMeta)
	h.handle("GET", "/api/v1/resolve", h.apiResolve)
	h.handle("GET", "/api/v1/address", h.apiAddress)
	h.handle("GET", "/api/v1/mentions", h.apiMentions)
	h.handle("GET", "/api/v1/tx", h.apiTx)
	h.handle("GET", "/api/v1/bridge", h.apiBridge)
	h.handle("GET", "/api/v1/archive", h.apiArchive)
	h.registerAuth()
	h.registerMonitor()
	h.registerCases()
	h.registerKeys()
}

const bridgeDiagnosticsEnv = "CHAINHOUND_BRIDGE_DIAGNOSTICS"

func (h *Hub) apiMeta(w http.ResponseWriter, _ *http.Request, _ params) {
	meta := map[string]any{
		"version":   Version,
		"chains":    chainreg.All(),
		"sources":   intel.Sources(),
		"playbook":  arsenal.Playbook(),
		"monitor":   h.monitor != nil,
		"cases":     h.cases != nil,
		"data_note": h.dataErr,
		"protected": h.protected(),
	}
	if os.Getenv(bridgeDiagnosticsEnv) == "1" {
		meta["bridges"] = bridge.Providers()
	}
	reply(w, http.StatusOK, meta)
}

// subject kinds the search box understands
const (
	kindAddress = "address"
	kindTx      = "tx"
	kindURL     = "url"
	kindENS     = "ens"
	kindQuery   = "query"
)

var (
	reEVMTx    = regexp.MustCompile(`^0x[0-9a-fA-F]{64}$`)
	reHexTx    = regexp.MustCompile(`^[0-9a-fA-F]{64}$`)
	reSolTx    = regexp.MustCompile(`^[1-9A-HJ-NP-Za-km-z]{80,90}$`)
	reTonTx    = regexp.MustCompile(`^[A-Za-z0-9+/_-]{43}=$`)
	reENS      = regexp.MustCompile(`^[a-z0-9-]{1,63}(\.[a-z0-9-]{1,63})*\.eth$`)
	reHostname = regexp.MustCompile(`^[a-zA-Z0-9-]{1,63}(\.[a-zA-Z0-9-]{1,63})+$`)
)

// subject - what the investigator typed, classified
type subject struct {
	Kind    string `json:"kind"`
	Value   string `json:"value"`
	Chain   string `json:"chain,omitempty"`   // address family or the network of an ENS name
	Address string `json:"address,omitempty"` // filled when an ENS name resolved
	Note    string `json:"note,omitempty"`
}

// classify - decide what kind of subject a search string is, without any network call
func classify(q string) subject {
	q = strings.TrimSpace(q)
	switch {
	case q == "":
		return subject{Kind: kindQuery}
	case reEVMTx.MatchString(q), reHexTx.MatchString(q), reSolTx.MatchString(q), reTonTx.MatchString(q):
		return subject{Kind: kindTx, Value: q}
	}
	if family := chains.Detect(chains.UserAddress(q)); family != "" {
		return subject{Kind: kindAddress, Value: q, Chain: family}
	}
	low := strings.ToLower(q)
	if reENS.MatchString(low) {
		return subject{Kind: kindENS, Value: low, Chain: "ethereum"}
	}
	if strings.Contains(q, "://") || (reHostname.MatchString(q) && net.ParseIP(q) == nil) {
		if u := arsenal.NormalizeURL(q); u != "" {
			return subject{Kind: kindURL, Value: u}
		}
	}
	if len(q) > 200 {
		q = q[:200]
	}
	return subject{Kind: kindQuery, Value: q}
}

func (h *Hub) apiResolve(w http.ResponseWriter, r *http.Request, _ params) {
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	s := classify(q)
	if hint := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("chain"))); hint != "" {
		if hint == chainreg.FamilyEVM {
			hint = "ethereum"
		}
		scope, ok := chainreg.ByKey(hint)
		if !ok {
			fail(w, http.StatusBadRequest, "unknown network")
			return
		}
		if addr := chains.UserAddressOnNetwork(q, scope.Key); addr != "" {
			s = subject{Kind: kindAddress, Value: addr, Chain: scope.Key}
		} else if txscan.ValidHashForChain(q, scope.Key) {
			s = subject{Kind: kindTx, Value: q, Chain: scope.Key}
		} else if s.Kind == kindAddress || s.Kind == kindTx || (s.Kind == kindENS && scope.Key != "ethereum") {
			fail(w, http.StatusBadRequest, "the selected network does not support this input")
			return
		}
	}
	if s.Kind == kindENS {
		ctx, cancel := context.WithTimeout(r.Context(), 12*time.Second)
		defer cancel()
		address, err := intel.ResolveEthereumAddress(ctx, s.Value)
		switch {
		case err != nil:
			s.Note = "name service could not verify this record: " + err.Error()
		case address == "":
			s.Note = "the name does not resolve to an address"
		default:
			s.Address = address
		}
	}
	reply(w, http.StatusOK, s)
}

// label - compact attribution attached to addresses in API answers
type label struct {
	Name     string   `json:"name,omitempty"`
	Category string   `json:"category,omitempty"`
	Flags    []string `json:"flags,omitempty"`
}

func toLabel(e *intel.Entity) (label, bool) {
	if e == nil || (e.Name == "" && e.Category == "" && len(e.Flags) == 0) {
		return label{}, false
	}
	l := label{Name: e.Name, Category: e.Category}
	for _, f := range e.Flags {
		l.Flags = append(l.Flags, f.Code)
	}
	return l, true
}

// presenceRow - one EVM network of an address with its USD value
type presenceRow struct {
	evmx.ChainPresence
	USD      float64 `json:"usd"`
	CanTrace bool    `json:"can_trace,omitempty"`
}

type addressCard struct {
	Role      *osint.GraphAttribution `json:"role,omitempty"`
	Network   string                  `json:"network"`
	CanTrace  bool                    `json:"can_trace,omitempty"`
	Address   string                  `json:"address"`
	Family    string                  `json:"family"`
	Explorer  string                  `json:"explorer"`
	Entity    *intel.Entity           `json:"entity"`
	Presence  []presenceRow           `json:"presence,omitempty"`
	Info      *chains.AddressInfo     `json:"info,omitempty"`
	InfoError string                  `json:"info_error,omitempty"`
	InfoUSD   float64                 `json:"info_usd,omitempty"`
	TotalUSD  float64                 `json:"total_usd"`
	PriceNote string                  `json:"price_note,omitempty"`
}

// addressNetwork resolves the network of the attribution lookup. EVM without a
// network keeps the original Ethereum default. An explicit hint must match.
func addressNetwork(family, hint string) (chainreg.Chain, bool) {
	hint = strings.ToLower(strings.TrimSpace(hint))
	if hint == "" || hint == family {
		hint = family
		if family == chainreg.FamilyEVM {
			hint = "ethereum"
		}
	}
	chain, ok := chainreg.ByKey(hint)
	return chain, ok && (chain.Key == family || family == chainreg.FamilyEVM && chain.Family == family)
}

// apiAddress - everything the hub knows about one address in a single answer
func (h *Hub) apiAddress(w http.ResponseWriter, r *http.Request, _ params) {
	addr := strings.TrimSpace(r.URL.Query().Get("address"))
	hint := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("chain")))
	lookupAddress := chains.UserAddressOnNetwork(addr, hint)
	if lookupAddress == "" {
		if hint != "" && chains.UserAddress(addr) != "" {
			fail(w, http.StatusBadRequest, "network does not support this address format")
		} else {
			fail(w, http.StatusBadRequest, "unrecognized address format")
		}
		return
	}
	family := chains.Detect(lookupAddress)
	if scope, ok := chainreg.ByKey(hint); ok && scope.Family != chainreg.FamilyEVM {
		family = scope.Key
	}
	ctx, cancel := context.WithTimeout(r.Context(), apiTimeout)
	defer cancel()

	network, ok := addressNetwork(family, hint)
	if !ok {
		fail(w, http.StatusBadRequest, "network does not support this address format")
		return
	}
	card := addressCard{Address: lookupAddress, Family: family, Network: network.Key,
		CanTrace: chains.AdapterFor(network.Key) != nil, Explorer: chainreg.AddressURL(network.Key, lookupAddress)}

	if role, ok := osint.GraphAttributionOnChain(lookupAddress, network.Key); ok {
		card.Role = &role
	}

	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		defer safe.Recover(func(f error) {
			card.Entity = &intel.Entity{Address: addr, Chain: network.Key, Errors: map[string]string{"lookup": f.Error()}}
		})
		card.Entity = intel.Lookup(ctx, network.Key, lookupAddress)
	}()

	if family == "evm" {
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer safe.Recover(nil)
			for _, p := range evmx.Presence(ctx, lookupAddress) {
				card.Presence = append(card.Presence, presenceRow{ChainPresence: p, CanTrace: chains.AdapterFor(p.Chain) != nil})
			}
		}()
	} else {
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer safe.Recover(func(f error) { card.InfoError = f.Error() })
			info, err := adapterInfo(ctx, family, lookupAddress)
			if err != nil {
				card.InfoError = err.Error()
				return
			}
			card.Info = info
		}()
	}
	wg.Wait()

	h.valueAddress(ctx, &card)
	reply(w, http.StatusOK, card)
}

// adapterInfo - balance snapshot through the chain adapters, bounded by the context
func adapterInfo(ctx context.Context, family, addr string) (*chains.AddressInfo, error) {
	adapter := chains.AdapterFor(family)
	if adapter == nil {
		return nil, context.Canceled
	}
	type result struct {
		info *chains.AddressInfo
		err  error
	}
	ch := make(chan result, 1)
	go func() {
		defer safe.Recover(func(f error) { ch <- result{nil, f} })
		info, err := adapter.Info(addr)
		ch <- result{info, err}
	}()
	select {
	case res := <-ch:
		return res.info, res.err
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// valueAddress - price the holdings at the current rates
func (h *Hub) valueAddress(ctx context.Context, card *addressCard) {
	var keys []string
	for _, p := range card.Presence {
		if !p.Active {
			continue
		}
		keys = append(keys, pricex.NativeKey(p.Chain))
		for _, t := range p.Tokens {
			keys = append(keys, pricex.TokenKey(p.Chain, t.AssetAddr))
		}
	}
	if card.Info != nil {
		keys = append(keys, pricex.NativeKey(card.Info.Chain))
	}
	rates, err := pricex.At(ctx, 0, keys)
	if err != nil && len(rates) == 0 {
		card.PriceNote = "rates unavailable: " + err.Error()
		return
	}
	for i := range card.Presence {
		p := &card.Presence[i]
		p.USD = p.Native * rates[pricex.NativeKey(p.Chain)]
		for _, t := range p.Tokens {
			p.USD += t.Amount * rates[pricex.TokenKey(p.Chain, t.AssetAddr)]
		}
		card.TotalUSD += p.USD
	}
	if card.Info != nil {
		card.InfoUSD = card.Info.Balance * rates[pricex.NativeKey(card.Info.Chain)]
		card.TotalUSD += card.InfoUSD
	}
}

type txAnswer struct {
	*txscan.Result
	Labels        map[string]label            `json:"labels"` // for callers inspecting a single network
	LabelsByChain map[string]map[string]label `json:"labels_by_chain"`
}

func (a *txAnswer) setLabels(chain string, labels map[string]label) {
	a.LabelsByChain[chain] = labels
	if len(a.Txs) == 1 {
		a.Labels = labels
	}
}

// apiTx - decode a transaction on whatever chain it lives, then label and price it
func (h *Hub) apiTx(w http.ResponseWriter, r *http.Request, _ params) {
	hash := strings.TrimSpace(r.URL.Query().Get("hash"))
	hint := strings.TrimSpace(r.URL.Query().Get("chain"))
	if classify(hash).Kind != kindTx && !txscan.ValidHashForChain(hash, hint) {
		fail(w, http.StatusBadRequest, "unrecognized transaction hash format")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), apiTimeout)
	defer cancel()

	res, err := txscan.Inspect(ctx, hash, hint)
	if err != nil {
		fail(w, http.StatusBadRequest, err.Error())
		return
	}
	if res.Txs == nil {
		res.Txs = []txscan.Tx{}
	}
	ans := txAnswer{Result: res, Labels: map[string]label{}, LabelsByChain: map[string]map[string]label{}}

	var wg sync.WaitGroup
	var mu sync.Mutex
	for i := range res.Txs {
		tx := &res.Txs[i]
		wg.Add(2)
		go func() {
			defer wg.Done()
			defer safe.Recover(nil) // the transaction is shown without prices
			priceTx(ctx, tx)
		}()
		go func() {
			defer wg.Done()
			defer safe.Recover(nil) // the transaction is shown without labels
			found := intel.LookupMany(ctx, tx.Chain, txAddresses(tx, 80))
			labels := map[string]label{}
			for addr, e := range found {
				if l, ok := toLabel(e); ok {
					labels[addr] = l
				}
			}
			mu.Lock()
			ans.setLabels(tx.Chain, labels)
			mu.Unlock()
		}()
	}
	wg.Wait()
	reply(w, http.StatusOK, ans)
}

// txAddresses - distinct parties of a transaction, capped
func txAddresses(tx *txscan.Tx, limit int) []string {
	seen := map[string]bool{}
	var out []string
	add := func(a string) {
		if a == "" || seen[a] || len(out) >= limit || chains.Detect(a) == "" {
			return
		}
		seen[a] = true
		out = append(out, a)
	}
	add(tx.From)
	add(tx.To)
	for _, m := range tx.Movements {
		add(m.From)
		add(m.To)
	}
	return out
}

// priceTx - value every movement at the rate of the moment the transaction settled
func priceTx(ctx context.Context, tx *txscan.Tx) {
	keyOf := func(m txscan.Movement) string {
		if m.Kind == txscan.KindNFT {
			return ""
		}
		if m.AssetAddr == "" {
			return pricex.NativeKey(tx.Chain)
		}
		return pricex.TokenKey(tx.Chain, m.AssetAddr)
	}
	var keys []string
	for _, m := range tx.Movements {
		keys = append(keys, keyOf(m))
	}
	rates, _ := pricex.At(ctx, tx.Timestamp, keys)
	for i := range tx.Movements {
		if rate, ok := rates[keyOf(tx.Movements[i])]; ok {
			tx.Movements[i].AmountUSD = tx.Movements[i].Amount * rate
		}
	}
}

// apiBridge - resolve a cross-chain transfer by transaction hash, or list the transfers of a wallet
func (h *Hub) apiBridge(w http.ResponseWriter, r *http.Request, _ params) {
	q := r.URL.Query()
	ctx, cancel := context.WithTimeout(r.Context(), apiTimeout)
	defer cancel()

	var (
		res *bridge.Result
		err error
	)
	switch {
	case q.Get("hash") != "":
		hash := strings.TrimSpace(q.Get("hash"))
		if classify(hash).Kind != kindTx {
			fail(w, http.StatusBadRequest, "unrecognized transaction hash format")
			return
		}
		res, err = bridge.Resolve(ctx, hash)
	case q.Get("address") != "":
		addr := chains.UserAddress(q.Get("address"))
		if addr == "" {
			fail(w, http.StatusBadRequest, "unrecognized address format")
			return
		}
		limit, _ := strconv.Atoi(q.Get("limit"))
		res, err = bridge.Wallet(ctx, addr, limit)
	default:
		fail(w, http.StatusBadRequest, "pass a transaction hash or a wallet address")
		return
	}
	if err != nil {
		fail(w, http.StatusBadRequest, err.Error())
		return
	}
	reply(w, http.StatusOK, presentBridgeResult(res, os.Getenv(bridgeDiagnosticsEnv) == "1"))
}

// The hub publishes route evidence and aggregate coverage. The full adapter
// diagnostics are available locally through the bridge command.
type bridgeCoverage struct {
	Checked int `json:"checked"`
	Total   int `json:"total"`
}

type bridgeRoute struct {
	Protocol    string     `json:"protocol,omitempty"`
	Status      string     `json:"status"`
	Source      bridge.Leg `json:"source"`
	Destination bridge.Leg `json:"destination"`
	ExplorerURL string     `json:"explorer_url,omitempty"`
	Note        string     `json:"note,omitempty"`
	PayoutProof string     `json:"payout_proof,omitempty"`
}

type bridgeReport struct {
	Query     string         `json:"query"`
	Kind      string         `json:"kind"`
	Transfers []bridgeRoute  `json:"transfers"`
	Coverage  bridgeCoverage `json:"coverage"`
}

func presentBridgeResult(res *bridge.Result, diagnostics bool) any {
	var coverage bridgeCoverage
	for _, attempt := range res.Attempts {
		if attempt.Skipped {
			continue
		}
		coverage.Total++
		if attempt.Error == "" {
			coverage.Checked++
		}
	}
	if diagnostics {
		if res.Transfers == nil {
			res.Transfers = []bridge.Transfer{}
		}
		if res.Attempts == nil {
			res.Attempts = []bridge.Attempt{}
		}
		sort.SliceStable(res.Attempts, func(i, j int) bool {
			a, b := res.Attempts[i], res.Attempts[j]
			if a.Found != b.Found {
				return a.Found
			}
			if a.Skipped != b.Skipped {
				return !a.Skipped
			}
			return a.Name < b.Name
		})
		return struct {
			*bridge.Result
			Coverage bridgeCoverage `json:"coverage"`
		}{res, coverage}
	}
	report := bridgeReport{
		Query: res.Query, Kind: res.Kind, Coverage: coverage,
		Transfers: make([]bridgeRoute, 0, len(res.Transfers)),
	}
	for _, tr := range res.Transfers {
		note := tr.Note
		for _, attempt := range res.Attempts {
			if attempt.Found && attempt.Name != "" {
				note = strings.ReplaceAll(note, attempt.Name+" names ", "An alternative record names ")
			}
		}
		report.Transfers = append(report.Transfers, bridgeRoute{
			Protocol: tr.Protocol, Status: tr.Status, Source: tr.Source, Destination: tr.Dest,
			ExplorerURL: tr.ExplorerURL, Note: note, PayoutProof: tr.PayoutProof,
		})
	}
	return report
}

// apiArchive - what the web archive holds for a page
func (h *Hub) apiArchive(w http.ResponseWriter, r *http.Request, _ params) {
	page := casefile.NormalizeURL(r.URL.Query().Get("url"))
	if page == "" {
		fail(w, http.StatusBadRequest, "pass an http or https URL")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), apiTimeout)
	defer cancel()
	hist, err := casefile.Wayback{}.History(ctx, page)
	if err != nil {
		reply(w, http.StatusOK, map[string]any{"history": hist, "error": "archive index did not answer: " + err.Error()})
		return
	}
	reply(w, http.StatusOK, map[string]any{"history": hist})
}
