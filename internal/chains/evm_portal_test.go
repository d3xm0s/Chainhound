package chains

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"
)

const (
	portalTestAddress  = "0x1111111111111111111111111111111111111111"
	portalTestPeer     = "0x2222222222222222222222222222222222222222"
	portalTestContract = "0x3333333333333333333333333333333333333333"
	portalTestHead     = `{"number":100,"hash":"finalized"}`
)

func TestPortalKeepsValidPrefixOfBrokenStream(t *testing.T) {
	t.Setenv("CHAINHOUND_EVM_LOOKBACK_BLOCKS", "6")
	previous := httpClient
	t.Cleanup(func() { httpClient = previous })
	httpClient = &http.Client{Transport: evmTestTransport(func(req *http.Request) (*http.Response, error) {
		body := portalTestHead
		if req.Method == http.MethodPost {
			defer req.Body.Close()
			body = fmt.Sprintf(`{"header":{"number":97},"transactions":[{"hash":"valid","from":%q,"to":%q,"value":"0x42","status":1}]}`, portalTestAddress, portalTestPeer) + "\n" + `{"header":`
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, nil
	})}
	rows, coverage := readPortalTransfers(context.Background(), portalTestAddress, evmNetwork{Name: "base", Native: "ETH"}, 5)
	if len(rows) != 1 || rows[0].TxID != "valid" || coverage.Succeeded != 1 || coverage.Failed != 1 ||
		len(coverage.Limits) != 1 || coverage.Limits[0].Unread == nil || *coverage.Limits[0].Unread != (BlockRange{From: 98, To: 100}) {
		t.Fatalf("invalid or missing coverage for incomplete stream: rows=%+v coverage=%+v", rows, coverage)
	}
}

func TestPortalHistoryPaginatesAndPreservesExactAmounts(t *testing.T) {
	t.Setenv("CHAINHOUND_EVM_LOOKBACK_BLOCKS", "6")
	var ranges [][2]int64
	var metadataCalls []string
	setPortalFixture(t, func(request *http.Request) (int, string) {
		switch request.URL.String() {
		case portalOrigin + "base-mainnet/finalized-head":
			if request.Method != http.MethodGet {
				t.Fatalf("head method = %s", request.Method)
			}
			return http.StatusOK, portalTestHead
		case portalOrigin + "base-mainnet/finalized-stream":
			ranges = append(ranges, readPortalFixtureRange(t, request))
			switch len(ranges) {
			case 1:
				return http.StatusOK, fmt.Sprintf(`{"header":{"number":97,"timestamp":1700000097},"transactions":[
					{"hash":"native","from":%q,"to":%q,"value":"0xde0b6b3a7640001","status":1,"transactionIndex":0},
					{"hash":"reverted","from":%q,"to":%q,"value":"0xde0b6b3a7640000","status":0,"transactionIndex":1}
				]}`, portalTestAddress, portalTestPeer, portalTestAddress, portalTestPeer)
			case 2:
				return http.StatusOK, fmt.Sprintf(`{"header":{"number":100,"timestamp":1700000100},"logs":[
					{"transactionHash":"token","address":%q,"data":"0x%064x","topics":[%q,%q,%q],"logIndex":3,"transactionIndex":2},
					{"transactionHash":"nft","address":%q,"data":"0x","topics":[%q,%q,%q,"0x01"],"logIndex":4,"transactionIndex":2}
				]}`, portalTestContract, int64(9007199254740993), portalTransferTopic, portalAddressTopic(portalTestPeer), portalAddressTopic(portalTestAddress),
					portalTestContract, portalTransferTopic, portalAddressTopic(portalTestPeer), portalAddressTopic(portalTestAddress))
			}
			t.Fatalf("unexpected stream request %v", ranges)
		case "https://rpc.test/":
			var input struct {
				Method string            `json:"method"`
				Params []json.RawMessage `json:"params"`
			}
			if err := json.NewDecoder(request.Body).Decode(&input); err != nil {
				t.Fatal(err)
			}
			if input.Method != "eth_call" || len(input.Params) != 2 || string(input.Params[1]) != `"0x64"` {
				t.Fatalf("expected token metadata at event block, got %+v", input)
			}
			var args struct{ To, Data string }
			if err := json.Unmarshal(input.Params[0], &args); err != nil || args.To != portalTestContract {
				t.Fatalf("invalid token metadata target: %+v, %v", args, err)
			}
			metadataCalls = append(metadataCalls, args.Data)
			var result string
			switch args.Data {
			case "0x313ce567":
				result = fmt.Sprintf("0x%064x", 6)
			case "0x95d89b41":
				result = "0x54455354" + strings.Repeat("0", 56)
			default:
				t.Fatalf("unexpected metadata selector %s", args.Data)
			}
			return http.StatusOK, fmt.Sprintf(`{"jsonrpc":"2.0","id":1,"result":%q}`, result)
		default:
			t.Fatalf("unexpected request %s", request.URL)
		}
		return 0, ""
	})

	rows, coverage := readPortalTransfers(context.Background(), portalTestAddress, evmNetwork{Name: "base", Native: "ETH", RPC: "https://rpc.test/"}, 3)
	if want := [][2]int64{{95, 100}, {98, 100}}; !reflect.DeepEqual(ranges, want) {
		t.Fatalf("stream ranges = %v, want %v", ranges, want)
	}
	if want := []string{"0x313ce567", "0x95d89b41"}; !reflect.DeepEqual(metadataCalls, want) {
		t.Fatalf("metadata selectors = %v, want %v", metadataCalls, want)
	}
	if coverage.Succeeded != 2 || coverage.Failed != 0 || len(coverage.Limits) != 1 ||
		coverage.Limits[0].Chain != "base" || !strings.Contains(coverage.Limits[0].Detail, "95-100") {
		t.Fatalf("unexpected lookback coverage: %+v", coverage)
	}
	if len(rows) != 2 {
		t.Fatalf("transfers = %+v, want successful native and ERC-20 rows", rows)
	}
	if token := rows[0]; token.TxID != "token" || token.EventID != "log:3" || token.Timestamp != 1700000100 ||
		token.Asset != "TEST" || token.AssetID != portalTestContract || token.From != portalTestPeer ||
		token.To != portalTestAddress || token.AmountExact != "9007199254.740993" {
		t.Fatalf("unexpected exact ERC-20 row: %+v", token)
	}
	if native := rows[1]; native.TxID != "native" || native.EventID != "native" || native.Timestamp != 1700000097 ||
		native.Asset != "ETH" || native.AmountExact != "1.000000000000000001" {
		t.Fatalf("unexpected exact native row: %+v", native)
	}
}

func TestPortalHistoryReportsPartialCoverage(t *testing.T) {
	for _, test := range []struct {
		name   string
		status int
		error  string
	}{
		{name: "failed page", status: http.StatusBadGateway, error: "HTTP 502"},
		{name: "empty page", status: http.StatusOK, error: "no progress at block 41"},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Setenv("CHAINHOUND_EVM_LOOKBACK_BLOCKS", "60")
			var ranges [][2]int64
			setPortalFixture(t, func(request *http.Request) (int, string) {
				switch request.URL.String() {
				case portalOrigin + "polygon-mainnet/finalized-head":
					return http.StatusOK, portalTestHead
				case portalOrigin + "polygon-mainnet/finalized-stream":
					ranges = append(ranges, readPortalFixtureRange(t, request))
					if len(ranges) == 1 {
						return http.StatusOK, fmt.Sprintf(`{"header":{"number":100,"timestamp":1700000100},"transactions":[
							{"hash":"matched","from":%q,"to":%q,"value":"0x1","status":1,"transactionIndex":0}
						]}`, portalTestAddress, portalTestPeer)
					}
					if len(ranges) == 2 {
						return test.status, ""
					}
				}
				t.Fatalf("unexpected request %s", request.URL)
				return 0, ""
			})
			rows, coverage := readPortalTransfers(context.Background(), portalTestAddress, evmNetwork{Name: "polygon", Native: "POL"}, 2)
			if want := [][2]int64{{53, 100}, {41, 52}}; !reflect.DeepEqual(ranges, want) {
				t.Fatalf("stream ranges = %v, want %v", ranges, want)
			}
			if len(rows) != 1 || rows[0].TxID != "matched" || rows[0].AmountExact != "0.000000000000000001" {
				t.Fatalf("expected row from the completed window, got %+v", rows)
			}
			if coverage.Attempted != 2 || coverage.Succeeded != 1 || coverage.Failed != 1 || len(coverage.Failures) != 1 ||
				!strings.Contains(coverage.Failures[0].Error, test.error) {
				t.Fatalf("unexpected provider coverage: %+v", coverage)
			}
		})
	}
}

