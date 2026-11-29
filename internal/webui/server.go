package webui

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"strconv"
	"time"

	"github.com/d3xm0s/chainhound/internal/chainreg"
	"github.com/d3xm0s/chainhound/internal/chains"
	"github.com/d3xm0s/chainhound/internal/connection"
	"github.com/d3xm0s/chainhound/internal/deanon"
	"github.com/d3xm0s/chainhound/internal/demix"
	"github.com/d3xm0s/chainhound/internal/evmx"
	"github.com/d3xm0s/chainhound/internal/fingerprint"
	"github.com/d3xm0s/chainhound/internal/heuristics"
	"github.com/d3xm0s/chainhound/internal/netx"
	"github.com/d3xm0s/chainhound/internal/osint"
	"github.com/d3xm0s/chainhound/internal/profile"
	"github.com/d3xm0s/chainhound/internal/risk"
	"github.com/d3xm0s/chainhound/internal/trace"
	"github.com/d3xm0s/chainhound/internal/workprogress"
)

//go:embed index.html
var indexPage []byte

//go:embed graph.js
var graphScript []byte

//go:embed graph-entities.js
var graphEntityScript []byte

//go:embed tab-progress.js
var tabProgressScript []byte

//go:embed graph-history.js
var fullHistoryScript []byte

//go:embed fingerprint-movements.js
var fingerprintMovementScript []byte

//go:embed first-activity.js
var firstActivityScript []byte

//go:embed demix-pool.js
var demixPoolScript []byte

type traceResponse struct {
	Graph    *trace.Graph         `json:"graph"`
	Findings []heuristics.Finding `json:"findings"`
}

type scanResponse struct {
	Chain    string               `json:"chain"`
	Info     *chains.AddressInfo  `json:"info,omitempty"`
	Networks []chains.AddressInfo `json:"networks,omitempty"`
	Label    *osint.Label         `json:"label,omitempty"`
	Coverage *chains.Coverage     `json:"coverage,omitempty"`
	Error    string               `json:"error,omitempty"`
}

// Serve - run the local dashboard
func Serve(listen string) error {
	fmt.Printf("[chainhound] dashboard live at http://%s\n", listen)
	// Bound slow uploads while allowing long-lived progress and alert responses.
	server := &http.Server{
		Addr:              listen,
		Handler:           withPlatform(newHandler()),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       30 * time.Second,
		IdleTimeout:       2 * time.Minute,
		MaxHeaderBytes:    64 << 10,
	}
	return server.ListenAndServe()
}

func newHandler() http.Handler {
	templates := make(map[string]string)
	for _, chain := range chainreg.All() {
		if chain.TxLinkURL != "" {
			templates[chain.Key] = chain.TxLinkURL
		}
	}
	config, _ := json.Marshal(templates)
	page := bytes.Replace(indexPage, []byte(`id="tx-explorers">{}`), append([]byte(`id="tx-explorers">`), config...), 1)
	attributions, _ := json.Marshal(osint.GraphAttributionCatalog())
	page = bytes.Replace(page, []byte(`id="graph-attributions">{}`), append([]byte(`id="graph-attributions">`), attributions...), 1)
	mux := http.NewServeMux()
	serveScript := func(name string, script []byte) {
		mux.HandleFunc("/"+name, func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodGet && r.Method != http.MethodHead {
				w.Header().Set("Allow", "GET, HEAD")
				http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
				return
			}
			w.Header().Set("Content-Type", "application/javascript; charset=utf-8")
			w.Header().Set("Cache-Control", "no-cache, must-revalidate")
			http.ServeContent(w, r, name, time.Time{}, bytes.NewReader(script))
		})
	}
	serveScript("graph.js", graphScript)
	serveScript("graph-entities.js", graphEntityScript)
	serveScript("tab-progress.js", tabProgressScript)
	serveScript("graph-history.js", fullHistoryScript)
	serveScript("first-activity.js", firstActivityScript)
	serveScript("demix-pool.js", demixPoolScript)
	serveScript("fingerprint-movements.js", fingerprintMovementScript)
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-cache, must-revalidate")
		w.Write(page)
	})
	readOnly := func(path string, fn http.HandlerFunc) {
		mux.HandleFunc(path, func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodGet {
				w.Header().Set("Allow", http.MethodGet)
				writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "use GET"})
				return
			}
			fn(w, r)
		})
	}
	readOnly("/api/trace", handleTrace)
	mux.HandleFunc("/api/history", historyHandler(readHistoryPage))
	mux.HandleFunc("/history/snapshot", snapshotView(chains.ReadSavedHistoryWindow))
	mux.HandleFunc("/api/history/snapshots", savedHistoryIndex)
	mux.HandleFunc("/api/connection", connectionHandler(connection.NewProvider()))
	readOnly("/api/scan", handleScan)
	readOnly("/api/profile", handleProfile)
	readOnly("/api/deanon", handleDeanon)
	readOnly("/api/risk", handleRisk)
	readOnly("/api/demix", handleDemix)
	mux.HandleFunc("/api/demix/pool-events", demixPoolEventsHandler(evmx.NewClient(nil), netx.Default.GetJSON))
	readOnly("/api/fingerprint", handleFingerprint)
	mux.HandleFunc("/api/first-activity", firstActivityHandler(chains.ReadEVMFirstActivity))
	mux.HandleFunc("/api/first-activity/sample", handleFirstSample)
	readOnly("/api/prices", handlePrices)

	return mux
}

