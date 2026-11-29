package platform

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/d3xm0s/chainhound/internal/bridge"
	"github.com/d3xm0s/chainhound/internal/casefile"
	"github.com/d3xm0s/chainhound/internal/txscan"
)

const graphHTML = "<!DOCTYPE html><html><body><h1>graph</h1></body></html>"

// newHub - a hub around a stub graph page, with its own data directory
func newHub(t *testing.T) (*httptest.Server, *Hub) {
	t.Helper()
	SetDataDir(t.TempDir())
	graph := http.NewServeMux()
	graph.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		io.WriteString(w, graphHTML)
	})
	graph.HandleFunc("/api/scan", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"legacy":true}`)
	})
	hub := Wrap(graph).(*Hub)
	hub.cases.SetArchiver(stubArchive{})
	srv := httptest.NewServer(hub)
	t.Cleanup(srv.Close)
	return srv, hub
}

type stubArchive struct{}

func (stubArchive) Latest(context.Context, string) (*casefile.Snapshot, error) { return nil, nil }
func (stubArchive) Save(context.Context, string) (*casefile.Snapshot, error)   { return nil, nil }
func (stubArchive) History(context.Context, string) (*casefile.History, error) {
	return &casefile.History{Months: []string{}}, nil
}

type call struct {
	method, path, body string
	header             map[string]string
	host               string
}

func do(t *testing.T, srv *httptest.Server, c call) (*http.Response, string) {
	t.Helper()
	var body io.Reader
	if c.body != "" {
		body = strings.NewReader(c.body)
	}
	if c.method == "" {
		c.method = http.MethodGet
	}
	req, err := http.NewRequest(c.method, srv.URL+c.path, body)
	if err != nil {
		t.Fatal(err)
	}
	if c.body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range c.header {
		req.Header.Set(k, v)
	}
	if c.host != "" {
		req.Host = c.host
	}
	resp, err := srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(resp.Body)
	return resp, string(data)
}

// own - headers of a call made by the hub's own interface
var own = map[string]string{"X-Chainhound": "1"}

func TestForeignHostIsRejected(t *testing.T) {
	srv, _ := newHub(t)
	for _, host := range []string{"evil.example", "evil.example:8080", "127.0.0.1.evil.example", "localhost.evil.example"} {
		for _, path := range []string{"/", "/hub", "/api/v1/meta", "/api/scan"} {
			if resp, _ := do(t, srv, call{path: path, host: host}); resp.StatusCode != http.StatusForbidden {
				t.Errorf("host %q path %q: status %d, want 403", host, path, resp.StatusCode)
			}
		}
	}
	for _, host := range []string{"localhost:8080", "127.0.0.1", "[::1]:8080", "hub.localhost"} {
		if resp, _ := do(t, srv, call{path: "/hub", host: host}); resp.StatusCode != http.StatusOK {
			t.Errorf("loopback name %q: status %d, want 200", host, resp.StatusCode)
		}
	}
}

func TestStateChangesNeedSameOrigin(t *testing.T) {
	srv, _ := newHub(t)
	body := `{"title":"probe"}`
	host := strings.TrimPrefix(srv.URL, "http://")

	denied := []map[string]string{
		nil, // a plain cross-site form post carries no custom header
		{"X-Chainhound": "1", "Sec-Fetch-Site": "cross-site"},
		{"X-Chainhound": "1", "Sec-Fetch-Site": "same-site"},
		{"X-Chainhound": "1", "Origin": "http://evil.example"},
		{"X-Chainhound": "1", "Origin": "null"},
	}
	for i, hdr := range denied {
		if resp, _ := do(t, srv, call{method: "POST", path: "/api/v1/cases", body: body, header: hdr}); resp.StatusCode != http.StatusForbidden {
			t.Errorf("case %d: status %d, want 403", i, resp.StatusCode)
		}
	}
	allowed := []map[string]string{
		own,
		{"X-Chainhound": "1", "Sec-Fetch-Site": "same-origin", "Origin": "http://" + host},
	}
	for i, hdr := range allowed {
		if resp, out := do(t, srv, call{method: "POST", path: "/api/v1/cases", body: body, header: hdr}); resp.StatusCode != http.StatusOK {
			t.Errorf("case %d: status %d (%s), want 200", i, resp.StatusCode, out)
		}
	}
	// reads stay open to the interface without ceremony
	if resp, _ := do(t, srv, call{path: "/api/v1/cases"}); resp.StatusCode != http.StatusOK {
		t.Errorf("GET status %d", resp.StatusCode)
	}
	if resp, _ := do(t, srv, call{method: "POST", path: "/api/v1/cases", header: map[string]string{"X-Chainhound": "1", "Content-Type": "text/plain"}, body: ""}); resp.StatusCode != http.StatusUnsupportedMediaType {
		t.Errorf("non-JSON body: status %d, want 415", resp.StatusCode)
	}
}

func TestCrossSiteReadsAreRejected(t *testing.T) {
	srv, _ := newHub(t)
	for _, path := range []string{"/api/v1/meta", "/api/v1/cases", "/api/scan"} {
		for _, site := range []string{"cross-site", "same-site"} {
			if resp, _ := do(t, srv, call{path: path, header: map[string]string{"Sec-Fetch-Site": site}}); resp.StatusCode != http.StatusForbidden {
				t.Errorf("%s from %s: status %d, want 403", path, site, resp.StatusCode)
			}
		}
		// the interface itself, a typed address and a terminal client keep working
		for _, site := range []string{"same-origin", "none", ""} {
			hdr := map[string]string{}
			if site != "" {
				hdr["Sec-Fetch-Site"] = site
			}
			if resp, _ := do(t, srv, call{path: path, header: hdr}); resp.StatusCode != http.StatusOK {
				t.Errorf("%s with fetch site %q: status %d, want 200", path, site, resp.StatusCode)
			}
		}
	}
	// pages stay reachable by a link from anywhere
	if resp, _ := do(t, srv, call{path: "/hub", header: map[string]string{"Sec-Fetch-Site": "cross-site"}}); resp.StatusCode != http.StatusOK {
		t.Errorf("hub page by a foreign link: status %d", resp.StatusCode)
	}
}

// viaListener - serve one request as if it arrived on the given local address
func viaListener(hub http.Handler, ip, path string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodGet, path, nil)
	req.Host = "localhost:8080" // the recorder default is a foreign name, which the host check rejects on its own
	local := &net.TCPAddr{IP: net.ParseIP(ip), Port: 8080}
	req = req.WithContext(context.WithValue(req.Context(), http.LocalAddrContextKey, net.Addr(local)))
	rec := httptest.NewRecorder()
	hub.ServeHTTP(rec, req)
	return rec
}

func TestNetworkListenerIsClosedByDefault(t *testing.T) {
	t.Setenv(EnvNetwork, "")
	_, hub := newHub(t)
	for _, path := range []string{"/", "/hub", "/api/v1/cases", "/api/scan", "/hub/assets/app.js"} {
		for _, ip := range []string{"192.168.1.20", "10.0.0.5", "0.0.0.0", "2001:db8::1"} {
			if rec := viaListener(hub, ip, path); rec.Code != http.StatusForbidden {
				t.Errorf("%s on %s: status %d, want 403", path, ip, rec.Code)
			}
		}
		for _, ip := range []string{"127.0.0.1", "::1"} {
			if rec := viaListener(hub, ip, path); rec.Code != http.StatusOK {
				t.Errorf("%s on %s: status %d, want 200", path, ip, rec.Code)
			}
		}
	}
}

func TestNetworkListenerOpensOnRequest(t *testing.T) {
	t.Setenv(EnvNetwork, "1")
	_, hub := newHub(t)
	if rec := viaListener(hub, "192.168.1.20", "/api/v1/cases"); rec.Code != http.StatusOK {
		t.Errorf("explicitly allowed network access: status %d, want 200", rec.Code)
	}
}

func TestGraphPageGetsTheRail(t *testing.T) {
	srv, _ := newHub(t)
	resp, body := do(t, srv, call{path: "/"})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status %d", resp.StatusCode)
	}
	want := dockTag + "\n</body>"
	if !strings.Contains(body, want) || !strings.Contains(body, "<h1>graph</h1>") {
		t.Errorf("rail not mounted before the closing body tag: %q", body)
	}
	if strings.Count(body, "rail.js") != 1 {
		t.Errorf("rail mounted %d times", strings.Count(body, "rail.js"))
	}
	if got := resp.Header.Get("Content-Security-Policy"); got != cspGraph {
		t.Errorf("graph csp %q", got)
	}
	if resp.ContentLength != int64(len(body)) {
		t.Errorf("content length %d, body %d", resp.ContentLength, len(body))
	}
	for k, v := range map[string]string{"X-Content-Type-Options": "nosniff", "Referrer-Policy": "no-referrer", "X-Frame-Options": "DENY"} {
		if resp.Header.Get(k) != v {
			t.Errorf("header %s = %q", k, resp.Header.Get(k))
		}
	}
	// everything else of the graph server passes through untouched
	if resp, body := do(t, srv, call{path: "/api/scan"}); resp.StatusCode != http.StatusOK || body != `{"legacy":true}` {
		t.Errorf("legacy api: %d %q", resp.StatusCode, body)
	}
	if resp, _ := do(t, srv, call{path: "/missing"}); resp.StatusCode != http.StatusNotFound {
		t.Errorf("unknown graph path: %d", resp.StatusCode)
	}
}

func TestHubPageRunsWithoutInlineCode(t *testing.T) {
	srv, hub := newHub(t)
	resp, page := do(t, srv, call{path: "/hub"})
	if resp.StatusCode != http.StatusOK || resp.Header.Get("Content-Security-Policy") != cspHub {
		t.Fatalf("hub page: %d csp=%q", resp.StatusCode, resp.Header.Get("Content-Security-Policy"))
	}
	if regexp.MustCompile(`(?i)<script(\s[^>]*)?>[^<\s]`).MatchString(page) {
		t.Error("inline script in the hub page")
	}
	if regexp.MustCompile(`(?i)\son[a-z]+\s*=`).MatchString(page) || regexp.MustCompile(`(?i)\sstyle\s*=`).MatchString(page) || strings.Contains(strings.ToLower(page), "<style") {
		t.Error("inline handler or style in the hub page: the policy would block it")
	}
	// every asset the page and the modules reference must be in the build
	refs := regexp.MustCompile(`(?:src|href)="/hub/(assets/[^"]+)"`).FindAllStringSubmatch(page, -1)
	if len(refs) < 4 {
		t.Fatalf("expected asset references, got %v", refs)
	}
	for _, m := range refs {
		if _, err := fs.Stat(hub.assets, m[1]); err != nil {
			t.Errorf("page references %s which is not embedded", m[1])
		}
	}
	imports := regexp.MustCompile(`from '\./([a-z0-9-]+\.js)'`)
	entries, _ := fs.ReadDir(hub.assets, "assets")
	for _, e := range entries {
		src, _ := fs.ReadFile(hub.assets, "assets/"+e.Name())
		for _, m := range imports.FindAllStringSubmatch(string(src), -1) {
			if _, err := fs.Stat(hub.assets, "assets/"+m[1]); err != nil {
				t.Errorf("%s imports %s which is not embedded", e.Name(), m[1])
			}
		}
		if bytes.Contains(src, []byte("innerHTML =")) || bytes.Contains(src, []byte("insertAdjacentHTML")) || bytes.Contains(src, []byte("document.write")) {
			t.Errorf("%s builds markup from strings", e.Name())
		}
		if bytes.ContainsAny(src, "\u2014\u2013") {
			t.Errorf("%s contains a long dash", e.Name())
		}
	}

	for path, ctype := range map[string]string{
		"/hub/assets/app.js":   "text/javascript; charset=utf-8",
		"/hub/assets/app.css":  "text/css; charset=utf-8",
		"/hub/assets/icon.svg": "image/svg+xml",
	} {
		if resp, _ := do(t, srv, call{path: path}); resp.StatusCode != http.StatusOK || resp.Header.Get("Content-Type") != ctype {
			t.Errorf("%s: %d %q", path, resp.StatusCode, resp.Header.Get("Content-Type"))
		}
	}
	for _, path := range []string{"/hub/assets/../index.html", "/hub/assets/..%2f..%2fserver.go", "/hub/assets/nope.js", "/hub/assets/"} {
		if resp, _ := do(t, srv, call{path: path}); resp.StatusCode != http.StatusNotFound {
			t.Errorf("%s: status %d, want 404", path, resp.StatusCode)
		}
	}
}

