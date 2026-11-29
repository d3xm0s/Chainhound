package chains

import (
	"context"
	"encoding/json"
	"fmt"
	"math/big"
	"net/http"
	"reflect"
	"strings"
	"testing"
)

func TestIndexedReserveResumesAfterLastCompleteBlock(t *testing.T) {
	t.Setenv("CHAINHOUND_EVM_LOOKBACK_BLOCKS", "60")
	var primary, backup [][2]int64
	setPortalFixture(t, func(req *http.Request) (int, string) {
		if req.Method == http.MethodGet {
			return 200, portalTestHead
		}
		span := readPortalFixtureRange(t, req)
		primary = append(primary, span)
		if len(primary) == 1 {
			return 200, fmt.Sprintf(`{"header":{"number":60,"timestamp":99},"transactions":[{"hash":"before","from":%q,"to":%q,"value":"0x1","status":1}]}`, portalTestPeer, portalTestAddress)
		}
		return 529, ""
	})
	bad := indexReader{"unavailable", func(ctx context.Context, addr string, n evmNetwork, lo, hi int64) ([]portalEvent, int64, error) {
		return nil, lo - 1, fmt.Errorf("HTTP 503")
	}}
	good := indexReader{"secondary", func(ctx context.Context, addr string, n evmNetwork, lo, hi int64) ([]portalEvent, int64, error) {
		backup = append(backup, [2]int64{lo, hi})
		if lo == 61 {
			return []portalEvent{{transfer: Transfer{TxID: "after", From: addr, To: portalTestPeer, Asset: "ETH", AssetID: "native", EventID: "native"}, value: big.NewInt(2), block: 65}}, 65, nil
		}
		return nil, hi, nil
	}}
	rows, c := indexedTransfers(context.Background(), portalTestAddress, evmNetwork{Name: "base", Native: "ETH"}, 10, []indexReader{bad, good})
	if !reflect.DeepEqual(primary, [][2]int64{{53, 100}, {61, 100}}) || !reflect.DeepEqual(backup, [][2]int64{{61, 100}, {66, 100}, {41, 52}}) {
		t.Fatalf("primary %v reserve %v", primary, backup)
	}
	if len(rows) != 2 || rows[0].TxID != "after" || rows[1].TxID != "before" || len(c.Backfilled) != 2 || c.Backfilled[0].BlockRange != (BlockRange{61, 100}) || c.Backfilled[1].BlockRange != (BlockRange{41, 52}) {
		t.Fatalf("rows %+v coverage %+v", rows, c)
	}
	if c.Failed != 2 || len(c.Limits) != 1 || c.Limits[0].Unread != nil || !strings.Contains(c.Limits[0].Detail, "41-100 searched") {
		t.Fatalf("%+v", c)
	}
}

func TestIndexedReserveHandlesBusyHeadAndRejectsBadCursor(t *testing.T) {
	t.Setenv("CHAINHOUND_EVM_LOOKBACK_BLOCKS", "10")
	setPortalFixture(t, func(req *http.Request) (int, string) {
		if req.URL.Host == "portal.sqd.dev" {
			return 529, ""
		}
		var method struct{ Method string }
		if err := json.NewDecoder(req.Body).Decode(&method); err != nil {
			t.Fatal(err)
		}
		switch method.Method {
		case "eth_chainId":
			return 200, `{"id":1,"result":"0x89"}`
		case "eth_getBlockByNumber":
			return 200, fmt.Sprintf(`{"id":1,"result":{"number":"0x64","hash":"0x%s"}}`, strings.Repeat("b", 64))
		}
		t.Fatal(method.Method)
		return 0, ""
	})
	first := indexReader{"stalled", func(ctx context.Context, addr string, n evmNetwork, lo, hi int64) ([]portalEvent, int64, error) {
		return nil, lo - 1, nil
	}}
	second := indexReader{"valid", func(ctx context.Context, addr string, n evmNetwork, lo, hi int64) ([]portalEvent, int64, error) {
		if lo != 91 || hi != 100 {
			t.Fatalf("unexpected range %d %d", lo, hi)
		}
		return nil, hi, nil
	}}
	_, c := indexedTransfers(context.Background(), portalTestAddress, evmNetwork{Name: "polygon", RPC: "https://rpc.test", ChainID: 137}, 1, []indexReader{first, second})
	if len(c.Backfilled) != 1 || c.Backfilled[0].Provider != "valid" || c.Failed != 2 || len(c.Limits) != 1 || c.Limits[0].Unread != nil {
		t.Fatal(c)
	}
}

func TestNextIndexContinuesAfterPartialReserveFailure(t *testing.T) {
	var reads Coverage
	sources := []indexReader{
		{"first", func(ctx context.Context, addr string, n evmNetwork, lo, hi int64) ([]portalEvent, int64, error) {
			return []portalEvent{{block: lo}}, lo, fmt.Errorf("second page failed")
		}},
		{"next", func(ctx context.Context, addr string, n evmNetwork, lo, hi int64) ([]portalEvent, int64, error) {
			if lo != 51 {
				t.Fatalf("replayed already committed blocks: %d", lo)
			}
			return nil, hi, nil
		}},
	}
	rows, end, err := readReservePage(context.Background(), portalTestAddress, evmNetwork{Name: "base"}, 50, 55, &sources, &reads)
	if err != nil || end != 50 || len(rows) != 1 {
		t.Fatal(rows, end, err)
	}
	_, end, err = readReservePage(context.Background(), portalTestAddress, evmNetwork{Name: "base"}, end+1, 55, &sources, &reads)
	if err != nil || end != 55 || len(reads.Backfilled) != 2 || reads.Failed != 1 {
		t.Fatal(reads, end, err)
	}
}
