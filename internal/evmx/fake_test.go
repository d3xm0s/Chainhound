package evmx

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/d3xm0s/chainhound/internal/chainreg"
)

// fakeCall - one decoded JSON-RPC request as a fake node sees it
type fakeCall struct {
	Host   string
	Method string
	Params []json.RawMessage
}

// fakeNet - in-memory replacement of the network: every host is a JSON-RPC
// node whose behaviour the test scripts through answer
type fakeNet struct {
	mu       sync.Mutex
	requests map[string]int // HTTP requests per host
	sizes    map[string][]int
	maxBatch map[string]int // hosts that refuse larger batches with HTTP 400
	status   map[string]int // hosts that answer every request with this HTTP status
	reverse  bool           // answer batches in reverse order
	answer   func(c fakeCall) (result any, rpcErr *RPCError)
}

func newFakeNet(answer func(c fakeCall) (any, *RPCError)) *fakeNet {
	return &fakeNet{
		requests: map[string]int{}, sizes: map[string][]int{},
		maxBatch: map[string]int{}, status: map[string]int{}, answer: answer,
	}
}

func (f *fakeNet) hits(host string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.requests[host]
}

func (f *fakeNet) total() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, v := range f.requests {
		n += v
	}
	return n
}

func (f *fakeNet) RoundTrip(req *http.Request) (*http.Response, error) {
	host := req.URL.Host
	body, _ := io.ReadAll(req.Body)
	f.mu.Lock()
	f.requests[host]++
	limit, forced := f.maxBatch[host], f.status[host]
	f.mu.Unlock()

	if forced != 0 {
		return httpReply(forced, []byte(`{"message":"scripted failure"}`)), nil
	}
	type wire struct {
		ID     int               `json:"id"`
		Method string            `json:"method"`
		Params []json.RawMessage `json:"params"`
	}
	var calls []wire
	single := false
	trimmed := bytes.TrimSpace(body)
	if len(trimmed) > 0 && trimmed[0] == '[' {
		if err := json.Unmarshal(trimmed, &calls); err != nil {
			return httpReply(400, []byte(`{"message":"bad json"}`)), nil
		}
	} else {
		var one wire
		if err := json.Unmarshal(trimmed, &one); err != nil {
			return httpReply(400, []byte(`{"message":"bad json"}`)), nil
		}
		calls, single = []wire{one}, true
	}
	f.mu.Lock()
	f.sizes[host] = append(f.sizes[host], len(calls))
	f.mu.Unlock()
	if limit > 0 && len(calls) > limit {
		return httpReply(400, []byte(`{"message":"Too many requests"}`)), nil
	}

	type reply struct {
		JSONRPC string    `json:"jsonrpc"`
		ID      int       `json:"id"`
		Result  any       `json:"result,omitempty"`
		Error   *RPCError `json:"error,omitempty"`
	}
	out := make([]json.RawMessage, 0, len(calls))
	for _, c := range calls {
		res, rpcErr := f.answer(fakeCall{Host: host, Method: c.Method, Params: c.Params})
		var raw []byte
		if rpcErr == nil && res == nil {
			raw = []byte(`{"jsonrpc":"2.0","id":` + itoa(c.ID) + `,"result":null}`)
		} else {
			raw, _ = json.Marshal(reply{JSONRPC: "2.0", ID: c.ID, Result: res, Error: rpcErr})
		}
		out = append(out, raw)
	}
	if single {
		return httpReply(200, out[0]), nil
	}
	if f.reverse {
		for i, j := 0, len(out)-1; i < j; i, j = i+1, j-1 {
			out[i], out[j] = out[j], out[i]
		}
	}
	joined, _ := json.Marshal(out)
	return httpReply(200, joined), nil
}

func httpReply(code int, body []byte) *http.Response {
	return &http.Response{
		StatusCode: code,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       io.NopCloser(bytes.NewReader(body)),
	}
}

func itoa(n int) string {
	b, _ := json.Marshal(n)
	return string(b)
}

// unitChain - a chain that exists only inside tests, with scripted endpoints
func unitChain(hosts ...string) chainreg.Chain {
	ch := chainreg.Chain{Key: "unit", Name: "Unit Chain", Family: chainreg.FamilyEVM, EVMID: 999999, Native: "ETH", Decimals: 18}
	for _, h := range hosts {
		ch.RPC = append(ch.RPC, "https://"+h)
	}
	return ch
}

// paramString - the i-th call parameter as a string, empty when it is not one
func paramString(c fakeCall, i int) string {
	if i >= len(c.Params) {
		return ""
	}
	var s string
	if json.Unmarshal(c.Params[i], &s) != nil {
		return ""
	}
	return s
}

// paramCall - the eth_call object of a call: target contract and calldata
func paramCall(c fakeCall) (to, data string) {
	if len(c.Params) == 0 {
		return "", ""
	}
	var obj struct {
		To   string `json:"to"`
		Data string `json:"data"`
	}
	if json.Unmarshal(c.Params[0], &obj) != nil {
		return "", ""
	}
	return obj.To, obj.Data
}

func loadFixture(t *testing.T, name string, out any) {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatalf("fixture %s: %v", name, err)
	}
	if err := json.Unmarshal(raw, out); err != nil {
		t.Fatalf("fixture %s: %v", name, err)
	}
}

// abiStringHex - ABI encoding of a dynamic string, as symbol() returns it
func abiStringHex(s string) string {
	pad := func(b []byte) []byte {
		if r := len(b) % 32; r != 0 {
			b = append(b, make([]byte, 32-r)...)
		}
		return b
	}
	word := func(n int) []byte {
		w := make([]byte, 32)
		w[28], w[29], w[30], w[31] = byte(n>>24), byte(n>>16), byte(n>>8), byte(n)
		return w
	}
	out := append(word(32), word(len(s))...)
	out = append(out, pad([]byte(s))...)
	return "0x" + hexEncode(out)
}

func uintHex(n int) string {
	w := make([]byte, 32)
	w[28], w[29], w[30], w[31] = byte(n>>24), byte(n>>16), byte(n>>8), byte(n)
	return "0x" + hexEncode(w)
}

func hexEncode(b []byte) string {
	const digits = "0123456789abcdef"
	out := make([]byte, len(b)*2)
	for i, c := range b {
		out[i*2], out[i*2+1] = digits[c>>4], digits[c&15]
	}
	return string(out)
}
