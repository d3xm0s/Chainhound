package chains

import (
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

type evmTestTransport func(*http.Request) (*http.Response, error)

func (fn evmTestTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	return fn(req)
}

func TestEthereumHistoryRecoversOnlyMissingFeedsWithBoundedRoutescanReads(t *testing.T) {
	const addr = "0x1111111111111111111111111111111111111111"
	const peer = "0x2222222222222222222222222222222222222222"
	const contract = "0x3333333333333333333333333333333333333333"
	const timestamp = "2026-11-26T00:00:00Z"
	const nativeStatus = `"isError":"0","txreceipt_status":"1"`
	native := fmt.Sprintf(`{"status":"1","message":"OK","result":[{"hash":"fallback-native","from":%q,"to":%q,"value":"100000000000000001","timeStamp":"1795651200",%s}]}`, addr, peer, nativeStatus)
	token := fmt.Sprintf(`{"items":[{"chainId":"1","txHash":"fallback-token","logIndex":0,"from":%q,"to":%q,"amount":"5","timestamp":%q,"tokenAddress":%q,"tokenSymbol":"TOK","tokenDecimals":0}]}`, peer, addr, timestamp, contract)

	for _, both := range []bool{false, true} {
		t.Run(fmt.Sprintf("both primary feeds fail %v", both), func(t *testing.T) {
			calls := map[string]int{}
			original := httpClient
			t.Cleanup(func() { httpClient = original })
			httpClient = &http.Client{Transport: evmTestTransport(func(req *http.Request) (*http.Response, error) {
				if req.URL.Host == "eth.test" && strings.HasSuffix(req.URL.Path, "/internal-transactions") {
					return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`{"items":[]}`))}, nil
				}
				deadline, ok := req.Context().Deadline()
				if !ok || time.Until(deadline) <= 0 || time.Until(deadline) > 8*time.Second {
					return nil, fmt.Errorf("missing bounded request context")
				}
				code, body := http.StatusOK, "{}"
				switch {
				case req.URL.Host == "eth.test" && strings.HasSuffix(req.URL.Path, "/transactions"):
					calls["primary native"]++
					code = http.StatusInternalServerError
				case req.URL.Host == "eth.test" && strings.HasSuffix(req.URL.Path, "/token-transfers"):
					calls["primary token"]++
					if both {
						code = http.StatusBadGateway
					} else {
						body = `{"items":[]}`
					}
				case req.URL.Host == "api.routescan.io" && req.URL.Query().Get("action") == "txlist":
					calls["fallback native"]++
					body = native
				case req.URL.Host == "api.routescan.io" && strings.HasSuffix(req.URL.Path, "/erc20-transfers"):
					calls["fallback token"]++
					body = token
				default:
					return nil, fmt.Errorf("unexpected history request %s", req.URL)
				}
				return &http.Response{StatusCode: code, Body: io.NopCloser(strings.NewReader(body))}, nil
			})}

			useInternalTransport(t, httpClient.Transport)
			evm := &EVM{Networks: []evmNetwork{{Name: "ethereum", Host: "https://eth.test", Native: "ETH", ChainID: 1, RoutescanFallback: true}}}
			transfers, coverage := ReadTransfers(evm, addr, 10)
			n := 1
			if both {
				n = 2
			}
			if len(transfers) != n || coverage.Failed != n || coverage.Succeeded != 3 ||
				calls["primary native"] != 1 || calls["primary token"] != 1 ||
				calls["fallback native"] != 1 || calls["fallback token"] != n-1 {
				t.Fatalf("unexpected fallback result %+v, coverage %+v, calls %+v", transfers, coverage, calls)
			}
			if got := transfers[0]; got.TxID != "fallback-native" || got.AmountExact != "0.100000000000000001" || got.EventID != "native" {
				t.Fatalf("native transfer not recovered: %+v", got)
			}
			if both {
				if got := transfers[1]; got.TxID != "fallback-token" || got.AmountExact != "5" || got.EventID != "log:0" || got.AssetID != contract {
					t.Fatalf("token event not recovered: %+v", got)
				}
			}
		})
	}
}

func TestEVMReadsReportPartialCoverageAndZeroDecimalEvents(t *testing.T) {
	const addr = "0x1111111111111111111111111111111111111111"
	const peer = "0x2222222222222222222222222222222222222222"
	const contract = "0x3333333333333333333333333333333333333333"
	native := fmt.Sprintf(`{"items":[{"hash":"native","status":"ok","from":{"hash":%q},"to":{"hash":%q},"value":"1000000000000000000"},
		{"hash":"failed","status":"error","from":{"hash":%q},"to":{"hash":%q},"value":"1000000000000000000"}]}`, addr, peer, addr, peer)
	tokens := fmt.Sprintf(`{"items":[{"transaction_hash":"token","from":{"hash":%q},"to":{"hash":%q},"total":{"value":"12","decimals":"0"},
		"token":{"symbol":"ETH","type":"ERC-20","address_hash":%q,"decimals":"0"},"log_index":0}]}`, addr, peer, contract)

	original := httpClient
	t.Cleanup(func() { httpClient = original })
	httpClient = &http.Client{Transport: evmTestTransport(func(req *http.Request) (*http.Response, error) {
		code, body := http.StatusOK, `{"items":[]}`
		switch {
		case req.URL.Host == "base.test":
			code, body = http.StatusServiceUnavailable, "{}"
		case strings.HasSuffix(req.URL.Path, "/transactions"):
			body = native
		case strings.HasSuffix(req.URL.Path, "/token-transfers") && req.URL.Query().Get("type") == "ERC-20":
			body = tokens
		}
		return &http.Response{StatusCode: code, Body: io.NopCloser(strings.NewReader(body))}, nil
	})}
	useInternalTransport(t, httpClient.Transport)
	evm := &EVM{Networks: []evmNetwork{
		{Name: "ethereum", Host: "https://eth.test", Native: "ETH"},
		{Name: "base", Host: "https://base.test", Native: "ETH"},
	}}
	transfers, coverage := ReadTransfers(evm, addr, 25)
	if coverage.Attempted != 5 || coverage.Succeeded != 3 || coverage.Failed != 2 || len(coverage.Failures) != 2 {
		t.Fatalf("unexpected coverage: %+v", coverage)
	}
	if len(transfers) != 2 || transfers[0].Amount != 1 || transfers[0].AssetID != "native" ||
		transfers[1].Amount != 12 || transfers[1].AssetID != contract || transfers[1].EventID != "log:0" {
		t.Fatalf("unexpected transfers: %+v", transfers)
	}
	if _, err := (&EVM{Networks: evm.Networks[1:]}).Transfers(addr, 25); err == nil {
		t.Fatal("all unavailable providers must return an error")
	}
}
