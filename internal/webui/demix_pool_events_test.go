package webui

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"

	"github.com/d3xm0s/chainhound/internal/chainreg"
	"github.com/d3xm0s/chainhound/internal/evmx"
	"github.com/d3xm0s/chainhound/internal/netx"
)

type journalRPC []evmx.Reply

func (f journalRPC) Batch(_ context.Context, _ chainreg.Chain, calls []evmx.Call) ([]evmx.Reply, error) {
	if len(calls) != 1 {
		return nil, errors.New("provider refuses mixed batches")
	}
	if calls[0].Method == "eth_getLogs" {
		return f[1:], nil
	}
	return f[:1], nil
}
func journalMockIndex(t *testing.T, tip uint64, reply func(url.Values) string) poolIndexRead {
	t.Helper()
	return func(_ context.Context, raw string, out any, _ ...netx.Option) error {
		u, err := url.Parse(raw)
		if err != nil {
			return err
		}
		switch {
		case strings.HasSuffix(u.Path, "/blocks"):
			return json.Unmarshal([]byte(fmt.Sprintf(`{"items":[{"number":%d,"chainId":"1"}]}`, tip)), out)
		case u.Query().Get("module") == "proxy":
			return json.Unmarshal([]byte(`{"result":`+journalHeader()+`}`), out)
		case u.Query().Get("action") == "getLogs":
			return json.Unmarshal([]byte(reply(u.Query())), out)
		default:
			return errors.New("unexpected reserve URL")
		}
	}
}
func journalHeader() string {
	return `{"number":"0x1940000","hash":"0x` + strings.Repeat("a", 64) + `"}`
}

func TestPoolEventsWithdrawsNetAmountToRecipient(t *testing.T) {
	const pool = "0xa160cdab225685da1d56aa342ad8841c3b53f291"
	const recipient = "8f510dcd206b69e625fd9c2e41f34a1240242fff"
	const relayer = "63606c4011e97a73bcd844cde6a38d45a728bc0e"
	log := poolLog{Address: pool, TransactionHash: "0x" + strings.Repeat("f", 64), BlockNumber: "0xdd8399", LogIndex: "0x8a", Topics: []string{poolWithdrawalTopic, "0x" + strings.Repeat("0", 24) + relayer},
		Data: "0x" + strings.Repeat("0", 24) + recipient + strings.Repeat("a", 64) + fmt.Sprintf("%064x", int64(418803500000000000))}
	row, err := decodePoolLog(log, pool, "100000000000000000000", 14517025, 14517625)
	if err != nil || row.Recipient != "0x"+recipient || row.Relayer != "0x"+relayer || row.Amount != "99581196500000000000" || row.Fee != "418803500000000000" || row.LogIndex != 138 {
		t.Fatalf("withdrawal %+v: %v", row, err)
	}
	log.Topics[0] = poolDepositTopic
	log.Data = "0x" + fmt.Sprintf("%064x%064x", 23340, 1649041718)
	row, err = decodePoolLog(log, pool, "100000000000000000000", 14517025, 14517625)
	if err != nil || row.Leaf == nil || *row.Leaf != 23340 || row.Recipient != "" || row.Amount != "100000000000000000000" {
		t.Fatalf("deposit %+v: %v", row, err)
	}
	log.Removed = true
	if _, err = decodePoolLog(log, pool, "100000000000000000000", 14517025, 14517625); err == nil {
		t.Fatal("accepted a removed log")
	}
}

func TestPoolJournalLimitsRangeAndDistinguishesEmptyFromUnavailable(t *testing.T) {
	const pool = "0xa160cdab225685da1d56aa342ad8841c3b53f291"
	for _, tc := range []struct {
		address, from, to, logs string
		status                  int
	}{
		{pool, "0", "600", "[]", 200}, {pool, "0", "601", "[]", 400}, {pool, "99999999", "99999999", "[]", 400},
		{pool, "1", "0", "[]", 400}, {pool, "0", "0", "null", 502}, {pool, "0", "600", "[{}]", 502},
		{"0x0000000000000000000000000000000000000001", "0", "1", "[]", 400},
	} {
		buf := httptest.NewRecorder()
		h := demixPoolEventsHandler(journalRPC{{Result: json.RawMessage(journalHeader())}, {Result: json.RawMessage(tc.logs)}}, journalMockIndex(t, 26000000, func(url.Values) string { return `{"status":"1","message":"OK","result":[]}` }))
		h(buf, httptest.NewRequest("GET", "/api/demix/pool-events?address="+tc.address+"&from_block="+tc.from+"&to_block="+tc.to, nil))
		if buf.Code != tc.status {
			t.Errorf("%+v: %d, %s", tc, buf.Code, buf.Body)
		}
		if buf.Code == 200 && !strings.Contains(buf.Body.String(), `"events":[]`) {
			t.Fatalf("missing empty event list: %s", buf.Body)
		}
	}
}

