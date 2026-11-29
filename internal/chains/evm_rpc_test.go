package chains

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"testing"
)

func TestRPCRecoveryStaysInsideMissingInterval(t *testing.T) {
	const addr = "0x1111111111111111111111111111111111111111"
	network := evmNetwork{Name: "base", ChainID: 8453, Native: "ETH", RPC: "https://rpc.test",
		RPCTokenContracts: []string{"0x3333333333333333333333333333333333333333"}}
	for _, tc := range []struct {
		name             string
		lo, hi           uint64
		nativeFrom, last uint64
		tokensFrom       uint64
	}{
		{"short historical gap", 12, 13, 12, 13, 12},
		{"wide historical gap", 100, 300, 293, 300, 173},
		{"partly ahead of RPC", 995, 1005, 995, 999, 995},
		{"entirely ahead", 1001, 1005, 0, 0, 0},
		{"inverted", 300, 100, 0, 0, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			previous := httpClient
			t.Cleanup(func() { httpClient = previous })
			var blocks []uint64
			logQueries := 0
			httpClient = &http.Client{Transport: evmTestTransport(func(req *http.Request) (*http.Response, error) {
				var call struct {
					Method string
					Params []json.RawMessage
				}
				if err := json.NewDecoder(req.Body).Decode(&call); err != nil {
					return nil, err
				}
				var result any
				switch call.Method {
				case "eth_chainId":
					result = "0x2105"
				case "eth_blockNumber":
					result = "0x3e8" // 1000
				case "eth_getBlockByNumber":
					var tag string
					if err := json.Unmarshal(call.Params[0], &tag); err != nil {
						return nil, err
					}
					height, err := strconv.ParseUint(tag, 0, 64)
					if err != nil {
						return nil, err
					}
					blocks = append(blocks, height)
					result = evmRPCBlock{Number: tag, Hash: tag, Timestamp: "0x1", Transactions: []evmRPCTransaction{}}
				case "eth_getLogs":
					var filter struct{ FromBlock, ToBlock string }
					if err := json.Unmarshal(call.Params[0], &filter); err != nil {
						return nil, err
					}
					if filter.FromBlock != fmt.Sprintf("0x%x", tc.tokensFrom) || filter.ToBlock != fmt.Sprintf("0x%x", tc.last) {
						t.Fatalf("log query outside the expected interval: %+v", filter)
					}
					logQueries++
					result = []evmRPCLog{}
				default:
					return nil, fmt.Errorf("unexpected RPC: %s", call.Method)
				}
				body, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "result": result})
				return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(string(body)))}, err
			})}
			_, coverage := readRPCTransferRange(context.Background(), addr, network, 25, tc.lo, tc.hi)
			if tc.last == 0 {
				if coverage.Failed != 1 || coverage.Succeeded != 0 || len(blocks) != 0 || logQueries != 0 {
					t.Fatalf("unavailable window produced a sample: %+v, blocks %v, logs %d", coverage, blocks, logQueries)
				}
				return
			}
			var wantBlocks []uint64
			for i := tc.nativeFrom; i <= tc.last; i++ {
				wantBlocks = append(wantBlocks, i)
			}
			if !slices.Equal(wantBlocks, blocks) || logQueries != 2 || coverage.Succeeded != 2 || coverage.Failed != 0 {
				t.Fatalf("unexpected sample: blocks %v, logs %d, coverage %+v", blocks, logQueries, coverage)
			}
			if tc.hi > tc.last && !strings.Contains(coverage.Limits[0].Detail, "1000-1005") {
				t.Fatalf("gap beyond RPC head was not disclosed: %+v", coverage.Limits)
			}
		})
	}
}

