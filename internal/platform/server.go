// Package platform is the investigation hub served next to the graph
// dashboard: transaction inspector, cross-chain resolver, attribution,
// watchlist with alerts and case files. It wraps the graph
// handler, adds its own pages and API under /hub and /api/v1, and puts the
// same security envelope around everything the server answers.
package platform

import (
	"bytes"
	"context"
	"embed"
	"fmt"
	"io/fs"
	"log"
	"net"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/d3xm0s/chainhound/internal/access"
	"github.com/d3xm0s/chainhound/internal/casefile"
	"github.com/d3xm0s/chainhound/internal/intel"
	"github.com/d3xm0s/chainhound/internal/monitor"
	"github.com/d3xm0s/chainhound/internal/osint"
	"github.com/d3xm0s/chainhound/internal/safe"
	"github.com/d3xm0s/chainhound/internal/store"
)

// EnvNetwork - environment variable that lets the server answer on
// non-loopback addresses without a password. By default an unprotected
// dashboard serves the machine it runs on and nothing else; with a password
// set it may be reached over the network and asks every visitor to log in.
const EnvNetwork = "CHAINHOUND_ALLOW_NETWORK"

// EnvTrustedProxy names the IP of a TLS proxy that overwrites X-Forwarded-Proto.
const EnvTrustedProxy = "CHAINHOUND_TRUSTED_PROXY"

// Version - platform release shown in the interface
const Version = "1.0"

// Only package the resources the interface uses, even when the builder keeps
// unrelated files or a local profile alongside the application sources.
//
//go:embed hub/index.html hub/login.html
//go:embed hub/assets/app.css hub/assets/login.css hub/assets/rail.css hub/assets/transfer-case.css hub/assets/icon.svg
//go:embed hub/assets/app.js hub/assets/core.js hub/assets/i18n.js hub/assets/login.js hub/assets/rail.js hub/assets/transfer-case.js
//go:embed hub/assets/view-home.js hub/assets/view-inspect.js hub/assets/view-bridges.js hub/assets/view-monitor.js hub/assets/view-cases.js hub/assets/view-keys.js
var hubFS embed.FS

// dockTag - script that mounts the hub navigation on the graph page
const dockTag = `<script src="/hub/assets/rail.js?v=1.2" data-active="graph" defer></script>`

// Both pages load executable scripts from local assets. The graph uses inline styles.
const (
	cspHub = "default-src 'self'; script-src 'self'; style-src 'self'; img-src 'self' data:; " +
		"connect-src 'self'; object-src 'none'; base-uri 'none'; frame-ancestors 'none'; form-action 'self'"
	cspGraph = "default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; " +
		"img-src 'self' data:; connect-src 'self'; object-src 'none'; base-uri 'none'; frame-ancestors 'none'; form-action 'self'"
)

var (
	dataDirMu sync.Mutex
	dataDir   string
)

type profilePathKey struct{}

// DataDirFromContext returns the validated profile of the Hub serving this request.
func DataDirFromContext(ctx context.Context) string {
	dir, _ := ctx.Value(profilePathKey{}).(string)
	return dir
}

// SetDataDir - choose where watchlists, cases and caches live; call before Wrap
func SetDataDir(dir string) {
	dataDirMu.Lock()
	defer dataDirMu.Unlock()
	dataDir = dir
}

// Hub - the platform services behind one HTTP handler
type Hub struct {
	alertStreamSlots chan struct{}
	researchSlots    chan struct{}
	graph            http.Handler
	assets           fs.FS
	routes           []route
	monitor          *monitor.Service
	cases            *casefile.Store
	dataErr          string // why persistent features are off, empty when they work
	dir              string
	logger           *log.Logger
	guard            *access.Guard
	network          bool      // requests on non-loopback addresses are answered without a password
	exposed          sync.Once // the non-loopback notice is printed once
	trustedProxy     net.IP
}

