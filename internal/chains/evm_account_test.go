package chains

import (
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"testing"
)

func TestEVMIndexedAccountVerifiedCounterAndReserves(t *testing.T) {
	const address = "0x1111111111111111111111111111111111111111"
	const from = "0x2222222222222222222222222222222222222222"
	net := evmNetwork{Name: "base", Native: "ETH", ChainID: 8453, RPC: "https://rpc.test", Portal: true}
	for _, scenario := range []string{"history", "verified empty", "bounded", "unknown"} {
		t.Run(scenario, func(t *testing.T) {
			pages := 0
			setPortalFixture(t, func(req *http.Request) (int, string) {
				switch req.URL.Host {
				case "rpc.test":
					return 500, ""
				case "proxyetherscan.api.live.ledger.com":
					q := req.URL.Query()
					if q.Get("action") == "balance" {
						return 200, `{"status":"1","message":"OK","result":"250000000000000000"}`
					}
					if q.Get("action") != "txlist" || q.Get("sort") != "asc" || q.Get("startblock") != "0" || q.Get("address") != address {
						t.Fatalf("unexpected query %v", q)
					}
					pages++
					if q.Get("page") != strconv.Itoa(pages) {
						t.Fatalf("unexpected page %v", q)
					}
					switch scenario {
					case "history":
						return 200, fmt.Sprintf(`{"status":"1","message":"OK","result":[{"hash":"0x%064x","from":%q,"to":%q,"blockNumber":"42"}]}`, 1, from, address)
					case "verified empty":
						return 200, `{"status":"0","message":"No transactions found","result":[]}`
					case "bounded":
						rows := make([]string, 100)
						for i := range rows {
							rows[i] = fmt.Sprintf(`{"hash":"0x%064x","from":%q,"to":%q,"blockNumber":"42"}`, 100*pages+i, address, from)
						}
						return 200, `{"status":"1","message":"OK","result":[` + strings.Join(rows, ",") + `]}`
					default:
						return 200, `{"status":"0","message":"NOTOK","result":[]}`
					}
				case "base.trezor.io":
					if scenario == "bounded" {
						return 200, fmt.Sprintf(`{"address":%q,"txs":4000,"nonTokenTxs":520,"nonce":"9"}`, address)
					}
					return 200, fmt.Sprintf(`{"address":%q,"txs":7,"nonce":"5"}`, address)
				}
				t.Fatalf("unexpected request %s", req.URL)
				return 0, ""
			})
			infos, coverage := (&EVM{Networks: []evmNetwork{net}}).NetworkActivity(address)
			if len(infos) != 1 || infos[0].Balance != .25 {
				t.Fatalf("native balance was not recovered: %+v", infos)
			}
			want := map[string]int{"history": 1, "bounded": 520}[scenario]
			if infos[0].TxCount != want || infos[0].TxCountUnavailable != (scenario == "unknown") {
				t.Fatalf("wrong count: %+v", infos[0])
			}
			if len(coverage.Failures) == 0 || !coverage.Failures[0].Recovered || (len(coverage.Limits) > 0) != (scenario == "unknown") {
				t.Fatalf("wrong coverage %+v", coverage)
			}
			if scenario == "bounded" && (pages != 3 || !coverage.Failures[1].Recovered) {
				t.Fatalf("reserve must recover capped history, pages=%d, coverage=%+v", pages, coverage)
			}
		})
	}
}