func TestRouting(t *testing.T) {
	srv, _ := newHub(t)
	if resp, _ := do(t, srv, call{path: "/api/v1/nothing"}); resp.StatusCode != http.StatusNotFound {
		t.Errorf("unknown endpoint: %d", resp.StatusCode)
	}
	if resp, _ := do(t, srv, call{method: "DELETE", path: "/api/v1/meta", header: own}); resp.StatusCode != http.StatusMethodNotAllowed {
		t.Errorf("wrong method: %d", resp.StatusCode)
	}
	if resp, _ := do(t, srv, call{method: "TRACE", path: "/api/v1/meta"}); resp.StatusCode != http.StatusMethodNotAllowed {
		t.Errorf("unsupported method: %d", resp.StatusCode)
	}
	if p, ok := match(split("/api/v1/cases/{id}/notes/{item}"), split("/api/v1/cases/abc/notes/n1")); !ok || p["id"] != "abc" || p["item"] != "n1" {
		t.Errorf("pattern match: %v %v", p, ok)
	}
	if _, ok := match(split("/api/v1/cases/{id}"), split("/api/v1/cases/")); ok {
		t.Error("empty segment matched a parameter")
	}
	t.Setenv(bridgeDiagnosticsEnv, "")
	resp, body := do(t, srv, call{path: "/api/v1/meta"})
	type catalogEntry struct {
		Key string `json:"key"`
	}
	var meta struct {
		Bridges  []catalogEntry   `json:"bridges"`
		Sources  []catalogEntry   `json:"sources"`
		Version  string           `json:"version"`
		Chains   []map[string]any `json:"chains"`
		Playbook []map[string]any `json:"playbook"`
		Monitor  bool             `json:"monitor"`
		Cases    bool             `json:"cases"`
	}
	if err := json.Unmarshal([]byte(body), &meta); err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("meta: %d %v", resp.StatusCode, err)
	}
	if meta.Version != Version || len(meta.Chains) < 20 || len(meta.Playbook) != 5 || !meta.Monitor || !meta.Cases {
		t.Errorf("meta content: %+v", meta)
	}
	if meta.Bridges != nil {
		t.Fatal("default hub metadata contains the bridge adapter catalog")
	}
	keys := make(map[string]bool)
	for _, entry := range meta.Sources {
		if entry.Key == "" || keys[entry.Key] {
			t.Errorf("invalid or duplicate catalog key %q", entry.Key)
		}
		keys[entry.Key] = true
	}
	if !keys["uniswap-token-list"] {
		t.Error("missing attribution catalog entry")
	}
	t.Setenv(bridgeDiagnosticsEnv, "1")
	_, full := do(t, srv, call{path: "/api/v1/meta"})
	if err := json.Unmarshal([]byte(full), &meta); err != nil || len(meta.Bridges) != len(bridge.Providers()) {
		t.Fatalf("diagnostic catalog: entries=%d error=%v", len(meta.Bridges), err)
	}
	for _, step := range meta.Playbook {
		if _, ok := step["tools"]; ok {
			t.Error("public playbook step includes catalog entries")
		}
	}
	if resp.Header.Get("Cache-Control") != "no-store" {
		t.Errorf("api answers must not be cached: %q", resp.Header.Get("Cache-Control"))
	}
}

