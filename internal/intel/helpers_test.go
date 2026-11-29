package intel

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/d3xm0s/chainhound/internal/netx"
)

// addresses the offline world knows
const (
	addrRonin    = "0x098B716B8Aaf21512996dC57EB0615e2383E2f96"
	addrBinance  = "0x28C6c06298d514Db089934071355E5743bf21d60"
	addrTornado  = "0x47CE0C6eD5B0Ce3d3A51fdb1C52DC66a7c3c2936"
	addrGate     = "0x0D0707963952f2fBA59dD06f2b425ace40b492Fe"
	addrLazarus  = "0x3Cffd56B47B7b41c56258D9C7731ABaDc360E073"
	addrCompound = "0x6C8c6b02E7b2BE14d4fA6022Dfd6d75921D90E4E"
	addrVitalik  = "0xd8dA6BF26964aF9D7eEd9e03E53415D37aA96045"
	addrNobody   = "0x104f4A9204a28536c0Bf548eE9F14A7c16c1FE05"
	addrDrainer  = "0x101ce0cedd142f199c9ef61739ae59b6611a0fc0"
	addrPhisher  = "0x09750ad360fdb7a2ee23669c4503c974d86d8694"

	addrTronHot    = "TV6MuMXfmLbBqPZvBHdwFsDnQeVfnmiuSi"
	addrTronFrozen = "TA3941uFAvmVibSkQ6fMJXxmaSNovX86mz"
	addrBTCNamed   = "1NDyJtNTjmwk5xPNhjgAMu4HDHigtobu1s"
	addrBTCPlain   = "bc1qm34lsc65zpw79lxes69zkqmk6ee3ewf0j77s3h"
	addrXRP        = "rEb8TK3gBgk5auZkwc6sHnwrGVJH8DuaLh"
	addrTON        = "EQCD39VS5jcptHL8vMjEXrzGaRcCVYto7HUn4bpAOg8xqB2N"
	addrSolana     = "9WzDXwBbmkg8ZTbNMqUxvQRAyrZzDsGYdLVL9zYtAWWM"
)

func fixture(t testing.TB, name string) []byte {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatalf("fixture %s: %v", name, err)
	}
	return raw
}

// handler - answers one fake request with a status and a body
type handler func(req *http.Request, body []byte) (int, []byte)

// fakeNet - transport that serves recorded answers and counts what was asked
type fakeNet struct {
	mu     sync.Mutex
	routes map[string]handler // "host/path" prefix -> handler, longest prefix wins
	hits   map[string]int
	stray  []string
}

func (f *fakeNet) RoundTrip(req *http.Request) (*http.Response, error) {
	var body []byte
	if req.Body != nil {
		body, _ = io.ReadAll(req.Body)
		req.Body.Close()
	}
	key := req.URL.Host + req.URL.Path

	f.mu.Lock()
	best := ""
	for prefix := range f.routes {
		if strings.HasPrefix(key, prefix) && len(prefix) > len(best) {
			best = prefix
		}
	}
	h := f.routes[best]
	if h == nil {
		f.stray = append(f.stray, key)
	} else {
		f.hits[best]++
	}
	f.mu.Unlock()

	status, data := http.StatusNotFound, []byte(`{"error":"no route"}`)
	if h != nil {
		status, data = h(req, body)
	}
	return &http.Response{
		StatusCode: status,
		Status:     http.StatusText(status),
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       io.NopCloser(bytes.NewReader(data)),
		Request:    req,
	}, nil
}

func (f *fakeNet) set(prefix string, h handler) {
	f.mu.Lock()
	f.routes[prefix] = h
	f.mu.Unlock()
}

func (f *fakeNet) count(prefix string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.hits[prefix]
}

func (f *fakeNet) total() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, c := range f.hits {
		n += c
	}
	return n
}

func static(body []byte) handler {
	return func(*http.Request, []byte) (int, []byte) { return http.StatusOK, body }
}

func failing(status int) handler {
	return func(*http.Request, []byte) (int, []byte) { return status, []byte(`{"error":"down"}`) }
}

