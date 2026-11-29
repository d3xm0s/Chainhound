package webui

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

type quoteTransport func(*http.Request) (*http.Response, error)

func (f quoteTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestPricesUseFreshQuotesAndCorrectPolygonToken(t *testing.T) {
	oldClient := priceClient
	t.Cleanup(func() { priceClient = oldClient; priceStore.quotes = nil; priceStore.nextRefresh = time.Time{} })
	priceStore.quotes = nil
	priceStore.nextRefresh = time.Time{}
	calls := 0
	priceClient = &http.Client{Transport: quoteTransport(func(r *http.Request) (*http.Response, error) {
		calls++
		q := r.URL.Query()
		if strings.Contains(q.Get("ids"), "matic-network") || !strings.Contains(q.Get("ids"), "polygon-ecosystem-token") || q.Get("include_last_updated_at") != "true" {
			t.Fatalf("query %v", q)
		}
		body := fmt.Sprintf(`{"polygon-ecosystem-token":{"usd":0.25,"last_updated_at":%d},"litecoin":{"usd":42,"last_updated_at":1},"tether":{"usd":0.98,"last_updated_at":%d}}`, time.Now().Unix(), time.Now().Unix())
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body))}, nil
	})}
	for i := 0; i < 2; i++ {
		rec := httptest.NewRecorder()
		handlePrices(rec, httptest.NewRequest("GET", "/api/prices", nil))
		var got map[string]float64
		if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
			t.Fatal(err)
		}
		if rec.Code != 200 || got["POL"] != 0.25 || got["USDT"] != 0.98 || len(got) != 2 || rec.Header().Get("X-Prices-As-Of") == "" {
			t.Fatalf("bad response %v %d", got, rec.Code)
		}
	}
	if calls != 1 {
		t.Fatalf("upstream requests %d", calls)
	}
	priceStore.quotes = nil
	rec := httptest.NewRecorder()
	handlePrices(rec, httptest.NewRequest("GET", "/api/prices", nil))
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("cold cache without current quotes returned %d", rec.Code)
	}
}
