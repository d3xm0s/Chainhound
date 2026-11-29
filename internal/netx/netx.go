// Package netx is the shared outbound HTTP layer for the platform modules:
// bounded retries with backoff, per-host pacing, response size caps and a
// small TTL cache. Every data source goes through it, so one place decides
// how politely and how reliably the engine talks to public APIs.
package netx

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// UserAgent - identity sent with every outbound request
const UserAgent = "Chainhound/1.2"

const (
	defaultTimeout = 20 * time.Second
	defaultRetries = 2
	defaultMaxBody = 16 << 20
	maxBackoff     = 8 * time.Second
	maxRetryAfter  = 15 * time.Second
)

// Options - construction parameters, zero values pick sane defaults
type Options struct {
	Timeout   time.Duration            // per attempt
	Retries   int                      // extra attempts after the first one
	MaxBody   int64                    // response size cap in bytes
	UserAgent string                   // overrides the default identity
	Pace      map[string]time.Duration // minimum gap between requests per host
	Transport http.RoundTripper        // custom transport, tests plug in here
}

// Client - HTTP client with retries, pacing and caching
type Client struct {
	hc      *http.Client
	ua      string
	timeout time.Duration
	retries int
	maxBody int64

	mu    sync.Mutex
	pace  map[string]time.Duration
	gates map[string]*paceGate

	cache *ttlCache
}

// paceGate lets only the head of a host's queue wait on the dispatch timer.
type paceGate struct {
	turn chan struct{}
	next time.Time
}

// StatusError - a response outside 2xx, with a short body sample for diagnostics
type StatusError struct {
	Code int
	Host string
	Body string `json:"-"` // for internal status classification only
}

func (e *StatusError) Error() string {
	return fmt.Sprintf("http %d from %s", e.Code, e.Host)
}

// Status - HTTP status carried by an error, 0 when the error is not a StatusError
func Status(err error) int {
	var se *StatusError
	if errors.As(err, &se) {
		return se.Code
	}
	return 0
}

// NotFound - true when the remote side answered 404
func NotFound(err error) bool { return Status(err) == http.StatusNotFound }

// defaultPace - spacing that keeps the engine inside the free tiers of public APIs
var defaultPace = map[string]time.Duration{
	"api.blockchair.com":               1200 * time.Millisecond,
	"toncenter.com":                    1100 * time.Millisecond,
	"api.gopluslabs.io":                700 * time.Millisecond,
	"sandbox-api.3xpl.com":             600 * time.Millisecond,
	"api.trongrid.io":                  250 * time.Millisecond,
	"api.mainnet-beta.solana.com":      150 * time.Millisecond,
	"eth.blockscout.com":               120 * time.Millisecond,
	"explorer.optimism.io":             120 * time.Millisecond,
	"web.archive.org":                  500 * time.Millisecond,
	"metadata.services.blockscout.com": 150 * time.Millisecond,
}

// New - build a client, missing options fall back to defaults
func New(o Options) *Client {
	if o.Timeout <= 0 {
		o.Timeout = defaultTimeout
	}
	if o.Retries < 0 {
		o.Retries = 0
	} else if o.Retries == 0 {
		o.Retries = defaultRetries
	}
	if o.MaxBody <= 0 {
		o.MaxBody = defaultMaxBody
	}
	if o.UserAgent == "" {
		o.UserAgent = UserAgent
	}
	pace := make(map[string]time.Duration, len(defaultPace)+len(o.Pace))
	for h, d := range defaultPace {
		pace[h] = d
	}
	for h, d := range o.Pace {
		pace[h] = d
	}
	hc := &http.Client{Transport: o.Transport}
	if hc.Transport == nil {
		tr := http.DefaultTransport.(*http.Transport).Clone()
		tr.MaxIdleConnsPerHost = 8
		tr.ResponseHeaderTimeout = o.Timeout
		hc.Transport = Transport(tr)
	}
	return &Client{
		hc:      hc,
		ua:      o.UserAgent,
		timeout: o.Timeout,
		retries: o.Retries,
		maxBody: o.MaxBody,
		pace:    pace,
		gates:   map[string]*paceGate{},
		cache:   newTTLCache(4096),
	}
}

// Default - process-wide client shared by the platform modules
var Default = New(Options{})

// SetPace - adjust the minimum gap between requests to one host
func (c *Client) SetPace(host string, gap time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if gap <= 0 {
		delete(c.pace, host)
		return
	}
	c.pace[host] = gap
}

// reqConfig - per-request knobs collected from options
type reqConfig struct {
	headers       map[string]string
	cacheTTL      time.Duration
	timeout       time.Duration
	retries       int
	hasRetry      bool
	noRedirects   bool
	retryStatuses []int
}

// Option - per-request modifier
type Option func(*reqConfig)

// WithHeader - add one request header
func WithHeader(key, value string) Option {
	return func(rc *reqConfig) {
		if rc.headers == nil {
			rc.headers = map[string]string{}
		}
		rc.headers[http.CanonicalHeaderKey(key)] = value
	}
}

// WithCache - reuse a successful response for the given time
func WithCache(ttl time.Duration) Option {
	return func(rc *reqConfig) { rc.cacheTTL = ttl }
}

