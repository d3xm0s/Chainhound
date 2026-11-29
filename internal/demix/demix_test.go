package demix

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/d3xm0s/chainhound/internal/routescan"
)

const fixtureSubject = "0x0000000000000000000000000000000000000001"

func TestBuildReportMarksPartialHistory(t *testing.T) {
	pool := pools[0].Address
	fetch := func(rawURL string, dest any) (string, error) {
		switch {
		case strings.HasSuffix(rawURL, fixtureSubject+"/internal-transactions?filter=to"):
			body := fmt.Sprintf(`{"items":[
				{"transaction_hash":"withdrawal","success":true,"from":{"hash":%q},"to":{"hash":%q},"value":"98000000000000000","timestamp":"2026-01-02T12:00:00Z"},
				{"transaction_hash":"withdrawal","success":true,"from":{"hash":%q},"to":{"hash":%q},"value":"2000000000000000","timestamp":"2026-01-02T12:00:00Z"},
				{"transaction_hash":"reverted","success":false,"from":{"hash":%q},"to":{"hash":%q},"value":"98000000000000000","timestamp":"2026-01-02T12:00:00Z"}]}`,
				pool, fixtureSubject, pool, fixtureSubject, pool, fixtureSubject)
			return "", json.Unmarshal([]byte(body), dest)
		case strings.HasSuffix(rawURL, fixtureSubject+"/transactions?filter=from"):
			return "", errors.New("HTTP 503")
		case strings.HasSuffix(rawURL, "/transactions/withdrawal/logs"):
			data := fmt.Sprintf("0x%s%s%064x%064x", strings.Repeat("0", 24), fixtureSubject[2:], 0, int64(2000000000000000))
			body := fmt.Sprintf(`{"items":[{"address":{"hash":%q},"topics":[%q],"data":%q}]}`, pool, withdrawalEvent, data)
			return "", json.Unmarshal([]byte(body), dest)
		case strings.HasSuffix(rawURL, "filter=to"):
			body := fmt.Sprintf(`{"items":[
				{"hash":"deposit","from":{"hash":"fixture-depositor"},"to":{"hash":%q},"status":"ok","raw_input":%q,"value":"100000000000000000","timestamp":"2026-01-02T10:00:00Z"},
				{"hash":"failed","from":{"hash":"fixture-failed-depositor"},"to":{"hash":%q},"status":"error","raw_input":%q,"value":"100000000000000000","timestamp":"2026-01-02T11:00:00Z"},
				{"hash":"net-amount","from":{"hash":"fixture-net-amount"},"to":{"hash":%q},"status":"ok","raw_input":%q,"value":"98000000000000000","timestamp":"2026-01-02T11:00:00Z"}]}`,
				pool, depositSelector, pool, depositSelector, pool, depositSelector)
			return rawURL + "&page=2", json.Unmarshal([]byte(body), dest)
		case strings.HasSuffix(rawURL, "page=2"):
			return "", errors.New("HTTP 429")
		default:
			t.Fatalf("unexpected provider request %s", rawURL)
			return "", nil
		}
	}

	report, err := buildWithReader(context.Background(), fixtureSubject, fetch, nil)
	if err != nil || len(report.Withdrawals) != 1 || len(report.Warnings) != 2 {
		t.Fatalf("expected a partial report, got %+v, %v", report, err)
	}
	withdrawal := report.Withdrawals[0]
	if !withdrawal.CandidatesIncomplete || withdrawal.Amount != 0.098 || withdrawal.AnonSet != 1 ||
		withdrawal.Candidates[0].Address != "fixture-depositor" || withdrawal.Candidates[0].TimingWeight != 1 {
		t.Fatalf("expected observed candidate with incomplete coverage, got %+v", withdrawal)
	}
	if !strings.Contains(report.Warnings[0], "page 1: HTTP 503") || !strings.Contains(report.Warnings[1], "page 2: HTTP 429") {
		t.Fatalf("expected details for both failing pages, got %v", report.Warnings)
	}
}

func TestBuildReportRejectsTotalOutage(t *testing.T) {
	fetch := func(string, any) (string, error) {
		return "", errors.New("provider unavailable")
	}

	report, err := buildWithReader(context.Background(), fixtureSubject, fetch, nil)
	if report != nil || err == nil || !strings.Contains(err.Error(), "history unavailable") {
		t.Fatalf("expected upstream failure, got %+v, %v", report, err)
	}
}

func TestReadPagesRejectsRepeatedCursor(t *testing.T) {
	fetch := func(path string, _ any) (string, error) { return path, nil }
	pages, err := readPages("fixture", fetch, func(bsTxPage) bool { return true })
	if pages != 1 || err == nil || !strings.Contains(err.Error(), "repeated") {
		t.Fatalf("expected cursor cycle, got pages=%d, err=%v", pages, err)
	}
}