func TestBridgeResultVisibility(t *testing.T) {
	result := &bridge.Result{
		Query: "hash", Kind: "tx",
		Attempts: []bridge.Attempt{
			{Provider: "a", Name: "Lookup A", Found: true},
			{Provider: "b", Name: "Lookup B", Found: true, Error: "internal-api.example timed out"},
			{Provider: "c", Name: "Lookup C", Skipped: true},
		},
		Transfers: []bridge.Transfer{{
			Protocol: "Transfer protocol", Provider: "a", ProviderName: "Lookup A", AlsoSeen: []string{"b"},
			Source: bridge.Leg{AmountRaw: "100", TxHash: "source-hash"}, Dest: bridge.Leg{TxHash: "dest-hash"},
			Status: bridge.StatusCompleted, Note: "Lookup B names alternate-address as the receiver of this delivery",
			ExplorerURL: "https://receipt.example/order/tx",
		}},
	}
	for _, diagnostics := range []bool{false, true} {
		body, err := json.Marshal(presentBridgeResult(result, diagnostics))
		if err != nil {
			t.Fatal(err)
		}
		for _, fragment := range []string{"Transfer protocol", "100", "source-hash", "dest-hash", "alternate-address", "receipt.example", `"coverage":{"checked":1,"total":2}`} {
			if !bytes.Contains(body, []byte(fragment)) {
				t.Errorf("diagnostics=%v: missing %q", diagnostics, fragment)
			}
		}
		for _, fragment := range []string{`"attempts":`, `"provider_name":`, `"also_seen":`, "Lookup A", "Lookup B", "Lookup C", "internal-api.example"} {
			if bytes.Contains(body, []byte(fragment)) != diagnostics {
				t.Errorf("diagnostics=%v: unexpected visibility of %q", diagnostics, fragment)
			}
		}
	}
}

