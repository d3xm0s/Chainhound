package platform

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/d3xm0s/chainhound/internal/access"
	"github.com/d3xm0s/chainhound/internal/chains"
	"github.com/d3xm0s/chainhound/internal/monitor"
)

const testPassword = "correct horse battery"

// lockedHub - a hub whose data directory holds a password
func lockedHub(t *testing.T) (*httptest.Server, *Hub) {
	t.Helper()
	dir := t.TempDir()
	if err := access.SetPassword(dir, testPassword); err != nil {
		t.Fatal(err)
	}
	t.Setenv(EnvNetwork, "")
	srv, hub := newHub(t)
	SetDataDir(dir)
	hub = Wrap(hub.graph).(*Hub)
	hub.cases.SetArchiver(stubArchive{})
	srv.Config.Handler = hub
	return srv, hub
}

// raw - one request without following redirects, optionally with a session cookie
func raw(t *testing.T, srv *httptest.Server, method, path, body, cookie string, header map[string]string) (*http.Response, string) {
	t.Helper()
	var rd io.Reader
	if body != "" {
		rd = strings.NewReader(body)
	}
	req, err := http.NewRequest(method, srv.URL+path, rd)
	if err != nil {
		t.Fatal(err)
	}
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range header {
		if k == "Host" {
			req.Host = v
			continue
		}
		req.Header.Set(k, v)
	}
	if cookie != "" {
		req.AddCookie(&http.Cookie{Name: sessionCookie, Value: cookie})
	}
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(resp.Body)
	return resp, string(data)
}

func signIn(t *testing.T, srv *httptest.Server) *http.Cookie {
	t.Helper()
	resp, out := raw(t, srv, "POST", "/api/v1/login", `{"password":"`+testPassword+`"}`, "", own)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("login: %d %s", resp.StatusCode, out)
	}
	for _, c := range resp.Cookies() {
		if c.Name == sessionCookie {
			return c
		}
	}
	t.Fatal("login set no session cookie")
	return nil
}

func TestProtectedHubAsksEveryoneToSignIn(t *testing.T) {
	srv, _ := lockedHub(t)

	redirects := map[string]string{
		"/hub":                      "/login",
		"/":                         "/login?next=%2F",
		"/?address=0xab":            "/login?next=%2F%3Faddress%3D0xab",
		"/history/snapshot?head=98": "/login?next=%2Fhistory%2Fsnapshot%3Fhead%3D98",
	}
	for path, want := range redirects {
		resp, _ := raw(t, srv, "GET", path, "", "", nil)
		if resp.StatusCode != http.StatusSeeOther || resp.Header.Get("Location") != want {
			t.Errorf("%s: %d -> %q, want a redirect to %q", path, resp.StatusCode, resp.Header.Get("Location"), want)
		}
	}
	for _, path := range []string{"/api/v1/cases", "/api/v1/meta", "/api/scan", "/api/v1/alerts/stream", "/hub/assets/app.js", "/hub/assets/core.js"} {
		if resp, out := raw(t, srv, "GET", path, "", "", nil); resp.StatusCode != http.StatusUnauthorized {
			t.Errorf("%s without a session: %d %s", path, resp.StatusCode, out)
		}
	}
	if resp, _ := raw(t, srv, "POST", "/api/v1/cases", `{"title":"x"}`, "", own); resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("write without a session: %d", resp.StatusCode)
	}
	if resp, _ := raw(t, srv, "GET", "/api/v1/cases", "", "forged-token", nil); resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("forged cookie: %d", resp.StatusCode)
	}

	// the login page and what it is built from stay reachable
	for _, path := range []string{"/login", "/hub/assets/login.js", "/hub/assets/login.css", "/hub/assets/icon.svg", "/api/v1/session"} {
		if resp, _ := raw(t, srv, "GET", path, "", "", nil); resp.StatusCode != http.StatusOK {
			t.Errorf("%s must be open: %d", path, resp.StatusCode)
		}
	}
	resp, page := raw(t, srv, "GET", "/login", "", "", nil)
	if resp.Header.Get("Content-Security-Policy") != cspHub || resp.Header.Get("Cache-Control") != "no-store" {
		t.Errorf("login page headers: %v", resp.Header)
	}
	if strings.Contains(page, "<script>") || strings.Contains(page, "onclick=") || !strings.Contains(page, `type="password"`) {
		t.Error("login page must carry a password field and no inline code")
	}
	_, out := raw(t, srv, "GET", "/api/v1/session", "", "", nil)
	var state struct{ Required, Authenticated bool }
	json.Unmarshal([]byte(out), &state)
	if !state.Required || state.Authenticated {
		t.Errorf("session state: %s", out)
	}
}