// Wrap - mount the hub around the graph dashboard handler
func Wrap(graph http.Handler) http.Handler {
	assets, err := fs.Sub(hubFS, "hub")
	if err != nil {
		panic(err) // the directory is compiled in, a failure here is a build defect
	}
	h := &Hub{
		researchSlots:    make(chan struct{}, 16),
		alertStreamSlots: make(chan struct{}, 32),
		graph:            graph,
		assets:           assets,
		logger:           log.New(os.Stderr, "[chainhound] ", 0),
	}
	switch strings.ToLower(strings.TrimSpace(os.Getenv(EnvNetwork))) {
	case "1", "true", "yes", "on":
		h.network = true
	}
	h.trustedProxy = net.ParseIP(strings.TrimSpace(os.Getenv(EnvTrustedProxy)))
	h.openData()
	h.register()
	return h
}

// openData - start the persistent services; without a data directory the
// stateless tools keep working and the interface says what is missing
func (h *Hub) openData() {
	dataDirMu.Lock()
	want := dataDir
	dataDirMu.Unlock()

	dir, err := store.Dir(want)
	if err != nil {
		h.dataErr = "data directory unavailable: " + err.Error()
		h.logger.Println(h.dataErr)
		return
	}
	h.dir = dir
	h.guard = access.Open(dir)
	if h.guard.Enabled() {
		h.logger.Println("password protection is on")
	}
	intel.SetDataDir(dir)

	mon, err := monitor.Open(monitor.Options{Dir: dir, Label: builtinLabel})
	if err != nil {
		h.dataErr = "watchlist unavailable: " + err.Error()
		h.logger.Println(h.dataErr)
	} else {
		h.monitor = mon
		go supervise(mon.Run)
	}

	cases, err := casefile.Open(dir)
	if err != nil {
		msg := "case files unavailable: " + err.Error()
		h.logger.Println(msg)
		if h.dataErr == "" {
			h.dataErr = msg
		}
	} else {
		h.cases = cases
	}
	h.logger.Printf("investigation hub at /hub - data directory %s", dir)
}

// supervise - keep the watchlist loop alive: a fault in it must not leave the
// investigator without alerts while the dashboard looks healthy
func supervise(run func(context.Context)) {
	for {
		err := safe.Call(func() error {
			run(context.Background())
			return nil
		})
		if err == nil {
			return
		}
		time.Sleep(5 * time.Second)
	}
}

// builtinLabel - instant offline attribution for alert counterparties
func builtinLabel(_, address string) (string, string) {
	if l, ok := osint.Lookup(address); ok {
		return l.Name, l.Category
	}
	return "", ""
}