func handleTrace(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	network := query.Get("chain")
	addr := chains.UserAddressOnNetwork(query.Get("address"), network)
	if _, valid := trace.RootNetwork(addr, network); !valid {
		message := "unrecognized address format"
		if network != "" && chains.UserAddress(query.Get("address")) != "" {
			message = "unsupported chain for this address"
		}
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": message})
		return
	}
	depth, err := strconv.Atoi(query.Get("depth"))
	if query.Get("depth") != "" && (err != nil || depth < 1 || depth > 10) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "depth must be from 1 to 10"})
		return
	}
	maxNodes, err := strconv.Atoi(query.Get("max"))
	if query.Get("max") != "" && (err != nil || maxNodes < 1 || maxNodes > 500) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "max must be from 1 to 500"})
		return
	}
	minAmount, err := strconv.ParseFloat(query.Get("min"), 64)
	if query.Get("min") != "" && (err != nil || minAmount < 0 || math.IsNaN(minAmount) || math.IsInf(minAmount, 0)) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "min must be a finite nonnegative amount"})
		return
	}

	g := trace.TraceContext(r.Context(), addr, trace.Options{
		Network:          network,
		Depth:            depth,
		MaxNodes:         maxNodes,
		MinAmount:        minAmount,
		TxLimit:          25,
		IncludeTransfers: true,
	})
	if r.Context().Err() != nil {
		return
	}
	enrichGraphExchanges(r.Context(), g)
	writeJSON(w, http.StatusOK, traceResponse{
		Graph:    g,
		Findings: heuristics.Analyze(g, r.URL.Query().Get("lang")),
	})
}

func handleScan(w http.ResponseWriter, r *http.Request) {
	addr := chains.UserAddress(r.URL.Query().Get("address"))
	chain := chains.Detect(addr)
	if chain == "" {
		writeJSON(w, http.StatusBadRequest, scanResponse{Error: "unrecognized address format"})
		return
	}
	adapter := chains.AdapterFor(chain)
	serveTabRead(w, r, chains.BalanceReadCount(adapter), func(counter *workprogress.Counter) (any, error) {
		if err := counter.Stage("balance"); err != nil {
			return nil, err
		}
		resp := scanResponse{Chain: chain}
		if l, ok := osint.LookupOnChain(addr, chain); ok {
			resp.Label = &l
		}
		if evm, ok := adapter.(*chains.EVM); ok {
			networks, coverage, err := evm.NetworkActivityProgress(r.Context(), addr, counter.Finish)
			if err != nil {
				return nil, err
			}
			resp.Networks, resp.Coverage = networks, &coverage
			if coverage.Succeeded == 0 {
				resp.Error = "EVM balance sources unavailable"
			}
		} else {
			info, _, err := chains.ReadInfoProgress(r.Context(), adapter, addr, counter.Finish)
			if err != nil {
				resp.Error = err.Error()
			} else {
				resp.Info = info
			}
		}
		if resp.Error != "" {
			return resp, fmt.Errorf("%s", resp.Error)
		}
		return resp, nil
	}, nil)
}

func handleProfile(w http.ResponseWriter, r *http.Request) {
	addr := chains.UserAddress(r.URL.Query().Get("address"))
	if chains.Detect(addr) == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "unrecognized address format"})
		return
	}
	adapter := chains.AdapterFor(chains.Detect(addr))
	if r.Header.Get("Accept") == "application/x-ndjson" {
		w.Header().Set("X-Chainhound-Fingerprint-Units", strconv.Itoa(fingerprint.WorkUnits(adapter)))
	}
	type partialProfile struct {
		*profile.Profile
		Error string `json:"error"`
	}
	serveTabRead(w, r, profile.WorkUnits(adapter), func(counter *workprogress.Counter) (any, error) {
		p, _, err := profile.BuildWithProgress(r.Context(), addr, counter)
		if err != nil {
			if p == nil {
				return nil, err
			}
			return partialProfile{p, err.Error()}, err
		}
		return p, nil
	}, func(report any, err error) any {
		partial, _ := report.(partialProfile)
		return map[string]any{"error": err.Error(), "profile": partial.Profile}
	})
}

