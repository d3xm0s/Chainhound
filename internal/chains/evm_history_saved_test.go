package chains

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

func TestSavedHistoryRejectsDuplicateAndUnrelatedEvents(t *testing.T) {
	const block = 98
	address := portalTestAddress
	row := savedHistoryRow{Block: block, Transfer: Transfer{
		TxID: fmt.Sprintf("0x%064x", block), Chain: "polygon", From: portalTestPeer, To: address,
		Amount: 1, AmountExact: "1", Timestamp: 100, Asset: "USDC", AssetID: portalTestContract, EventID: "log:1",
	}}
	for _, tc := range []struct {
		name string
		edit func(*savedHistoryRow)
	}{
		{"duplicate", func(*savedHistoryRow) {}},
		{"wrong address", func(r *savedHistoryRow) { r.EventID = "log:2"; r.To = portalTestPeer }},
		{"wrong amount", func(r *savedHistoryRow) { r.EventID = "log:2"; r.AmountExact = "2" }},
		{"wrong block", func(r *savedHistoryRow) { r.EventID = "log:2"; r.Block++ }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			other := row
			tc.edit(&other)
			var buf bytes.Buffer
			gz := gzip.NewWriter(&buf)
			if err := json.NewEncoder(gz).Encode([]savedHistoryRow{row, other}); err != nil {
				t.Fatal(err)
			}
			if err := gz.Close(); err != nil {
				t.Fatal(err)
			}
			p := savedHistoryChunk{block, block, 2, fmt.Sprintf("%x", sha256.Sum256(buf.Bytes()))}
			s := savedHistory{path: t.TempDir(), network: "polygon", address: address, feed: "erc20", index: savedHistoryFeed{2, []savedHistoryChunk{p}}}
			if err := os.WriteFile(filepath.Join(s.path, "erc20-000000.json.gz"), buf.Bytes(), 0600); err != nil {
				t.Fatal(err)
			}
			if rows, err := s.readChunk(0); err == nil || len(rows) != 0 {
				t.Fatal("invalid page returned events", rows, err)
			}
		})
	}
}

