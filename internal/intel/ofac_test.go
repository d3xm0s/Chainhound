package intel

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func sdnEntries(t *testing.T) []ofacEntry {
	t.Helper()
	prev := sdnMinRows
	sdnMinRows = 1
	defer func() { sdnMinRows = prev }()
	entries, err := parseSDN(fixture(t, "sdn_sample.csv"), fixture(t, "sdn_comments_sample.csv"))
	if err != nil {
		t.Fatalf("parseSDN: %v", err)
	}
	return entries
}

func entryFor(entries []ofacEntry, addr string) (ofacEntry, bool) {
	for _, e := range entries {
		if e.Address == addr {
			return e, true
		}
	}
	return ofacEntry{}, false
}

func TestParseSDN(t *testing.T) {
	entries := sdnEntries(t)

	lazarus, ok := entryFor(entries, addrRonin)
	if !ok {
		t.Fatal("the Ronin exploiter address is missing")
	}
	if lazarus.Asset != "ETH" || lazarus.Name != "LAZARUS GROUP" || lazarus.Program != "DPRK3" || lazarus.Kind != "" {
		t.Errorf("entity fields = %+v", lazarus)
	}

	// both addresses are split between the 1000 character remark and its continuation
	for addr, asset := range map[string]string{
		"TSbGiFzG9xFXUYgGA6RwbS3jvKNpeA4c3R": "TRX",
		"3F6bbvS1krsc1qR8FsbTDfYQyvkMm3QvmR": "XBT",
	} {
		e, ok := entryFor(entries, addr)
		if !ok || e.Asset != asset {
			t.Errorf("address %s cut by the remark limit was not reassembled: %+v", addr, e)
		}
	}
	for _, e := range entries {
		if e.Address == "TSbGiFzG9xFXUYgGA6Rw" || e.Address == "3F6bbvS1krsc1qR8FsbTDfYQyvkMm" {
			t.Errorf("truncated fragment listed as an address: %s", e.Address)
		}
	}

	isil, _ := entryFor(entries, "TSbGiFzG9xFXUYgGA6RwbS3jvKNpeA4c3R")
	if isil.Name != "ISIL KHORASAN" || isil.Program != "FTO, SDGT" {
		t.Errorf("program list formatting: %+v", isil)
	}

	per := map[string]int{}
	for _, e := range entries {
		per[e.Asset]++
	}
	if per["ETH"] != 8 || per["XBT"] < 40 || per["TRX"] < 100 {
		t.Errorf("address counts per asset look wrong: %v", per)
	}
}

func TestParseSDNRejectsCutDownloads(t *testing.T) {
	prev := sdnMinRows
	sdnMinRows = 1000
	defer func() { sdnMinRows = prev }()
	if _, err := parseSDN(fixture(t, "sdn_sample.csv"), fixture(t, "sdn_comments_sample.csv")); err == nil {
		t.Error("a three row export must not pass as the full sanctions list")
	}
	sdnMinRows = 1
	if _, err := parseSDN([]byte("1,\"NOBODY\",\"-0- \",\"X\",\"-0- \",\"-0- \",\"-0- \",\"-0- \",\"-0- \",\"-0- \",\"-0- \",\"no addresses\"\r\n"), nil); err == nil {
		t.Error("an export without digital currency addresses must be rejected")
	}
	if _, err := parseSDN([]byte("<html>Service Unavailable</html>"), nil); err == nil {
		t.Error("an error page must be rejected")
	}
}

func TestParseAddressList(t *testing.T) {
	body := "0x098B716B8Aaf21512996dC57EB0615e2383E2f96\n\n  12QtD5BFwRsdNsAZY76UVE1xyCGNTojH9h \r\n404: Not Found\n<html>\nshort\nbitcoincash:qq3vlashthktqpeppuv7trmw070e3mydgq63zq348v\n"
	got := parseAddressList([]byte(body))
	want := []string{
		"0x098B716B8Aaf21512996dC57EB0615e2383E2f96",
		"12QtD5BFwRsdNsAZY76UVE1xyCGNTojH9h",
		"bitcoincash:qq3vlashthktqpeppuv7trmw070e3mydgq63zq348v",
	}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Errorf("parseAddressList = %v", got)
	}
}