func TestPoolJournalFallsBackToSameRangeForFailureAndFalseEmpty(t *testing.T) {
	const pool = "0xa160cdab225685da1d56aa342ad8841c3b53f291"
	event := poolLog{Address: pool, Topics: []string{poolDepositTopic, "0x" + strings.Repeat("f", 64)}, Data: "0x" + fmt.Sprintf("%064x%064x", 23340, 1649041718), BlockNumber: "0xdd8321", LogIndex: "0xed", TransactionHash: "0x" + strings.Repeat("b", 64)}
	bytes, _ := json.Marshal([]poolLog{event})
	for _, primary := range []evmx.Reply{{Err: &evmx.RPCError{Code: -32000}}, {Result: json.RawMessage("[]")}, {Result: json.RawMessage("[{}]")}} {
		index := journalMockIndex(t, 26500000, func(q url.Values) string {
			if q.Get("fromBlock") != "14517025" || q.Get("toBlock") != "14517625" || q.Get("address") != pool {
				t.Fatalf("changed range: %s", q)
			}
			return `{"status":"1","message":"OK","result":` + string(bytes) + "}"
		})
		rec := httptest.NewRecorder()
		rpc := journalRPC{{Err: &evmx.RPCError{Code: -32000}}, primary}
		demixPoolEventsHandler(rpc, index)(rec, httptest.NewRequest("GET", "/api/demix/pool-events?address="+pool+"&from_block=14517025&to_block=14517625", nil))
		if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"leaf_index":23340`) || !strings.Contains(rec.Body.String(), `"source":"Routescan"`) {
			t.Fatal(rec.Code, rec.Body.String())
		}
	}
}

func TestPoolJournalRejectsUnverifiedArchiveWindows(t *testing.T) {
	const pool = "0xa160cdab225685da1d56aa342ad8841c3b53f291"
	for _, tc := range []struct {
		tip      uint64
		envelope string
	}{
		{15, `{"status":"1","message":"OK","result":[]}`},
		{100, `{"status":"0","message":"NOTOK","result":[]}`},
		{100, `{"status":"1","message":"OK","result":null}`},
		{100, `{"status":"1","message":"OK","result":[]}`}, // no corroboration for an empty window
	} {
		index := journalMockIndex(t, tc.tip, func(url.Values) string { return tc.envelope })
		rec := httptest.NewRecorder()
		demixPoolEventsHandler(journalRPC{{Result: json.RawMessage(journalHeader())}, {Err: &evmx.RPCError{Code: -32000}}}, index)(rec, httptest.NewRequest("GET", "/api/demix/pool-events?address="+pool+"&from_block=10&to_block=20", nil))
		if rec.Code != 502 {
			t.Fatal(tc, rec.Code, rec.Body.String())
		}
	}
}

func TestSaturatedArchiveBisectsOrFailsAtOneBlock(t *testing.T) {
	saturated, _ := json.Marshal(make([]poolLog, 1000))
	var ranges []string
	index := journalMockIndex(t, 100, func(q url.Values) string {
		lo, _ := strconv.Atoi(q.Get("fromBlock"))
		hi, _ := strconv.Atoi(q.Get("toBlock"))
		ranges = append(ranges, fmt.Sprintf("%d-%d", lo, hi))
		if hi-lo > 0 || lo == 100 {
			return `{"status":"1","message":"OK","result":` + string(saturated) + "}"
		}
		return `{"status":"1","message":"OK","result":[]}`
	})
	if _, err := indexedPoolLogs(context.Background(), index, "0xpool", 9, 10); err != nil {
		t.Fatal(err)
	}
	if strings.Join(ranges, ",") != "9-10,9-9,10-10" {
		t.Fatal(ranges)
	}
	if _, err := indexedPoolLogs(context.Background(), index, "0xpool", 100, 100); err == nil {
		t.Fatal("accepted a saturated block")
	}
}
