package chains

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/d3xm0s/chainhound/internal/netx"
)

const (
	internalPool   = "0x12d66f87a04a9e220743712ce6d9bb1b5616b8fc"
	internalPayee  = "0xd43e25cc32a0abdb3928fea6dfec436af8f77cd2"
	internalPayout = "0x19124bfb0db3573339dfdc0912e90ca1ad9ed2961bfe2be5ad01d3fb46e1a3e7"
)

func payoutFrame(index int) internalFrame {
	ok := true
	return internalFrame{Hash: internalPayout, Index: &index, Type: "call", Success: &ok,
		From: internalAddress{internalPool}, To: internalAddress{internalPayee},
		Value: "97848068375700000", Timestamp: "2026-11-26T13:40:23.000000Z"}
}

func TestEthereumInternalValueFrames(t *testing.T) {
	network := evmNetwork{Name: "ethereum", Native: "ETH"}
	type fixture struct {
		change func(*internalFrame)
		keep   bool
		bad    bool
	}
	for name, tc := range map[string]fixture{
		"payout": {func(f *internalFrame) {}, true, false},
		"create": {func(f *internalFrame) {
			f.To, f.CreatedContract, f.Type = internalAddress{}, f.To, "CREATE2"
		}, true, false},
		"selfdestruct": {func(f *internalFrame) { f.Type = "selfdestruct" }, true, false},
		"zero":         {func(f *internalFrame) { f.Value = "0" }, false, false},
		"root":         {func(f *internalFrame) { *f.Index = 0 }, false, false},
		"self":         {func(f *internalFrame) { f.To = f.From }, false, false},
		"delegatecall": {func(f *internalFrame) { f.Type = "delegatecall" }, false, false},
		"callcode":     {func(f *internalFrame) { f.Type = "callcode" }, false, false},
		"staticcall":   {func(f *internalFrame) { f.Type = "staticcall" }, false, false},
		"failed":       {func(f *internalFrame) { *f.Success = false }, false, false},
		"reverted":     {func(f *internalFrame) { s := "Reverted"; f.Error = &s }, false, false},
		"no index":     {func(f *internalFrame) { f.Index = nil }, false, true},
		"bad hash":     {func(f *internalFrame) { f.Hash = "unknown" }, false, true},
		"bad time":     {func(f *internalFrame) { f.Timestamp = "" }, false, true},
		"no status":    {func(f *internalFrame) { f.Success = nil }, false, true},
		"bad amount":   {func(f *internalFrame) { f.Value = "0.3" }, false, true},
		"bad address":  {func(f *internalFrame) { f.To.Hash = "" }, false, true},
		"unrelated":    {func(f *internalFrame) { f.From = f.To }, false, true},
	} {
		t.Run(name, func(t *testing.T) {
			frame := payoutFrame(14)
			tc.change(&frame)
			row, bad := frame.transfer(internalPool, network)
			if (row.TxID != "") != tc.keep || bad != tc.bad {
				t.Fatalf("row %+v, bad %v", row, bad)
			}
			if tc.keep && (row.AmountExact != "0.0978480683757" || row.Amount != 0.0978480683757 ||
				row.TxID != internalPayout || row.EventID != "trace:14" || row.AssetID != "native" ||
				row.Chain != "ethereum" || row.Asset != "ETH" || row.From != internalPool ||
				row.To != internalPayee || row.Timestamp != 1795700423) {
				t.Fatalf("incorrect payment details: %+v", row)
			}
		})
	}
}

func useInternalTransport(t *testing.T, transport http.RoundTripper) {
	t.Helper()
	old := ethereumInternalHTTP
	t.Cleanup(func() { ethereumInternalHTTP = old })
	ethereumInternalHTTP = netx.New(netx.Options{Transport: transport})
}

func serveInternalFrames(t *testing.T, respond func(*http.Request) (int, internalPage)) {
	t.Helper()
	useInternalTransport(t, evmTestTransport(func(r *http.Request) (*http.Response, error) {
		if r.URL.Host != "eth.test" || r.URL.Path != "/api/v2/addresses/"+internalPool+"/internal-transactions" ||
			r.URL.Query().Get("include_zero_value") != "false" {
			t.Fatalf("unexpected internal history request: %s", r.URL)
		}
		deadline, ok := r.Context().Deadline()
		if !ok || time.Until(deadline) <= 0 || time.Until(deadline) > ethereumInternalTimeout {
			t.Fatal("internal history needs a bounded read")
		}
		status, page := respond(r)
		body, err := json.Marshal(page)
		if err != nil {
			return nil, err
		}
		return &http.Response{StatusCode: status, Body: io.NopCloser(bytes.NewReader(body))}, nil
	}))
}