func TestPortalHistoryKeepsCompletedPagesInAnIncompleteWindow(t *testing.T) {
	t.Setenv("CHAINHOUND_EVM_LOOKBACK_BLOCKS", "60")
	var ranges [][2]int64
	setPortalFixture(t, func(request *http.Request) (int, string) {
		switch request.URL.String() {
		case portalOrigin + "base-mainnet/finalized-head":
			return http.StatusOK, portalTestHead
		case portalOrigin + "base-mainnet/finalized-stream":
			ranges = append(ranges, readPortalFixtureRange(t, request))
			switch len(ranges) {
			case 1:
				return http.StatusOK, fmt.Sprintf(`{"header":{"number":100,"timestamp":1700000100},"transactions":[
					{"hash":"newest-observed","from":%q,"to":%q,"value":"0x1","status":1,"transactionIndex":0}
				]}`, portalTestAddress, portalTestPeer)
			case 2:
				return http.StatusOK, fmt.Sprintf(`{"header":{"number":46,"timestamp":1700000046},"transactions":[
					{"hash":"earlier-in-block","from":%q,"to":%q,"value":"0x2","status":1,"transactionIndex":0},
					{"hash":"later-in-block","from":%q,"to":%q,"value":"0x3","status":1,"transactionIndex":1}
				]}`, portalTestAddress, portalTestPeer, portalTestAddress, portalTestPeer)
			case 3:
				return http.StatusBadGateway, ""
			}
		}
		t.Fatalf("unexpected request %s after stream ranges %v", request.URL, ranges)
		return 0, ""
	})
	rows, coverage := readPortalTransfers(context.Background(), portalTestAddress, evmNetwork{Name: "base", Native: "ETH"}, 3)
	if want := [][2]int64{{53, 100}, {41, 52}, {47, 52}}; !reflect.DeepEqual(ranges, want) {
		t.Fatalf("stream ranges = %v, want %v", ranges, want)
	}
	if len(rows) != 3 || rows[0].TxID != "newest-observed" || rows[1].TxID != "later-in-block" || rows[2].TxID != "earlier-in-block" {
		t.Fatalf("expected sorted rows from both fully read pages, got %+v", rows)
	}
	if coverage.Attempted != 3 || coverage.Succeeded != 2 || coverage.Failed != 1 || len(coverage.Failures) != 1 ||
		!strings.Contains(coverage.Failures[0].Error, "HTTP 502") || len(coverage.Limits) != 1 ||
		!strings.Contains(coverage.Limits[0].Detail, "partial history: finalized blocks 47-52 were not read") {
		t.Fatalf("history remained partial despite returning the requested number of rows: %+v", coverage)
	}
}

