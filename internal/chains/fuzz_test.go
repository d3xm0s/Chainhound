package chains

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"sync/atomic"
	"testing"
	"time"

	"github.com/d3xm0s/chainhound/internal/netx"
)

// fuzzNet - a network where every source answers 200 with the same document
type fuzzNet struct{ body atomic.Pointer[[]byte] }

func (n *fuzzNet) RoundTrip(req *http.Request) (*http.Response, error) {
	body := *n.body.Load()
	return &http.Response{
		StatusCode: http.StatusOK, Status: "200 OK", Request: req,
		Header: http.Header{"Content-Type": []string{"application/json"}},
		Body:   io.NopCloser(bytes.NewReader(body)),
	}, nil
}

// useFuzzNet - route every outbound request of the package to the fuzzed document
func useFuzzNet(f *testing.F) *fuzzNet {
	net := &fuzzNet{}
	empty := []byte(`{}`)
	net.body.Store(&empty)
	prevClient, prevInternal := httpClient, ethereumInternalHTTP
	httpClient = &http.Client{Transport: net}
	ethereumInternalHTTP = netx.New(netx.Options{Transport: net, Retries: -1})
	ethereumInternalHTTP.SetPace("eth.blockscout.com", 0) // politeness toward a real host only slows the search down
	f.Cleanup(func() { httpClient, ethereumInternalHTTP = prevClient, prevInternal })
	return net
}

