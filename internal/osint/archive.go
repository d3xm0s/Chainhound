// Chainhound - multi-chain investigation engine
// Author: d3xm0s <null0x1sec@proton.me>

package osint

import (
	"fmt"
	"net/http"
	"time"
)

// Evidence - archived copies of a page for the case file
type Evidence struct {
	Original     string `json:"original"`
	Wayback      string `json:"wayback"`
	ArchiveToday string `json:"archive_today"`
	Saved        bool   `json:"saved"`
}

var archiveClient = &http.Client{Timeout: 45 * time.Second}

// Snapshot - preserve a web page as evidence on both major archives
// scammers delete pages, archived copies survive takedowns
func Snapshot(pageURL string) Evidence {
	ev := Evidence{
		Original:     pageURL,
		Wayback:      "https://web.archive.org/web/" + pageURL,
		ArchiveToday: "https://archive.ph/newest/" + pageURL,
	}
	req, err := http.NewRequest("GET", "https://web.archive.org/save/"+pageURL, nil)
	if err != nil {
		return ev
	}
	req.Header.Set("User-Agent", "Chainhound/1.0")
	resp, err := archiveClient.Do(req)
	if err != nil {
		return ev
	}
	resp.Body.Close()
	if resp.StatusCode == http.StatusOK || resp.StatusCode == http.StatusFound {
		ev.Saved = true
		if loc := resp.Header.Get("Content-Location"); loc != "" {
			ev.Wayback = "https://web.archive.org" + loc
		}
	}
	return ev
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
