package webui

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/d3xm0s/chainhound/internal/chains"
)

func TestSnapshotViewPagesInBothDirections(t *testing.T) {
	const address = "0x1111111111111111111111111111111111111111"
	const url = "/history/snapshot?network=polygon&address=" + address + "&head=98"
	for _, tc := range []struct {
		suffix                       string
		total, offset, count, status int
	}{
		{"&order=asc", 67, 37, 30, 200},
		{"&order=asc&page=3", 67, 0, 7, 200},
		{"&page=2", 67, 30, 30, 200},
		{"&feed=native", 0, 0, 0, 200},
		{"&page=4", 67, 0, 0, 404},
		{"&order=bad", 67, 0, 0, 400},
	} {
		t.Run(tc.suffix, func(t *testing.T) {
			read := func(dir, net, addr, feed string, h uint64, offset, limit int) ([]chains.Transfer, int, bool, error) {
				if h != 98 || addr != address || net != "polygon" {
					t.Fatal(net, addr, h)
				}
				if limit == 0 {
					return nil, tc.total, true, nil
				}
				if offset != tc.offset || limit != tc.count {
					t.Fatal(offset, limit)
				}
				rows := make([]chains.Transfer, limit)
				for i := range rows {
					rows[i] = chains.Transfer{Chain: net, TxID: fmt.Sprintf("0x%064x", offset+i), From: address, To: address, AmountExact: "1", Asset: "<script>sample</script>", EventID: fmt.Sprintf("log:%d.", offset+i)}
				}
				return rows, tc.total, true, nil
			}
			w := httptest.NewRecorder()
			snapshotView(read)(w, httptest.NewRequest(http.MethodGet, url+tc.suffix, nil))
			if w.Code != tc.status {
				t.Fatalf("status %d", w.Code)
			}
			if tc.status != 200 {
				return
			}
			body := w.Body.String()
			if strings.Contains(body, "<script>sample") || !strings.Contains(body, "История адреса") || w.Header().Get("Cache-Control") != "no-store" {
				t.Fatal("invalid or unescaped page")
			}
			if tc.count > 1 {
				first := strings.Index(body, fmt.Sprintf(">log:%d.<", tc.offset))
				last := strings.Index(body, fmt.Sprintf(">log:%d.<", tc.offset+tc.count-1))
				if first < 0 || last < 0 || (first > last) != strings.Contains(tc.suffix, "order=asc") {
					t.Fatal("incorrect event order")
				}
			}
		})
	}
}