func TestEthereumInternalPagesKeepDistinctFramesAndPartialResults(t *testing.T) {
	network := evmNetwork{Name: "ethereum", Native: "ETH", Host: "https://eth.test"}
	for _, fail := range []bool{false, true} {
		t.Run(strconv.FormatBool(fail), func(t *testing.T) {
			calls := 0
			serveInternalFrames(t, func(req *http.Request) (int, internalPage) {
				calls++
				frame := payoutFrame(14)
				if calls == 1 {
					return 200, internalPage{Items: []internalFrame{frame, frame}, Next: &internalCursor{BlockNumber: "26499732"}}
				}
				if req.URL.Query().Get("block_number") != "26499732" {
					t.Fatalf("unstable pagination: %s", req.URL)
				}
				if fail {
					return 503, internalPage{}
				}
				return 200, internalPage{Items: []internalFrame{frame, payoutFrame(15)}}
			})
			rows, coverage := readEthereumInternalTransfers(context.Background(), internalPool, network, 25)
			wantCalls := 2
			if fail {
				wantCalls += 2
			}
			if calls != wantCalls || coverage.Attempted != 2 || len(rows) == 0 || rows[0].EventID != "trace:14" {
				t.Fatalf("unexpected page reads: %+v %+v", rows, coverage)
			}
			if fail {
				if len(rows) != 1 || coverage.Failed != 1 || coverage.Failures[0].Source != ethereumInternalSource {
					t.Fatalf("partial results lost: %+v %+v", rows, coverage)
				}
			} else if len(rows) != 2 || rows[1].EventID != "trace:15" || coverage.Succeeded != 2 || len(coverage.Limits) != 0 {
				t.Fatalf("distinct frames lost: %+v %+v", rows, coverage)
			}
		})
	}
}

func TestInternalPageRetriesOnlyTransientReadsAtSameCursor(t *testing.T) {
	for _, tc := range []struct {
		name      string
		status    int
		wantRetry bool
	}{
		{"500", 500, true}, {"502", 502, true}, {"503", 503, true},
		{"504", 504, true}, {"529", 529, true}, {"connection closed", 0, true},
		{"not found", 404, false}, {"invalid JSON", 200, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			cursor := internalCursor{BlockNumber: "26499732", TransactionIndex: "120", Index: "14"}
			endpoint := "https://eth.test/api/v2/addresses/" + internalPayee + "/internal-transactions?" + cursor.query()
			useInternalTransport(t, evmTestTransport(func(req *http.Request) (*http.Response, error) {
				if req.URL.String() != endpoint {
					t.Fatal("retried a different page", req.URL)
				}
				calls++
				if calls == 1 {
					if tc.status == 0 {
						return nil, io.ErrUnexpectedEOF
					}
					return &http.Response{StatusCode: tc.status, Body: io.NopCloser(strings.NewReader("broken"))}, nil
				}
				raw, _ := json.Marshal(internalPage{Items: []internalFrame{payoutFrame(14)}})
				return &http.Response{StatusCode: 200, Body: io.NopCloser(bytes.NewReader(raw))}, nil
			}))
			pager := newInternalPager(strings.SplitN(endpoint, "?", 2)[0])
			pager.endpoint = endpoint
			h := newInternalAddressHistory(internalPayee, evmNetwork{Name: "ethereum", Native: "ETH"})
			_, err := h.read(context.Background(), pager, 0)
			if tc.wantRetry {
				if calls != 2 || err != nil || len(h.moves) != 1 || h.coverage.Succeeded != 1 || h.coverage.Failed != 0 {
					t.Fatalf("retry did not recover page: calls=%d, moves=%d, coverage=%+v, err=%v", calls, len(h.moves), h.coverage, err)
				}
			} else if calls != 1 || err == nil || len(h.moves) != 0 || h.coverage.Failed != 1 {
				t.Fatalf("permanent error must surface: calls=%d, err=%v", calls, err)
			}
		})
	}
}

