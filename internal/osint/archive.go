package osint

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/d3xm0s/chainhound/internal/netx"
)

// Evidence records a confirmed Wayback capture or links for later lookup.
type Evidence struct {
	Original     string `json:"original"`
	Wayback      string `json:"wayback"`
	ArchiveToday string `json:"archive_today"`
	Saved        bool   `json:"saved"`
	CaptureError string `json:"capture_error,omitempty"`
}

const waybackOrigin = "https://web.archive.org"

var archiveClient = &http.Client{
	Transport: netx.Transport(nil),
	Timeout:   45 * time.Second,
	CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	},
}

// Snapshot requests a Wayback capture. Archive.today is available for lookup.
func Snapshot(pageURL string) Evidence {
	return SnapshotContext(context.Background(), pageURL)
}

// SnapshotContext submits a capture request and keeps only a confirmed replay.
func SnapshotContext(ctx context.Context, pageURL string) Evidence {
	ev := Evidence{Original: strings.TrimSpace(pageURL)}
	target, err := archiveTarget(ev.Original)
	if err != nil {
		ev.CaptureError = err.Error()
		return ev
	}
	ev.Wayback = waybackOrigin + "/web/*/" + target.String()
	ev.ArchiveToday = "https://archive.ph/newest/" + target.String()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, waybackOrigin+"/save/"+target.String(), nil)
	if err != nil {
		ev.CaptureError = err.Error()
		return ev
	}
	req.Header.Set("User-Agent", "Chainhound/1.0")
	resp, err := archiveClient.Do(req)
	if err != nil {
		ev.CaptureError = netx.RequestError(waybackOrigin, err).Error()
		return ev
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 200 && resp.StatusCode < 400 {
		for _, header := range []string{"Content-Location", "Location"} {
			if replay := confirmedWaybackReplay(req.URL, target, resp.Header.Get(header)); replay != "" {
				ev.Saved = true
				ev.Wayback = replay
				return ev
			}
		}
	}
	ev.CaptureError = fmt.Sprintf("Wayback returned HTTP %d without a confirmed timestamped replay", resp.StatusCode)
	return ev
}

// FindSnapshot checks the Wayback availability index without submitting the page.
func FindSnapshot(raw string) (string, error) {
	return FindSnapshotContext(context.Background(), raw)
}

// FindSnapshotContext looks up a confirmed replay with the caller's deadline.
func FindSnapshotContext(ctx context.Context, raw string) (string, error) {
	target, err := archiveTarget(strings.TrimSpace(raw))
	if err != nil {
		return "", err
	}
	endpoint := "https://archive.org/wayback/available?" + url.Values{"url": {target.String()}}.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return "", err
	}
	resp, err := archiveClient.Do(req)
	if err != nil {
		return "", netx.RequestError(endpoint, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("Wayback lookup returned HTTP %d", resp.StatusCode)
	}
	var result struct {
		Snapshots *struct {
			Closest struct {
				Available              bool
				URL, Timestamp, Status string
			}
		} `json:"archived_snapshots"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 256<<10)).Decode(&result); err != nil {
		return "", err
	}
	if result.Snapshots == nil {
		return "", fmt.Errorf("Wayback response contains no snapshot index")
	}
	closest := result.Snapshots.Closest
	if !closest.Available {
		return "", nil
	}
	replay, err := url.Parse(closest.URL)
	if err != nil || !strings.EqualFold(replay.Host, "web.archive.org") ||
		(replay.Scheme != "http" && replay.Scheme != "https") {
		return "", fmt.Errorf("invalid Wayback replay URL")
	}
	replay.Scheme = "https"
	if closest.Status != "200" || !strings.HasPrefix(replay.Path, "/web/"+closest.Timestamp+"/") ||
		confirmedWaybackReplay(replay, target, replay.String()) == "" {
		return "", fmt.Errorf("Wayback replay does not match the requested page and timestamp")
	}
	return replay.String(), nil
}

func archiveTarget(raw string) (*url.URL, error) {
	target, err := url.Parse(raw)
	if err != nil || (target.Scheme != "http" && target.Scheme != "https") || target.Hostname() == "" || target.User != nil {
		return nil, fmt.Errorf("expected an absolute HTTP or HTTPS URL without credentials")
	}
	if target.Path == "" {
		target.Path = "/"
	}
	target.Fragment = ""
	target.RawFragment = ""
	return target, nil
}

func confirmedWaybackReplay(request, target *url.URL, location string) string {
	replay, err := request.Parse(location)
	if err != nil || replay.Scheme != "https" || !strings.EqualFold(replay.Host, "web.archive.org") || replay.User != nil || replay.Fragment != "" {
		return ""
	}
	parts := strings.SplitN(replay.EscapedPath(), "/", 4)
	if len(parts) != 4 || parts[1] != "web" || len(parts[2]) != 14 {
		return ""
	}
	if _, err := time.Parse("20060102150405", parts[2]); err != nil {
		return ""
	}
	targetURL := parts[3]
	if replay.RawQuery != "" || replay.ForceQuery {
		targetURL += "?" + replay.RawQuery
	}
	archived, err := archiveTarget(targetURL)
	if err != nil || archived.Scheme != target.Scheme || !strings.EqualFold(archived.Host, target.Host) ||
		archived.EscapedPath() != target.EscapedPath() || archived.RawQuery != target.RawQuery {
		return ""
	}
	return replay.String()
}

// ExplorerURL - canonical block explorer link for an address
func ExplorerURL(chain, addr string) string {
	switch chain {
	case "bitcoin":
		return "https://mempool.space/address/" + addr
	case "ethereum", "evm":
		return "https://etherscan.io/address/" + addr
	case "bsc":
		return "https://bscscan.com/address/" + addr
	case "polygon":
		return "https://polygonscan.com/address/" + addr
	case "arbitrum":
		return "https://arbiscan.io/address/" + addr
	case "optimism":
		return "https://optimistic.etherscan.io/address/" + addr
	case "base":
		return "https://basescan.org/address/" + addr
	case "solana":
		return "https://solscan.io/account/" + addr
	case "tron":
		return "https://tronscan.org/#/address/" + addr
	case "xrp":
		return "https://xrpscan.com/account/" + addr
	case "ton":
		return "https://tonscan.org/address/" + addr
	case "litecoin":
		return "https://blockchair.com/litecoin/address/" + addr
	case "dogecoin":
		return "https://blockchair.com/dogecoin/address/" + addr
	case "bitcoin-cash":
		return "https://blockchair.com/bitcoin-cash/address/" + addr
	}
	return fmt.Sprintf("https://blockchair.com/search?q=%s", addr)
}
