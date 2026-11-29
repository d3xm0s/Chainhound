package webui

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestGraphHistoryScriptRoute(t *testing.T) {
	handler := newHandler()
	for _, method := range []string{http.MethodGet, http.MethodHead, http.MethodPost} {
		t.Run(method, func(t *testing.T) {
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, httptest.NewRequest(method, "/graph-history.js", nil))
			if method == http.MethodPost {
				if rec.Code != http.StatusMethodNotAllowed || rec.Header().Get("Allow") != "GET, HEAD" {
					t.Fatalf("unexpected method response: %d, Allow=%q", rec.Code, rec.Header().Get("Allow"))
				}
				return
			}
			if rec.Code != http.StatusOK || !strings.HasPrefix(rec.Header().Get("Content-Type"), "application/javascript") {
				t.Fatalf("unexpected script response: %d, Content-Type=%q", rec.Code, rec.Header().Get("Content-Type"))
			}
			if method == http.MethodGet && (rec.Body.Len() == 0 || !bytes.Equal(rec.Body.Bytes(), fullHistoryScript)) {
				t.Fatal("response does not contain the embedded dashboard script")
			}
			if method == http.MethodHead && rec.Body.Len() != 0 {
				t.Fatal("HEAD returned a body")
			}
		})
	}
}

func TestDashboardAndInvalidAPIInputs(t *testing.T) {
	handler := newHandler()
	for _, tc := range []struct {
		path string
		code int
	}{
		{"/", http.StatusOK},
		{"/missing", http.StatusNotFound},
		{"/api/scan?address=invalid", http.StatusBadRequest},
		{"/api/trace?address=invalid", http.StatusBadRequest},
		{"/api/trace?address=0x1111111111111111111111111111111111111111&chain=bitcoin", http.StatusBadRequest},
		{"/api/trace?address=0x1111111111111111111111111111111111111111&chain=avalanche", http.StatusBadRequest},
		{"/api/trace?address=1BitcoinEaterAddressDontSendf59kuE&chain=ethereum", http.StatusBadRequest},
		{"/api/trace?address=0x1111111111111111111111111111111111111111&chain=unknown", http.StatusBadRequest},
		{"/api/trace?address=0x1111111111111111111111111111111111111111&min=NaN", http.StatusBadRequest},
		{"/api/trace?address=0x1111111111111111111111111111111111111111&depth=999", http.StatusBadRequest},
		{"/api/profile?address=invalid", http.StatusBadRequest},
		{"/api/deanon?address=invalid", http.StatusBadRequest},
		{"/api/risk?address=invalid", http.StatusBadRequest},
		{"/api/risk?address=1BitcoinEaterAddressDontSendf59kuE&depth=4", http.StatusBadRequest},
		{"/api/risk?address=1BitcoinEaterAddressDontSendf59kuE&depth=oops", http.StatusBadRequest},
		{"/api/demix?address=invalid", http.StatusBadRequest},
		{"/api/fingerprint?address=0x1111111111111111111111111111111111111111&compare=invalid", http.StatusBadRequest},
	} {
		t.Run(tc.path, func(t *testing.T) {
			recorder := httptest.NewRecorder()
			handler.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, tc.path, nil))
			if recorder.Code != tc.code {
				t.Fatalf("status %d, want %d", recorder.Code, tc.code)
			}
			if tc.code == http.StatusBadRequest {
				var body map[string]string
				if err := json.Unmarshal(recorder.Body.Bytes(), &body); err != nil || body["error"] == "" {
					t.Fatalf("missing JSON error: %s", recorder.Body.String())
				}
			}
			if tc.path == "/" && !strings.Contains(recorder.Body.String(), `id="graph"`) {
				t.Fatal("dashboard canvas missing")
			}
		})
	}
}

func TestDashboardRejectsMistypedChecksumBeforeReading(t *testing.T) {
	const typo = "0x51e9d833Ecae4E8D9D8Be17300AEE6D3398C135D"
	const other = "0x1111111111111111111111111111111111111111"
	h := newHandler()
	for _, path := range []string{
		"/api/trace?address=" + typo,
		"/api/scan?address=" + typo,
		"/api/history?network=ethereum&feed=native&address=" + typo,
		"/api/profile?address=" + typo,
		"/api/deanon?address=" + typo,
		"/api/risk?address=" + typo,
		"/api/demix?address=" + typo,
		"/api/fingerprint?address=" + typo,
		"/api/fingerprint?address=" + other + "&compare=" + typo,
		"/api/first-activity?chain=ethereum&address=" + typo,
		"/api/connection?from=" + typo + "&to=" + other,
		"/api/connection?from=" + other + "&to=" + typo,
		"/api/demix/pool-events?from_block=1&to_block=2&address=0xa160CdAB225685dA1d56aa342Ad8841c3b53f291",
	} {
		t.Run(path, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			cancel()
			req := httptest.NewRequest(http.MethodGet, path, nil).WithContext(ctx)
			res := httptest.NewRecorder()
			h.ServeHTTP(res, req)
			var body struct{ Error string }
			if res.Code != http.StatusBadRequest || json.Unmarshal(res.Body.Bytes(), &body) != nil || body.Error == "" {
				t.Fatalf("expected an input error, got %d: %s", res.Code, res.Body.String())
			}
		})
	}
}