func TestInspectorNetworkScope(t *testing.T) {
	for _, tc := range []struct{ family, hint, want string }{
		{"evm", "", "ethereum"}, {"evm", "evm", "ethereum"},
		{"evm", "base", "base"}, {"evm", "matic", "polygon"},
		{"evm", "chain-999", ""}, {"evm", "bitcoin", ""},
		{"bitcoin", "base", ""}, {"bitcoin", "bitcoin", "bitcoin"},
		{"litecoin", "bitcoin", ""}, {"tron", "", "tron"},
	} {
		got, ok := addressNetwork(tc.family, tc.hint)
		if ok != (tc.want != "") || ok && got.Key != tc.want {
			t.Errorf("scope %q / %q yielded %q, valid %v", tc.family, tc.hint, got.Key, ok)
		}
	}
	srv, _ := newHub(t)
	resp, _ := do(t, srv, call{path: "/api/v1/address?address=0x098b716b8aaf21512996dc57eb0615e2383e2f96&chain=bitcoin"})
	if resp.StatusCode != http.StatusBadRequest {
		t.Errorf("Ethereum address with Bitcoin scope returned %v", resp.Status)
	}
}

func TestMistypedWalletRejectedAcrossHub(t *testing.T) {
	srv, hub := newHub(t)
	c, err := hub.cases.Create("Address validation", "", "")
	if err != nil {
		t.Fatal(err)
	}
	for _, address := range []string{
		"0x51e9d833Ecae4E8D9D8Be17300AEE6D3398C135D", // one letter of the checksum changed
		"0x51E9d833Ecae4E8D9D8Be17300AEE6D3398C135g", // non-hexadecimal
	} {
		if got := classify(address); got.Kind != kindQuery {
			t.Fatalf("resolve classified invalid wallet as %s", got.Kind)
		}
		for _, request := range []call{
			{path: "/api/v1/address?address=" + address},
			{path: "/api/v1/bridge?address=" + address},
			{method: "POST", path: "/api/v1/watch", body: `{"address":"` + address + `"}`, header: own},
			{method: "POST", path: "/api/v1/cases/" + c.ID + "/subjects", body: `{"kind":"address","value":"` + address + `"}`, header: own},
		} {
			resp, body := do(t, srv, request)
			if resp.StatusCode != http.StatusBadRequest {
				t.Errorf("%s: %d %s", request.path, resp.StatusCode, body)
			}
		}
	}
	c, err = hub.cases.Get(c.ID)
	if err != nil || len(c.Subjects) != 0 || len(hub.monitor.List()) != 0 {
		t.Fatalf("invalid wallets changed stored data: case=%v, watches=%v, err=%v", c, hub.monitor.List(), err)
	}
}

