package chains

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"time"

	"github.com/d3xm0s/chainhound/internal/netx"
)

// httpClient - every history source is reached through the guarded transport:
// a source cannot redirect the reader into the local network
var httpClient = &http.Client{Timeout: 25 * time.Second, Transport: netx.Transport(nil)}

// maxResponse - largest answer a history source may send. A source that
// streams without end must cost one failed read, not the memory of the process.
const maxResponse = 32 << 20

// getJSON - fetch JSON with retry on rate limits
func getJSON(url string, out interface{}) error {
	return getJSONContext(context.Background(), url, out)
}

func getJSONContext(ctx context.Context, url string, out interface{}) error {
	return legacyJSON(ctx, http.MethodGet, url, nil, out)
}

// postJSON - JSON-RPC style POST helper
func postJSON(url string, body interface{}, out interface{}) error {
	payload, err := json.Marshal(body)
	if err != nil {
		return err
	}
	return legacyJSON(context.Background(), http.MethodPost, url, payload, out)
}

func legacyJSON(ctx context.Context, method, endpoint string, payload []byte, out any) error {
	var lastErr error
	for attempt := 0; attempt < 3; attempt++ {
		if attempt > 0 {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(time.Duration(attempt*2) * time.Second):
			}
		}
		req, err := http.NewRequestWithContext(ctx, method, endpoint, bytes.NewReader(payload))
		if err != nil {
			return fmt.Errorf("invalid history endpoint")
		}
		if payload != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		req.Header.Set("User-Agent", "Chainhound/1.0")
		resp, err := httpClient.Do(req)
		if err != nil {
			lastErr = netx.RequestError(endpoint, err)
			continue
		}
		if resp.StatusCode != http.StatusOK {
			resp.Body.Close()
			lastErr = &netx.StatusError{Code: resp.StatusCode, Host: netx.EndpointHost(endpoint)}
			if resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode == 430 {
				continue
			}
			return lastErr
		}
		err = json.NewDecoder(io.LimitReader(resp.Body, maxResponse)).Decode(out)
		resp.Body.Close()
		if err != nil {
			return fmt.Errorf("invalid JSON response from %s", netx.EndpointHost(endpoint))
		}
		return nil
	}
	return lastErr
}
