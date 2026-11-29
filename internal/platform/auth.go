package platform

import (
	"errors"
	"io/fs"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/d3xm0s/chainhound/internal/access"
)

// sessionCookie - carries the session token; the browser never shows it to scripts
const sessionCookie = "chainhound_session"

// open paths - what an unauthenticated visitor may reach: the login page, the
// three files it is built from and the calls it makes
var openAssets = map[string]bool{
	"/hub/assets/login.js":  true,
	"/hub/assets/login.css": true,
	"/hub/assets/icon.svg":  true,
}

func openPath(r *http.Request) bool {
	path := r.URL.Path
	switch {
	case path == "/login":
		return true
	case openAssets[path]:
		return r.Method == http.MethodGet || r.Method == http.MethodHead
	case path == "/api/v1/session":
		return r.Method == http.MethodGet || r.Method == http.MethodHead
	case path == "/api/v1/login", path == "/api/v1/logout":
		return r.Method == http.MethodPost
	}
	return false
}

func (h *Hub) registerAuth() {
	h.handle("GET", "/api/v1/session", h.apiSession)
	h.handle("POST", "/api/v1/login", h.apiLogin)
	h.handle("POST", "/api/v1/logout", h.apiLogout)
}

// protected - true when a password guards this server
func (h *Hub) protected() bool {
	return h.guard != nil && h.guard.Enabled()
}

// authenticated - true when the request carries a live session
func (h *Hub) authenticated(r *http.Request) bool {
	c, err := r.Cookie(sessionCookie)
	return err == nil && h.guard != nil && h.guard.Valid(c.Value)
}

// deny - answer a request that needs a session and has none
func (h *Hub) deny(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	path := r.URL.Path
	switch {
	case strings.HasPrefix(path, "/api/"):
		fail(w, http.StatusUnauthorized, "authentication required")
	case (path == "/" || path == "/hub" || path == "/hub/" || path == "/history/snapshot") && (r.Method == http.MethodGet || r.Method == http.MethodHead):
		target := "/login"
		if next := r.URL.RequestURI(); next != "/hub" && next != "/hub/" {
			target += "?next=" + url.QueryEscape(next)
		}
		http.Redirect(w, r, target, http.StatusSeeOther)
	default:
		http.Error(w, "authentication required", http.StatusUnauthorized)
	}
}

// serveLogin - the login page; without a password there is nothing to log in to
func (h *Hub) serveLogin(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if !h.protected() {
		http.Redirect(w, r, "/hub", http.StatusSeeOther)
		return
	}
	// the page sends the visitor on to "next" after a successful login: a link
	// that names anything but a path on this server is answered without it
	if next, asked := r.URL.Query()["next"]; asked && (len(next) != 1 || !localPath(next[0])) {
		http.Redirect(w, r, "/login", http.StatusSeeOther)
		return
	}
	page, err := fs.ReadFile(h.assets, "login.html")
	if err != nil {
		http.Error(w, "login page missing from the build", http.StatusInternalServerError)
		return
	}
	hdr := w.Header()
	hdr.Set("Content-Type", "text/html; charset=utf-8")
	hdr.Set("Cache-Control", "no-store")
	hdr.Set("Content-Security-Policy", cspHub)
	w.Write(page)
}

// localPath - true when target can only lead to a page of this server. A
// browser drops tabs and line breaks from a URL before reading it, so
// "/<tab>/host" is "//host", another site: control characters are refused
// outright, and so is a backslash, which browsers read as a slash.
func localPath(target string) bool {
	if len(target) > 2048 || !strings.HasPrefix(target, "/") || strings.HasPrefix(target, "//") {
		return false
	}
	for _, r := range target {
		if r < 0x20 || r == 0x7f || r == '\\' {
			return false
		}
	}
	u, err := url.Parse(target)
	return err == nil && u.Scheme == "" && u.Host == "" && u.User == nil
}