func TestClassify(t *testing.T) {
	cases := map[string]string{
		"0x098B716B8Aaf21512996dC57EB0615e2383E2f96":                                               kindAddress,
		"bc1qm34lsc65zpw79lxes69zkqmk6ee3ewf0j77s3h":                                               kindAddress,
		"TR7NHqjeKQxGTCi8q8ZY4pL8otSzgjLj6t":                                                       kindAddress,
		"9WzDXwBbmkg8ZTbNMqUxvQRAyrZzDsGYdLVL9zYtAWWM":                                             kindAddress,
		"0xc28fad5e8d5e0ce6a2eaf67b6687be5d58113e16be590824d6cfa1a94467d0b7":                       kindTx,
		"c28fad5e8d5e0ce6a2eaf67b6687be5d58113e16be590824d6cfa1a94467d0b7":                         kindTx,
		"5xwQ78971zzUMySVNtV55egEf6AnipnqcnDQtkzJA8nLb4qvtWz2j6amAuQzci4c6zzx7Dm2X62vpDj4LNuSeQAf": kindTx,
		"vitalik.eth":                kindENS,
		"https://scam.example/claim": kindURL,
		"scam-site.example":          kindURL,
		"8.8.8.8":                    kindQuery,
		"some_username":              kindQuery,
		"":                           kindQuery,
		"javascript:alert(1)":        kindQuery,
		"<script>alert(1)</script>":  kindQuery,
		"  0x098B716B8Aaf21512996dC57EB0615e2383E2f96  ": kindAddress,
	}
	for in, want := range cases {
		if got := classify(in).Kind; got != want {
			t.Errorf("classify(%q) = %s, want %s", in, got, want)
		}
	}
}