func TestSignInAndOut(t *testing.T) {
	srv, _ := lockedHub(t)

	if resp, _ := raw(t, srv, "POST", "/api/v1/login", `{"password":"wrong horse battery"}`, "", own); resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("wrong password: %d", resp.StatusCode)
	}
	// a foreign page cannot even try: the login call needs the same proof as every write
	if resp, _ := raw(t, srv, "POST", "/api/v1/login", `{"password":"`+testPassword+`"}`, "", nil); resp.StatusCode != http.StatusForbidden {
		t.Errorf("login without the same-origin header: %d", resp.StatusCode)
	}
	if resp, _ := raw(t, srv, "POST", "/api/v1/login", `{"password":"`+testPassword+`"}`, "",
		map[string]string{"X-Chainhound": "1", "Sec-Fetch-Site": "cross-site"}); resp.StatusCode != http.StatusForbidden {
		t.Errorf("cross-site login: %d", resp.StatusCode)
	}

	c := signIn(t, srv)
	if !c.HttpOnly || c.SameSite != http.SameSiteStrictMode || c.Path != "/" || c.MaxAge <= 0 || len(c.Value) < 40 {
		t.Errorf("session cookie attributes: %+v", c)
	}
	for _, path := range []string{"/hub", "/", "/api/v1/cases", "/api/scan", "/hub/assets/app.js"} {
		if resp, out := raw(t, srv, "GET", path, "", c.Value, nil); resp.StatusCode != http.StatusOK {
			t.Errorf("%s with a session: %d %s", path, resp.StatusCode, out)
		}
	}
	_, out := raw(t, srv, "GET", "/api/v1/meta", "", c.Value, nil)
	if !strings.Contains(out, `"protected":true`) {
		t.Errorf("meta must tell the interface that protection is on: %s", out)
	}
	if strings.Contains(out, c.Value) {
		t.Error("the session token leaked into an API answer")
	}

	resp, _ := raw(t, srv, "POST", "/api/v1/logout", `{}`, c.Value, own)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("logout: %d", resp.StatusCode)
	}
	if resp, _ := raw(t, srv, "GET", "/api/v1/cases", "", c.Value, nil); resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("the session survived logout: %d", resp.StatusCode)
	}
}

func TestGuessingIsThrottled(t *testing.T) {
	srv, _ := lockedHub(t)
	last := 0
	for i := 0; i < 7; i++ {
		resp, _ := raw(t, srv, "POST", "/api/v1/login", `{"password":"guess number one"}`, "", own)
		last = resp.StatusCode
		if last == http.StatusTooManyRequests {
			if resp.Header.Get("Retry-After") == "" {
				t.Error("a throttled answer must say how long to wait")
			}
			break
		}
	}
	if last != http.StatusTooManyRequests {
		t.Fatalf("seven wrong passwords in a row were all checked, last status %d", last)
	}
	if resp, _ := raw(t, srv, "POST", "/api/v1/login", `{"password":"`+testPassword+`"}`, "", own); resp.StatusCode != http.StatusTooManyRequests {
		t.Errorf("the right password must wait out the lock too: %d", resp.StatusCode)
	}
}