// ServeHTTP - one entry point: host check, hub pages, hub API, then the graph
func (h *Hub) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	// a handler that breaks down answers with an error instead of a dropped
	// connection; the fault is logged with its stack by the safe package
	defer safe.Recover(func(error) {
		if strings.HasPrefix(r.URL.Path, "/api/") {
			fail(w, http.StatusInternalServerError, "internal error, see the server log")
			return
		}
		http.Error(w, "internal error, see the server log", http.StatusInternalServerError)
	})
	if h.guard == nil {
		w.Header().Set("Cache-Control", "no-store")
		http.Error(w, "dashboard access configuration unavailable", http.StatusServiceUnavailable)
		return
	}
	protected := h.protected()
	if protected && !h.privateTransport(r) {
		w.Header().Set("Cache-Control", "no-store")
		http.Error(w, "use HTTPS or a loopback SSH tunnel to access this dashboard", http.StatusForbidden)
		return
	}
	// without a password the loopback name check is the only fence against a
	// hostile page; with one, a foreign name gets the login page and nothing else
	if !protected && !trustedHost(r) {
		http.Error(w, "forbidden host", http.StatusForbidden)
		return
	}
	if !protected && !loopbackListener(r) {
		if !h.network {
			h.exposed.Do(func() {
				h.logger.Println("refusing requests on a non-loopback address: no password is set. " +
					"Run \"chainhound passwd\" to protect the dashboard, or keep the default 127.0.0.1 listener")
			})
			http.Error(w, "network access is disabled: no password is set on this server. "+
				"Run \"chainhound passwd\" on it, or use it through its loopback address.", http.StatusForbidden)
			return
		}
		h.exposed.Do(func() {
			h.logger.Println("WARNING: serving on a non-loopback address without authentication - " +
				"anyone who can reach this port can read case files, change the watchlist and set alert channels")
		})
	}
	hdr := w.Header()
	hdr.Set("X-Content-Type-Options", "nosniff")
	hdr.Set("Referrer-Policy", "no-referrer")
	hdr.Set("X-Frame-Options", "DENY")
	hdr.Set("Cross-Origin-Opener-Policy", "same-origin")
	hdr.Set("Cross-Origin-Resource-Policy", "same-origin")

	path := r.URL.Path
	if strings.HasPrefix(path, "/api/") {
		// what an investigation found does not belong in a browser cache;
		// a handler with its own policy sets it after this
		hdr.Set("Cache-Control", "no-store")
		if h.crossSite(r) {
			fail(w, http.StatusForbidden, "cross-site request rejected")
			return
		}
	}
	if protected && !openPath(r) && !h.authenticated(r) {
		h.deny(w, r)
		return
	}
	if researchRequest(path) {
		select {
		case h.researchSlots <- struct{}{}:
			defer func() { <-h.researchSlots }()
		default:
			w.Header().Set("Retry-After", "2")
			fail(w, http.StatusTooManyRequests, "too many active investigations, retry shortly")
			return
		}
	}
	r = r.WithContext(context.WithValue(r.Context(), profilePathKey{}, h.dir))
	switch {
	case path == "/login":
		h.serveLogin(w, r)
	case path == "/hub" || path == "/hub/":
		h.servePage(w, r)
	case strings.HasPrefix(path, "/hub/assets/"):
		h.serveAsset(w, r)
	case strings.HasPrefix(path, "/api/v1/"):
		h.serveAPI(w, r)
	case path == "/" && (r.Method == http.MethodGet || r.Method == http.MethodHead):
		h.serveGraph(w, r)
	default:
		h.graph.ServeHTTP(w, r)
	}
}

// Keep local case management, alert delivery and logout available during upstream reads.
func researchRequest(path string) bool {
	if !strings.HasPrefix(path, "/api/") {
		return false
	}
	if !strings.HasPrefix(path, "/api/v1/") {
		return true
	}
	switch strings.TrimRight(path, "/") {
	case "/api/v1/resolve", "/api/v1/address", "/api/v1/mentions", "/api/v1/tx", "/api/v1/bridge", "/api/v1/archive":
		return true
	}
	return false
}

// loopbackListener - true when the request arrived on a loopback address, or
// when the listener cannot be identified (a test recorder, a unix socket)
func loopbackListener(r *http.Request) bool {
	local, _ := r.Context().Value(http.LocalAddrContextKey).(net.Addr)
	if local == nil {
		return true
	}
	lhost, _, err := net.SplitHostPort(local.String())
	if err != nil {
		return true
	}
	ip := net.ParseIP(lhost)
	return ip == nil || ip.IsLoopback()
}