func TestOFACIndexLookups(t *testing.T) {
	newWorld(t)
	snap := ofacSnapshot{Origin: originTreasury, Entries: []ofacEntry{
		{Address: addrRonin, Asset: "ETH", Name: "LAZARUS GROUP", Program: "DPRK3"},
		{Address: addrRonin, Asset: "USDC", Name: "LAZARUS GROUP", Program: "DPRK3"},
		{Address: "12QtD5BFwRsdNsAZY76UVE1xyCGNTojH9h", Asset: "XBT", Name: "KHORASHADIZADEH, Ali", Kind: "individual", Program: "CYBER2"},
		{Address: "bc1qsanctionedsanctionedsanctionedsanct0", Asset: "XBT"},
		{Address: "bitcoincash:qq3vlashthktqpeppuv7trmw070e3mydgq63zq348v", Asset: "BCH"},
	}}
	payload, _ := json.Marshal(snap)
	if err := ofacData.replace(payload); err != nil {
		t.Fatal(err)
	}

	hits := map[string]bool{
		strings.ToLower(addrRonin):                                          true, // hex ignores case
		canonical(strings.ToUpper(addrRonin[2:])):                           false,
		"12QtD5BFwRsdNsAZY76UVE1xyCGNTojH9h":                                true,
		"12qtd5bfwrsdnsazy76uve1xycgntojh9h":                                false, // base58 is case sensitive
		"12QtD5BFwRsdNsAZY76UVE1xyCGNTojH9H":                                false,
		canonical("BC1QSANCTIONEDSANCTIONEDSANCTIONEDSANCT0"):               true, // bech32 ignores case
		canonical("qq3vlashthktqpeppuv7trmw070e3mydgq63zq348v"):             true, // cashaddr with or without its prefix
		canonical("bitcoincash:qq3vlashthktqpeppuv7trmw070e3mydgq63zq348v"): true,
		strings.ToLower(addrBinance):                                        false,
	}
	for key, want := range hits {
		if got := ofacLookup(key) != nil; got != want {
			t.Errorf("ofacLookup(%q) = %v, want %v", key, got, want)
		}
	}

	got, err := queryOFAC(context.Background(), &query{subjects: []subject{
		classify("", strings.ToUpper(addrRonin[:2])+strings.ToUpper(addrRonin[2:])),
		classify("", addrRonin),
		classify("", "12QtD5BFwRsdNsAZY76UVE1xyCGNTojH9h"),
	}})
	if err != nil {
		t.Fatal(err)
	}
	f := got[strings.ToLower(addrRonin)]
	if f == nil || !f.listed {
		t.Fatal("listed address not reported")
	}
	if fl, _ := factFlag(f, FlagSanctioned); fl.Detail != "OFAC SDN list: LAZARUS GROUP, program DPRK3, listed as ETH, USDC address" || fl.Severity != SeverityHigh {
		t.Errorf("flag = %+v", fl)
	}
	person := got["12QtD5BFwRsdNsAZY76UVE1xyCGNTojH9h"]
	if fl, _ := factFlag(person, FlagSanctioned); fl.Detail != "OFAC SDN list: KHORASHADIZADEH, Ali (individual), program CYBER2, listed as XBT address" {
		t.Errorf("individual listing = %+v", fl)
	}
}