func TestCaseAPIFlow(t *testing.T) {
	srv, _ := newHub(t)
	post := func(path, body string) (int, map[string]any) {
		resp, out := do(t, srv, call{method: "POST", path: path, body: body, header: own})
		var v map[string]any
		_ = json.Unmarshal([]byte(out), &v)
		return resp.StatusCode, v
	}
	code, v := post("/api/v1/cases", `{"title":"Drainer <b>case</b>","summary":"two wallets"}`)
	if code != http.StatusOK {
		t.Fatalf("create: %d %v", code, v)
	}
	id := v["case"].(map[string]any)["id"].(string)
	base := "/api/v1/cases/" + id

	if code, v = post(base+"/subjects", `{"value":"0x098B716B8Aaf21512996dC57EB0615e2383E2f96","label":"Drainer","role":"suspect","chain":"ethereum"}`); code != http.StatusOK {
		t.Fatalf("subject: %d %v", code, v)
	}
	if code, _ = post(base+"/subjects", `{"value":"not an address"}`); code != http.StatusBadRequest {
		t.Errorf("bad subject: %d", code)
	}
	if code, _ = post(base+"/notes", `{"kind":"hypothesis","text":"same operator"}`); code != http.StatusOK {
		t.Errorf("note: %d", code)
	}
	if code, v = post(base+"/evidence", `{"url":"javascript:alert(1)"}`); code != http.StatusBadRequest {
		t.Errorf("hostile evidence url: %d %v", code, v)
	}
	if code, v = post(base+"/evidence", `{"url":"scam.example/claim","title":"landing"}`); code != http.StatusOK || v["evidence_id"] == "" {
		t.Errorf("evidence: %d %v", code, v)
	}
	if code, _ = post("/api/v1/cases/..%2f..%2fsecret/notes", `{"text":"x"}`); code != http.StatusNotFound {
		t.Errorf("traversal id: %d", code)
	}

	resp, md := do(t, srv, call{path: base + "/export?format=md"})
	if resp.StatusCode != http.StatusOK || !strings.HasPrefix(resp.Header.Get("Content-Disposition"), `attachment; filename="`+id+`.md"`) {
		t.Fatalf("export: %d %q", resp.StatusCode, resp.Header.Get("Content-Disposition"))
	}
	if !strings.Contains(md, "# Drainer &lt;b>case&lt;/b>") || !strings.Contains(md, "## Hypotheses") || !strings.Contains(md, "etherscan.io/address/0x098B716B") {
		t.Errorf("markdown export:\n%s", md)
	}
	if resp, body := do(t, srv, call{path: base + "/export?format=canvas"}); resp.StatusCode != http.StatusOK || !json.Valid([]byte(body)) {
		t.Errorf("canvas export: %d", resp.StatusCode)
	}
	if resp, _ := do(t, srv, call{path: base + "/export?format=exe"}); resp.StatusCode != http.StatusBadRequest {
		t.Errorf("unknown format: %d", resp.StatusCode)
	}

	// answers that echo investigator text must stay inert JSON
	resp, raw := do(t, srv, call{path: base})
	if ct := resp.Header.Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
		t.Errorf("content type %q", ct)
	}
	if strings.Contains(raw, "<b>") {
		t.Errorf("angle brackets are not escaped in the JSON answer: %s", raw)
	}

	if resp, _ := do(t, srv, call{method: "DELETE", path: base, header: own}); resp.StatusCode != http.StatusOK {
		t.Errorf("delete: %d", resp.StatusCode)
	}
	if resp, _ := do(t, srv, call{path: base}); resp.StatusCode != http.StatusNotFound {
		t.Errorf("deleted case still served: %d", resp.StatusCode)
	}
}