// trustedHost - DNS rebinding defense: a loopback listener answers only to
// loopback names, so a hostile page cannot reach it through its own domain
func trustedHost(r *http.Request) bool {
	if !loopbackListener(r) {
		return true // network mode is an explicit choice of the operator, checked before this
	}
	host := r.Host
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	host = strings.ToLower(strings.Trim(host, "[]"))
	if host == "localhost" || strings.HasSuffix(host, ".localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// crossSite - the browser says another site started this request. Reads return
// nothing to a foreign page, but they still make the engine query public
// sources on its behalf, so a hostile page could burn the rate limits of the
// investigator. Clients without fetch metadata (terminal tools) pass.
func (h *Hub) crossSite(r *http.Request) bool {
	if site := r.Header.Get("Sec-Fetch-Site"); site != "" && site != "same-origin" && site != "none" {
		return true
	}
	// browsers that predate fetch metadata still name the calling origin
	return h.foreignOrigin(r)
}

// foreignOrigin - the request names an origin other than this server
func (h *Hub) foreignOrigin(r *http.Request) bool {
	if len(r.Header.Values("Origin")) > 1 {
		return true
	}
	origin := r.Header.Get("Origin")
	if origin == "" {
		return false
	}
	scheme := "http://"
	if h.encrypted(r) {
		scheme = "https://"
	}
	return !strings.EqualFold(origin, scheme+r.Host)
}

func (h *Hub) servePage(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	page, err := fs.ReadFile(h.assets, "index.html")
	if err != nil {
		http.Error(w, "hub page missing from the build", http.StatusInternalServerError)
		return
	}
	hdr := w.Header()
	hdr.Set("Content-Type", "text/html; charset=utf-8")
	hdr.Set("Cache-Control", "no-cache, must-revalidate")
	hdr.Set("Content-Security-Policy", cspHub)
	w.Write(page)
}

var assetTypes = map[string]string{
	".js":  "text/javascript; charset=utf-8",
	".css": "text/css; charset=utf-8",
	".svg": "image/svg+xml",
}

func (h *Hub) serveAsset(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	name := strings.TrimPrefix(r.URL.Path, "/hub/")
	if !fs.ValidPath(name) {
		http.NotFound(w, r)
		return
	}
	data, err := fs.ReadFile(h.assets, name)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	ctype := "application/octet-stream"
	if i := strings.LastIndexByte(name, '.'); i >= 0 {
		if t, ok := assetTypes[name[i:]]; ok {
			ctype = t
		}
	}
	hdr := w.Header()
	hdr.Set("Content-Type", ctype)
	hdr.Set("Cache-Control", "no-cache, must-revalidate")
	w.Write(data)
}

// serveGraph - the graph dashboard with the hub navigation mounted on it
func (h *Hub) serveGraph(w http.ResponseWriter, r *http.Request) {
	buf := &capture{header: http.Header{}, code: http.StatusOK}
	h.graph.ServeHTTP(buf, r)

	hdr := w.Header()
	for k, v := range buf.header {
		hdr[k] = v
	}
	body := buf.body.Bytes()
	if buf.code == http.StatusOK && strings.HasPrefix(buf.header.Get("Content-Type"), "text/html") {
		if i := bytes.LastIndex(body, []byte("</body>")); i >= 0 {
			out := make([]byte, 0, len(body)+len(dockTag)+1)
			out = append(out, body[:i]...)
			out = append(out, dockTag...)
			out = append(out, '\n')
			out = append(out, body[i:]...)
			body = out
		}
		hdr.Set("Content-Security-Policy", cspGraph)
	}
	hdr.Set("Content-Length", fmt.Sprint(len(body)))
	w.WriteHeader(buf.code)
	if r.Method != http.MethodHead {
		w.Write(body)
	}
}

// capture - in-memory response used to post-process the graph page
type capture struct {
	header http.Header
	body   bytes.Buffer
	code   int
}

func (c *capture) Header() http.Header         { return c.header }
func (c *capture) Write(p []byte) (int, error) { return c.body.Write(p) }
func (c *capture) WriteHeader(code int)        { c.code = code }

// apiTimeout - upper bound for one API call including every upstream it fans out to
const apiTimeout = 45 * time.Second

func (h *Hub) serveAPI(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet, http.MethodHead:
	case http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete:
		// The origin was verified before dispatch. This header also requires a browser preflight.
		if r.Header.Get("X-Chainhound") == "" {
			fail(w, http.StatusForbidden, "cross-site request rejected")
			return
		}
	default:
		fail(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	h.dispatch(w, r)
}