// FuzzAdapterDocuments - whatever a history source answers, an adapter returns
// transfers or a recorded failure. A document that crashes or hangs an adapter
// would take the trace, the risk walk and the watchlist down with it.
func FuzzAdapterDocuments(f *testing.F) {
	for _, doc := range []string{
		``, `null`, `[]`, `{}`, `[null]`, `{"result":null}`, `{"result":[]}`, `{"data":[]}`, `0`, `"x"`,
		// esplora-like transaction list
		`[{"txid":"aa","status":{"confirmed":true,"block_time":1700000000},"vin":[{"prevout":{"scriptpubkey_address":"bc1qm34lsc65zpw79lxes69zkqmk6ee3ewf0j77s3h","value":5}}],"vout":[{"scriptpubkey_address":"1A1zP1eP5QGefi2DMPTfTL5SLmv7DivfNa","value":4}]}]`,
		`[{"txid":"","status":null,"vin":[null],"vout":[null]}]`,
		// account style histories
		`{"result":{"transactions":[{"tx":{"TransactionType":"Payment","Account":"rEb8TK3gBgk5auZkwc6sHnwrGVJH8DuaLh","Destination":"r","Amount":"10","date":1,"hash":"H"},"meta":{"delivered_amount":{"value":"1","currency":"USD"}}}]}}`,
		`{"ok":true,"result":[{"transaction_id":{"hash":"h","lt":"1"},"utime":1,"in_msg":{"source":"","destination":"EQCD39VS5jcptHL8vMjEXrzGaRcCVYto7HUn4bpAOg8xqB2N","value":"5"},"out_msgs":[{"destination":"x","value":"1"}]}]}`,
		`{"data":[{"transaction_id":"t","token_info":{"symbol":"USDT","decimals":6,"address":"TR7NHqjeKQxGTCi8q8ZY4pL8otSzgjLj6t"},"from":"TV6MuMXfmLbBqPZvBHdwFsDnQeVfnmiuSi","to":"T","value":"1000000","block_timestamp":1700000000000}],"meta":{"fingerprint":"f"},"success":true}`,
		`{"data":[{"txID":"t","raw_data":{"contract":[{"type":"TransferContract","parameter":{"value":{"amount":1,"owner_address":"41","to_address":"41"}}}],"timestamp":1}}]}`,
		`{"jsonrpc":"2.0","id":1,"result":[{"signature":"s","blockTime":1,"err":null}]}`,
		`{"jsonrpc":"2.0","id":1,"result":{"blockTime":1,"meta":{"preBalances":[1],"postBalances":[2],"preTokenBalances":[],"postTokenBalances":[{"accountIndex":9,"mint":"m","owner":"o","uiTokenAmount":{"amount":"1","decimals":0}}]},"transaction":{"message":{"accountKeys":[{"pubkey":"9WzDXwBbmkg8ZTbNMqUxvQRAyrZzDsGYdLVL9zYtAWWM"}]}}}}`,
		// explorer and index pages of the EVM readers
		`{"status":"1","message":"OK","result":[{"blockNumber":"1","timeStamp":"1","hash":"0x","from":"0x","to":"0x","value":"1","tokenDecimal":"x","contractAddress":""}]}`,
		`{"items":[{"hash":"0x","from":{"hash":"0x"},"to":null,"value":"1","timestamp":"2024-01-01T00:00:00Z","total":{"decimals":null,"value":"1"},"token":null}],"next_page_params":{"block_number":1,"index":1}}`,
		`{"txs":[{"txid":"t","blockHeight":1,"vin":[{"addresses":null}],"vout":[{"addresses":[]}],"value":"1"}],"page":1,"totalPages":99999}`,
		`{"address":"x","txs":[{"hash":"h","inputs":[{"addresses":["a"],"output_value":1}],"outputs":[{"addresses":null,"value":1}],"confirmed":"2024-01-01T00:00:00Z"}],"hasMore":true}`,
	} {
		f.Add([]byte(doc))
	}

	net := useFuzzNet(f)
	subjects := []struct {
		adapter Adapter
		address string
	}{
		{&BTC{}, "bc1qm34lsc65zpw79lxes69zkqmk6ee3ewf0j77s3h"},
		{newBlockCypher("litecoin", "LTC", "ltc"), "LgNzSZu4SUBaXaZvx3k8as6WFzwAr7aLeA"},
		{newDogecoin(), "DH5yaieqoZN36fDVciNyRueRGvGLR3mr7L"},
		{newHaskoinBCH(), "bitcoincash:qp3wjpa3tjlj042z2wv7hahsldgwhwy0rq9sywjpyy"},
		{&XRP{}, "rEb8TK3gBgk5auZkwc6sHnwrGVJH8DuaLh"},
		{&TON{}, "EQCD39VS5jcptHL8vMjEXrzGaRcCVYto7HUn4bpAOg8xqB2N"},
		{&Tron{}, "TV6MuMXfmLbBqPZvBHdwFsDnQeVfnmiuSi"},
		{&Solana{endpoint: "https://solana.test"}, "9WzDXwBbmkg8ZTbNMqUxvQRAyrZzDsGYdLVL9zYtAWWM"},
	}
	f.Fuzz(func(t *testing.T, body []byte) {
		net.body.Store(&body)
		for _, s := range subjects {
			_, _ = ReadTransfers(s.adapter, s.address, 10)
			_, _ = s.adapter.Info(s.address)
		}
	})
}