func setPortalFixture(t *testing.T, respond func(*http.Request) (int, string)) {
	t.Helper()
	previous := httpClient
	t.Cleanup(func() { httpClient = previous })
	httpClient = &http.Client{Transport: evmTestTransport(func(request *http.Request) (*http.Response, error) {
		if request.Body != nil {
			defer request.Body.Close()
		}
		status, response := respond(request)
		if response != "" && strings.HasSuffix(request.URL.Path, "/finalized-stream") {
			response = strings.ReplaceAll(response, "\n", "") + "\n"
		}
		return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(response))}, nil
	})}
}

func readPortalFixtureRange(t *testing.T, request *http.Request) [2]int64 {
	t.Helper()
	var input struct {
		Type         string
		FromBlock    int64
		ToBlock      int64
		Transactions []map[string][]string
		Logs         []map[string][]string
	}
	if request.Method != http.MethodPost {
		t.Fatalf("stream method = %s", request.Method)
	}
	if err := json.NewDecoder(request.Body).Decode(&input); err != nil {
		t.Fatal(err)
	}
	transactions := []map[string][]string{{"from": {portalTestAddress}}, {"to": {portalTestAddress}}}
	logs := []map[string][]string{
		{"topic0": {portalTransferTopic}, "topic1": {portalAddressTopic(portalTestAddress)}},
		{"topic0": {portalTransferTopic}, "topic2": {portalAddressTopic(portalTestAddress)}},
	}
	if input.Type != "evm" || !reflect.DeepEqual(input.Transactions, transactions) || !reflect.DeepEqual(input.Logs, logs) {
		t.Fatalf("unexpected SQD address selection: %+v", input)
	}
	return [2]int64{input.FromBlock, input.ToBlock}
}