// WithTimeout - override the per-attempt timeout
func WithTimeout(d time.Duration) Option {
	return func(rc *reqConfig) { rc.timeout = d }
}

// WithRetries - override the number of extra attempts, 0 disables retrying
func WithRetries(n int) Option {
	return func(rc *reqConfig) { rc.retries, rc.hasRetry = n, true }
}

// WithoutRedirects keeps credential-bearing deliveries at the configured URL.
func WithoutRedirects() Option {
	return func(rc *reqConfig) { rc.noRedirects = true }
}

// WithRetryStatuses extends the transient HTTP statuses for one request.
func WithRetryStatuses(codes ...int) Option {
	return func(rc *reqConfig) { rc.retryStatuses = codes }
}

// GetJSON - GET a URL and decode the JSON body into out
func (c *Client) GetJSON(ctx context.Context, rawURL string, out any, opts ...Option) error {
	body, err := c.Do(ctx, http.MethodGet, rawURL, nil, opts...)
	if err != nil {
		return err
	}
	return decode(body, out, rawURL)
}

// PostJSON - POST a JSON payload and decode the JSON answer into out
func (c *Client) PostJSON(ctx context.Context, rawURL string, payload, out any, opts ...Option) error {
	data, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	opts = append([]Option{WithHeader("Content-Type", "application/json")}, opts...)
	body, err := c.Do(ctx, http.MethodPost, rawURL, data, opts...)
	if err != nil {
		return err
	}
	return decode(body, out, rawURL)
}

// GetBytes - GET a URL and return the raw body
func (c *Client) GetBytes(ctx context.Context, rawURL string, opts ...Option) ([]byte, error) {
	return c.Do(ctx, http.MethodGet, rawURL, nil, opts...)
}

func decode(body []byte, out any, rawURL string) error {
	if out == nil {
		return nil
	}
	if err := json.Unmarshal(body, out); err != nil {
		return fmt.Errorf("invalid JSON response from %s", EndpointHost(rawURL))
	}
	return nil
}

// Do - run one logical request: cache lookup, pacing, bounded retries
func (c *Client) Do(ctx context.Context, method, rawURL string, payload []byte, opts ...Option) ([]byte, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	rc := reqConfig{}
	for _, o := range opts {
		o(&rc)
	}
	timeout := c.timeout
	if rc.timeout > 0 {
		timeout = rc.timeout
	}
	retries := c.retries
	if rc.hasRetry {
		retries = max(0, rc.retries)
	}

	var key string
	if rc.cacheTTL > 0 {
		// Include representation headers and hash request data before retaining a key.
		metadata, err := json.Marshal([]any{method, rawURL, rc.headers, rc.noRedirects})
		if err != nil {
			return nil, err
		}
		digest := sha256.New()
		digest.Write(metadata)
		digest.Write(payload)
		key = string(digest.Sum(nil))
		if hit, ok := c.cache.get(key); ok {
			return hit, nil
		}
	}

	host := EndpointHost(rawURL)
	var lastErr error
	for attempt := 0; attempt <= retries; attempt++ {
		if attempt > 0 {
			delay := backoff(attempt, lastErr)
			if delay > maxRetryAfter {
				return nil, lastErr
			}
			if err := sleep(ctx, delay); err != nil {
				return nil, err
			}
		}
		if err := c.waitTurn(ctx, host); err != nil {
			return nil, err
		}
		body, err := c.attempt(ctx, method, rawURL, payload, rc, timeout)
		if err == nil {
			if key != "" {
				c.cache.put(key, body, rc.cacheTTL)
			}
			return body, nil
		}
		lastErr = err
		if ctx.Err() != nil || (!retryable(err) && !slices.Contains(rc.retryStatuses, Status(err))) {
			break
		}
	}
	return nil, lastErr
}

// attempt - one HTTP round trip with its own deadline
func (c *Client) attempt(ctx context.Context, method, rawURL string, payload []byte, rc reqConfig, timeout time.Duration) ([]byte, error) {
	actx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	var rd io.Reader
	if payload != nil {
		rd = bytes.NewReader(payload)
	}
	req, err := http.NewRequestWithContext(actx, method, rawURL, rd)
	if err != nil {
		return nil, errors.New("invalid request endpoint")
	}
	req.Header.Set("User-Agent", c.ua)
	req.Header.Set("Accept", "application/json")
	for k, v := range rc.headers {
		req.Header.Set(k, v)
	}

	hc := c.hc
	if rc.noRedirects {
		local := *hc
		local.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
		hc = &local
	}
	resp, err := hc.Do(req)
	if err != nil {
		return nil, RequestError(rawURL, err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, c.maxBody+1))
	if err != nil {
		return nil, RequestError(rawURL, err)
	}
	if int64(len(body)) > c.maxBody {
		return nil, fmt.Errorf("%s: response exceeds %d bytes", EndpointHost(rawURL), c.maxBody)
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		se := &StatusError{Code: resp.StatusCode, Host: EndpointHost(rawURL), Body: sample(body)}
		if ra := retryAfter(resp.Header.Get("Retry-After")); ra > 0 {
			return nil, &retryAfterError{StatusError: se, wait: ra}
		}
		return nil, se
	}
	return body, nil
}

