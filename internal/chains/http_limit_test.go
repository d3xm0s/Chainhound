package chains

import (
	"io"
	"net/http"
	"strings"
	"testing"
)

// endless - a source that never stops sending
type endless struct{ sent int64 }

func (e *endless) Read(p []byte) (int, error) {
	const item = `"0x0000000000000000000000000000000000000000",`
	for i := range p {
		if e.sent == 0 {
			p[i] = '['
		} else {
			p[i] = item[(e.sent-1)%int64(len(item))]
		}
		e.sent++
	}
	return len(p), nil
}

type endlessTransport struct{ stream *endless }

func (t endlessTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	return &http.Response{StatusCode: http.StatusOK, Status: "200 OK", Request: req, Header: http.Header{}, Body: io.NopCloser(t.stream)}, nil
}

func TestSourceThatNeverStopsSendingIsOneFailedRead(t *testing.T) {
	previous := httpClient
	t.Cleanup(func() { httpClient = previous })
	for name, read := range map[string]func(out any) error{
		"get":  func(out any) error { return getJSON("https://history.test/address", out) },
		"post": func(out any) error { return postJSON("https://history.test/rpc", map[string]int{"id": 1}, out) },
	} {
		stream := &endless{}
		httpClient = &http.Client{Transport: endlessTransport{stream}}
		var rows []string
		if err := read(&rows); err == nil {
			t.Errorf("%s: an endless answer was accepted with %d rows", name, len(rows))
		}
		if stream.sent < maxResponse {
			t.Errorf("%s: gave up after %d bytes, a long answer below the limit must be read", name, stream.sent)
		}
		if stream.sent > maxResponse+1<<20 {
			t.Errorf("%s: read %d bytes of an endless answer, the limit is %d", name, stream.sent, int64(maxResponse))
		}
	}
}

func TestHistoryHTTPDiagnosticOnlyReportsProviderAndStatus(t *testing.T) {
	const endpoint = "https://user:SYNTHETIC@provider.test/SYNTHETIC?key=SYNTHETIC"
	original := httpClient
	httpClient = &http.Client{Transport: evmTestTransport(func(req *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: http.StatusForbidden, Header: make(http.Header), Body: http.NoBody, Request: req}, nil
	})}
	t.Cleanup(func() { httpClient = original })
	err := getJSON(endpoint, nil)
	if err == nil || !strings.Contains(err.Error(), "403") || !strings.Contains(err.Error(), "provider.test") || strings.Contains(err.Error(), "SYNTHETIC") {
		t.Fatal("history error must include only status and provider")
	}
}