func portalAddressTopic(address string) string { return "0x" + strings.Repeat("0", 24) + address[2:] }

func TestPortalRetriesBusyReadAtSameRange(t *testing.T) {
	calls := 0
	setPortalFixture(t, func(req *http.Request) (int, string) {
		body, err := io.ReadAll(req.Body)
		if err != nil || string(body) != "same query" {
			t.Fatalf("retry body changed: %q, %v", body, err)
		}
		calls++
		if calls == 1 {
			return 529, ""
		}
		return http.StatusOK, "ok"
	})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	res, err := portalRequest(ctx, "https://portal.test/finalized-stream", []byte("same query"), false, false)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if calls != 2 {
		t.Fatalf("expected two attempts, got %d", calls)
	}
}

func TestPortalNarrowsBusyRangeFromNewestBlock(t *testing.T) {
	t.Setenv("CHAINHOUND_EVM_LOOKBACK_BLOCKS", "5000")
	var windows [][2]int64
	setPortalFixture(t, func(req *http.Request) (int, string) {
		if req.Method == http.MethodGet {
			return http.StatusOK, `{"number":10000,"hash":"head"}`
		}
		window := readPortalFixtureRange(t, req)
		windows = append(windows, window)
		start, end := window[0], window[1]
		if end-start+1 > 512 {
			return 529, ""
		}
		if end == 9568 {
			return http.StatusOK, fmt.Sprintf(`{"header":{"number":%d},"transactions":[{"hash":"found","from":%q,"to":%q,"value":"0x1","status":1}]}`, end, portalTestPeer, portalTestAddress)
		}
		return http.StatusOK, fmt.Sprintf(`{"header":{"number":%d}}`, end)
	})
	rows, coverage := readPortalTransfers(context.Background(), portalTestAddress, evmNetwork{Name: "base", Native: "ETH"}, 1)
	if len(rows) != 1 || rows[0].TxID != "found" || coverage.Failed != 0 || len(coverage.Limits) != 0 {
		t.Fatalf("rows=%v coverage=%v ranges=%v", rows, coverage, windows)
	}
	if got := windows[len(windows)-1]; got != [2]int64{9057, 9568} {
		t.Fatalf("narrowed range = %v, want 9057-9568", got)
	}
}