func TestMonitorAPIFlow(t *testing.T) {
	srv, hub := newHub(t)
	send := func(method, path, body string) (int, string) {
		resp, out := do(t, srv, call{method: method, path: path, body: body, header: own})
		return resp.StatusCode, out
	}
	if code, _ := send("POST", "/api/v1/watch/missing/poll", `{}`); code != http.StatusNotFound {
		t.Errorf("poll missing watch: %d", code)
	}
	if code, out := send("POST", "/api/v1/watch", `{"address":"nope"}`); code != http.StatusBadRequest {
		t.Errorf("bad address: %d %s", code, out)
	}
	code, out := send("POST", "/api/v1/watch", `{"address":"0x098B716B8Aaf21512996dC57EB0615e2383E2f96","label":"suspect","direction":"out","interval":3600}`)
	if code != http.StatusOK {
		t.Fatalf("add: %d %s", code, out)
	}
	list := hub.monitor.List()
	if len(list) != 1 || list[0].Direction != "out" || list[0].Interval != 3600 {
		t.Fatalf("watchlist: %+v", list)
	}
	id := list[0].ID
	if code, _ := send("PATCH", "/api/v1/watch/"+id, `{"paused":true}`); code != http.StatusOK || !hub.monitor.List()[0].Paused {
		t.Errorf("pause: %d", code)
	}
	if code, _ := send("PATCH", "/api/v1/watch/ffffffffffff", `{"paused":true}`); code != http.StatusNotFound {
		t.Errorf("unknown watch: %d", code)
	}

	token := "123456789:" + strings.Repeat("A", 35)
	code, out = send("PUT", "/api/v1/notify", `{"telegram_token":"`+token+`","telegram_chat":"-100123456789"}`)
	if code != http.StatusOK || strings.Contains(out, token) {
		t.Errorf("notify set: %d, secret echoed: %v", code, strings.Contains(out, token))
	}
	if _, out := send("GET", "/api/v1/notify", ""); strings.Contains(out, token) || !strings.Contains(out, `"telegram":true`) {
		t.Errorf("notify view: %s", out)
	}
	if code, _ := send("PUT", "/api/v1/notify", `{"discord_webhook":"https://evil.example/api/webhooks/1/x"}`); code != http.StatusBadRequest {
		t.Errorf("foreign discord webhook accepted: %d", code)
	}

	if code, _ := send("DELETE", "/api/v1/watch/"+id, ""); code != http.StatusOK || len(hub.monitor.List()) != 0 {
		t.Errorf("remove: %d", code)
	}
}

func TestCatalogIsUnavailableThroughTheHub(t *testing.T) {
	srv, _ := lockedHub(t)
	session := signIn(t, srv)
	for _, path := range []string{
		"/api/v1/tools",
		"/api/v1/tools?address=0x098B716B8Aaf21512996dC57EB0615e2383E2f96",
		"/hub/assets/view-arsenal.js",
	} {
		for _, method := range []string{http.MethodGet, http.MethodHead} {
			resp, _ := raw(t, srv, method, path, "", session.Value, nil)
			if resp.StatusCode != http.StatusNotFound {
				t.Errorf("%s %s returned %d, want 404", method, path, resp.StatusCode)
			}
		}
	}
}

func TestHandlerThatBreaksDownAnswersWithAnError(t *testing.T) {
	SetDataDir(t.TempDir())
	graph := http.NewServeMux()
	graph.HandleFunc("/api/trace", func(http.ResponseWriter, *http.Request) {
		var rows []int
		_ = rows[3] // a decoder trusting the shape of a foreign document
	})
	hub := Wrap(graph).(*Hub)
	hub.handle("GET", "/api/v1/broken", func(http.ResponseWriter, *http.Request, params) {
		var nothing map[string]int
		nothing["x"] = 1
	})
	srv := httptest.NewServer(hub)
	t.Cleanup(srv.Close)

	for _, path := range []string{"/api/v1/broken", "/api/trace"} {
		resp, body := do(t, srv, call{path: path})
		if resp.StatusCode != http.StatusInternalServerError || !strings.Contains(body, `"error"`) ||
			!strings.HasPrefix(resp.Header.Get("Content-Type"), "application/json") {
			t.Errorf("%s: status %d, type %q, body %q", path, resp.StatusCode, resp.Header.Get("Content-Type"), body)
		}
		if strings.Contains(body, "index out of range") || strings.Contains(body, "nil map") {
			t.Errorf("%s: the answer must not carry internals of the fault: %q", path, body)
		}
	}
	// the server is still answering
	if resp, _ := do(t, srv, call{path: "/api/v1/session"}); resp.StatusCode != http.StatusOK {
		t.Errorf("the server did not survive a broken handler: %d", resp.StatusCode)
	}
}

