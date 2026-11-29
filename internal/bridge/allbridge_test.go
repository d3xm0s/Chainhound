package bridge

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"testing"
)

const (
	allbridgeSend      = "6e83f4d4b792321df2d60070a0d588a988e6360afb73176014962a1b8c9b2acb"
	allbridgeReceive   = "0x81a9fdae79353629cc123d0be11987bc98d6e85aef7a8fe76cd843b353edfa6c"
	allbridgeSender    = "TXkw1HgkcQLkYkCdkB5pzJV7zAG4b7hTDM"
	allbridgeRecipient = "0xdb8fad79b0a4ebaed8191a3f014c824cdf35d962"
)

func TestAllbridgeSearchAndWallet(t *testing.T) {
	row := fmt.Sprintf(`{"id":"real","status":"Complete","sendTransactionHash":%q,"receiveTransactionHash":%q,"fromAddress":%q,"toAddress":%q,"fromChainSymbol":"TRX","toChainSymbol":"BAS","fromTokenAddress":"TR7NHqjeKQxGTCi8q8ZY4pL8otSzgjLj6t","toTokenAddress":"0x833589fcd6edb6e08f4c7c32d4f71b54bda02913","fromAmount":"850","toAmount":"847.28124","timestamp":1795751922000,"transactions":[{"chainSymbol":"BAS","txId":%q,"blockTime":1795752018000}]}`, allbridgeSend, allbridgeReceive, allbridgeSender, allbridgeRecipient, allbridgeReceive)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Allbridge-Client") != "chainhound" {
			t.Error("client identification missing")
		}
		switch r.URL.Path {
		case "/search":
			fmt.Fprint(w, `[{"itemType":"Transfer","value":"real"},{"itemType":"Transfer","value":"real"}]`)
		case "/transfers/real":
			fmt.Fprint(w, row)
		case "/transfers":
			fmt.Fprint(w, `{"items":[`+row+`]}`)
		case "/token-info":
			fmt.Fprint(w, `{"TRX":{"tokens":[{"tokenAddress":"TR7NHqjeKQxGTCi8q8ZY4pL8otSzgjLj6t","symbol":"USDT"}]},"BAS":{"tokens":[{"tokenAddress":"0x833589fCD6eDb6E08f4c7C32D4f71b54bdA02913","symbol":"USDC"}]}}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	a := newAllbridge()
	a.api = srv.URL
	ctx := context.Background()
	for _, h := range []string{allbridgeSend, allbridgeReceive} {
		ts, err := a.byTx(ctx, h, classifyHash(h))
		if err != nil || len(ts) != 1 {
			t.Fatalf("resolve %s: %v %v", h, ts, err)
		}
		got := ts[0]
		if got.Source.Chain != "tron" || got.Dest.Chain != "base" || got.Source.Token != "USDT" || got.Dest.Token != "USDC" || got.Source.Amount != 850 || got.Dest.Amount != 847.28124 || got.Status != StatusCompleted || got.Dest.Timestamp != 1795752018 {
			t.Fatalf("unexpected transfer: %+v", got)
		}
	}
	if ts, err := a.byTx(ctx, hashA, hashEVM); len(ts) != 0 || err != nil {
		t.Fatalf("foreign transaction: %v %v", ts, err)
	}
	for _, tc := range []struct {
		addr string
		want int
	}{{allbridgeSender, 1}, {"0x" + strings.ToUpper(allbridgeRecipient[2:]), 1}, {strings.ToLower(allbridgeSender), 0}, {"0x0000000000000000000000000000000000000001", 0}} {
		ts, err := a.byWallet(ctx, tc.addr, 1)
		if err != nil || len(ts) != tc.want {
			t.Errorf("wallet %s: got %d want %d, err=%v", tc.addr, len(ts), tc.want, err)
		}
	}
}

func TestAllbridgeMissAndUpstreamErrors(t *testing.T) {
	for _, tc := range []struct {
		body            string
		status          int
		wallet, failure bool
	}{
		{"[]", 200, false, false}, {`{"items":[]}`, 200, true, false},
		{"null", 200, false, true}, {"{}", 200, true, true}, {`[{"itemType":"Transfer","value":"one"}]`, 200, false, true},
		{`{"items":[{}]}`, 200, true, true}, {"unavailable", 503, false, true}, {"forbidden", 403, true, true},
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(tc.status); fmt.Fprint(w, tc.body) }))
		a := newAllbridge()
		a.api = srv.URL
		var err error
		if tc.wallet {
			_, err = a.byWallet(context.Background(), allbridgeRecipient, 10)
		} else {
			_, err = a.byTx(context.Background(), allbridgeSend, hashHex64)
		}
		srv.Close()
		if (err != nil) != tc.failure {
			t.Errorf("body %q wallet=%v: %v", tc.body, tc.wallet, err)
		}
	}
}

func TestAllbridgeWalletPagination(t *testing.T) {
	for _, tc := range []struct {
		name                          string
		available, limit, pages, want int
		failPage, repeatPage          int
		newActivity                   bool
	}{
		{name: "default", available: 75, limit: 50, pages: 3, want: 50},
		{name: "new transfer shifts the next page", available: 75, limit: 50, pages: 3, want: 50, newActivity: true},
		{name: "exact last page", available: 40, limit: 50, pages: 2, want: 40},
		{name: "one more", available: 21, limit: 50, pages: 2, want: 21},
		{name: "smaller than a page", available: 70, limit: 2, pages: 1, want: 2},
		{name: "unavailable later page", available: 75, limit: 50, pages: 2, want: 20, failPage: 2},
		{name: "index changed between pages", available: 75, limit: 50, pages: 2, want: 20, repeatPage: 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var pages []int
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/token-info" {
					fmt.Fprint(w, "{}")
					return
				}
				query := r.URL.Query()
				size, _ := strconv.Atoi(query.Get("limit"))
				page, _ := strconv.Atoi(query.Get("page"))
				pages = append(pages, page)
				if r.URL.Path != "/transfers" || query.Get("account") != allbridgeRecipient ||
					size != min(20, tc.limit) || page != len(pages) || page > tc.pages {
					t.Errorf("unexpected request %s", r.URL)
					http.Error(w, "invalid page request", http.StatusBadRequest)
					return
				}
				if page == tc.failPage {
					http.Error(w, "unavailable", http.StatusForbidden)
					return
				}
				if page == tc.repeatPage {
					page = 1
				}
				items := []allbridgeRow{}
				start := (page - 1) * size
				if tc.newActivity && page > 1 {
					start--
				}
				for i := start; i < min(start+size+1, tc.available); i++ {
					items = append(items, allbridgeRow{
						ID: strconv.Itoa(i), SendHash: fmt.Sprintf("0x%064x", i+1),
						FromChain: "TRX", ToChain: "BAS", Recipient: allbridgeRecipient,
					})
				}
				json.NewEncoder(w).Encode(map[string][]allbridgeRow{"items": items})
			}))
			defer srv.Close()
			a := newAllbridge()
			a.api = srv.URL
			ts, attempts := fanOut(context.Background(), []provider{a}, func(p provider) (bool, func(context.Context) ([]Transfer, error)) {
				return true, func(ctx context.Context) ([]Transfer, error) { return p.byWallet(ctx, allbridgeRecipient, tc.limit) }
			})
			wantFailure := tc.failPage != 0 || tc.repeatPage != 0
			if len(ts) != tc.want || len(pages) != tc.pages || !attempts[0].Found || (attempts[0].Error != "") != wantFailure {
				t.Fatalf("got %d transfers, pages %v, attempt %+v", len(ts), pages, attempts[0])
			}
			for i, tr := range ts {
				if want := fmt.Sprintf("0x%064x", i+1); tr.Source.TxHash != want {
					t.Fatalf("row %d: got %s, want %s", i, tr.Source.TxHash, want)
				}
			}
		})
	}
}

func TestAllbridgeLive(t *testing.T) {
	if os.Getenv("CHAINHOUND_LIVE") != "1" {
		t.Skip("set CHAINHOUND_LIVE=1 to query Allbridge Core")
	}
	a := newAllbridge()
	for _, hash := range []string{allbridgeSend, allbridgeReceive} {
		ctx, cancel := context.WithTimeout(context.Background(), providerTimeout)
		ts, err := a.byTx(ctx, hash, classifyHash(hash))
		cancel()
		if err != nil || len(ts) != 1 {
			t.Fatalf("hash %s: %v %v", hash, ts, err)
		}
		tr := ts[0]
		if tr.Status != StatusCompleted || tr.Source.TxHash != allbridgeSend || tr.Dest.TxHash != allbridgeReceive || tr.Source.Address != allbridgeSender || !sameAddr(tr.Dest.Address, allbridgeRecipient) || tr.Source.Amount != 850 || tr.Source.Token != "USDT" || tr.Dest.Amount != 847.28124 || tr.Dest.Token != "USDC" {
			t.Fatalf("unexpected transfer %+v", tr)
		}
		t.Logf("%s: %g %s (%s) -> %g %s (%s)", hash, tr.Source.Amount, tr.Source.Token, tr.Source.Chain, tr.Dest.Amount, tr.Dest.Token, tr.Dest.Chain)
	}
	for _, tc := range []struct {
		address string
		minRows int
	}{{allbridgeRecipient, 1}, {"0x95d090c6c9eeb28e2ea1af2915ab0b86bb8ac501", defaultWalletLimit}} {
		ctx, cancel := context.WithTimeout(context.Background(), providerTimeout)
		ts, err := a.byWallet(ctx, tc.address, defaultWalletLimit)
		cancel()
		if err != nil || len(ts) < tc.minRows || len(ts) > defaultWalletLimit {
			t.Fatalf("wallet %s: got %d transfers, err=%v", tc.address, len(ts), err)
		}
		for _, tr := range ts {
			if !sameAddr(tr.Source.Address, tc.address) && !sameAddr(tr.Dest.Address, tc.address) {
				t.Fatalf("foreign wallet result: %+v", tr)
			}
		}
		t.Logf("wallet %s: %d recent transfers", tc.address, len(ts))
	}
}

func TestAllbridgeLifecycle(t *testing.T) {
	a := newAllbridge()
	// Preload an empty token table so these lifecycle checks run offline.
	a.tokens.get(staticTTL, func() (map[string]allbridgeNetwork, bool) { return nil, true })
	row := allbridgeRow{ID: "sample", SendHash: allbridgeSend, FromChain: "TRX", ToChain: "BAS", Recipient: allbridgeRecipient}
	for _, tc := range []struct {
		status, hash, want string
		refund             bool
	}{
		{"Pending", "", StatusPending, false},
		{"Complete", "", StatusUnknown, false},
		{"Complete", allbridgeReceive, StatusCompleted, false},
		{"Complete", allbridgeReceive, StatusRefunded, true},
	} {
		row.Status, row.ReceiveHash, row.Refunded = tc.status, tc.hash, tc.refund
		tr := a.transfers(context.Background(), []allbridgeRow{row})[0]
		if tr.Status != tc.want || (tc.refund && tr.Dest != (Leg{})) {
			t.Fatalf("%s refunded=%v: %+v", tc.status, tc.refund, tr)
		}
	}
	row.ReceiveHash = "not-a-transaction"
	if row.valid() {
		t.Error("malformed payout hash was accepted")
	}
	for _, ref := range []string{".", "..", "one/two", " spaced "} {
		if allbridgeRef(ref) {
			t.Errorf("unsafe transfer reference: %q", ref)
		}
	}
}