func TestPortalNarrowsRemainingPageAfterPartialProgress(t *testing.T) {
	t.Setenv("CHAINHOUND_EVM_LOOKBACK_BLOCKS", "5000")
	var resumed [][2]int64
	setPortalFixture(t, func(req *http.Request) (int, string) {
		if req.Method == http.MethodGet {
			return http.StatusOK, `{"number":10000,"hash":"head"}`
		}
		window := readPortalFixtureRange(t, req)
		switch window {
		case [2]int64{9953, 10000}, [2]int64{9569, 9952}:
			return http.StatusOK, fmt.Sprintf(`{"header":{"number":%d}}`, window[1])
		case [2]int64{6497, 9568}:
			return http.StatusOK, fmt.Sprintf(`{"header":{"number":6599},"transactions":[{"hash":"kept-prefix","from":%q,"to":%q,"value":"0x1","status":1}]}`, portalTestPeer, portalTestAddress)
		case [2]int64{6600, 9568}:
			return 529, ""
		}
		resumed = append(resumed, window)
		if window[1] == 9568 {
			return http.StatusOK, fmt.Sprintf(`{"header":{"number":9568},"transactions":[{"hash":"tail","from":%q,"to":%q,"value":"0x2","status":1}]}`, portalTestPeer, portalTestAddress)
		}
		return http.StatusOK, fmt.Sprintf(`{"header":{"number":%d}}`, window[1])
	})
	rows, coverage := readPortalTransfers(context.Background(), portalTestAddress, evmNetwork{Name: "polygon", Native: "POL"}, 2)
	next := int64(6600)
	for _, span := range resumed {
		if span[0] != next || span[1] < span[0] || span[1]-span[0]+1 > 512 {
			t.Fatalf("overlap, gap or unsplit retry in %v, wanted next block %d", resumed, next)
		}
		next = span[1] + 1
	}
	if next != 9569 || len(rows) != 2 || rows[0].TxID != "tail" || rows[1].TxID != "kept-prefix" ||
		coverage.Failed != 0 || len(coverage.Limits) != 0 {
		t.Fatalf("resumed history = %v, coverage %+v, ranges %v", rows, coverage, resumed)
	}
}

