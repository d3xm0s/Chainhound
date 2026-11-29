package chains

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
)

func TestThreeXplRejectsUnindexedTokenModule(t *testing.T) {
	// On Polygon the sandbox can report a fresh chain tip while the ERC-20
	// module at the requested height has not processed any data yet.
	setPortalFixture(t, func(req *http.Request) (int, string) {
		if req.URL.Host != "sandbox-api.3xpl.com" || req.URL.Path != "/polygon/block/107" {
			t.Fatalf("unexpected request %s", req.URL)
		}
		return 200, `{"context"
 "encoding/json"
 "fmt":{"code":200},"data":{"block":{"block":107,"hash":"0x` + strings.Repeat("a", 64) + `","events":{"polygon-main":0,"polygon-erc-20":null}}}}`
	})
	rows, last, err := threeXplPage(context.Background(), portalTestAddress, evmNetwork{Name: "polygon", ChainID: 137}, 97, 107)
	if err == nil || last != 96 || len(rows) != 0 {
		t.Fatalf("unindexed module accepted: last=%d, err=%v", last, err)
	}
}

func TestThreeXplRejectsUnverifiedLowerBound(t *testing.T) {
	hash := "0x" + strings.Repeat("a", 64)
	for _, c := range []struct{ name, lowerCount, lowerHash, message string }{
		{"missing lower module", "null", hash, "not indexed"},
		{"wrong lower block hash", "0", "0x" + strings.Repeat("b", 64), "disagree"},
	} {
		t.Run(c.name, func(t *testing.T) {
			setPortalFixture(t, func(req *http.Request) (int, string) {
				if req.URL.Host == "sandbox-api.3xpl.com" {
					block, count, blockHash := 107, "0", hash
					switch req.URL.Path {
					case "/polygon/block/97":
						block, count, blockHash = 97, c.lowerCount, c.lowerHash
					case "/polygon/block/107":
					default:
						t.Fatalf("unexpected index request %s", req.URL)
					}
					return 200, fmt.Sprintf(`{"context":{"code":200},"data":{"block":{"block":%d,"hash":%q,"events":{"polygon-main":0,"polygon-erc-20":%s}}}}`, block, blockHash, count)
				}
				var input struct {
					Method string
					Params []json.RawMessage
				}
				if err := json.NewDecoder(req.Body).Decode(&input); err != nil {
					t.Fatal(err)
				}
				if input.Method == "eth_chainId" {
					return 200, `{"id":1,"result":"0x89"}`
				}
				if input.Method != "eth_getBlockByNumber" {
					t.Fatalf("unexpected RPC %s", input.Method)
				}
				return 200, fmt.Sprintf(`{"id":1,"result":{"number":%s,"hash":%q,"timestamp":"0x778"}}`, input.Params[0], hash)
			})
			rows, last, err := threeXplPage(context.Background(), portalTestAddress, evmNetwork{Name: "polygon", ChainID: 137, RPC: "https://rpc.test"}, 97, 107)
			if err == nil || !strings.Contains(err.Error(), c.message) || !strings.Contains(err.Error(), "97") || last != 96 || len(rows) != 0 {
				t.Fatalf("wrong lower boundary status: rows=%v, last=%d, err=%v", rows, last, err)
			}
		})
	}
}

func TestThreeXplAddressPaginationBoundaries(t *testing.T) {
	hash := "0x" + strings.Repeat("a", 64)
	index := func(v int64) *int64 { return &v }
	var rows []threeXplEvent
	for i := int64(threeXplPageSize); i > 0; i-- {
		rows = append(rows, threeXplEvent{Block: index(15), SortKey: index(i), Transaction: hash})
	}
	prev := threeXplPosition{block: -1}
	hashes := make(map[string]int64)
	done, err := collectThreeXplPage(rows, &prev, 10, 20, hashes)
	if done || err != nil || len(hashes) != 1 {
		t.Fatalf("full page or duplicates mishandled: done=%t, err=%v", done, err)
	}
	done, err = collectThreeXplPage([]threeXplEvent{{Block: index(15), SortKey: index(0), Transaction: hash}, {Block: index(8), SortKey: index(10)}}, &prev, 10, 20, hashes)
	if !done || err != nil || len(hashes) != 1 {
		t.Fatalf("boundary mishandled: done=%t, err=%v", done, err)
	}
	if _, err := collectThreeXplPage(rows, &prev, 10, 20, hashes); err == nil {
		t.Fatal("accepted reordered address history")
	}
	if _, err := collectThreeXplPage(nil, &prev, 10, 20, hashes); err == nil {
		t.Fatal("accepted an omitted address module")
	}
}

func TestThreeXplCrossChecksReportedEventTotal(t *testing.T) {
	total := int64(123)
	for _, c := range []struct {
		page, count int
		oldest      int64
		ok          bool
	}{
		{0, 0, -1, false}, {1, 4, 12, false}, {1, 23, 12, true},
		{0, 4, 9, true}, {0, 100, 12, true}, {1, 24, 11, false},
	} {
		err := validateThreeXplCount(&total, c.page, c.count, c.oldest, 10)
		if (err == nil) != c.ok {
			t.Fatalf("page=%d count=%d oldest=%d err=%v", c.page, c.count, c.oldest, err)
		}
	}
}