func TestSavedHistoryPaginationAndIntegrity(t *testing.T) {
	const head = 100
	const peer = "0xAaAaAaAaAaAaAaAaAaAaAaAaAaAaAaAaAaAaAaAa"
	addr := portalTestAddress
	dir := t.TempDir()
	path := filepath.Join(dir, "verified-history", "polygon", addr, "100")
	if err := os.MkdirAll(path, 0700); err != nil {
		t.Fatal(err)
	}
	feed := savedHistoryFeed{}
	makePage := func(index int, blocks ...int64) {
		var buf bytes.Buffer
		gz := gzip.NewWriter(&buf)
		var rows []savedHistoryRow
		for j, num := range blocks {
			rows = append(rows, savedHistoryRow{Block: num, Transfer: Transfer{
				TxID: fmt.Sprintf("0x%064x", num), Chain: "polygon", From: peer, To: addr,
				Amount: 1, AmountExact: "1", Timestamp: num, Asset: "USDC", AssetID: portalTestContract,
				EventID: fmt.Sprintf("log:%d", len(blocks)-j),
			}})
		}
		if err := json.NewEncoder(gz).Encode(rows); err != nil {
			t.Fatal(err)
		}
		if err := gz.Close(); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(path, fmt.Sprintf("erc20-%06d.json.gz", index)), buf.Bytes(), 0600); err != nil {
			t.Fatal(err)
		}
		feed.Pages = append(feed.Pages, savedHistoryChunk{blocks[0], blocks[len(blocks)-1], len(rows), fmt.Sprintf("%x", sha256.Sum256(buf.Bytes()))})
		feed.Total += len(rows)
	}
	makePage(0, 96, 94, 94)
	makePage(1, 72, 70)
	manifest := savedHistoryManifest{Version: 1, Complete: true, Network: "polygon", Address: addr, Head: 100, BlockHash: fmt.Sprintf("0x%064x", 100), Feeds: map[string]savedHistoryFeed{"native": {Pages: []savedHistoryChunk{}}, "erc20": feed}}
	writeManifest := func() {
		data, err := json.Marshal(manifest)
		if err != nil {
			t.Fatal(err)
		}
		if err = os.WriteFile(filepath.Join(path, "manifest.json"), data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	writeManifest()
	// A newer snapshot directory can exist while its pages are still being written.
	if err := os.Mkdir(filepath.Join(filepath.Dir(path), "101"), 0700); err != nil {
		t.Fatal(err)
	}
	for _, network := range []string{"", "polygon", "base"} {
		heads, err := LatestSavedHistory(dir, addr, network)
		if err != nil || (network == "base" && len(heads) != 0) || (network != "base" && heads["polygon"] != head) {
			t.Fatal(network, heads, err)
		}
	}
	scope := historyScope("polygon", addr, "erc20", head)
	read := func(cursor string) (EVMHistoryPage, bool, error) {
		return ReadSavedHistoryPage(dir, "polygon", addr, "erc20", head, cursor)
	}
	first, found, err := read("")
	if err != nil || !found || first.Done || len(first.Transfers) != 3 || first.Next != (ledgerHistoryPosition{high: 93}).encode(scope) {
		t.Fatal(first, found, err)
	}
	if first.Transfers[0].From != "0xaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa" {
		t.Fatal("noncanonical account in archived transfer", first.Transfers[0])
	}
	middle, ok, err := read((ledgerHistoryPosition{high: 95}).encode(scope))
	if err != nil || !ok || len(middle.Transfers) != 2 || middle.Next != first.Next || middle.Transfers[0].Timestamp != 94 {
		t.Fatal(middle, ok, err)
	}
	final, ok, err := read(first.Next)
	if err != nil || !ok || !final.Done || final.Next != "" || len(final.Transfers) != 2 || final.Transfers[1].Timestamp != 70 {
		t.Fatal(final, ok, err)
	}
	for _, pos := range []ledgerHistoryPosition{{high: 95, page: 1}, {high: 95, blockHash: manifest.BlockHash, nextTx: 2}} {
		if _, ok, err := read(pos.encode(scope)); err != nil || ok {
			t.Fatalf("stole an in-block cursor %v %v", ok, err)
		}
	}
	if _, _, err := read((ledgerHistoryPosition{high: 95}).encode("foreign")); err == nil {
		t.Fatal("accepted foreign cursor")
	}
	old, ok, err := read((ledgerHistoryPosition{high: 30}).encode(scope))
	if err != nil || !ok || !old.Done || len(old.Transfers) != 0 {
		t.Fatal(old, ok, err)
	}
	empty, ok, err := ReadSavedHistoryPage(dir, "polygon", addr, "native", head, "")
	if err != nil || !ok || !empty.Done || len(empty.Transfers) != 0 {
		t.Fatal(empty, ok, err)
	}
	if _, ok, err := ReadSavedHistoryPage(dir, "polygon", addr, "erc20", 101, ""); err != nil || ok {
		t.Fatal("used wrong snapshot")
	}
	if _, ok, err := ReadSavedHistoryPage(dir, "polygon", addr, "erc20", 0, ""); err != nil || ok {
		t.Fatal("used archive for live head")
	}
	window := func(offset, limit int) ([]Transfer, int, bool, error) {
		return ReadSavedHistoryWindow(dir, "polygon", addr, "erc20", head, offset, limit)
	}
	cross, total, ok, err := window(2, 2)
	if err != nil || !ok || total != 5 || len(cross) != 2 || cross[0].Timestamp != 94 || cross[1].Timestamp != 72 {
		t.Fatal(cross, total, ok, err)
	}
	if end, total, ok, err := window(900, 10); err != nil || !ok || total != 5 || end == nil || len(end) != 0 {
		t.Fatal(end, total, ok, err)
	}
	if _, _, _, err := window(0, 101); err == nil {
		t.Fatal("allowed unbounded window")
	}
	if err := os.WriteFile(filepath.Join(path, "erc20-000000.json.gz"), []byte("corrupted"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, total, ok, err := window(0, 0); err != nil || !ok || total != 5 {
		t.Fatal(total, ok, err)
	}
	if _, ok, err := read(""); err == nil || !ok {
		t.Fatal("served damaged file")
	}
	if tail, _, ok, err := window(4, 1); err != nil || !ok || len(tail) != 1 || tail[0].Timestamp != 70 {
		t.Fatal(tail, ok, err)
	}
	manifest.Feeds["erc20"].Pages[1].High = 94
	writeManifest()
	if _, _, _, err := window(4, 1); err == nil {
		t.Fatal("accepted overlapping archive pages")
	}
}