func TestProtectedNetworkTransport(t *testing.T) {
	t.Setenv(EnvTrustedProxy, "192.0.2.9")
	_, hub := lockedHub(t)
	for _, tc := range []struct {
		name, peer, host, forward, origin string
		want                              int
	}{
		{"cleartext", "192.0.2.3", "hound.example", "", "", 403},
		{"untrusted forwarded scheme", "192.0.2.3", "hound.example", "https", "", 403},
		{"forwarded cleartext", "192.0.2.9", "hound.example", "http", "", 403},
		{"trusted proxy", "192.0.2.9", "hound.example", "https", "https://hound.example", 200},
		{"loopback proxy", "127.0.0.1", "hound.example", "https", "https://hound.example", 200},
		{"origin with wrong scheme", "127.0.0.1", "hound.example", "https", "http://hound.example", 403},
		{"loopback tunnel", "127.0.0.1", "localhost:8080", "", "http://localhost:8080", 200},
		{"foreign hostname on loopback", "127.0.0.1", "hound.example", "", "", 403},
		{"external peer with localhost host", "192.0.2.3", "localhost:8080", "", "", 403},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/api/v1/session", nil)
			req.RemoteAddr = net.JoinHostPort(tc.peer, "41000")
			req.Host = tc.host
			local := &net.TCPAddr{IP: net.ParseIP(tc.peer), Port: 8080}
			req = req.WithContext(context.WithValue(req.Context(), http.LocalAddrContextKey, net.Addr(local)))
			if tc.forward != "" {
				req.Header.Set("X-Forwarded-Proto", tc.forward)
			}
			if tc.origin != "" {
				req.Header.Set("Origin", tc.origin)
			}
			res := httptest.NewRecorder()
			hub.ServeHTTP(res, req)
			if res.Code != tc.want {
				t.Errorf("status %d, want %d", res.Code, tc.want)
			}
		})
	}
}

func TestStorageUnavailableClosesDashboard(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "file")
	if err := os.WriteFile(file, nil, 0600); err != nil {
		t.Fatal(err)
	}
	SetDataDir(filepath.Join(file, "unavailable"))
	t.Cleanup(func() { SetDataDir("") })
	t.Setenv(EnvNetwork, "1")
	hub := Wrap(http.NotFoundHandler())
	for _, path := range []string{"/hub", "/login", "/api/v1/session", "/api/trace"} {
		rec := viaListener(hub, "127.0.0.1", path)
		if rec.Code != http.StatusServiceUnavailable {
			t.Fatalf("%s: %d", path, rec.Code)
		}
	}
}

