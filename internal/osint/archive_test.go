package osint

import (
	"io"
	"net/http"
	"strings"
	"testing"
)

type archiveFixtureTransport func(*http.Request) (*http.Response, error)

func (f archiveFixtureTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	return f(request)
}

func TestSnapshotRequiresConfirmedReplay(t *testing.T) {
	const target = "https://example.test/article?a=1"
	const replay = "/web/20261126120000/" + target
	tests := []struct {
		name       string
		pageURL    string
		code       int
		headerName string
		location   string
		wantSaved  bool
		wantCall   bool
	}{
		{name: "content location", pageURL: target + "#section", code: 200, headerName: "Content-Location", location: replay, wantSaved: true, wantCall: true},
		{name: "same-origin redirect", pageURL: target, code: 302, headerName: "Location", location: waybackOrigin + replay, wantSaved: true, wantCall: true},
		{name: "generic successful response", pageURL: target, code: 200, wantCall: true},
		{name: "error status", pageURL: target, code: 500, headerName: "Content-Location", location: replay, wantCall: true},
		{name: "off-origin redirect", pageURL: target, code: 302, headerName: "Location", location: "https://other.test" + replay, wantCall: true},
		{name: "wrong page", pageURL: target, code: 200, headerName: "Content-Location", location: "/web/20261126120000/https://example.test/other", wantCall: true},
		{name: "invalid timestamp", pageURL: target, code: 200, headerName: "Content-Location", location: "/web/20269926120000/" + target, wantCall: true},
		{name: "non-HTTP link", pageURL: "file:///local/path"},
		{name: "URL credentials", pageURL: "https://example-user@example.test/article"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			previousClient := archiveClient
			t.Cleanup(func() { archiveClient = previousClient })
			calls := 0
			archiveClient = &http.Client{
				CheckRedirect: previousClient.CheckRedirect,
				Transport: archiveFixtureTransport(func(request *http.Request) (*http.Response, error) {
					calls++
					if request.Method != http.MethodGet || request.URL.String() != waybackOrigin+"/save/"+target {
						t.Fatalf("unexpected archive request %s %s", request.Method, request.URL)
					}
					headers := make(http.Header)
					if tc.headerName != "" {
						headers.Set(tc.headerName, tc.location)
					}
					return &http.Response{StatusCode: tc.code, Header: headers, Body: io.NopCloser(strings.NewReader(""))}, nil
				}),
			}
			got := Snapshot(tc.pageURL)
			if tc.wantCall && calls != 1 || !tc.wantCall && calls != 0 {
				t.Fatalf("made %d archive requests, want call = %t", calls, tc.wantCall)
			}
			if got.Saved != tc.wantSaved {
				t.Fatalf("snapshot = %+v, want confirmed = %t", got, tc.wantSaved)
			}
			if !tc.wantCall {
				if got.Wayback != "" || got.ArchiveToday != "" || got.CaptureError == "" {
					t.Fatalf("invalid source unexpectedly produced archive links: %+v", got)
				}
				return
			}
			if got.ArchiveToday != "https://archive.ph/newest/"+target {
				t.Fatalf("unexpected Archive.today lookup: %q", got.ArchiveToday)
			}
			if tc.wantSaved && (got.Wayback != waybackOrigin+replay || got.CaptureError != "") {
				t.Fatalf("invalid confirmed replay: %+v", got)
			}
			if !tc.wantSaved && (got.Wayback != waybackOrigin+"/web/*/"+target || got.CaptureError == "") {
				t.Fatalf("invalid fallback lookup: %+v", got)
			}
		})
	}
}

func TestFindSnapshotReadsIndexWithoutSubmitting(t *testing.T) {
	const page = "https://mempool.space/address/1BitcoinEaterAddressDontSendf59kuE"
	const stamp = "20250421141309"
	const replay = "https://web.archive.org/web/" + stamp + "/" + page
	for _, tc := range []struct {
		name, response, want string
		fails                bool
	}{
		{"indexed", `{"archived_snapshots":{"closest":{"available":true,"status":"200","timestamp":"20250421141309","url":"http://web.archive.org/web/20250421141309/` + page + `"}}}`, replay, false},
		{"empty", `{"archived_snapshots":{}}`, "", false},
		{"foreign-target", `{"archived_snapshots":{"closest":{"available":true,"status":"200","timestamp":"20250421141309","url":"https://web.archive.org/web/20250421141309/https://example.org/"}}}`, "", true},
		{"missing-index", `{}`, "", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			previous := archiveClient
			t.Cleanup(func() { archiveClient = previous })
			archiveClient = &http.Client{Transport: archiveFixtureTransport(func(req *http.Request) (*http.Response, error) {
				if req.Method != "GET" || req.URL.Host != "archive.org" || req.URL.Path != "/wayback/available" || req.URL.Query().Get("url") != page {
					t.Fatalf("unexpected lookup %s", req.URL)
				}
				return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(tc.response))}, nil
			})}
			got, err := FindSnapshot(page)
			if got != tc.want || (err != nil) != tc.fails {
				t.Fatalf("got %q, %v", got, err)
			}
		})
	}
}