// retryAfterError - status error that carries the server's own cooldown hint
type retryAfterError struct {
	*StatusError
	wait time.Duration
}

func (e *retryAfterError) Unwrap() error { return e.StatusError }

// waitTurn advances the host clock only when a request can be sent. Cancelled
// callers release their turn without adding delay for later investigations.
func (c *Client) waitTurn(ctx context.Context, host string) error {
	c.mu.Lock()
	gap := c.pace[host]
	if gap <= 0 {
		c.mu.Unlock()
		return ctx.Err()
	}
	gate := c.gates[host]
	if gate == nil {
		gate = &paceGate{turn: make(chan struct{}, 1)}
		c.gates[host] = gate
	}
	c.mu.Unlock()

	select {
	case <-ctx.Done():
		return ctx.Err()
	case gate.turn <- struct{}{}:
	}
	defer func() { <-gate.turn }()
	if err := sleep(ctx, time.Until(gate.next)); err != nil {
		return err
	}
	gate.next = time.Now().Add(gap)
	return nil
}

// retryable - transient failures worth another attempt
func retryable(err error) bool {
	switch Status(err) {
	case 0:
		return !errors.Is(err, context.Canceled)
	case http.StatusTooManyRequests, 430, http.StatusRequestTimeout,
		http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout,
		520, 521, 522, 523, 524:
		return true
	}
	return false
}

// backoff - exponential delay with jitter, a Retry-After hint wins when present
func backoff(attempt int, err error) time.Duration {
	var ra *retryAfterError
	if errors.As(err, &ra) && ra.wait > 0 {
		return ra.wait
	}
	d := 400 * time.Millisecond << uint(attempt-1)
	if d > maxBackoff {
		d = maxBackoff
	}
	return d + time.Duration(rand.Int63n(int64(250*time.Millisecond)))
}

func retryAfter(v string) time.Duration {
	if v == "" {
		return 0
	}
	if secs, err := strconv.Atoi(strings.TrimSpace(v)); err == nil && secs > 0 {
		if secs > int(maxRetryAfter/time.Second) {
			return maxRetryAfter + time.Second
		}
		return time.Duration(secs) * time.Second
	}
	if at, err := http.ParseTime(v); err == nil {
		if d := time.Until(at); d > 0 {
			return d
		}
	}
	return 0
}

func sleep(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return ctx.Err()
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// RPCDiagnostic keeps useful failure categories without exposing a node's
// message, which can echo a credential or a complete request.
func RPCDiagnostic(code int, message string) string {
	label := fmt.Sprintf("RPC error %d", code)
	if len(message) > 1024 {
		message = message[:1024]
	}
	message = strings.ToLower(message)
	for _, category := range []string{"rate limit", "too many requests", "unavailable", "overloaded", "timeout", "timed out", "execution reverted", "method not found", "invalid params"} {
		if strings.Contains(message, category) {
			return label + ": " + category
		}
	}
	return label
}

// RequestError reports the failure category without echoing a request URL,
// a proxy's response, or a certificate name supplied by a remote peer.
func RequestError(rawURL string, err error) error {
	if err == nil {
		return nil
	}
	for _, known := range []error{context.Canceled, context.DeadlineExceeded, errBodyRedirect, errLocalRedirect, errDowngrade, errProxyRedirect} {
		if errors.Is(err, known) {
			return fmt.Errorf("%s: %w", EndpointHost(rawURL), known)
		}
	}
	var timeout net.Error
	if errors.As(err, &timeout) && timeout.Timeout() {
		return fmt.Errorf("%s: %w", EndpointHost(rawURL), context.DeadlineExceeded)
	}
	return fmt.Errorf("connection to %s failed", EndpointHost(rawURL))
}

// EndpointHost retains only the host and optional port used for pacing and
// diagnostics. A malformed endpoint can itself contain a credential.
func EndpointHost(rawURL string) string {
	u, err := url.Parse(rawURL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" {
		return "remote"
	}
	return u.Host
}

// sample - short single-line excerpt of an error body
func sample(body []byte) string {
	const limit = 180
	if len(body) > 4096 {
		body = body[:4096]
	}
	s := strings.Join(strings.Fields(string(body)), " ")
	if strings.HasPrefix(s, "<") {
		return "" // html error pages carry no signal
	}
	if len(s) > limit {
		s = s[:limit] + "..."
	}
	return s
}

// GetJSON - package level shortcut over the Default client
func GetJSON(ctx context.Context, rawURL string, out any, opts ...Option) error {
	return Default.GetJSON(ctx, rawURL, out, opts...)
}

// PostJSON - package level shortcut over the Default client
func PostJSON(ctx context.Context, rawURL string, payload, out any, opts ...Option) error {
	return Default.PostJSON(ctx, rawURL, payload, out, opts...)
}

// GetBytes - package level shortcut over the Default client
func GetBytes(ctx context.Context, rawURL string, opts ...Option) ([]byte, error) {
	return Default.GetBytes(ctx, rawURL, opts...)
}