func TestRPCFallbackBoundsAndConfirmsNativeAndTokenTransfers(t *testing.T) {
	const (
		addr     = "0x1111111111111111111111111111111111111111"
		peer     = "0x2222222222222222222222222222222222222222"
		contract = "0x3333333333333333333333333333333333333333"
	)
	log := evmRPCLog{
		Address: contract,
		Topics:  []string{evmTransferTopic, "0x" + strings.Repeat("0", 24) + addr[2:], "0x" + strings.Repeat("0", 24) + peer[2:]},
		Data:    fmt.Sprintf("0x%064x", 123000000), BlockNumber: "0x1",
		BlockHash: "block1", TxHash: "token", LogIndex: "0x3",
	}
	primaryMetaPruned := false
	original := httpClient
	t.Cleanup(func() { httpClient = original })
	httpClient = &http.Client{Transport: evmTestTransport(func(req *http.Request) (*http.Response, error) {
		var request struct {
			Method string            `json:"method"`
			Params []json.RawMessage `json:"params"`
		}
		if err := json.NewDecoder(req.Body).Decode(&request); err != nil {
			return nil, err
		}
		var result any
		switch request.Method {
		case "eth_chainId":
			result = "0x89"
		case "eth_blockNumber":
			result = "0x2"
		case "eth_getBalance":
			result = "0xde0b6b3a7640000"
		case "eth_getBlockByNumber":
			bn := strings.Trim(string(request.Params[0]), "\"")
			block := evmRPCBlock{Hash: "block" + bn[2:], Number: bn, Timestamp: "0x100", Transactions: []evmRPCTransaction{}}
			if bn == "0x1" {
				block.Transactions = []evmRPCTransaction{
					{Hash: "native", From: addr, To: peer, Value: "0xde0b6b3a7640000"},
					{Hash: "failed", From: addr, To: peer, Value: "0xde0b6b3a7640000"},
				}
			}
			result = block
		case "eth_getLogs":
			var filter struct {
				Address []string `json:"address"`
				ToBlock string   `json:"toBlock"`
			}
			if err := json.Unmarshal(request.Params[0], &filter); err != nil {
				return nil, err
			}
			if len(filter.Address) != 1 || filter.Address[0] != contract || filter.ToBlock != "0x1" {
				return nil, fmt.Errorf("unexpected fallback filter %+v", filter)
			}
			result = []evmRPCLog{log, {Address: contract, Topics: append(log.Topics, "0x00")}}
		case "eth_getTransactionReceipt":
			txHash := strings.Trim(string(request.Params[0]), "\"")
			receipt := evmRPCReceipt{Hash: txHash, BlockHash: "block1", Status: "0x1"}
			switch txHash {
			case "token":
				receipt.Logs = []evmRPCLog{log}
			case "failed":
				receipt.Status = "0x0"
			}
			result = receipt
		case "eth_call":
			if string(request.Params[1]) != `"0x1"` {
				return nil, fmt.Errorf("expected metadata at block of log")
			}
			if primaryMetaPruned && req.URL.Host == "rpc.test" {
				return &http.Response{StatusCode: http.StatusForbidden, Body: io.NopCloser(strings.NewReader("historical state unavailable"))}, nil
			}
			if strings.Contains(string(request.Params[0]), "0x313ce567") {
				result = fmt.Sprintf("0x%064x", 6)
			} else {
				var symbol [32]byte
				copy(symbol[:], "TEST")
				result = fmt.Sprintf("0x%x", symbol)
			}
		default:
			return nil, fmt.Errorf("unexpected RPC request %s", request.Method)
		}
		response, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "result": result})
		if err != nil {
			return nil, err
		}
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(string(response)))}, nil
	})}
	network := evmNetwork{
		Name: "polygon", Native: "POL", ChainID: 137, RPC: "https://rpc.test",
		RPCTokenContracts: []string{contract},
	}

	rows, coverage := readRPCTransfers(context.Background(), addr, network, 20, true, true)
	if coverage.Succeeded != 3 || coverage.Failed != 0 || len(coverage.Limits) != 2 {
		t.Fatalf("unexpected coverage: %+v", coverage)
	}
	if len(rows) != 2 || rows[0].TxID != "native" || rows[0].Amount != 1 || rows[0].Asset != "POL" ||
		rows[1].TxID != "token" || rows[1].Amount != 123 || rows[1].AssetID != contract ||
		rows[1].Asset != "TEST" || rows[1].EventID != "log:3" || rows[1].From != addr || rows[1].To != peer {
		t.Fatalf("unexpected confirmed rows: %+v", rows)
	}
	balance, err := rpcNativeBalance(context.Background(), network, addr)
	if err != nil || balance != 1 {
		t.Fatalf("RPC balance = %f, %v", balance, err)
	}
	primaryMetaPruned = true
	rows, coverage = readRPCTransferRange(context.Background(), addr, network, 20, 1, 1)
	if len(rows) != 1 || rows[0].TxID != "native" || coverage.Failed == 0 {
		t.Fatalf("token with unverified historical decimals must be excluded: %+v, %+v", rows, coverage)
	}
	network.ArchiveRPC = "https://archive.test"
	rows, coverage = readRPCTransferRange(context.Background(), addr, network, 20, 1, 1)
	if len(rows) != 2 || rows[1].TxID != "token" || rows[1].AmountExact != "123" || rows[1].Asset != "TEST" ||
		coverage.Succeeded != 3 || coverage.Failed != 1 {
		t.Fatalf("archive should recover token metadata for the exact historical block: %+v, %+v", rows, coverage)
	}
	network.ChainID = 56
	rows, coverage = readRPCTransfers(context.Background(), addr, network, 20, true, true)
	if len(rows) != 0 || coverage.Succeeded != 0 || coverage.Failed != 1 {
		t.Fatalf("wrong chain must fail closed, got %+v, %+v", rows, coverage)
	}
}