// route prefixes of the offline world
const (
	rtMetadata   = "metadata.services.blockscout.com/api/v1/metadata"
	rtENS        = "bens.services.blockscout.com/"
	rtGoPlus     = "api.gopluslabs.io/api/v1/address_security/"
	rtSDN        = "sanctionslistservice.ofac.treas.gov/api/PublicationPreview/exports/SDN.CSV"
	rtSDNNotes   = "sanctionslistservice.ofac.treas.gov/api/PublicationPreview/exports/SDN_COMMENTS.CSV"
	rtMirror     = "raw.githubusercontent.com/0xB10C/"
	rtSniffer    = "raw.githubusercontent.com/scamsniffer/scam-database/main/blacklist/address.json"
	rtSnifferWeb = "raw.githubusercontent.com/scamsniffer/scam-database/main/blacklist/domains.json"
	rtDarklist   = "raw.githubusercontent.com/MyEtherWallet/"
	rtMetaMask   = "raw.githubusercontent.com/MetaMask/"
	rtEthRPC     = "ethereum-rpc.publicnode.com"
	rtBaseRPC    = "base-rpc.publicnode.com"
	rtTronCall   = "api.trongrid.io/wallet/triggerconstantcontract"
	rtTronTag    = "apilist.tronscanapi.com/api/account/tag"
	rtXRPNames   = "api.xrpscan.com/api/v1/names/well-known"
	rtTonBulk    = "tonapi.io/v2/accounts/_bulk"
	rtWalletExp  = "www.walletexplorer.com/api/1/address-lookup"
)

// frozen - addresses the fake stablecoin contracts report as blacklisted
var frozen = map[string]bool{
	strings.ToLower(addrRonin)[2:]: true,
}

// rpcHandler - answers eth_call batches the way a blacklist getter would
func rpcHandler(_ *http.Request, body []byte) (int, []byte) {
	var reqs []struct {
		ID     int               `json:"id"`
		Params []json.RawMessage `json:"params"`
	}
	if json.Unmarshal(body, &reqs) != nil {
		return http.StatusBadRequest, []byte(`{"error":"batch expected"}`)
	}
	type resp struct {
		JSONRPC string `json:"jsonrpc"`
		ID      int    `json:"id"`
		Result  string `json:"result"`
	}
	out := make([]resp, 0, len(reqs))
	for i := len(reqs) - 1; i >= 0; i-- { // reversed: answers must be matched by id, not by position
		var call struct {
			Data string `json:"data"`
		}
		_ = json.Unmarshal(reqs[i].Params[0], &call)
		word := strings.Repeat("0", 64)
		if len(call.Data) >= 40 && frozen[call.Data[len(call.Data)-40:]] {
			word = strings.Repeat("0", 63) + "1"
		}
		out = append(out, resp{"2.0", reqs[i].ID, "0x" + word})
	}
	raw, _ := json.Marshal(out)
	return http.StatusOK, raw
}

// metadataHandler - serves the recorded tags of the asked chain, filtered to the asked addresses
func metadataHandler(t testing.TB) handler {
	eth, bsc := fixture(t, "blockscout_metadata_eth.json"), fixture(t, "blockscout_metadata_bsc.json")
	return func(req *http.Request, _ []byte) (int, []byte) {
		src := eth
		switch req.URL.Query().Get("chainId") {
		case "1":
		case "56":
			src = bsc
		default:
			return http.StatusOK, []byte(`{"addresses":{}}`)
		}
		var all struct {
			Addresses map[string]json.RawMessage `json:"addresses"`
		}
		_ = json.Unmarshal(src, &all)
		asked := map[string]bool{}
		for _, a := range strings.Split(req.URL.Query().Get("addresses"), ",") {
			asked[strings.ToLower(a)] = true
		}
		out := map[string]json.RawMessage{}
		for a, v := range all.Addresses {
			if asked[strings.ToLower(a)] {
				out[a] = v
			}
		}
		raw, _ := json.Marshal(map[string]any{"addresses": out})
		return http.StatusOK, raw
	}
}

