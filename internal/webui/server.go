// Chainhound - multi-chain investigation engine
// Author: d3xm0s <null0x1sec@proton.me>

package webui

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"

	"github.com/d3xm0s/chainhound/internal/chains"
	"github.com/d3xm0s/chainhound/internal/deanon"
	"github.com/d3xm0s/chainhound/internal/heuristics"
	"github.com/d3xm0s/chainhound/internal/osint"
	"github.com/d3xm0s/chainhound/internal/profile"
	"github.com/d3xm0s/chainhound/internal/trace"
)

//go:embed index.html
var indexPage []byte

type traceResponse struct {
	Graph    *trace.Graph         `json:"graph"`
	Findings []heuristics.Finding `json:"findings"`
}

type scanResponse struct {
	Chain    string               `json:"chain"`
	Info     *chains.AddressInfo  `json:"info,omitempty"`
	Networks []chains.AddressInfo `json:"networks,omitempty"`
	Label    *osint.Label         `json:"label,omitempty"`
	Error    string               `json:"error,omitempty"`
}

// Serve - run the local dashboard
func Serve(listen string) error {
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Write(indexPage)
	})
	mux.HandleFunc("/api/trace", handleTrace)
	mux.HandleFunc("/api/scan", handleScan)
	mux.HandleFunc("/api/profile", handleProfile)
	mux.HandleFunc("/api/deanon", handleDeanon)
	mux.HandleFunc("/api/prices", handlePrices)

	fmt.Printf("[chainhound] dashboard live at http://%s\n", listen)
	return http.ListenAndServe(listen, mux)
}

func handleTrace(w http.ResponseWriter, r *http.Request) {
	addr := r.URL.Query().Get("address")
	if chains.Detect(addr) == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "unrecognized address format"})
		return
	}
	depth, _ := strconv.Atoi(r.URL.Query().Get("depth"))
	maxNodes, _ := strconv.Atoi(r.URL.Query().Get("max"))
	minAmount, _ := strconv.ParseFloat(r.URL.Query().Get("min"), 64)

	g := trace.Trace(addr, trace.Options{
		Depth:     depth,
		MaxNodes:  maxNodes,
		MinAmount: minAmount,
		TxLimit:   25,
	})
	writeJSON(w, http.StatusOK, traceResponse{
		Graph:    g,
		Findings: heuristics.Analyze(g, r.URL.Query().Get("lang")),
	})
}

func handleScan(w http.ResponseWriter, r *http.Request) {
	addr := r.URL.Query().Get("address")
	chain := chains.Detect(addr)
	if chain == "" {
		writeJSON(w, http.StatusBadRequest, scanResponse{Error: "unrecognized address format"})
		return
	}
	resp := scanResponse{Chain: chain}
	if l, ok := osint.Lookup(addr); ok {
		resp.Label = &l
	}
	adapter := chains.AdapterFor(chain)
	if evm, ok := adapter.(*chains.EVM); ok {
		resp.Networks = evm.NetworkActivity(addr)
	} else {
		info, err := adapter.Info(addr)
		if err != nil {
			resp.Error = err.Error()
		} else {
			resp.Info = info
		}
	}
	writeJSON(w, http.StatusOK, resp)
}

func handleProfile(w http.ResponseWriter, r *http.Request) {
	addr := r.URL.Query().Get("address")
	if chains.Detect(addr) == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "unrecognized address format"})
		return
	}
	p, err := profile.Build(addr)
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]interface{}{"error": err.Error(), "profile": p})
		return
	}
	writeJSON(w, http.StatusOK, p)
}

func handleDeanon(w http.ResponseWriter, r *http.Request) {
	addr := r.URL.Query().Get("address")
	if chains.Detect(addr) == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "unrecognized address format"})
		return
	}
	rep, err := deanon.Build(addr)
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, rep)
}

func writeJSON(w http.ResponseWriter, code int, v interface{}) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(v)
}
