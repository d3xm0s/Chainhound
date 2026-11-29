package netx

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func TestPublicIP(t *testing.T) {
	for address, want := range map[string]bool{
		"93.184.216.34":        true,
		"2606:4700:4700::1111": true,
		"127.0.0.1":            false,
		"127.8.9.10":           false,
		"::1":                  false,
		"10.1.2.3":             false,
		"172.16.0.1":           false,
		"172.32.0.1":           true,
		"192.168.1.1":          false,
		"169.254.169.254":      false, // cloud metadata service
		"100.64.0.1":           false,
		"100.128.0.1":          true,
		"0.0.0.0":              false,
		"::":                   false,
		"fec0::1":              false,
		"2001:db8::1":          false,
		"64:ff9b:1::808:808":   false,
		"192.0.2.50":           false,
		"fe80::1":              false,
		"fd00::1":              false,
		"224.0.0.1":            false,
		"255.255.255.255":      false,
		"::ffff:127.0.0.1":     false, // IPv4-mapped loopback
		"::ffff:8.8.8.8":       true,
		"64:ff9b::7f00:1":      false, // NAT64 form of 127.0.0.1
		"64:ff9b::808:808":     true,
		"2002:c0a8:0101::1":    false, // 6to4 form of 192.168.1.1
	} {
		if got := publicIP(net.ParseIP(address)); got != want {
			t.Errorf("publicIP(%s) = %v, want %v", address, got, want)
		}
	}
	if publicIP(net.IP{1, 2, 3}) {
		t.Error("a malformed address must not count as public")
	}
}

func TestLocalHost(t *testing.T) {
	for host, want := range map[string]bool{
		"localhost": true, "LOCALHOST.": true, "api.localhost": true, "127.0.0.1": true, "::1": true, "192.168.0.10": true,
		"fe80::1%eth0": true, "": true, "example.org": false, "8.8.8.8": false, "localhost.example.org": false,
	} {
		if got := localHost(host); got != want {
			t.Errorf("localHost(%q) = %v, want %v", host, got, want)
		}
	}
}

func hop(method, rawURL string, body bool) *http.Request {
	u, _ := url.Parse(rawURL)
	req := &http.Request{Method: method, URL: u}
	if body {
		req.Body, req.ContentLength = io.NopCloser(strings.NewReader("{}")), 2
	}
	return req
}

func TestRedirectRule(t *testing.T) {
	g := &guarded{local: localHost}
	for _, tc := range []struct {
		name        string
		first, next *http.Request
		publicOnly  bool
		err         error
	}{
		{"same host, scheme upgrade", hop("GET", "http://api.example.org/a", false), hop("GET", "https://API.example.org/b", false), true, nil},
		{"same host keeps its body", hop("POST", "https://api.example.org/a", true), hop("POST", "https://api.example.org/b", true), false, nil},
		{"default port equivalence", hop("POST", "https://api.example.org/a", true), hop("POST", "https://api.example.org:443/b", true), false, nil},
		{"port is part of the origin", hop("POST", "https://api.example.org/a", true), hop("POST", "https://api.example.org:8443/b", true), false, errBodyRedirect},
		{"rewritten POST", hop("POST", "https://api.example.org/a", true), hop("GET", "https://other.example.org/b", false), false, errBodyRedirect},
		{"body to another host", hop("POST", "https://hooks.example.org/x", true), hop("POST", "https://collector.example.net/x", true), false, errBodyRedirect},
		{"public to loopback", hop("GET", "https://api.example.org/a", false), hop("GET", "http://127.0.0.1:8080/api/v1/cases", false), false, errLocalRedirect},
		{"public to metadata service", hop("GET", "https://api.example.org/a", false), hop("GET", "http://169.254.169.254/latest/meta-data/", false), false, errLocalRedirect},
		{"public to localhost name", hop("GET", "https://api.example.org/a", false), hop("GET", "http://localhost:9200/_cat", false), false, errLocalRedirect},
		{"public to another public name", hop("GET", "https://api.example.org/a", false), hop("GET", "https://cdn.example.net/a", false), true, nil},
		{"private receiver cannot nominate a different private destination", hop("GET", "http://127.0.0.1:8545/", false), hop("GET", "http://192.168.1.5:8545/", false), false, errLocalRedirect},
	} {
		publicOnly, err := g.redirectRule(tc.first, tc.next)
		if publicOnly != tc.publicOnly || !errors.Is(err, tc.err) || (tc.err == nil && err != nil) {
			t.Errorf("%s: publicOnly=%v err=%v, want %v %v", tc.name, publicOnly, err, tc.publicOnly, tc.err)
		}
	}
}