func TestOFACColdStartThenOfficialUpgrade(t *testing.T) {
	fn := newWorld(t)
	gate := make(chan struct{})
	sample := fixture(t, "sdn_sample.csv")
	fn.set(rtSDN, func(*http.Request, []byte) (int, []byte) {
		<-gate // the official export is slow, the quick extract must not wait for it
		return http.StatusOK, sample
	})

	ctx := context.Background()
	e := LookupMany(ctx, "", []string{addrRonin})[addrRonin]
	fl := findFlag(e, FlagSanctioned, srcOFAC)
	if fl.Detail != "OFAC SDN list, listed as ETH address" {
		t.Fatalf("flag from the quick extract = %+v, errors %v", fl, e.Errors)
	}
	if e.Category != CatSanctioned {
		t.Errorf("category = %q", e.Category)
	}

	close(gate)
	ofacSettle(ctx)
	e = LookupMany(ctx, "", []string{addrRonin})[addrRonin]
	fl = findFlag(e, FlagSanctioned, srcOFAC)
	if fl.Detail != "OFAC SDN list: LAZARUS GROUP, program DPRK3, listed as ETH address" {
		t.Errorf("flag after the official export arrived = %+v", fl)
	}
	if !hasTag(e, TagName, "LAZARUS GROUP", srcOFAC) {
		t.Errorf("the listed entity must be offered as a name: %+v", e.Tags)
	}
	if fn.count(rtSDN) != 1 || fn.count(rtSDNNotes) != 1 {
		t.Errorf("official export fetched %d and %d times", fn.count(rtSDN), fn.count(rtSDNNotes))
	}
}

func TestOFACFallsBackToOfficialExport(t *testing.T) {
	fn := newWorld(t)
	fn.set(rtMirror, failing(http.StatusBadGateway))
	e := Lookup(context.Background(), "", addrRonin)
	if fl := findFlag(e, FlagSanctioned, srcOFAC); !strings.Contains(fl.Detail, "LAZARUS GROUP") {
		t.Errorf("flag = %+v, errors = %v", fl, e.Errors)
	}
	if e.Errors[srcOFAC] != "" {
		t.Errorf("a working fallback is not an error: %v", e.Errors)
	}
}

func TestOFACUnavailableIsAnErrorNotAClean(t *testing.T) {
	fn := newWorld(t)
	fn.set(rtMirror, failing(http.StatusBadGateway))
	fn.set(rtSDN, failing(http.StatusServiceUnavailable))
	e := Lookup(context.Background(), "", addrNobody)
	if e.Errors[srcOFAC] == "" {
		t.Fatalf("an unreachable sanctions list must be reported: %+v", e)
	}
	if contain(e.Sources, srcOFAC) {
		t.Error("a failed source must not be listed as answered")
	}
	if !contain(e.Sources, srcBlockscout) {
		t.Error("other sources keep working when one list is down")
	}

	// the failure is remembered briefly: the next lookup does not hammer the hosts again
	before := fn.count(rtSDN) + fn.count(rtMirror)
	Lookup(context.Background(), "", addrRonin)
	if after := fn.count(rtSDN) + fn.count(rtMirror); after != before {
		t.Errorf("retried the download right away: %d -> %d requests", before, after)
	}
}

func TestOFACRequiresTheCommentsFile(t *testing.T) {
	fn := newWorld(t)
	fn.set(rtMirror, failing(http.StatusBadGateway))
	fn.set(rtSDNNotes, failing(http.StatusNotFound))
	e := Lookup(context.Background(), "", addrRonin)
	if e.Errors[srcOFAC] == "" {
		t.Error("an export without its continuation file would be silently short and must be refused")
	}
}