// FuzzEVMDocuments - the same promise for the EVM readers, which stitch one
// history together from explorers, index services and RPC nodes
func FuzzEVMDocuments(f *testing.F) {
	for _, doc := range []string{
		``, `null`, `[]`, `{}`, `{"result":null}`, `{"status":"1","message":"OK","result":[]}`, `{"status":"0","message":"No transactions found","result":[]}`,
		`{"status":"1","message":"OK","result":"19000000"}`, `{"status":"1","message":"OK","result":{"blockNumber":"19000000","timeStamp":"1700000000"}}`,
		`{"status":"1","message":"OK","result":[{"blockNumber":"19000000","blockHash":"0x` + hash64 + `","timeStamp":"1700000000","hash":"0x` + hash64 + `","transactionIndex":"1","from":"0x28c6c06298d514db089934071355e5743bf21d60","to":"0x00000000000000000000000000000000000000aa","value":"1000","isError":"0","txreceipt_status":"1","contractAddress":"","tokenDecimal":"6","tokenSymbol":"USDT"}]}`,
		`{"jsonrpc":"2.0","id":1,"result":"0x121eac0"}`, `{"jsonrpc":"2.0","id":1,"result":{"number":"0x121eac0","hash":"0x` + hash64 + `","timestamp":"0x6553f100","transactions":[]}}`,
		`[{"jsonrpc":"2.0","id":1,"result":"0x1"},{"jsonrpc":"2.0","id":2,"error":{"code":-32000,"message":"x"}}]`,
		`{"items":[{"hash":"0x` + hash64 + `","block_number":19000000,"timestamp":"2024-01-01T00:00:00.000000Z","from":{"hash":"0x28c6c06298d514db089934071355e5743bf21d60"},"to":{"hash":"0x00000000000000000000000000000000000000aa"},"value":"1","result":"success","total":{"decimals":"6","value":"5"},"token":{"address_hash":"0xdac17f958d2ee523a2206206994597c13d831ec7","symbol":"USDT","decimals":"6","type":"ERC-20"},"log_index":3}],"next_page_params":null}`,
		`{"coin_balance":"1","hash":"0x28c6c06298d514db089934071355e5743bf21d60","is_contract":false}`, `{"transactions_count":"7","token_transfers_count":"x"}`,
		`{"data":{"address":{"balances":null,"events":{"ethereum-main":[{"transaction":"0x","block":1,"effect":"-1","time":"2024-01-01T00:00:00Z"}]}}},"context":{"code":200}}`,
	} {
		f.Add([]byte(doc))
	}
	net := useFuzzNet(f)
	const address = "0x28c6c06298d514db089934071355e5743bf21d60"
	const usdt = "0xdac17f958d2ee523a2206206994597c13d831ec7"
	var readers []Adapter
	for _, network := range []string{"ethereum", "base", "bsc"} {
		readers = append(readers, AdapterFor(network))
	}
	f.Fuzz(func(t *testing.T, body []byte) {
		net.body.Store(&body)
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		for _, reader := range readers {
			_, _ = ReadTransfers(reader, address, 5)
			_, _ = reader.Info(address)
			if scoped, ok := reader.(*EVM); ok {
				_, _ = scoped.IncomingTransfers(ctx, address, "native", 1_700_000_000, 5)
				_, _ = scoped.IncomingTransfers(ctx, address, usdt, 1_700_000_000, 5)
			}
		}
	})
}

const hash64 = "3ea0b30f7a0f83a414596f284e6e9a1270fcbcabab1c55426934320f1ac6055e"

// FuzzAddressText - what a person pastes into the address field
func FuzzAddressText(f *testing.F) {
	for _, s := range []string{
		"", " ", "0x", "0x28C6c06298d514Db089934071355E5743bf21d60", "bc1qm34lsc65zpw79lxes69zkqmk6ee3ewf0j77s3h",
		"BC1QM34LSC65ZPW79LXES69ZKQMK6EE3EWF0J77S3H", "bitcoincash:qp3wjpa3tjlj042z2wv7hahsldgwhwy0rq9sywjpyy",
		"TV6MuMXfmLbBqPZvBHdwFsDnQeVfnmiuSi", "EQCD39VS5jcptHL8vMjEXrzGaRcCVYto7HUn4bpAOg8xqB2N", "rEb8TK3gBgk5auZkwc6sHnwrGVJH8DuaLh",
		"9WzDXwBbmkg8ZTbNMqUxvQRAyrZzDsGYdLVL9zYtAWWM", "41a614f803b6fd780986a42c78ec9c7f77e6ded13c", "../../etc/passwd", "a\x00b", "\xff\xfe",
	} {
		f.Add(s, "12345678901234567890", 6)
	}
	f.Fuzz(func(t *testing.T, text, amount string, decimals int) {
		canonical := CanonicalAddress(text)
		network := Detect(text)
		if network != "" && Detect(canonical) == "" {
			t.Errorf("%q is a %s address, its canonical form %q is not an address", text, network, canonical)
		}
		_ = AdapterFor(network)
		_ = tronAddr(text)
		_ = decimalUnits(amount, decimals%80)
		_ = sumExactDecimals(amount, text)
		_, _ = dogechainUnits(amount)
		_, _ = xrpAmount(amount)
		_, _ = xrpAmount(map[string]interface{}{"value": amount, "currency": text})
		_, _ = decodeInternalCursor(text, amount)
		_, _ = parseFirstQuantity(amount)
		_ = parseTime(amount)
	})
}