func TestEthereumInternalCoverageForBoundedAndIncompleteHistory(t *testing.T) {
	network := evmNetwork{Name: "ethereum", Native: "ETH", Host: "https://eth.test"}
	for _, name := range []string{"sample", "pending", "cursor", "bad row"} {
		t.Run(name, func(t *testing.T) {
			serveInternalFrames(t, func(*http.Request) (int, internalPage) {
				frame := payoutFrame(14)
				page := internalPage{Items: []internalFrame{frame}}
				switch name {
				case "sample":
					bad := payoutFrame(15)
					bad.Hash = ""
					page.Items = append(page.Items, bad) // outside the requested sample
				case "pending":
					page.Meta.Status = 2
				case "cursor":
					page.Items = []internalFrame{}
					page.Next = &internalCursor{Index: "1"}
				case "bad row":
					page.Items[0].Hash = ""
				}
				return 200, page
			})
			rows, c := readEthereumInternalTransfers(context.Background(), internalPool, network, 1)
			switch name {
			case "sample":
				if len(rows) != 1 || len(c.Samples) != 1 || len(c.Limits) != 0 || c.Failed != 0 {
					t.Fatalf("requested sample recorded as incomplete: %+v", c)
				}
			case "cursor":
				if c.Failed != 1 || !strings.Contains(c.Failures[0].Error, "repeated") {
					t.Fatalf("non-progressing cursor accepted: %+v", c)
				}
			default:
				if len(c.Limits) != 1 || len(c.Samples) != 0 || c.Failed != 0 {
					t.Fatalf("missing incomplete history: %+v", c)
				}
			}
		})
	}
}

func TestEthereumInternalSparsePagesAndCancellation(t *testing.T) {
	for _, stop := range []bool{false, true} {
		t.Run(strconv.FormatBool(stop), func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), ethereumInternalTimeout)
			defer cancel()
			n := 0
			serveInternalFrames(t, func(*http.Request) (int, internalPage) {
				n++
				if stop {
					cancel()
				}
				if n == 15 {
					return 200, internalPage{Items: []internalFrame{payoutFrame(14)}}
				}
				zero := payoutFrame(14)
				zero.Value = "0"
				return 200, internalPage{Items: []internalFrame{zero}, Next: &internalCursor{BlockNumber: json.Number(strconv.Itoa(100 - n))}}
			})
			rows, c := readEthereumInternalHistory(ctx, internalPool, evmNetwork{Name: "ethereum", Native: "ETH", Host: "https://eth.test"}, 1)
			if stop {
				if n != 1 || len(rows) != 0 || c.Failed+len(c.Limits) == 0 {
					t.Fatalf("continued after cancellation: %d, %+v", n, c)
				}
			} else if n != 15 || len(rows) != 1 || c.Failed != 0 || len(c.Limits)+len(c.Samples) != 0 {
				t.Fatalf("did not exhaust sparse history: %d, %+v, %+v", n, rows, c)
			}
		})
	}
}

func TestEthereumInternalCursorDecodesBlockscoutFilter(t *testing.T) {
	var page internalPage
	const sample = `{"items":[],"next_page_params":{"block_number":26499732,"transaction_index":120,"index":14,"items_count":50,"include_zero_value":false}}`
	if err := json.Unmarshal([]byte(sample), &page); err != nil || page.Next == nil {
		t.Fatalf("Blockscout cursor did not decode: %+v, %v", page, err)
	}
	if s := page.Next.query(); s != "block_number=26499732&include_zero_value=false&index=14&items_count=50&transaction_index=120" {
		t.Fatalf("unexpected continuation query %q", s)
	}
}

func TestEthereumInternalPendingEmptyPageIsUnavailable(t *testing.T) {
	serveInternalFrames(t, func(*http.Request) (int, internalPage) {
		page := internalPage{Items: []internalFrame{}}
		page.Meta.Status = 2
		return 200, page
	})
	network := evmNetwork{Name: "ethereum", Native: "ETH", Host: "https://eth.test"}
	rows, coverage := readEthereumInternalTransfers(context.Background(), internalPool, network, 25)
	if len(rows) != 0 || coverage.Succeeded != 0 || coverage.Failed != 1 || !strings.Contains(coverage.Failures[0].Error, "indexing") {
		t.Fatalf("unexpected pending coverage: %+v, rows %+v", coverage, rows)
	}
}

