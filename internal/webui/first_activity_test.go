package webui

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/d3xm0s/chainhound/internal/chains"
)

func TestFirstActivityNetworkAndLabel(t *testing.T) {
	const addr = "0xabc0000000000000000000000000000000000001"
	calls := 0
	handler := firstActivityHandler(func(_ context.Context, chain, address string) (chains.EVMFirstActivity, error) {
		calls++
		if address != addr {
			t.Fatalf("address %q", address)
		}
		return chains.EVMFirstActivity{Chain: chain, Address: address, Incoming: chains.FirstActivitySearch{
			State: "partial", Event: &chains.FirstActivityEvent{Transfer: chains.Transfer{From: "0x12d66f87a04a9e220743712ce6d9bb1b5616b8fc"}}}}, nil
	})
	for _, chain := range []string{"ethereum", "base"} {
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequest("GET", "/api/first-activity?chain="+chain+"&address="+"0x"+strings.ToUpper(addr[2:]), nil))
		var actual struct {
			FundingLabel *struct{ Name string }     `json:"funding_label"`
			Incoming     chains.FirstActivitySearch `json:"incoming"`
			CheckedAt    int64                      `json:"checked_at"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &actual); err != nil {
			t.Fatal(err)
		}
		if rec.Code != http.StatusOK || actual.CheckedAt <= 0 || actual.Incoming.State != "partial" || (actual.FundingLabel != nil) != (chain == "ethereum") {
			t.Fatalf("incorrect network attribution/coverage: %s", rec.Body.String())
		}
	}
	for _, check := range []struct {
		method, path string
		code         int
	}{
		{"POST", "/api/first-activity", 405}, {"GET", "/api/first-activity?address=" + addr + "&chain=other", 400},
		{"GET", "/api/first-activity?address=bad&chain=ethereum", 400},
	} {
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequest(check.method, check.path, nil))
		if rec.Code != check.code {
			t.Fatalf("%s returned %d", check.path, rec.Code)
		}
	}
	if calls != 2 {
		t.Fatalf("unexpected provider calls: %d", calls)
	}
}
