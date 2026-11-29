package netx

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"syscall"
	"time"
)

// An explicitly configured local receiver is permitted. A redirect from a
// public source is not authority to read from the local network or forward
// credentials to a different origin.
var (
	errBodyRedirect  = errors.New("redirect refused: the request body belongs to a different origin")
	errLocalRedirect = errors.New("redirect refused: destination is not public")
	errDowngrade     = errors.New("redirect refused: HTTPS is required")
	errProxyRedirect = errors.New("redirect refused: the proxy controls destination resolution")
)

type publicOnlyKey struct{}

// Transport keeps separate connection pools for the original destination and
// for redirects that require an address check on every new connection.
func Transport(base *http.Transport) http.RoundTripper {
	if base == nil {
		base = http.DefaultTransport.(*http.Transport).Clone()
	}
	public := base.Clone()
	public.Proxy = nil
	public.DialTLSContext = nil
	public.DialTLS = nil
	dialer := &net.Dialer{Timeout: 30 * time.Second, KeepAlive: 30 * time.Second, ControlContext: publicOnlyControl}
	public.DialContext = dialer.DialContext
	return &guarded{base: base, public: public, local: localHost}
}

type guarded struct {
	base, public *http.Transport
	local        func(host string) bool
}

func (g *guarded) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.Response == nil || req.Response.Request == nil {
		return g.base.RoundTrip(req)
	}
	previous := req.Response.Request
	first := previous
	for first.Response != nil && first.Response.Request != nil {
		first = first.Response.Request
	}
	if previous.URL.Scheme == "https" && req.URL.Scheme != "https" {
		return nil, errDowngrade
	}
	publicOnly, err := g.redirectRule(first, req)
	if err != nil {
		return nil, err
	}
	req = req.Clone(req.Context())
	// net/http includes the complete previous path and query in Referer.
	req.Header.Del("Referer")
	if !sameOrigin(first.URL, req.URL) || !sameOrigin(previous.URL, req.URL) {
		// Integration credentials can use any header name. Copy only headers
		// needed to retrieve public data.
		headers := make(http.Header)
		for _, key := range []string{"Accept", "Accept-Language", "User-Agent", "Range"} {
			if values := req.Header.Values(key); len(values) > 0 {
				headers[key] = values
			}
		}
		req.Header = headers
		req.Host = ""
	}
	if !publicOnly {
		return g.base.RoundTrip(req)
	}
	if g.base.Proxy != nil {
		proxy, err := g.base.Proxy(req)
		if err != nil || proxy != nil {
			return nil, errProxyRedirect
		}
	}
	return g.public.RoundTrip(req.WithContext(context.WithValue(req.Context(), publicOnlyKey{}, true)))
}

func (g *guarded) redirectRule(first, next *http.Request) (bool, error) {
	if next.URL.User != nil {
		return false, errors.New("redirect refused: embedded credentials")
	}
	if sameOrigin(first.URL, next.URL) {
		return false, nil
	}
	// Inspect the original method as well: a 301, 302 or 303 may have
	// rewritten the outgoing POST to a bodyless GET.
	if first.Method != http.MethodGet && first.Method != http.MethodHead ||
		first.ContentLength != 0 || next.ContentLength != 0 ||
		(first.Body != nil && first.Body != http.NoBody) || (next.Body != nil && next.Body != http.NoBody) {
		return false, errBodyRedirect
	}
	if g.local(next.URL.Hostname()) {
		return false, errLocalRedirect
	}
	return true, nil
}

func sameOrigin(a, b *url.URL) bool {
	return a.Scheme == b.Scheme && strings.EqualFold(a.Hostname(), b.Hostname()) && effectivePort(a) == effectivePort(b)
}

func effectivePort(u *url.URL) string {
	if port := u.Port(); port != "" {
		return port
	}
	if u.Scheme == "https" {
		return "443"
	}
	return "80"
}

func (g *guarded) CloseIdleConnections() {
	g.base.CloseIdleConnections()
	g.public.CloseIdleConnections()
}

// publicOnlyControl - runs right before a connection is made, with the
// address the name resolved to. Checking here, not before the lookup, is what
// defeats a name that answers with a private address.
func publicOnlyControl(ctx context.Context, _, address string, _ syscall.RawConn) error {
	if ctx.Value(publicOnlyKey{}) == nil {
		return nil
	}
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		return errLocalRedirect
	}
	if i := strings.IndexByte(host, '%'); i >= 0 {
		host = host[:i] // zone of a link-local address
	}
	if ip := net.ParseIP(host); ip == nil || !publicIP(ip) {
		return fmt.Errorf("%w (%s)", errLocalRedirect, host)
	}
	return nil
}

// localHost - true when a URL host names this machine or a private network outright
func localHost(host string) bool {
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	if host == "" || host == "localhost" || strings.HasSuffix(host, ".localhost") {
		return true
	}
	if i := strings.IndexByte(host, '%'); i >= 0 {
		host = host[:i]
	}
	ip := net.ParseIP(host)
	return ip != nil && !publicIP(ip)
}

var (
	nat64Prefix = netip.MustParsePrefix("64:ff9b::/96")
	globalV6    = netip.MustParsePrefix("2000::/3")
	teredo      = netip.MustParsePrefix("2001::/32")
	documentV6  = netip.MustParsePrefix("2001:db8::/32")
	sixToFour   = netip.MustParsePrefix("2002::/16")
)

// PublicIP - true for an address routed on the public internet
func PublicIP(ip net.IP) bool { return publicIP(ip) }

// publicIP - false for every address that is not routed on the public internet
func publicIP(ip net.IP) bool {
	if ip.IsLoopback() || ip.IsPrivate() || ip.IsUnspecified() || ip.IsMulticast() ||
		ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsInterfaceLocalMulticast() {
		return false
	}
	if v4 := ip.To4(); v4 != nil {
		switch {
		case v4[0] == 0, v4[0] >= 240: // "this network", reserved and broadcast
			return false
		case v4[0] == 100 && v4[1]&0xc0 == 64: // 100.64.0.0/10 carrier-grade NAT
			return false
		case v4[0] == 192 && v4[1] == 0 && v4[2] == 0: // 192.0.0.0/24 protocol assignments
			return false
		case v4[0] == 192 && v4[1] == 0 && v4[2] == 2,
			v4[0] == 198 && v4[1] == 51 && v4[2] == 100,
			v4[0] == 203 && v4[1] == 0 && v4[2] == 113: // documentation
			return false
		case v4[0] == 198 && v4[1]&0xfe == 18: // 198.18.0.0/15 benchmarking
			return false
		}
		return true
	}
	addr, ok := netip.AddrFromSlice(ip)
	if !ok || !addr.Is6() {
		return false
	}
	switch {
	case nat64Prefix.Contains(addr):
		return publicIP(net.IP(ip[12:16]))
	case sixToFour.Contains(addr):
		return publicIP(net.IP(ip[2:6]))
	case !globalV6.Contains(addr), teredo.Contains(addr), documentV6.Contains(addr):
		return false
	}
	return true
}
