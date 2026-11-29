package netx

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestCacheSeparatesRepresentationsAndOwnsBody(t *testing.T) {
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		io.WriteString(w, r.Header.Get("Accept-Language"))
	}))
	defer srv.Close()
	c := New(Options{})
	for _, lang := range []string{"ru", "en", "ru", "en"} {
		body, err := c.GetBytes(context.Background(), srv.URL, WithHeader("Accept-Language", lang), WithCache(time.Minute))
		if err != nil || string(body) != lang {
			t.Fatalf("language %s returned %q, %v", lang, body, err)
		}
		body[0] = 'X'
	}
	if calls != 2 {
		t.Fatalf("requests %d", calls)
	}
}

func TestLongProviderCooldownStopsRetry(t *testing.T) {
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		w.Header().Set("Retry-After", "900")
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	defer srv.Close()
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	c := New(Options{})
	_, err := c.GetBytes(ctx, srv.URL)
	if Status(err) != 429 || calls != 1 || ctx.Err() != nil {
		t.Fatalf("calls %d, provider error %v, deadline %v", calls, err, ctx.Err())
	}
}

func TestCacheIsBoundedInBytes(t *testing.T) {
	c := newTTLCache(4096)
	megabyte := bytes.Repeat([]byte{'x'}, 1<<20)
	for i := 0; i < 200; i++ {
		c.put(fmt.Sprintf("answer-%d", i), megabyte, time.Hour)
	}
	if c.bytes > maxCacheBytes || len(c.items) > maxCacheBytes>>20 {
		t.Errorf("the cache holds %d bytes in %d entries, the budget is %d", c.bytes, len(c.items), int64(maxCacheBytes))
	}
	if _, ok := c.get("answer-199"); !ok {
		t.Error("the newest answer must be kept")
	}
	if _, ok := c.get("answer-0"); ok {
		t.Error("the oldest answer must have made room")
	}

	// an answer too large to keep is simply fetched again next time
	c.put("huge", bytes.Repeat([]byte{'y'}, maxCachedBody+1), time.Hour)
	if _, ok := c.get("huge"); ok {
		t.Error("an oversized answer was cached")
	}

	// replacing an entry does not leak its bytes
	before := c.bytes
	c.put("answer-199", megabyte[:10], time.Hour)
	if c.bytes != before-int64(len(megabyte))+10 {
		t.Errorf("byte accounting drifted: %d, want %d", c.bytes, before-int64(len(megabyte))+10)
	}
}

func TestCancelledWaiterDoesNotExtendProviderCooldown(t *testing.T) {
	const host = "example.test"
	c := New(Options{Pace: map[string]time.Duration{host: time.Hour}})
	if err := c.waitTurn(context.Background(), host); err != nil {
		t.Fatal(err)
	}
	before := c.gates[host].next
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Millisecond)
	defer cancel()
	if err := c.waitTurn(ctx, host); err != context.DeadlineExceeded {
		t.Fatalf("wait returned %v", err)
	}
	if !c.gates[host].next.Equal(before) {
		t.Fatal("cancelled request consumed a provider time slot")
	}
}

func TestDiagnosticsRedactEndpointsAndResponses(t *testing.T) {
	const endpoint = "https://user:SYNTHETIC@provider.test:8443/SYNTHETIC?key=SYNTHETIC"
	if host := EndpointHost(endpoint); host != "provider.test:8443" {
		t.Fatalf("unexpected endpoint host %q", host)
	}
	if host := EndpointHost("https://SYNTHETIC%zz"); host != "remote" {
		t.Fatal("invalid endpoints must have a generic label")
	}
	if got := RPCDiagnostic(-32000, "provider unavailable: SYNTHETIC"); got != "RPC error -32000: unavailable" {
		t.Fatal("RPC diagnostics should retain only code and known category")
	}
	for _, err := range []error{
		RequestError(endpoint, errors.New("SYNTHETIC")),
		&StatusError{Code: 400, Host: "provider.test", Body: "SYNTHETIC"},
	} {
		if strings.Contains(err.Error(), "SYNTHETIC") || !strings.Contains(err.Error(), "provider.test") {
			t.Fatal("diagnostic revealed the response or endpoint credential")
		}
	}
}