func TestClientThatTricklesItsBodyIsCutOff(t *testing.T) {
	previous := bodyTimeout
	bodyTimeout = 300 * time.Millisecond
	t.Cleanup(func() { bodyTimeout = previous })
	srv, _ := newHub(t)

	conn, err := net.Dial("tcp", strings.TrimPrefix(srv.URL, "http://"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	// the headers promise 200 bytes, one arrives and then nothing
	fmt.Fprintf(conn, "POST /api/v1/cases HTTP/1.1\r\nHost: %s\r\nContent-Type: application/json\r\nX-Chainhound: 1\r\nContent-Length: 200\r\n\r\n{",
		strings.TrimPrefix(srv.URL, "http://"))
	conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	start := time.Now()
	status, err := bufio.NewReader(conn).ReadString('\n')
	if err != nil {
		t.Fatalf("the server kept waiting for the body: %v after %v", err, time.Since(start))
	}
	if !strings.Contains(status, "400") || time.Since(start) > 3*time.Second {
		t.Errorf("answer %q after %v", strings.TrimSpace(status), time.Since(start))
	}
}

func TestInspectorUsesNetworkHintForLegacyAddress(t *testing.T) {
	srv, _ := newHub(t)
	resp, body := do(t, srv, call{path: "/api/v1/resolve?q=3CWFddi6m4ndiGyKqzYvsFYagqDLPVMTzC&chain=bitcoin-cash"})
	var s subject
	if resp.StatusCode != http.StatusOK || json.Unmarshal([]byte(body), &s) != nil || s.Kind != kindAddress ||
		s.Value != "bitcoincash:ppm2qsznhks23z7629mms6s4cwef74vcwvn0h829pq" || s.Chain != "bitcoin-cash" {
		t.Fatalf("legacy BCH resolution: %d %s", resp.StatusCode, body)
	}
}

func TestInspectorScopesTransactionLabels(t *testing.T) {
	const addr = "0x0000000000000000000000000000000000001234"
	eth := map[string]label{addr: {Name: "Ethereum contract"}}
	base := map[string]label{addr: {Name: "Base contract"}}
	answer := txAnswer{Result: &txscan.Result{Txs: []txscan.Tx{{Chain: "ethereum"}, {Chain: "base"}}}, Labels: map[string]label{}, LabelsByChain: map[string]map[string]label{}}
	answer.setLabels("ethereum", eth)
	answer.setLabels("base", base)
	if len(answer.Labels) != 0 || answer.LabelsByChain["ethereum"][addr].Name != eth[addr].Name || answer.LabelsByChain["base"][addr].Name != base[addr].Name {
		t.Fatal("labels moved between transaction networks")
	}
	answer.Txs = answer.Txs[:1]
	answer.setLabels("ethereum", eth)
	if answer.Labels[addr].Name != eth[addr].Name {
		t.Fatal("single-network transaction lost its label")
	}
}

func TestResolveDoesNotSwitchSelectedNetwork(t *testing.T) {
	srv, _ := newHub(t)
	for _, q := range []string{
		"q=1BoatSLRHtKNngkdXEeobR76b53LETtpyT&chain=solana",
		"q=0x" + strings.Repeat("a", 64) + "&chain=bitcoin",
		"q=0x" + strings.Repeat("b", 40) + "&chain=unknown",
		"q=wallet.eth&chain=bitcoin", "q=wallet.eth&chain=base",
	} {
		resp, body := do(t, srv, call{path: "/api/v1/resolve?" + q})
		if resp.StatusCode != http.StatusBadRequest || strings.Contains(body, `"kind"`) || strings.Contains(body, `"address"`) {
			t.Errorf("input escaped network scope: %s: %d %s", q, resp.StatusCode, body)
		}
	}
}

func TestStorageFailureIsTheServersFaultAndKeepsItsPathsPrivate(t *testing.T) {
	dir := t.TempDir()
	SetDataDir(dir)
	hub := Wrap(http.NotFoundHandler()).(*Hub)
	srv := httptest.NewServer(hub)
	t.Cleanup(srv.Close)

	resp, body := do(t, srv, call{method: "POST", path: "/api/v1/cases", body: `{"title":"kept"}`, header: own})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("create: %d %s", resp.StatusCode, body)
	}
	var created struct{ Case struct{ ID string } }
	if err := json.Unmarshal([]byte(body), &created); err != nil || created.Case.ID == "" {
		t.Fatalf("%s: %v", body, err)
	}
	// the stored file is damaged behind the back of the server
	file := filepath.Join(dir, "cases", created.Case.ID+".json")
	if err := os.WriteFile(file, []byte(`{"id": "broken", "title": `), 0o600); err != nil {
		t.Fatal(err)
	}
	resp, body = do(t, srv, call{path: "/api/v1/cases/" + created.Case.ID})
	if resp.StatusCode != http.StatusInternalServerError || strings.Contains(body, dir) || strings.Contains(body, ".json") {
		t.Errorf("a damaged file: status %d, body %s", resp.StatusCode, body)
	}
	// a request that is wrong by itself is still the caller's fault
	if resp, _ := do(t, srv, call{method: "POST", path: "/api/v1/cases", body: `{"title":""}`, header: own}); resp.StatusCode != http.StatusBadRequest {
		t.Errorf("an empty title: %d", resp.StatusCode)
	}
}