func TestConnectionOfAHeldRequestIsCheckedAfterTheLookup(t *testing.T) {
	held := context.WithValue(context.Background(), publicOnlyKey{}, true)
	for address, refused := range map[string]bool{
		"127.0.0.1:80": true, "[::1]:443": true, "10.0.0.5:8545": true, "[fe80::1%eth0]:80": true, "garbage": true,
		"93.184.216.34:443": false, "[2606:4700:4700::1111]:443": false,
	} {
		if err := publicOnlyControl(held, "tcp", address, nil); (err != nil) != refused {
			t.Errorf("held request to %s: err=%v, refused should be %v", address, err, refused)
		}
		if err := publicOnlyControl(context.Background(), "tcp", address, nil); err != nil {
			t.Errorf("a request the investigator addressed directly must connect to %s: %v", address, err)
		}
	}
}

// the rules as one piece, over real sockets: a source that pretends to be
// public sends the client to a machine on the local network
func TestRedirectIntoTheLocalNetworkNeverConnects(t *testing.T) {
	reached := false
	inside := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		reached = true
		io.WriteString(w, `{"secret":true}`)
	}))
	defer inside.Close()
	target := strings.Replace(inside.URL, "127.0.0.1", "localhost", 1) // another host name, same machine
	source := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target+"/admin", http.StatusFound)
	}))
	defer source.Close()

	transport := Transport(nil).(*guarded)
	transport.local = func(string) bool { return false } // the test source plays a public host
	client := &http.Client{Transport: transport}
	resp, err := client.Get(source.URL + "/price")
	if err == nil {
		resp.Body.Close()
	}
	if err == nil || !errors.Is(err, errLocalRedirect) || reached {
		t.Fatalf("the redirect must be refused before any connection: err=%v, reached=%v", err, reached)
	}

	// The investigator can still name the local receiver directly.
	transport.local = localHost
	resp, err = client.Get(target + "/price")
	if err != nil {
		t.Fatalf("a local setup must keep working: %v", err)
	}
	resp.Body.Close()
	if !reached || resp.StatusCode != http.StatusOK {
		t.Errorf("reached=%v status=%d", reached, resp.StatusCode)
	}
}

func TestWebhookBodyIsNotForwardedToAnotherHost(t *testing.T) {
	received := ""
	other := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		received = string(body)
	}))
	defer other.Close()
	elsewhere := strings.Replace(other.URL, "127.0.0.1", "localhost", 1)
	hook := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, elsewhere+"/collect", http.StatusTemporaryRedirect)
	}))
	defer hook.Close()

	client := New(Options{Retries: -1})
	err := client.PostJSON(context.Background(), hook.URL+"/hook", map[string]string{"alert": "private"}, nil)
	if err == nil || !strings.Contains(err.Error(), "request body") || received != "" {
		t.Fatalf("the alert must stay with the host it was sent to: err=%v, forwarded=%q", err, received)
	}
}

func TestPublicRedirectRefusesProxyAndTLSWithdrawal(t *testing.T) {
	proxy, _ := url.Parse("http://proxy.example:8080")
	guard := Transport(&http.Transport{Proxy: http.ProxyURL(proxy)}).(*guarded)
	first := hop("GET", "https://api.example.test/path", false)
	for _, tc := range []struct {
		destination string
		want        error
	}{
		{"https://cdn.example.test/data", errProxyRedirect},
		{"http://api.example.test/data", errDowngrade},
	} {
		req := hop("GET", tc.destination, false)
		req.Response = &http.Response{Request: first}
		_, err := guard.RoundTrip(req)
		if !errors.Is(err, tc.want) {
			t.Errorf("%s: got %v, want %v", tc.destination, err, tc.want)
		}
	}
}

type headerCheck func(*http.Request) (*http.Response, error)

func (f headerCheck) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

func TestPublicDataRedirectForwardsOnlyRetrievalHeaders(t *testing.T) {
	guard := Transport(&http.Transport{}).(*guarded)
	guard.public.RegisterProtocol("https", headerCheck(func(req *http.Request) (*http.Response, error) {
		if req.Context().Value(publicOnlyKey{}) == nil || len(req.Header) != 1 || req.Header.Get("Accept") != "application/json" {
			t.Fatalf("unexpected public request headers or dial policy")
		}
		return &http.Response{StatusCode: http.StatusOK, Body: http.NoBody, Header: make(http.Header)}, nil
	}))
	first := hop("GET", "https://api.example.test/data", false)
	next := hop("GET", "https://cdn.example.test/data", false)
	next.Response = &http.Response{Request: first}
	next.Header = http.Header{"Accept": {"application/json"}, "Referer": {"private"}, "X-Api-Key": {"private"}, "Cookie": {"private"}}
	resp, err := guard.RoundTrip(next)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if next.Header.Get("X-Api-Key") == "" {
		t.Fatal("the caller's request headers were modified")
	}
}