func TestIndexedTokenMetadataUsesVerifiedArchiveAtTheEventBlock(t *testing.T) {
	const (
		contract = "0x3333333333333333333333333333333333333333"
		blockTag = "0x180f75e8"
		primary  = "https://primary.test/rpc"
		archive  = "https://archive.test/rpc"
	)
	for _, test := range []struct {
		name    string
		chainID string
		wantErr bool
	}{
		{name: "archive fallback", chainID: "0xa4b1"},
		{name: "wrong archive chain", chainID: "0x1", wantErr: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			previous := httpClient
			t.Cleanup(func() { httpClient = previous })
			var calls []string
			httpClient = &http.Client{Transport: evmTestTransport(func(request *http.Request) (*http.Response, error) {
				defer request.Body.Close()
				var rpc struct {
					Method string            `json:"method"`
					Params []json.RawMessage `json:"params"`
				}
				if err := json.NewDecoder(request.Body).Decode(&rpc); err != nil {
					t.Fatal(err)
				}
				calls = append(calls, request.URL.Host+"/"+rpc.Method)
				var body string
				if rpc.Method == "eth_chainId" && request.URL.String() == archive {
					body = fmt.Sprintf(`{"jsonrpc":"2.0","id":1,"result":%q}`, test.chainID)
				} else {
					if rpc.Method != "eth_call" || len(rpc.Params) != 2 || string(rpc.Params[1]) != fmt.Sprintf("%q", blockTag) {
						t.Fatalf("expected metadata at the event block, got %+v", rpc)
					}
					var query struct{ To, Data string }
					if err := json.Unmarshal(rpc.Params[0], &query); err != nil || query.To != contract {
						t.Fatalf("expected the original contract, got %+v, %v", query, err)
					}
					switch {
					case request.URL.String() == primary && query.Data == "0x313ce567":
						body = `{"jsonrpc":"2.0","id":1,"error":{"code":-32000,"message":"missing trie node"}}`
					case request.URL.String() == archive && query.Data == "0x313ce567":
						body = fmt.Sprintf(`{"jsonrpc":"2.0","id":1,"result":"0x%064x"}`, 6)
					case request.URL.String() == archive && query.Data == "0x95d89b41":
						body = `{"jsonrpc":"2.0","id":1,"result":"0x55534443` + strings.Repeat("0", 56) + `"}`
					default:
						t.Fatalf("unexpected metadata request %s %+v", request.URL, query)
					}
				}
				return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body))}, nil
			})}
			rpc := &evmRPC{ctx: context.Background(), endpoint: primary}
			network := evmNetwork{Name: "arbitrum", ChainID: 42161, RPC: primary, ArchiveRPC: archive}
			symbol, decimals, err := rpc.indexedTokenMetadata(network, "", contract, blockTag, &Coverage{})
			wantCalls := "primary.test/eth_call,archive.test/eth_chainId"
			if test.wantErr {
				if err == nil {
					t.Fatalf("accepted archive with the wrong chain, got %q, %d", symbol, decimals)
				}
			} else {
				wantCalls += ",archive.test/eth_call,archive.test/eth_call"
				if err != nil || symbol != "USDC" || decimals != 6 {
					t.Fatalf("archive metadata = %q, %d, %v", symbol, decimals, err)
				}
			}
			if got := strings.Join(calls, ","); got != wantCalls {
				t.Fatalf("RPC calls = %s, want %s", got, wantCalls)
			}
		})
	}
}