func TestEthereumInternalTransactionVerification(t *testing.T) {
	for _, state := range []string{"success", "failed transaction", "reverted ancestor", "mismatched transaction", "indexing", "missing timestamp", "no matching trace", "API failure"} {
		t.Run(state, func(t *testing.T) {
			checks := 0
			useInternalTransport(t, evmTestTransport(func(req *http.Request) (*http.Response, error) {
				prefix := "/api/v2/transactions/" + internalPayout
				frame := payoutFrame(14)
				var data any
				code := 200
				switch req.URL.Path {
				case "/api/v2/addresses/" + internalPayee + "/internal-transactions":
					frame.Timestamp, frame.Index = "", nil
					data = internalPage{Items: []internalFrame{frame, frame}}
				case prefix:
					checks++
					tx := map[string]string{"hash": internalPayout, "status": "ok", "timestamp": frame.Timestamp}
					switch state {
					case "failed transaction":
						tx["status"] = "error"
					case "missing timestamp":
						tx["timestamp"] = ""
					case "mismatched transaction":
						tx["hash"] = strings.Replace(internalPayout, "19124", "19125", 1)
					case "API failure":
						code = 503
					}
					data = tx
				case prefix + "/internal-transactions":
					if state == "failed transaction" {
						t.Fatal("queried traces of a failed transaction")
					}
					frame.Timestamp = "" // the transaction supplies the block time
					if state == "reverted ancestor" {
						msg := "Parent reverted"
						frame.Error = &msg
					}
					other := payoutFrame(15)
					other.To.Hash = internalPool
					page := internalPage{Items: []internalFrame{frame, other}}
					if state == "no matching trace" {
						page.Items = []internalFrame{other}
					}
					if state == "indexing" {
						page.Meta.Status = 2
					}
					data = page
				default:
					t.Fatalf("unexpected request %s", req.URL)
				}
				raw, err := json.Marshal(data)
				if err != nil {
					t.Fatal(err)
				}
				return &http.Response{StatusCode: code, Body: io.NopCloser(bytes.NewReader(raw))}, nil
			}))
			rows, c := readEthereumInternalTransfers(context.Background(), internalPayee, evmNetwork{Name: "ethereum", Native: "ETH", Host: "https://eth.test"}, 60)
			wantChecks := 1
			if state == "API failure" {
				wantChecks += 2
			}
			if checks != wantChecks {
				t.Fatalf("verified one transaction %d times", checks)
			}
			switch state {
			case "success":
				if len(rows) != 1 || rows[0].AmountExact != "0.0978480683757" || rows[0].EventID != "trace:14" || rows[0].Timestamp != 1795700423 || len(c.Limits)+c.Failed != 0 {
					t.Fatalf("payout recovery: %+v %+v", rows, c)
				}
			case "failed transaction", "reverted ancestor":
				if len(rows)+len(c.Limits)+c.Failed != 0 {
					t.Fatalf("reverted value accepted: %+v %+v", rows, c)
				}
			default:
				if len(rows) != 0 || len(c.Limits) == 0 {
					t.Fatalf("incomplete evidence accepted: %+v %+v", rows, c)
				}
			}
		})
	}
}

