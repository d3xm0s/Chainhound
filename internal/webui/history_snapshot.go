package webui

import (
	_ "embed"
	"fmt"
	"html/template"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/d3xm0s/chainhound/internal/chainreg"
	"github.com/d3xm0s/chainhound/internal/chains"
	"github.com/d3xm0s/chainhound/internal/platform"
)

//go:embed history-snapshot.html
var snapshotHTML string

var snapshotTemplate = template.Must(template.New("snapshot").Parse(snapshotHTML))

type archiveWindowReader func(string, string, string, string, uint64, int, int) ([]chains.Transfer, int, bool, error)

type snapshotEvent struct {
	Direction, Party, Amount, Asset, AssetID string
	Hash, Event, Time, Explorer              string
}

func savedHistoryIndex(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", "GET")
		http.Error(w, "GET required", http.StatusMethodNotAllowed)
		return
	}
	q, err := url.ParseQuery(r.URL.RawQuery)
	address, network := q.Get("address"), q.Get("network")
	if err != nil || len(q["address"]) != 1 || len(q["network"]) > 1 || chains.Detect(address) != "evm" || (network != "" && !isActivityNetwork(network)) {
		http.Error(w, "Invalid address or network", http.StatusBadRequest)
		return
	}
	heads, err := chains.LatestSavedHistory(platform.DataDirFromContext(r.Context()), address, network)
	if err != nil {
		http.Error(w, "Could not verify saved history", http.StatusInternalServerError)
		return
	}
	writeJSON(w, http.StatusOK, heads)
}

// A completed investigation can contain millions of events. Read only the
// requested window from the pinned local archive when displaying it.
func snapshotView(read archiveWindowReader) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'self' 'unsafe-inline'; img-src 'self'; frame-ancestors 'none'; base-uri 'none'")
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			http.Error(w, "GET or HEAD required", 405)
			return
		}
		q, queryErr := url.ParseQuery(r.URL.RawQuery)
		address, network, feed := strings.ToLower(q.Get("address")), q.Get("network"), q.Get("feed")
		if feed == "" {
			feed = "erc20"
		}
		head, err := strconv.ParseUint(q.Get("head"), 10, 63)
		if queryErr != nil || err != nil || head == 0 || !isActivityNetwork(network) || chains.Detect(address) != "evm" || (feed != "erc20" && feed != "native") {
			http.Error(w, "Invalid snapshot", 400)
			return
		}
		lang := q.Get("lang")
		if lang != "en" {
			lang = "ru"
		}
		copyText := func(ru, en string) string {
			if lang == "en" {
				return en
			}
			return ru
		}
		order := q.Get("order")
		if order == "" {
			order = "desc"
		}
		page := 1
		if raw := q.Get("page"); raw != "" {
			page, err = strconv.Atoi(raw)
		}
		if err != nil || page < 1 || (order != "desc" && order != "asc") {
			http.Error(w, "Invalid page", 400)
			return
		}
		dir := platform.DataDirFromContext(r.Context())
		_, total, found, err := read(dir, network, address, feed, head, 0, 0)
		if err != nil {
			http.Error(w, "Could not verify the saved history", 502)
			return
		}
		if !found {
			http.NotFound(w, r)
			return
		}
		const size = 30
		last := max(1, (total+size-1)/size)
		if page > last {
			http.NotFound(w, r)
			return
		}
		offset := (page - 1) * size
		count := min(size, total-offset)
		if order == "asc" {
			offset = total - offset - count
		}
		var transfers []chains.Transfer
		if count > 0 {
			var n int
			transfers, n, found, err = read(dir, network, address, feed, head, offset, count)
			if err != nil || !found || n != total || len(transfers) != count {
				http.Error(w, "Could not verify the saved history page", 502)
				return
			}
			if order == "asc" {
				slices.Reverse(transfers)
			}
		}
		reg, _ := chainreg.ByKey(network)
		var events []snapshotEvent
		for _, t := range transfers {
			direction, party := copyText("Входящий", "Incoming"), t.From
			if t.From == address {
				direction, party = copyText("Исходящий", "Outgoing"), t.To
			}
			if t.From == address && t.To == address {
				direction = copyText("Себе", "Self")
			}
			assetID := t.AssetID
			if assetID == "native" {
				assetID = ""
			}
			events = append(events, snapshotEvent{Direction: direction, Party: party, Amount: t.AmountExact, Asset: t.Asset, AssetID: assetID, Hash: t.TxID, Event: t.EventID, Time: time.Unix(t.Timestamp, 0).UTC().Format("2006-01-02 15:04:05"), Explorer: fmt.Sprintf(reg.TxLinkURL, t.TxID)})
		}
		link := func(f, o, l string, p int) string {
			v := url.Values{"address": {address}, "network": {network}, "head": {strconv.FormatUint(head, 10)}, "feed": {f}, "order": {o}, "lang": {l}, "page": {strconv.Itoa(p)}}
			return "/history/snapshot?" + v.Encode()
		}
		view := map[string]any{
			"RU": lang == "ru", "Lang": lang, "Address": address, "Network": reg.Name, "Native": reg.Native, "Head": head, "Total": total, "Page": page, "Last": last, "Rows": events,
			"NativeFeed": feed == "native", "Ascending": order == "asc", "NativeURL": link("native", order, lang, 1), "TokenURL": link("erc20", order, lang, 1),
			"FirstURL": link(feed, "asc", lang, 1), "RecentURL": link(feed, "desc", lang, 1), "RUURL": link(feed, order, "ru", page), "ENURL": link(feed, order, "en", page),
		}
		if page > 1 {
			view["Prev"] = link(feed, order, lang, page-1)
		}
		if page < last {
			view["Next"] = link(feed, order, lang, page+1)
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		if r.Method == http.MethodHead {
			return
		}
		_ = snapshotTemplate.Execute(w, view)
	}
}