func TestBlockscoutAccountReadsReservesOnlyForMissingData(t *testing.T) {
	const address = "0x1111111111111111111111111111111111111111"
	for _, tc := range []struct {
		name, net, balance, tabs                                        string
		balanceStatus, wantCount, ledgerBalance, ledgerCount, ethplorer int
		failAll                                                         bool
	}{
		{"valid primary", "optimism", "0", "2", 200, 2, 0, 0, 0, false},
		{"http 500 balance only", "ethereum", "0", "2", 500, 2, 1, 0, 0, false},
		{"null balance and counter", "optimism", "", "null", 200, 0, 1, 1, 0, false},
		{"capped ethereum count", "ethereum", "0", "51", 200, 11338, 0, 0, 1, false},
		{"unavailable reserves", "optimism", "0", "null", 500, 0, 1, 1, 0, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			counts := map[string]int{}
			setPortalFixture(t, func(req *http.Request) (int, string) {
				q := req.URL.Query()
				switch {
				case req.URL.Host == "bs.test" && strings.HasSuffix(req.URL.Path, "/tabs-counters"):
					return 200, `{"transactions_count":` + tc.tabs + `}`
				case req.URL.Host == "bs.test":
					raw := strconv.Quote(tc.balance)
					if tc.balance == "" {
						raw = "null"
					}
					return tc.balanceStatus, fmt.Sprintf(`{"hash":%q,"coin_balance":%s}`, address, raw)
				case req.URL.Host == "api.ethplorer.io":
					counts["ethplorer"]++
					if q.Get("showTxsCount") != "1" {
						t.Error("count not requested")
					}
					return 200, fmt.Sprintf(`{"address":%q,"countTxs":11338}`, address)
				case req.URL.Host == "proxyetherscan.api.live.ledger.com":
					action := q.Get("action")
					counts[action]++
					if tc.failAll {
						return 500, ""
					}
					if action == "balance" {
						return 200, `{"status":"1","message":"OK","result":"250000000000000000"}`
					}
					if action == "txlist" {
						return 200, `{"status":"0","message":"No transactions found","result":[]}`
					}
				}
				t.Fatalf("unexpected %s", req.URL)
				return 0, ""
			})
			chainID := uint64(1)
			if tc.net == "optimism" {
				chainID = 10
			}
			infos, c := (&EVM{Networks: []evmNetwork{{Name: tc.net, Host: "https://bs.test", Native: "ETH", ChainID: chainID}}}).NetworkActivity(address)
			if counts["balance"] != tc.ledgerBalance || counts["txlist"] != tc.ledgerCount || counts["ethplorer"] != tc.ethplorer {
				t.Fatalf("unnecessary or missing reserve reads: %+v", counts)
			}
			if tc.failAll {
				if len(c.Limits) != 2 || c.Succeeded != 0 || len(c.Failures) != 4 {
					t.Fatalf("missing unavailable state: %+v", c)
				}
				return
			}
			if len(infos) != 1 || infos[0].TxCount != tc.wantCount || infos[0].TxCountUnavailable || len(c.Limits) != 0 {
				t.Fatalf("wrong account or coverage: %+v %+v", infos, c)
			}
			if tc.ledgerBalance > 0 && infos[0].Balance != .25 {
				t.Fatalf("balance not recovered: %+v", infos[0])
			}
			for _, f := range c.Failures {
				if !f.Recovered {
					t.Fatalf("unresolved failed read: %+v", f)
				}
			}
		})
	}
}

func TestBalanceUnavailableWithVerifiedTransactionCount(t *testing.T) {
	const address = "0x1111111111111111111111111111111111111111"
	setPortalFixture(t, func(req *http.Request) (int, string) {
		if req.URL.Query().Get("action") == "txlist" {
			return 200, `{"status":"0","message":"No transactions found","result":[]}`
		}
		if strings.HasSuffix(req.URL.Path, "/tabs-counters") {
			return 200, `{"transactions_count":0}`
		}
		return 503, ""
	})
	for _, portal := range []bool{true, false} {
		e := &EVM{Networks: []evmNetwork{{Name: "base", Native: "ETH", ChainID: 8453, Host: "https://blockscout.test", RPC: "https://rpc.test", Portal: portal}}}
		info, coverage := e.NetworkActivity(address)
		if len(info) != 1 || !info[0].BalanceUnavailable || info[0].TxCountUnavailable || info[0].TxCount != 0 || !coverage.Incomplete() {
			t.Fatalf("expected unknown balance and observed zero transactions, got %+v, %+v", info, coverage)
		}
	}
}