func TestGraphLoadsEntityCatalogBeforeRendering(t *testing.T) {
	handler := newHandler()
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	_, tail, found := strings.Cut(rec.Body.String(), `id="graph-attributions">`)
	raw, after, closed := strings.Cut(tail, "</script>")
	var catalog map[string]map[string]struct{ Kind string }
	if !found || !closed || json.Unmarshal([]byte(raw), &catalog) != nil ||
		catalog["base"]["0x1231deb6f5749ef6ce6943a275a1d3e7486f4eae"].Kind != "contract" ||
		!strings.Contains(after, `<script src="/graph-entities.js"></script>`) {
		t.Fatal("graph lacks the network-specific catalog or the symbol renderer")
	}
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/graph-entities.js", nil))
	if rec.Code != http.StatusOK || !bytes.Equal(rec.Body.Bytes(), graphEntityScript) {
		t.Fatal("graph entity renderer unavailable")
	}
}

func TestDashboardEmbedsExplorerTemplatesForPersistedTransfers(t *testing.T) {
	rec := httptest.NewRecorder()
	newHandler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	_, part, ok := strings.Cut(rec.Body.String(), `id="tx-explorers">`)
	config, _, closed := strings.Cut(part, "</script>")
	var explorers map[string]string
	if !ok || !closed || json.Unmarshal([]byte(config), &explorers) != nil {
		t.Fatal("dashboard transaction explorer configuration is missing")
	}
	if explorers["litecoin"] != "https://litecoinspace.org/tx/%s" || explorers["ethereum"] != "https://etherscan.io/tx/%s" {
		t.Fatalf("missing explorer templates for transfer cards: %v", explorers)
	}
}

func TestRiskStreamReturnsFinalReportForLocallyLabeledAddress(t *testing.T) {
	const pool = "0x12d66f87a04a9e220743712ce6d9bb1b5616b8fc"
	req := httptest.NewRequest(http.MethodGet, "/api/risk?address="+pool, nil)
	req.Header.Set("Accept", "application/x-ndjson")
	w := httptest.NewRecorder()
	newHandler().ServeHTTP(w, req)
	if w.Code != http.StatusOK || w.Header().Get("Content-Type") != "application/x-ndjson" {
		t.Fatalf("unexpected stream headers %d, %v", w.Code, w.Header())
	}
	decoder := json.NewDecoder(w.Body)
	var status struct {
		Progress struct {
			Stage            string
			Completed, Total int
			Finished         bool
		}
	}
	if err := decoder.Decode(&status); err != nil || status.Progress.Stage != "labels" || !status.Progress.Finished ||
		status.Progress.Completed != 1 || status.Progress.Total != 1 {
		t.Fatalf("unexpected local-label progress %+v, err %v", status, err)
	}
	var msg struct {
		Report struct {
			Address string `json:"address"`
			Basis   string `json:"basis"`
		} `json:"report"`
	}
	if err := decoder.Decode(&msg); err != nil || msg.Report.Address != pool || msg.Report.Basis != "local-label" {
		t.Fatalf("unexpected report %+v, err %v", msg, err)
	}
	if err := decoder.Decode(&msg); err != io.EOF {
		t.Fatalf("unexpected data after report: %v", err)
	}
}

func TestGraphLoadsLocalScriptAndRejectsWritesToReadRoutes(t *testing.T) {
	h := newHandler()
	home := httptest.NewRecorder()
	h.ServeHTTP(home, httptest.NewRequest("GET", "/", nil))
	if bytes.Contains(home.Body.Bytes(), []byte("<script>")) || !strings.Contains(home.Body.String(), `<script src="/graph.js"></script>`) {
		t.Fatal("unexpected executable script on graph page")
	}
	asset := httptest.NewRecorder()
	h.ServeHTTP(asset, httptest.NewRequest("GET", "/graph.js", nil))
	if asset.Code != 200 || len(graphScript) == 0 || !bytes.Equal(asset.Body.Bytes(), graphScript) {
		t.Fatal("graph script unavailable")
	}
	for _, route := range []string{"/api/trace", "/api/scan", "/api/profile", "/api/risk", "/api/demix", "/api/deanon", "/api/fingerprint", "/api/prices"} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("POST", route, nil))
		if w.Code != 405 || w.Header().Get("Allow") != "GET" {
			t.Error("unexpected method accepted", route)
		}
	}
}
