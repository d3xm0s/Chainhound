package chains

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/d3xm0s/chainhound/internal/netx"
)

type blockCypherBackoff struct {
	status int
	until  time.Time
}

var blockCypherLimits = struct {
	sync.Mutex
	byNetwork map[string]blockCypherBackoff
}{byNetwork: make(map[string]blockCypherBackoff)}

func (b *blockCypher) fetchJSON(endpoint string, out any) error {
	if b.fallback == nil {
		return getJSON(endpoint, out)
	}
	blockCypherLimits.Lock()
	limited := blockCypherLimits.byNetwork[b.baseURL]
	blockCypherLimits.Unlock()
	if time.Now().Before(limited.until) {
		return fmt.Errorf("BlockCypher HTTP %d rate limit active until %s", limited.status, limited.until.UTC().Format(time.RFC3339))
	}

	req, err := http.NewRequest(http.MethodGet, endpoint, nil)
	if err != nil {
		return fmt.Errorf("invalid BlockCypher endpoint")
	}
	req.Header.Set("User-Agent", "Chainhound/1.0")
	reply, err := httpClient.Do(req)
	if err != nil {
		return netx.RequestError(endpoint, err)
	}
	defer reply.Body.Close()
	if reply.StatusCode == http.StatusTooManyRequests || reply.StatusCode == 430 {
		until := blockCypherRetryAt(reply.Header.Get("Retry-After"), time.Now())
		blockCypherLimits.Lock()
		if blockCypherLimits.byNetwork[b.baseURL].until.Before(until) {
			blockCypherLimits.byNetwork[b.baseURL] = blockCypherBackoff{status: reply.StatusCode, until: until}
		}
		blockCypherLimits.Unlock()
		return fmt.Errorf("BlockCypher HTTP %d rate limited until %s", reply.StatusCode, until.UTC().Format(time.RFC3339))
	}
	if reply.StatusCode != http.StatusOK {
		return fmt.Errorf("BlockCypher HTTP %d: %s", reply.StatusCode, netx.EndpointHost(endpoint))
	}
	return json.NewDecoder(io.LimitReader(reply.Body, maxResponse)).Decode(out)
}

func blockCypherRetryAt(value string, now time.Time) time.Time {
	if seconds, err := strconv.ParseUint(value, 10, 32); err == nil && seconds > 0 {
		return now.Add(time.Duration(seconds) * time.Second)
	}
	if date, err := http.ParseTime(value); err == nil && date.After(now) {
		return date
	}
	return now.Add(30 * time.Second)
}