func TestLogoutClosesAlertStreamBeforeNextEvent(t *testing.T) {
	srv, hub := lockedHub(t)
	const address = "0x1111111111111111111111111111111111111111"
	var transfers []chains.Transfer
	mon, err := monitor.Open(monitor.Options{
		Fetch: func(context.Context, string, string, int) ([]chains.Transfer, error) { return transfers, nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	hub.monitor = mon
	watch, err := mon.Add(address, "", "any", 0, 60)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err = mon.PollNow(ctx, watch.ID); err != nil {
		t.Fatal(err)
	}
	cookie := signIn(t, srv)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL+"/api/v1/alerts/stream", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.AddCookie(cookie)
	stream, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Body.Close()
	if stream.StatusCode != http.StatusOK {
		t.Fatalf("stream status %d", stream.StatusCode)
	}
	resp, _ := raw(t, srv, "POST", "/api/v1/logout", "{}", cookie.Value, own)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("logout status %d", resp.StatusCode)
	}
	transfers = []chains.Transfer{{TxID: "tx-after-logout", Chain: "ethereum", From: address,
		To: "0x2222222222222222222222222222222222222222", Amount: 1, Asset: "ETH", Timestamp: time.Now().Unix()}}
	alerts, err := mon.PollNow(ctx, watch.ID)
	if err != nil || len(alerts) != 1 {
		t.Fatalf("test event: %v, %v", alerts, err)
	}
	data, err := io.ReadAll(stream.Body)
	if err != nil || string(data) != ": connected\n\n" {
		t.Fatalf("stream after logout: %q, %v", data, err)
	}
}

func TestNoPasswordMeansNoLogin(t *testing.T) {
	srv, _ := newHub(t)
	if resp, _ := raw(t, srv, "GET", "/login", "", "", nil); resp.StatusCode != http.StatusSeeOther || resp.Header.Get("Location") != "/hub" {
		t.Errorf("login page without a password: %d -> %q", resp.StatusCode, resp.Header.Get("Location"))
	}
	if resp, _ := raw(t, srv, "POST", "/api/v1/login", `{"password":"`+testPassword+`"}`, "", own); resp.StatusCode != http.StatusNotFound {
		t.Errorf("login without a password: %d", resp.StatusCode)
	}
	_, out := raw(t, srv, "GET", "/api/v1/session", "", "", nil)
	if !strings.Contains(out, `"required":false`) || !strings.Contains(out, `"authenticated":true`) {
		t.Errorf("session state: %s", out)
	}
}

func TestThrottleCountsAnIPv6NetworkAsOneSource(t *testing.T) {
	for host, want := range map[string]string{
		"203.0.113.9":           "203.0.113.9",
		"2001:db8:1:2::1":       "2001:db8:1:2::/64",
		"2001:db8:1:2:ffff::9":  "2001:db8:1:2::/64",
		"2001:db8:1:3::1":       "2001:db8:1:3::/64",
		"fe80::1%eth0":          "fe80::/64",
		"::ffff:203.0.113.9":    "::ffff:203.0.113.9",
		"not an address at all": "not an address at all",
	} {
		if got := throttleKey(host); got != want {
			t.Errorf("throttleKey(%q) = %q, want %q", host, got, want)
		}
	}
}

func TestLoginOnlyLeadsBackToThisServer(t *testing.T) {
	for target, want := range map[string]bool{
		"/hub":                          true,
		"/hub#/cases":                   true,
		"/?address=0xabc":               true,
		"/api/v1/session":               true,
		"":                              false,
		"hub":                           false,
		"//evil.example":                false,
		"/\\evil.example":               false,
		"/\t/evil.example":              false, // a browser drops the tab and reads //evil.example
		"/\n/evil.example":              false,
		"/hub\r\nX-Injected: 1":         false,
		"https://evil.example/":         false,
		"/a\\b":                         false,
		"/" + strings.Repeat("a", 3000): false,
	} {
		if got := localPath(target); got != want {
			t.Errorf("localPath(%q) = %v, want %v", target, got, want)
		}
	}
}

func TestLoginPageRefusesALinkThatLeadsElsewhere(t *testing.T) {
	srv, _ := lockedHub(t)
	for path, status := range map[string]int{
		"/login":                                     http.StatusOK,
		"/login?next=%2Fhub":                         http.StatusOK,
		"/login?next=%2F%3Faddress%3D0xabc":          http.StatusOK,
		"/login?next=%2F%09%2Fevil.example":          http.StatusSeeOther, // "/<tab>/evil.example"
		"/login?next=%2F%2Fevil.example":             http.StatusSeeOther,
		"/login?next=https%3A%2F%2Fevil.example":     http.StatusSeeOther,
		"/login?next=%2Fhub&next=%2F%2Fevil.example": http.StatusSeeOther,
	} {
		resp, _ := raw(t, srv, http.MethodGet, path, "", "", nil)
		if resp.StatusCode != status {
			t.Errorf("%s: status %d, want %d", path, resp.StatusCode, status)
		}
		if status == http.StatusSeeOther && resp.Header.Get("Location") != "/login" {
			t.Errorf("%s: sent to %q, want the bare login page", path, resp.Header.Get("Location"))
		}
	}
}

func TestAlertStreamCapacityIsSeparateFromOtherRoutes(t *testing.T) {
	srv, hub := newHub(t)
	for i := 0; i < cap(hub.alertStreamSlots); i++ {
		hub.alertStreamSlots <- struct{}{}
	}
	resp, _ := raw(t, srv, http.MethodGet, "/api/v1/alerts/stream", "", "", nil)
	if resp.StatusCode != http.StatusTooManyRequests || resp.Header.Get("Retry-After") == "" {
		t.Fatalf("stream limit: %d", resp.StatusCode)
	}
	for _, tc := range []struct{ method, path string }{{"HEAD", "/api/v1/alerts/stream"}, {"GET", "/api/v1/alerts"}} {
		resp, _ := raw(t, srv, tc.method, tc.path, "", "", nil)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("%s %s affected by stream capacity: %d", tc.method, tc.path, resp.StatusCode)
		}
	}
}

type stalledAlertWriter struct {
	*httptest.ResponseRecorder
	deadline       time.Time
	flushAttempted bool
}

func (w *stalledAlertWriter) SetWriteDeadline(t time.Time) error { w.deadline = t; return nil }
func (w *stalledAlertWriter) FlushError() error {
	w.flushAttempted = true
	return os.ErrDeadlineExceeded
}

func TestUnwritableAlertStreamReleasesSlot(t *testing.T) {
	_, hub := newHub(t)
	w := &stalledAlertWriter{ResponseRecorder: httptest.NewRecorder()}
	req := httptest.NewRequest(http.MethodGet, "/api/v1/alerts/stream", nil)
	hub.apiAlertStream(w, req, nil)
	if !w.flushAttempted || w.deadline.IsZero() || w.deadline.After(time.Now().Add(6*time.Second)) || len(hub.alertStreamSlots) != 0 {
		t.Fatal("blocked stream had no bounded write deadline or retained its slot")
	}
}