// newWorld - swap the network for recorded answers and start from empty caches
func newWorld(t *testing.T) *fakeNet {
	t.Helper()
	fn := &fakeNet{routes: map[string]handler{}, hits: map[string]int{}}

	fn.set(rtMetadata, metadataHandler(t))
	fn.set(rtENS, static([]byte(`{"names":{"`+addrVitalik+`":"vitalik.eth"}}`)))
	fn.set("api.ensideas.com/ens/resolve/vitalik.eth", static([]byte(`{"name":"vitalik.eth","address":"`+addrVitalik+`"}`)))
	flagged, clean := fixture(t, "goplus_flagged.json"), fixture(t, "goplus_clean.json")
	fn.set(rtGoPlus, func(req *http.Request, _ []byte) (int, []byte) {
		if strings.Contains(strings.ToLower(req.URL.Path), strings.ToLower(addrRonin)) {
			return http.StatusOK, flagged
		}
		return http.StatusOK, clean
	})
	fn.set(rtSDN, static(fixture(t, "sdn_sample.csv")))
	fn.set(rtSDNNotes, static(fixture(t, "sdn_comments_sample.csv")))
	fn.set(rtMirror, func(req *http.Request, _ []byte) (int, []byte) {
		switch {
		case strings.HasSuffix(req.URL.Path, "_ETH.txt"):
			return http.StatusOK, []byte(addrRonin + "\n" + addrLazarus + "\n")
		case strings.HasSuffix(req.URL.Path, "_XBT.txt"):
			return http.StatusOK, []byte("12QtD5BFwRsdNsAZY76UVE1xyCGNTojH9h\n")
		case strings.HasSuffix(req.URL.Path, "_USDT.txt"):
			return http.StatusOK, []byte(addrTronFrozen + "\n")
		}
		return http.StatusNotFound, []byte("404: Not Found")
	})
	fn.set(rtSniffer, static(fixture(t, "scamsniffer_addresses.json")))
	fn.set(rtSnifferWeb, static(fixture(t, "scamsniffer_domains.json")))
	fn.set(rtDarklist, static(fixture(t, "mew_darklist.json")))
	fn.set(rtUniswapTokens, static([]byte(uniswapFixture)))
	fn.set(rtMetaMask, static(fixture(t, "metamask_config.json")))
	fn.set(rtEthRPC, rpcHandler)
	fn.set(rtBaseRPC, rpcHandler)
	fn.set(rtTronCall, func(_ *http.Request, body []byte) (int, []byte) {
		word := strings.Repeat("0", 64)
		if strings.Contains(string(body), addrTronFrozen) {
			word = strings.Repeat("0", 63) + "1"
		}
		return http.StatusOK, []byte(`{"result":{"result":true},"constant_result":["` + word + `"]}`)
	})
	tronTag := fixture(t, "tronscan_tag.json")
	fn.set(rtTronTag, func(req *http.Request, _ []byte) (int, []byte) {
		if req.URL.Query().Get("address") == addrTronHot {
			return http.StatusOK, tronTag
		}
		return http.StatusOK, []byte(`{"chainTags":{}}`)
	})
	fn.set(rtXRPNames, static(fixture(t, "xrp_names.json")))
	fn.set(rtTonBulk, static(fixture(t, "tonapi_bulk.json")))
	named, unnamed := fixture(t, "walletexplorer_named.json"), fixture(t, "walletexplorer_unnamed.json")
	fn.set(rtWalletExp, func(req *http.Request, _ []byte) (int, []byte) {
		if req.URL.Query().Get("address") == addrBTCNamed {
			return http.StatusOK, named
		}
		return http.StatusOK, unnamed
	})

	settle()
	prevClient, prevNow, prevRows, prevRetries := client, now, sdnMinRows, remoteRetries
	client = netx.New(netx.Options{Transport: fn, Retries: -1})
	remoteRetries = 0 // failures are scripted, retrying them only slows the suite down
	for _, host := range []string{
		"api.gopluslabs.io", "metadata.services.blockscout.com", "api.trongrid.io",
		"toncenter.com", "api.blockchair.com", "sandbox-api.3xpl.com",
	} {
		client.SetPace(host, 0)
	}
	sdnMinRows = 1
	SetDataDir("")
	resetState()
	t.Cleanup(func() {
		settle()
		client, now, sdnMinRows, remoteRetries = prevClient, prevNow, prevRows, prevRetries
		SetDataDir("")
		resetState()
	})
	return fn
}

// settle - wait until no list is loading or upgrading; background work of one
// test must never run into the globals of the next
func settle() {
	deadline := time.Now().Add(10 * time.Second)
	for busy() && time.Now().Before(deadline) {
		time.Sleep(2 * time.Millisecond)
	}
}

// fakeClock - controllable time source
type fakeClock struct {
	mu sync.Mutex
	t  time.Time
}

func useClock(t *testing.T) *fakeClock {
	t.Helper()
	c := &fakeClock{t: time.Unix(1_795_000_000, 0)}
	prev := now
	now = c.now
	t.Cleanup(func() {
		settle()
		now = prev
	})
	return c
}

func (c *fakeClock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *fakeClock) advance(d time.Duration) {
	c.mu.Lock()
	c.t = c.t.Add(d)
	c.mu.Unlock()
}

// flagSources - sources that raised a flag, sorted
func flagSources(e *Entity, code string) []string {
	var out []string
	for _, f := range e.Flags {
		if f.Code == code {
			out = append(out, f.Source)
		}
	}
	sort.Strings(out)
	return out
}

func hasFlag(e *Entity, code, source string) bool {
	for _, f := range e.Flags {
		if f.Code == code && f.Source == source {
			return true
		}
	}
	return false
}

func findFlag(e *Entity, code, source string) Flag {
	for _, f := range e.Flags {
		if f.Code == code && f.Source == source {
			return f
		}
	}
	return Flag{}
}

func hasTag(e *Entity, kind, value, source string) bool {
	for _, tg := range e.Tags {
		if tg.Kind == kind && tg.Value == value && tg.Source == source {
			return true
		}
	}
	return false
}

func contain(list []string, v string) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}
