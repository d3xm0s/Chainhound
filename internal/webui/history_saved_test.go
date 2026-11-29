package webui

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"testing"
)

func TestSavedHistoryUsesSelectedHubProfile(t *testing.T) {
	t.Setenv("CHAINHOUND_HOME", t.TempDir())
	dir := t.TempDir()
	SetDataDir(dir)
	t.Cleanup(func() { SetDataDir("") })

	path := filepath.Join(dir, "verified-history", "polygon", historyTestAddress, "100")
	if err := os.MkdirAll(path, 0700); err != nil {
		t.Fatal(err)
	}
	manifest := fmt.Sprintf(`{"version":1,"complete":true,"network":"polygon","address":"%s","head":100,"block_hash":"0x%064x","feeds":{"native":{"total":0,"pages":[]},"erc20":{"total":0,"pages":[]}}}`, historyTestAddress, 100)
	if err := os.WriteFile(filepath.Join(path, "manifest.json"), []byte(manifest), 0600); err != nil {
		t.Fatal(err)
	}
	h := withPlatform(newHandler())
	c := historyCursor{Version: 1, Address: historyTestAddress, Network: "polygon", Feed: "native", Head: 100}
	query := url.Values{"network": {c.Network}, "feed": {c.Feed}, "address": {c.Address}, "cursor": {c.encode()}}
	req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1/api/history?"+query.Encode(), nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	var page historyResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &page); err != nil {
		t.Fatalf("HTTP %d: %s", rec.Code, rec.Body)
	}
	if rec.Code != http.StatusOK || !page.Complete || page.Provider != "Verified local archive" ||
		page.Head != c.Head || page.NextCursor != "" || page.Transfers == nil || len(page.Transfers) != 0 {
		t.Fatalf("HTTP %d: %+v", rec.Code, page)
	}
}