func TestDatasetDiskMirror(t *testing.T) {
	fn := newWorld(t)
	dir := t.TempDir()
	SetDataDir(dir)
	ctx := context.Background()

	if e := Lookup(ctx, "", addrRonin); !hasFlag(e, FlagSanctioned, srcOFAC) {
		t.Fatalf("first lookup: %+v", e)
	}
	ofacSettle(ctx)
	settle()

	path := filepath.Join(dir, "intel", "ofac-sdn.json")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("list was not mirrored to disk: %v", err)
	}
	var env envelope
	var snap ofacSnapshot
	if json.Unmarshal(raw, &env) != nil || json.Unmarshal(env.Payload, &snap) != nil {
		t.Fatal("disk copy is not readable")
	}
	if snap.Origin != originTreasury || len(snap.Entries) == 0 || env.FetchedAt == 0 {
		t.Errorf("disk copy must hold the official list: origin %q, %d entries", snap.Origin, len(snap.Entries))
	}
	if left, _ := filepath.Glob(filepath.Join(dir, "intel", "*.tmp")); len(left) != 0 {
		t.Errorf("temporary files left behind: %v", left)
	}

	// a new process: memory is empty, every list host is down, the disk copy answers
	resetState()
	for _, rt := range []string{rtMirror, rtSDN, rtSDNNotes, rtSniffer, rtDarklist} {
		fn.set(rt, failing(http.StatusServiceUnavailable))
	}
	before := fn.count(rtMirror) + fn.count(rtSDN)
	e := Lookup(ctx, "", addrRonin)
	if fl := findFlag(e, FlagSanctioned, srcOFAC); !strings.Contains(fl.Detail, "LAZARUS GROUP") {
		t.Errorf("lookup from the disk copy = %+v, errors %v", fl, e.Errors)
	}
	if after := fn.count(rtMirror) + fn.count(rtSDN); after != before {
		t.Errorf("a fresh disk copy must not trigger downloads: %d -> %d", before, after)
	}
}

func TestDatasetServesStaleCopyWhenRefreshFails(t *testing.T) {
	fn := newWorld(t)
	clock := useClock(t)
	dir := t.TempDir()
	SetDataDir(dir)
	ctx := context.Background()

	Lookup(ctx, "", addrRonin)
	ofacSettle(ctx)
	settle()

	resetState()
	clock.advance(72 * time.Hour) // the disk copy is long past its TTL
	for _, rt := range []string{rtMirror, rtSDN, rtSDNNotes} {
		fn.set(rt, failing(http.StatusServiceUnavailable))
	}
	e := Lookup(ctx, "", addrRonin)
	if !hasFlag(e, FlagSanctioned, srcOFAC) {
		t.Errorf("a stale list beats no list: %+v", e.Errors)
	}
}

func TestDatasetRefreshesInBackgroundAfterTTL(t *testing.T) {
	fn := newWorld(t)
	clock := useClock(t)
	ctx := context.Background()

	if err := scamSnifferData.ensure(ctx); err != nil {
		t.Fatal(err)
	}
	if fn.count(rtSniffer) != 1 {
		t.Fatalf("first load took %d downloads", fn.count(rtSniffer))
	}
	clock.advance(time.Hour)
	_ = scamSnifferData.ensure(ctx)
	if fn.count(rtSniffer) != 1 {
		t.Error("a fresh list must not be downloaded again")
	}

	clock.advance(24 * time.Hour)
	if err := scamSnifferData.ensure(ctx); err != nil {
		t.Fatalf("an expired list keeps serving: %v", err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for fn.count(rtSniffer) < 2 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if fn.count(rtSniffer) != 2 {
		t.Errorf("expired list was not refreshed in the background: %d downloads", fn.count(rtSniffer))
	}
	if age := scamSnifferData.age(); age > time.Minute {
		// the refresh lands asynchronously, give it a moment
		time.Sleep(50 * time.Millisecond)
		if age = scamSnifferData.age(); age > time.Minute {
			t.Errorf("refreshed list still reports age %s", age)
		}
	}
}

func TestDatasetIgnoresCorruptDiskCopy(t *testing.T) {
	newWorld(t)
	dir := t.TempDir()
	SetDataDir(dir)
	if err := os.MkdirAll(filepath.Join(dir, "intel"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "intel", "scamsniffer-addresses.json"), []byte(`{"fetched_at": 1, "payload": [tru`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := scamSnifferData.ensure(context.Background()); err != nil {
		t.Fatalf("a corrupt disk copy must fall through to the network: %v", err)
	}
	e := LookupMany(context.Background(), "", []string{addrDrainer})[addrDrainer]
	if !hasFlag(e, FlagPhishing, srcScamSniffer) {
		t.Errorf("list not usable after recovering from a corrupt copy: %+v", e)
	}
}
