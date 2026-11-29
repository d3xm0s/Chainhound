package webui

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"github.com/d3xm0s/chainhound/internal/connection"
)

type emptyIndex struct{ headErr error }

func (i emptyIndex) Head(context.Context) (int64, error) { return 120, i.headErr }
func (emptyIndex) History(context.Context, string, int64, int64) connection.History {
	return connection.History{}
}

func TestConnectionHTTP(t *testing.T) {
	const pair = "/api/connection?from=0x1111111111111111111111111111111111111111&to=0x2222222222222222222222222222222222222222"
	for _, tc := range []struct {
		suffix, status string
		wantCode       int
		indexErr       error
	}{
		{"", "not_found", 200, nil}, {"&from_block=121", "", 400, nil}, {"&to_block=1&from_block=2", "", 400, nil},
		{"&to_block=-1", "", 400, nil}, {"&max_intermediaries=3", "", 400, nil}, {"&exclude_services=x", "", 400, nil},
		{"", "incomplete", 200, errors.New("index offline")},
	} {
		rec := httptest.NewRecorder()
		connectionHandler(emptyIndex{tc.indexErr})(rec, httptest.NewRequest(http.MethodGet, pair+tc.suffix, nil))
		var body connectionResponse
		if rec.Code != tc.wantCode || json.Unmarshal(rec.Body.Bytes(), &body) != nil || body.Status != tc.status {
			t.Errorf("%s: %d %s", tc.suffix, rec.Code, rec.Body)
		}
		if tc.status == "not_found" && (!body.Complete || body.FromBlock != 0 || body.ToBlock != 120) {
			t.Errorf("unexpected bounds/status: %+v", body)
		}
		if tc.status == "incomplete" && (body.Complete || len(body.Gaps) == 0) {
			t.Error("head error lost")
		}
	}
	for _, addr := range []string{"0x213…177d8", "0x0000000000000000000000000000000000000000", "0x2222222222222222222222222222222222222222"} {
		req := httptest.NewRequest("GET", pair, nil)
		q := req.URL.Query()
		q.Set("from", addr)
		req.URL.RawQuery = q.Encode()
		rec := httptest.NewRecorder()
		connectionHandler(emptyIndex{})(rec, req)
		if rec.Code != 400 {
			t.Errorf("%s: got %d", url.QueryEscape(addr), rec.Code)
		}
	}
}