func TestEVMUsesRPCOnlyForUnfinishedPortalRange(t *testing.T) {
	for _, partial := range []bool{false, true} {
		t.Run(fmt.Sprintf("partial=%t", partial), func(t *testing.T) {
			t.Setenv("CHAINHOUND_EVM_LOOKBACK_BLOCKS", "6")
			var rpcBlocks []string
			var logCalls int
			setPortalFixture(t, func(req *http.Request) (int, string) {
				switch req.URL.Host {
				case "portal.sqd.dev":
					if req.Method == http.MethodGet {
						return http.StatusOK, portalTestHead
					}
					window := readPortalFixtureRange(t, req)
					switch window {
					case [2]int64{95, 100}:
						return http.StatusOK, fmt.Sprintf(`{"header":{"number":98,"timestamp":98},"transactions":[{"hash":"prefix","from":%q,"to":%q,"value":"0x1","status":1}]}`, portalTestPeer, portalTestAddress)
					case [2]int64{99, 100}:
						if partial {
							return http.StatusBadGateway, ""
						}
						return http.StatusOK, `{"header":{"number":100}}`
					}
				case "rpc.test":
					if !partial {
						t.Errorf("unexpected RPC read after complete history")
						return http.StatusBadRequest, ""
					}
					var call struct {
						Method string
						Params []json.RawMessage
					}
					if err := json.NewDecoder(req.Body).Decode(&call); err != nil {
						t.Error(err)
						return http.StatusBadRequest, ""
					}
					var result any
					switch call.Method {
					case "eth_chainId":
						result = "0x89"
					case "eth_blockNumber":
						result = "0x100"
					case "eth_getBlockByNumber":
						tag := strings.Trim(string(call.Params[0]), "\"")
						rpcBlocks = append(rpcBlocks, tag)
						block := evmRPCBlock{Number: tag, Hash: "block" + tag, Timestamp: "0x64", Transactions: []evmRPCTransaction{}}
						if tag == "0x64" {
							block.Transactions = append(block.Transactions, evmRPCTransaction{Hash: "recovered", From: portalTestAddress, To: portalTestPeer, Value: "0x2"})
						}
						result = block
					case "eth_getTransactionReceipt":
						result = evmRPCReceipt{Hash: "recovered", BlockHash: "block0x64", Status: "0x1"}
					case "eth_getLogs":
						var filter struct{ FromBlock, ToBlock string }
						if err := json.Unmarshal(call.Params[0], &filter); err != nil || filter.FromBlock != "0x63" || filter.ToBlock != "0x64" {
							t.Errorf("log filter outside failed interval: %+v, %v", filter, err)
						}
						logCalls++
						result = []evmRPCLog{}
					default:
						t.Errorf("unexpected RPC method %s", call.Method)
						return http.StatusBadRequest, ""
					}
					encoded, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "result": result})
					if err != nil {
						t.Error(err)
						return http.StatusBadRequest, ""
					}
					return http.StatusOK, string(encoded)
				}
				t.Errorf("unexpected request %s", req.URL)
				return http.StatusBadRequest, ""
			})
			network := evmNetwork{Name: "polygon", Native: "POL", ChainID: 137, Portal: true, RPC: "https://rpc.test/", RPCTokenContracts: []string{portalTestContract}}
			rows, coverage := ReadTransfers(&EVM{Networks: []evmNetwork{network}}, portalTestAddress, 3)
			if !partial {
				if len(rows) != 1 || rows[0].TxID != "prefix" || len(rpcBlocks) != 0 || coverage.Failed != 0 || len(coverage.Sources) != 1 {
					t.Fatalf("unexpected reserve after complete SQD sample: rows %v coverage %+v", rows, coverage)
				}
				return
			}
			if !reflect.DeepEqual(rpcBlocks, []string{"0x63", "0x64"}) || logCalls != 2 || len(rows) != 2 ||
				rows[0].TxID != "recovered" || rows[0].AmountExact != "0.000000000000000002" || rows[1].TxID != "prefix" {
				t.Fatalf("missing or overlapping recovery: rows %v, blocks %v, log calls %d", rows, rpcBlocks, logCalls)
			}
			if coverage.Failed != 1 || len(coverage.Failures) != 1 || coverage.Failures[0].Source != "SQD" || len(coverage.Limits) == 0 ||
				coverage.Limits[0].Unread == nil || *coverage.Limits[0].Unread != (BlockRange{From: 99, To: 100}) {
				t.Fatalf("original SQD failure or bounds lost: %+v", coverage)
			}
			for _, source := range coverage.Sources {
				if source.Provider == "rpc.test" && source.FallbackFor == "SQD" && source.Succeeded == 2 {
					return
				}
			}
			t.Fatalf("missing RPC attribution: %+v", coverage.Sources)
		})
	}
}

func TestPortalRefusesInventedCounterparty(t *testing.T) {
	success := 1
	block := portalBlock{
		Transactions: []portalTransaction{{Hash: "tx", From: "invalid", To: portalTestAddress, Value: "0x1", Status: &success}},
		Logs: []portalLog{{TransactionHash: "log", Address: portalTestContract, Data: fmt.Sprintf("0x%064x", 1),
			Topics: []string{portalTransferTopic, "0x11" + strings.Repeat("0", 22) + portalTestPeer[2:], portalAddressTopic(portalTestAddress)}}},
	}
	if rows := block.events(portalTestAddress, evmNetwork{Name: "base", Native: "ETH"}); len(rows) != 0 {
		t.Fatalf("accepted invalid transfer parties: %+v", rows)
	}
}
