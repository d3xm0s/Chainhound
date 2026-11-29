package chains

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
)

func TestBNBScanOnlyAdvancesVerifiedPrefix(t *testing.T) {
	for _, test := range []struct {
		scenario string
		cursor   int64
	}{
		{"empty", 12}, {"before floor", 4}, {"behind", 4}, {"unverified health", 4}, {"token writer behind", 4}, {"capped", 9}, {"dense first block", 4}, {"missing count", 4},
	} {
		t.Run(test.scenario, func(t *testing.T) {
			hash := "0x" + strings.Repeat("c", 64)
			setPortalFixture(t, func(r *http.Request) (int, string) {
				if r.URL.Host != "bnbscan.com" {
					t.Fatal(r.URL)
				}
				if r.URL.Path == "/api/health" {
					floor, height := 1, 21
					if test.scenario == "before floor" {
						floor = 6
					}
					if test.scenario == "behind" {
						height = 10
					}
					if test.scenario == "unverified health" {
						return 200, `{"status":"ok","latestBlock":21}`
					}
					return 200, fmt.Sprintf(`{"latestBlock":%d,"completeness":{"status":"ok","gapCount":0,"missingBlocks":0,"trackedFromBlock":%d,"retentionFloorBlock":%d}}`, height, floor, floor)
				}
				var q struct {
					Entity string
					Filter struct {
						BlockFrom, BlockTo int64
						Address            string
					}
					Limit   int
					OrderBy string
				}
				if err := json.NewDecoder(r.Body).Decode(&q); err != nil {
					t.Fatal(err)
				}
				if q.OrderBy != "asc" {
					t.Fatal(q)
				}
				if q.Filter.Address == "" {
					if q.Entity != "token_transfers" || q.Limit != 1 {
						t.Fatal(q)
					}
					if test.scenario == "token writer behind" {
						return 200, `{"entity":"token_transfers","count":0,"data":[]}`
					}
					return 200, fmt.Sprintf(`{"entity":"token_transfers","count":1,"data":[{"blockNumber":%d,"txHash":%q}]}`, q.Filter.BlockFrom, hash)
				}
				if q.Filter.Address != portalTestAddress || q.Filter.BlockFrom != 5 || q.Filter.BlockTo != 12 || q.Limit != 100 {
					t.Fatal(q)
				}
				if test.scenario == "missing count" {
					return 200, fmt.Sprintf(`{"entity":%q,"data":[]}`, q.Entity)
				}
				if q.Entity == "token_transfers" && (test.scenario == "capped" || test.scenario == "dense first block") {
					block := 10
					if test.scenario == "dense first block" {
						block = 5
					}
					row := fmt.Sprintf(`{"blockNumber":%d,"fromAddress":%q,"txHash":%q}`, block, portalTestAddress, hash)
					return 200, fmt.Sprintf(`{"entity":"token_transfers","count":100,"data":[%s]}`, strings.TrimSuffix(strings.Repeat(row+",", 100), ","))
				}
				return 200, fmt.Sprintf(`{"entity":%q,"count":0,"data":[]}`, q.Entity)
			})
			rows, last, err := bnbScanPage(context.Background(), portalTestAddress, evmNetwork{Name: "bsc", ChainID: 56, Native: "BNB"}, 5, 12)
			if len(rows) != 0 || last != test.cursor || (err != nil) != (test.cursor == 4) {
				t.Fatalf("rows=%v cursor=%d err=%v", rows, last, err)
			}
		})
	}
}