type fixtureTransport func(*http.Request) (*http.Response, error)

func (transport fixtureTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	return transport(req)
}

func TestGetPagePreservesFilterAndCursorPrecision(t *testing.T) {
	originalClient := client
	t.Cleanup(func() { client = originalClient })
	client = &http.Client{Transport: fixtureTransport(func(*http.Request) (*http.Response, error) {
		body := `{"items":[],"next_page_params":{"index":9007199254740993}}`
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body))}, nil
	})}

	var page bsTxPage
	next, err := getPageContext(context.Background(), "https://fixture.invalid/address/transactions?filter=to&index=1&stale=old", &page)
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := url.Parse(next)
	if err != nil {
		t.Fatal(err)
	}
	query := parsed.Query()
	if query.Get("filter") != "to" || query.Get("index") != "9007199254740993" || query.Has("stale") {
		t.Fatalf("unexpected pagination query %s", parsed.RawQuery)
	}
}

func TestAddressHistoryUsesIndependentIndexAfterServerError(t *testing.T) {
	original := client
	t.Cleanup(func() { client = original })
	client = &http.Client{Transport: fixtureTransport(func(req *http.Request) (*http.Response, error) {
		if req.URL.Host == "eth.blockscout.com" {
			return &http.Response{StatusCode: 500, Body: http.NoBody}, nil
		}
		q := req.URL.Query()
		if req.URL.Host != "api.routescan.io" || q.Get("address") != fixtureSubject || q.Get("page") != "1" {
			t.Fatalf("unexpected backup request %s", req.URL)
		}
		if q.Get("action") != "txlist" && q.Get("action") != "txlistinternal" {
			t.Fatalf("unexpected action: %s", q.Get("action"))
		}
		body := fmt.Sprintf(`{"status":"1","result":[{"blockNumber":"16","from":%q,"to":%q,"hash":"ok","value":%q,"input":%q,"isError":"0","txreceipt_status":"1","timeStamp":"1700000000"},{"blockNumber":"15","from":%q,"hash":"failed","isError":"1"}]}`,
			fixtureSubject, pools[0].Address, pools[0].Wei, depositSelector, fixtureSubject)
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, nil
	})}
	report, err := Build(fixtureSubject)
	if err != nil || len(report.Deposits) != 1 || report.Deposits[0].TxID != "ok" || report.Deposits[0].Timestamp != 1700000000 || len(report.Withdrawals) != 0 {
		t.Fatalf("unexpected fallback report: %+v, %v", report, err)
	}
}

func TestReadWalletThroughLastPageAndRankAllWithdrawals(t *testing.T) {
	const recipient = fixtureSubject
	pool := pools[0]
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	fetch := func(u string, out any) (string, error) {
		switch p := out.(type) {
		case *bsInternalPage:
			i := 1
			if strings.HasPrefix(u, "test:") {
				_, _ = fmt.Sscanf(u, "test:%d", &i)
			}
			hash := fmt.Sprintf("w%d", i)
			p.Items = []bsInternalTx{{TxID: hash, Success: true, From: bsAddr{pool.Address}, To: bsAddr{recipient}, Value: pool.Wei, Ts: "2026-01-02T12:00:00Z"}}
			if i < 9 {
				return fmt.Sprintf("test:%d", i+1), nil
			}
		case *bsLogPage:
			p.Items = []receiptLog{{Address: bsAddr{pool.Address}, Topics: []string{withdrawalEvent}, Data: fmt.Sprintf("0x%024d%s%064d%064d", 0, recipient[2:], 0, 0)}}
		}
		return "", nil
	}
	var last Progress
	cb := func(p Progress) error {
		if p.Stage == "candidates" && p.Withdrawal == 0 && p.CompletedWithdrawals != 0 {
			t.Fatalf("marked work complete before reading the candidate window: %+v", p)
		}
		last = p
		return nil
	}
	rep, err := buildWithReader(ctx, recipient, fetch, cb)
	if err != nil || !rep.Complete || len(rep.Withdrawals) != 9 || last.Withdrawal != 9 || last.TotalWithdrawals != 9 || last.CompletedWithdrawals != 9 || last.Completed != 3 || last.Total != 3 || !last.Finished || last.Pages < 9 || rep.Withdrawals[8].AmountExact != "0.1" {
		t.Fatalf("all nine withdrawals expected; rep=%+v progress=%+v err=%v", rep, last, err)
	}
	cancel()
	_, err = buildWithReader(ctx, recipient, fetch, cb)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled read: %v", err)
	}
}