func TestLiveEthereumInternalAddressHistory(t *testing.T) {
	if os.Getenv("CHAINHOUND_LIVE") != "1" {
		t.Skip("set CHAINHOUND_LIVE=1 to query Blockscout")
	}
	for _, addr := range []string{internalPool, internalPayee} {
		rows, c := readEthereumInternalTransfers(context.Background(), addr, NewEVM().Networks[0], 60)
		if len(rows) == 0 || c.Failed != 0 || len(c.Limits) != 0 {
			t.Fatalf("%s: %d internal transfers, coverage %+v", addr, len(rows), c)
		}
		t.Logf("%s: %d transfers, %d pages, %d sampling boundaries", addr, len(rows), c.Succeeded, len(c.Samples))
		for _, move := range rows {
			if move.TxID == internalPayout && move.EventID == "trace:14" {
				if move.AmountExact != "0.0978480683757" || move.From != internalPool || move.To != internalPayee || move.Timestamp != 1795700423 {
					t.Fatalf("unexpected payout %+v", move)
				}
				t.Logf("payout %s %s %s ETH at %d", move.TxID, move.EventID, move.AmountExact, move.Timestamp)
			}
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), ethereumInternalTimeout)
	defer cancel()
	first, err := ReadEthereumInternalHistoryPage(ctx, internalPool, "")
	if err != nil || first.OldestBlock == 0 || first.RowsRead < len(first.Transfers) || len(first.Transfers) == 0 || first.Next == "" {
		t.Fatalf("live first page: %d moves, %d raw rows, oldest %d, cursor %q, %v", len(first.Transfers), first.RowsRead, first.OldestBlock, first.Next, err)
	}
	second, err := ReadEthereumInternalHistoryPage(ctx, internalPool, first.Next)
	if err != nil || second.OldestBlock > first.OldestBlock || first.Next == second.Next {
		t.Fatalf("live continuation failed: %q, %v", second.Next, err)
	}
	t.Logf("full-history cursor advanced: %d and %d verified monetary frames from %d and %d rows, through blocks %d and %d", len(first.Transfers), len(second.Transfers), first.RowsRead, second.RowsRead, first.OldestBlock, second.OldestBlock)
	network := NewEVM().Networks[0]
	var coverage Coverage
	check := readInternalTxCheck(ctx, internalPayout, internalPayee, network, &coverage)
	moves, ok := check.resolve(payoutFrame(14), internalPayee, network)
	if !ok || len(moves) != 1 || moves[0].AmountExact != "0.0978480683757" || moves[0].Timestamp != 1795700423 {
		t.Fatalf("transaction verification of known payout: %+v, %+v", moves, coverage)
	}
}

func TestEthereumInternalPageResume(t *testing.T) {
	calls := 0
	useInternalTransport(t, evmTestTransport(func(req *http.Request) (*http.Response, error) {
		calls++
		if req.URL.Host != "eth.blockscout.com" || req.URL.Path != "/api/v2/addresses/"+internalPayee+"/internal-transactions" || req.URL.Query().Get("include_zero_value") != "false" {
			t.Fatalf("unexpected target: %s", req.URL)
		}
		next := &internalCursor{BlockNumber: "26499732", TransactionIndex: "120", Index: "14"}
		frame := payoutFrame(14)
		delegate := frame
		delegate.Type = "delegatecall"
		delegate.BlockNumber = "26499732"
		page := internalPage{Items: []internalFrame{frame, delegate}, Next: next}
		if req.URL.Query().Get("block_number") != "" {
			if req.URL.Query().Get("block_number") != "26499732" || req.URL.Query().Get("transaction_index") != "120" || req.URL.Query().Get("index") != "14" {
				t.Fatal("lost the provider cursor")
			}
			if calls == 2 {
				delegate.BlockNumber = "26499730"
				page.Items, page.Next = []internalFrame{delegate}, nil
			}
		}
		raw, _ := json.Marshal(page)
		return &http.Response{StatusCode: 200, Body: io.NopCloser(bytes.NewReader(raw))}, nil
	}))
	page, err := ReadEthereumInternalHistoryPage(context.Background(), internalPayee, "")
	cursor := page.Next
	if err != nil || page.RowsRead != 2 || page.OldestBlock != 26499732 || page.Done || len(page.Transfers) != 1 || page.Transfers[0].AmountExact != "0.0978480683757" || cursor == "" {
		t.Fatalf("first page %+v %v", page, err)
	}
	if last, err := ReadEthereumInternalHistoryPage(context.Background(), internalPayee, cursor); err != nil || last.RowsRead != 1 || last.OldestBlock != 26499730 || !last.Done || len(last.Transfers) != 0 || last.Next != "" {
		t.Fatalf("last page %+v %v", last, err)
	}
	if _, next, err := ReadEthereumInternalPage(context.Background(), internalPayee, cursor); err == nil || next != "" {
		t.Fatal("same position accepted twice")
	}
	for _, token := range []string{cursor, "https://untrusted.example/x", strings.Repeat("A", 257),
		base64.RawURLEncoding.EncodeToString([]byte("1|" + internalPool + "|-1|0|10|"))} {
		if _, _, err := ReadEthereumInternalPage(context.Background(), internalPool, token); err == nil {
			t.Fatal("malformed or cross-address cursor accepted")
		}
	}
	if calls != 3 {
		t.Fatal("malformed cursor made a request")
	}
}