func handleDeanon(w http.ResponseWriter, r *http.Request) {
	addr := chains.UserAddress(r.URL.Query().Get("address"))
	if chains.Detect(addr) == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "unrecognized address format"})
		return
	}
	adapter := chains.AdapterFor(chains.Detect(addr))
	serveTabRead(w, r, deanon.WorkUnits(adapter), func(counter *workprogress.Counter) (any, error) {
		rep, err := deanon.BuildWithProgress(r.Context(), addr, counter)
		if err != nil {
			return nil, err
		}
		return rep, nil
	}, nil)
}

func handleRisk(w http.ResponseWriter, r *http.Request) {
	addr := chains.UserAddress(r.URL.Query().Get("address"))
	if chains.Detect(addr) == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "unrecognized address format"})
		return
	}
	depth := 2
	if raw := r.URL.Query().Get("depth"); raw != "" {
		value, err := strconv.Atoi(raw)
		if err != nil || value < 1 || value > 3 {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "risk depth must be from 1 to 3"})
			return
		}
		depth = value
	}
	if r.Header.Get("Accept") == "application/x-ndjson" {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Type", "application/x-ndjson")
		encoder := json.NewEncoder(w)
		flusher := http.NewResponseController(w)
		report, err := risk.ScoreWithProgress(r.Context(), addr, depth, func(p risk.Progress) error {
			if err := encoder.Encode(map[string]risk.Progress{"progress": p}); err != nil {
				return err
			}
			return flusher.Flush()
		})
		if err != nil {
			if r.Context().Err() == nil {
				_ = encoder.Encode(map[string]string{"error": err.Error()})
			}
			return
		}
		_ = encoder.Encode(map[string]*risk.Report{"report": report})
		return
	}
	rep, err := risk.ScoreWithProgress(r.Context(), addr, depth, nil)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, rep)
}

func handleDemix(w http.ResponseWriter, r *http.Request) {
	addr := chains.UserAddress(r.URL.Query().Get("address"))
	if chains.Detect(addr) != "evm" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "expected an Ethereum address"})
		return
	}
	if r.Header.Get("Accept") == "application/x-ndjson" {
		w.Header().Set("Content-Type", "application/x-ndjson")
		w.Header().Set("Cache-Control", "no-store")
		encoder := json.NewEncoder(w)
		controller := http.NewResponseController(w)
		report, err := demix.BuildWithProgress(r.Context(), addr, func(p demix.Progress) error {
			if err := encoder.Encode(map[string]demix.Progress{"progress": p}); err != nil {
				return err
			}
			return controller.Flush()
		})
		if err != nil {
			if r.Context().Err() == nil {
				_ = encoder.Encode(map[string]string{"error": err.Error()})
			}
			return
		}
		_ = encoder.Encode(map[string]*demix.Report{"report": report})
		return
	}
	rep, err := demix.BuildWithProgress(r.Context(), addr, nil)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, rep)
}

func handleFingerprint(w http.ResponseWriter, r *http.Request) {
	addr := chains.UserAddress(r.URL.Query().Get("address"))
	compare := r.URL.Query().Get("compare")
	other := chains.UserAddress(compare)
	if addr == "" || (compare != "" && other == "") {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "unrecognized address format"})
		return
	}
	total := fingerprint.WorkUnits(chains.AdapterFor(chains.Detect(addr)))
	if other != "" {
		total += fingerprint.WorkUnits(chains.AdapterFor(chains.Detect(other))) + 1
	}
	serveTabRead(w, r, total, func(counter *workprogress.Counter) (any, error) {
		a, err := fingerprint.BuildWithProgress(r.Context(), addr, counter)
		if err != nil {
			return nil, err
		}
		if other == "" {
			return a, nil
		}
		b, err := fingerprint.BuildWithProgress(r.Context(), other, counter)
		if err != nil {
			return nil, err
		}
		if err := counter.Stage("compare"); err != nil {
			return nil, err
		}
		result := fingerprint.Compare(a, b)
		return result, counter.Finish("compare", "")
	}, nil)
}

func writeJSON(w http.ResponseWriter, code int, v interface{}) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(v)
}
