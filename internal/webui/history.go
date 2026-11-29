package webui

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"time"

	"github.com/d3xm0s/chainhound/internal/chains"
	"github.com/d3xm0s/chainhound/internal/platform"
)

// A continuation is scoped to the address, network and feed that produced it.
// Provider adapters validate the embedded numeric paging fields before sending requests.
type historyCursor struct {
	Version  int    `json:"v"`
	Address  string `json:"a"`
	Network  string `json:"n"`
	Feed     string `json:"f"`
	Head     uint64 `json:"h,omitempty"`
	Position string `json:"p"`
}

func (c historyCursor) encode() string {
	data, _ := json.Marshal(c)
	return base64.RawURLEncoding.EncodeToString(data)
}

func parseHistoryCursor(raw, address, network, feed string) (historyCursor, error) {
	first := historyCursor{Version: 1, Address: address, Network: network, Feed: feed}
	if raw == "" {
		return first, nil
	}
	var c historyCursor
	if len(raw) <= 4096 {
		buf, err := base64.RawURLEncoding.Strict().DecodeString(raw)
		if err == nil && json.Unmarshal(buf, &c) == nil && c.Version == first.Version &&
			c.Address == address && c.Network == network && c.Feed == feed && validHistoryPosition(c.Position) &&
			((feed == "internal" && c.Head == 0 && c.Position != "") || (feed != "internal" && c.Head > 0)) {
			return c, nil
		}
	}
	return first, fmt.Errorf("invalid history cursor for this address, network or feed")
}

func validHistoryPosition(position string) bool {
	if len(position) > 512 {
		return false
	}
	_, err := base64.RawURLEncoding.Strict().DecodeString(position)
	return err == nil
}

type historyResponse struct {
	Address     string            `json:"address"`
	Network     string            `json:"network"`
	Feed        string            `json:"feed"`
	Provider    string            `json:"provider"`
	Transfers   []chains.Transfer `json:"transfers"`
	NextCursor  string            `json:"next_cursor"`
	Complete    bool              `json:"complete"`
	Head        uint64            `json:"head,omitempty"`
	OldestBlock uint64            `json:"oldest_block,omitempty"`
	RowsRead    *int              `json:"rows_read,omitempty"`
	Error       string            `json:"error,omitempty"`
}

func readHistoryPage(ctx context.Context, c historyCursor) (chains.EVMHistoryPage, error) {
	if c.Feed == "internal" {
		return chains.ReadEthereumInternalHistoryPage(ctx, c.Address, c.Position)
	}
	if c.Head > 0 {
		dir := platform.DataDirFromContext(ctx)
		if page, found, err := chains.ReadSavedHistoryPage(dir, c.Network, c.Address, c.Feed, c.Head, c.Position); found || err != nil {
			return page, err
		}
	}
	return chains.ReadEVMHistoryPage(ctx, c.Network, c.Address, c.Feed, c.Position, c.Head)
}

func historyHandler(read func(context.Context, historyCursor) (chains.EVMHistoryPage, error)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		q, queryErr := url.ParseQuery(r.URL.RawQuery)
		address, network, feed := chains.UserAddress(q.Get("address")), q.Get("network"), q.Get("feed")
		result := historyResponse{Address: address, Network: network, Feed: feed, Transfers: []chains.Transfer{}}
		fail := func(status int, reason string) {
			result.Error = reason
			writeJSON(w, status, result)
		}
		if r.Method != http.MethodGet {
			w.Header().Set("Allow", http.MethodGet)
			fail(http.StatusMethodNotAllowed, "use GET")
			return
		}
		if queryErr != nil || len(q["address"]) != 1 || len(q["network"]) != 1 || len(q["feed"]) != 1 || len(q["cursor"]) > 1 {
			fail(http.StatusBadRequest, "expected one address, network and feed and at most one cursor")
			return
		}
		if chains.Detect(address) != "evm" {
			fail(http.StatusBadRequest, "expected an EVM address")
			return
		}
		if !isActivityNetwork(network) {
			fail(http.StatusBadRequest, "unsupported EVM network")
			return
		}
		switch feed {
		case "native", "erc20":
			result.Provider = "Ledger / Etherscan"
		case "internal":
			if network != "ethereum" {
				fail(http.StatusBadRequest, "internal transfers are available on Ethereum only")
				return
			}
			result.Provider = "Blockscout"
		default:
			fail(http.StatusBadRequest, "feed must be native, erc20 or internal")
			return
		}
		raw := q.Get("cursor")
		c, err := parseHistoryCursor(raw, address, network, feed)
		if err != nil {
			fail(http.StatusBadRequest, err.Error())
			return
		}
		result.NextCursor, result.Head = raw, c.Head
		ctx, cancel := context.WithTimeout(r.Context(), 35*time.Second)
		defer cancel()
		page, err := read(ctx, c)
		if page.Provider != "" {
			result.Provider = page.Provider
		}
		if err == nil && (page.Done != (page.Next == "") || (!page.Done && page.Next == c.Position) ||
			(feed != "internal" && (page.Head == 0 || (c.Head != 0 && c.Head != page.Head)))) {
			err = fmt.Errorf("provider returned an inconsistent continuation or snapshot height")
		}
		if err == nil && !validHistoryPosition(page.Next) {
			err = fmt.Errorf("provider returned an invalid continuation")
		}
		if err != nil {
			// Keep the same finalized height when the index lags on the first page.
			if feed != "internal" && c.Head == 0 && page.Head > 0 {
				c.Head = page.Head
				result.Head, result.NextCursor = c.Head, c.encode()
			}
			status := http.StatusBadGateway
			if errors.Is(err, context.DeadlineExceeded) || errors.Is(ctx.Err(), context.DeadlineExceeded) {
				status = http.StatusGatewayTimeout
			}
			fail(status, err.Error())
			return
		}
		// Publish the whole page atomically. A failed retry never skips or duplicates part of a page.
		if page.Transfers != nil {
			result.Transfers = page.Transfers
		}
		result.Head, result.OldestBlock, result.Complete = page.Head, page.OldestBlock, page.Done
		result.RowsRead = &page.RowsRead
		result.NextCursor = ""
		if !page.Done {
			c.Head, c.Position = page.Head, page.Next
			result.NextCursor = c.encode()
		}
		writeJSON(w, http.StatusOK, result)
	}
}