func TestProgressCountsSharedCandidateWindowOnlyAfterItsReads(t *testing.T) {
	pool := pools[0]
	var last Progress
	seenWindow := false
	fetch := func(u string, out any) (string, error) {
		switch page := out.(type) {
		case *bsInternalPage:
			for _, tx := range []string{"first", "second"} {
				page.Items = append(page.Items, bsInternalTx{TxID: tx, Success: true, From: bsAddr{pool.Address},
					To: bsAddr{fixtureSubject}, Value: pool.Wei, Ts: "2026-01-02T12:00:00Z"})
			}
		case *bsLogPage:
			data := fmt.Sprintf("0x%024d%s%064d%064d", 0, fixtureSubject[2:], 0, 0)
			page.Items = []receiptLog{{Address: bsAddr{pool.Address}, Topics: []string{withdrawalEvent}, Data: data}}
		case *bsTxPage:
			if last.Stage == "candidates" {
				seenWindow = true
				if last.TotalWithdrawals != 2 || last.CompletedWithdrawals != 0 || last.FailedWithdrawals != 0 {
					t.Fatalf("window counted before its last page: %+v", last)
				}
				return "", errors.New("candidate history unavailable")
			}
		}
		return "", nil
	}
	rep, err := buildWithReader(context.Background(), fixtureSubject, fetch, func(p Progress) error {
		last = p
		return nil
	})
	if err != nil || rep.Complete || !seenWindow || !last.Finished || last.Completed != 2 || last.Failed != 1 ||
		last.Total != 3 || last.CompletedWithdrawals != 0 || last.FailedWithdrawals != 2 || last.TotalWithdrawals != 2 {
		t.Fatalf("unexpected report %+v, progress %+v, err %v", rep, last, err)
	}
}

func TestProgressDoesNotCompleteUnavailableHistory(t *testing.T) {
	var last Progress
	fetch := func(string, any) (string, error) { return "", errors.New("source is offline") }
	_, err := buildWithReader(context.Background(), fixtureSubject, fetch, func(p Progress) error {
		last = p
		return nil
	})
	if err == nil || !last.Finished || last.Stage != "deposits" || last.Completed != 0 ||
		last.Failed != 2 || last.Total != 3 || last.Pages != 0 {
		t.Fatalf("expected two failed stages and one unstarted stage: %+v, %v", last, err)
	}
}

func TestRoutedDepositRequiresMatchingEvent(t *testing.T) {
	pool := pools[3]
	commitment := strings.Repeat("f", 64)
	tx := bsTx{Hash: "routed", Status: "ok", Value: pool.Wei, Ts: "2022-04-04T01:00:00Z", From: bsAddr{fixtureSubject}, To: bsAddr{depositRouters[0]}, RawInput: "0x13d98d13" + strings.Repeat("0", 24) + pool.Address[2:] + commitment}
	for _, test := range []struct {
		topic string
		count int
	}{{"0x" + commitment, 1}, {"0x" + strings.Repeat("a", 64), 0}} {
		warnings := 0
		fetch := func(u string, out any) (string, error) {
			switch p := out.(type) {
			case *bsTxPage:
				p.Items = []bsTx{tx}
			case *bsLogPage:
				p.Items = []receiptLog{{Address: bsAddr{pool.Address}, Topics: []string{depositEvent, test.topic, "", ""}}}
				warnings++
			}
			return "", nil
		}
		deposits, _, err := findOwnDeposits(fixtureSubject, fetch)
		if err != nil || len(deposits) != test.count || warnings != 1 {
			t.Fatalf("routed deposit %v: %+v %v", test, deposits, err)
		}
	}
}

func TestHistoricalPageRetainsBoundary(t *testing.T) {
	original := client
	t.Cleanup(func() { client = original })
	var requests int
	client = &http.Client{Transport: fixtureTransport(func(r *http.Request) (*http.Response, error) {
		requests++
		q := r.URL.Query()
		if q.Get("endblock") != "600" {
			t.Fatalf("lost range in %s", r.URL)
		}
		rows := make([]routescan.AccountTx, 0, 500)
		for i := 0; i < 500; i++ {
			rows = append(rows, routescan.AccountTx{Hash: fmt.Sprintf("t%d", i), BlockNumber: "600", IsError: "0", ReceiptStatus: "1", From: fixtureSubject, To: pools[0].Address, Timestamp: "100"})
		}
		encoded, _ := json.Marshal(map[string]any{"status": "1", "result": rows})
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(string(encoded)))}, nil
	})}
	next, err := getRoutescanPage(context.Background(), fixtureSubject, "txlist", "from", 600, 1, "", &bsTxPage{})
	if err != nil || !strings.Contains(next, "previous=") {
		t.Fatal(next, err)
	}
	q, _ := url.Parse(next)
	_, err = getRoutescanPage(context.Background(), fixtureSubject, "txlist", "from", 600, 2, q.Query().Get("previous"), &bsTxPage{})
	if err == nil || requests != 2 {
		t.Fatalf("dense block replay: calls %d, error %v", requests, err)
	}
}