func (h *Hub) apiSession(w http.ResponseWriter, r *http.Request, _ params) {
	required := h.protected()
	reply(w, http.StatusOK, map[string]any{
		"required":      required,
		"authenticated": !required || h.authenticated(r),
		"min_password":  access.MinPassword,
	})
}

func (h *Hub) apiLogin(w http.ResponseWriter, r *http.Request, _ params) {
	var in struct {
		Password string `json:"password"`
	}
	if !readJSON(w, r, &in, 4096) {
		return
	}
	if h.guard == nil {
		fail(w, http.StatusNotFound, access.ErrDisabled.Error())
		return
	}
	token, err := h.guard.Login(sourceOf(r), in.Password)
	var locked *access.LockedError
	switch {
	case errors.Is(err, access.ErrDisabled):
		fail(w, http.StatusNotFound, err.Error())
		return
	case errors.As(err, &locked):
		wait := int(locked.Retry.Seconds()) + 1
		w.Header().Set("Retry-After", strconv.Itoa(wait))
		reply(w, http.StatusTooManyRequests, map[string]any{"error": err.Error(), "retry_after": wait})
		return
	case errors.Is(err, access.ErrWrong):
		h.logger.Printf("failed login from %s", sourceOf(r))
		fail(w, http.StatusUnauthorized, err.Error())
		return
	case err != nil:
		fail(w, http.StatusInternalServerError, err.Error())
		return
	}
	http.SetCookie(w, &http.Cookie{
		Name: sessionCookie, Value: token, Path: "/",
		MaxAge:   int(access.SessionLife.Seconds()),
		HttpOnly: true, Secure: h.encrypted(r), SameSite: http.SameSiteStrictMode,
	})
	reply(w, http.StatusOK, map[string]any{"authenticated": true})
}

func (h *Hub) apiLogout(w http.ResponseWriter, r *http.Request, _ params) {
	w.Header().Set("Clear-Site-Data", `"cache"`)
	if c, err := r.Cookie(sessionCookie); err == nil && h.guard != nil {
		h.guard.Logout(c.Value)
	}
	http.SetCookie(w, &http.Cookie{
		Name: sessionCookie, Value: "", Path: "/", MaxAge: -1,
		HttpOnly: true, Secure: h.encrypted(r), SameSite: http.SameSiteStrictMode,
	})
	reply(w, http.StatusOK, map[string]any{"authenticated": false})
}

// sourceOf - the peer address the throttle counts attempts for. Forwarding
// headers are ignored on purpose: a client could name any address in them.
func sourceOf(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return throttleKey(host)
}

// throttleKey - what counts as one source. A single IPv6 customer holds a
// whole /64: counted address by address it would have as many free attempts
// as it has addresses.
func throttleKey(host string) string {
	if i := strings.IndexByte(host, '%'); i >= 0 {
		host = host[:i]
	}
	ip := net.ParseIP(host)
	if ip == nil || ip.To4() != nil {
		return host
	}
	return ip.Mask(net.CIDRMask(64, 128)).String() + "/64"
}

// encrypted accepts the public scheme only from the immediate trusted proxy.
func (h *Hub) encrypted(r *http.Request) bool {
	if r.TLS != nil {
		return true
	}
	peer := peerIP(r)
	return (peer.IsLoopback() || h.trustedProxy != nil && h.trustedProxy.Equal(peer)) &&
		len(r.Header.Values("X-Forwarded-Proto")) == 1 && strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https")
}

func peerIP(r *http.Request) net.IP {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return nil
	}
	return net.ParseIP(host)
}

// Plain HTTP is suitable for a loopback connection, including an SSH tunnel.
func (h *Hub) privateTransport(r *http.Request) bool {
	return h.encrypted(r) || (len(r.Header.Values("X-Forwarded-Proto")) == 0 &&
		peerIP(r).IsLoopback() && loopbackListener(r) && trustedHost(r))
}
