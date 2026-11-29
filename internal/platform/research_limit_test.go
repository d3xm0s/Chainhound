package platform

import (
	"net/http"
	"testing"
)

func TestBusyInvestigationsDoNotBlockLocalDashboard(t *testing.T) {
	srv, h := newHub(t)
	for i := 0; i < cap(h.researchSlots); i++ {
		h.researchSlots <- struct{}{}
	}
	for _, path := range []string{"/api/trace", "/api/v1/mentions", "/api/v1/mentions/"} {
		resp, _ := do(t, srv, call{path: path})
		if resp.StatusCode != http.StatusTooManyRequests || resp.Header.Get("Retry-After") == "" {
			t.Fatal("missing capacity limit on", path)
		}
	}
	for _, path := range []string{"/hub", "/api/v1/meta"} {
		resp, _ := do(t, srv, call{path: path})
		if resp.StatusCode != http.StatusOK {
			t.Fatal("blocked local route", path)
		}
	}
	<-h.researchSlots
	resp, _ := do(t, srv, call{path: "/api/scan"})
	if resp.StatusCode != http.StatusOK || len(h.researchSlots) != cap(h.researchSlots)-1 {
		t.Fatal("capacity not released")
	}
}
