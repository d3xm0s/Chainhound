package intel

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"
)

func goplusResult(t *testing.T, name string) map[string]looseString {
	t.Helper()
	var resp goplusResponse
	if err := json.Unmarshal(fixture(t, name), &resp); err != nil {
		t.Fatal(err)
	}
	if int(resp.Code) != 1 {
		t.Fatalf("fixture %s is not a successful answer", name)
	}
	return resp.Result
}

func TestGoPlusFlagsFromRecordedAnswer(t *testing.T) {
	f := goplusFacts(goplusResult(t, "goplus_flagged.json"))
	want := map[string]string{
		FlagSanctioned:     SeverityHigh,
		FlagStolenFunds:    SeverityHigh,
		FlagBlacklistDoubt: SeverityMedium,
	}
	if len(f.flags) != len(want) {
		t.Fatalf("flags = %+v", f.flags)
	}
	for _, fl := range f.flags {
		if want[fl.Code] != fl.Severity {
			t.Errorf("flag %s has severity %q", fl.Code, fl.Severity)
		}
		if fl.Source != srcGoPlus || fl.Detail != "reported by SlowMist, BlockSec" {
			t.Errorf("flag %s lost its attribution: %+v", fl.Code, fl)
		}
	}
	if got := worstCategory(f.cats); got != CatSanctioned {
		t.Errorf("category = %q", got)
	}
}

func TestGoPlusSilenceIsNotAVerdict(t *testing.T) {
	if f := goplusFacts(goplusResult(t, "goplus_clean.json")); !f.empty() {
		t.Errorf("an answer without indicators must produce nothing: %+v", f)
	}
}

func TestGoPlusDoubtStaysADoubt(t *testing.T) {
	f := goplusFacts(map[string]looseString{"blacklist_doubt": "1", "data_source": ""})
	if len(f.flags) != 1 || f.flags[0].Code != FlagBlacklistDoubt || f.flags[0].Severity != SeverityMedium {
		t.Fatalf("flags = %+v", f.flags)
	}
	if len(f.cats) != 0 {
		t.Errorf("a doubt must not file the address under a category: %v", f.cats)
	}
}

func TestGoPlusIndicatorVariants(t *testing.T) {
	var result map[string]looseString
	raw := `{"phishing_activities":1,"mixer":"1","honeypot_related_address":"0","number_of_malicious_contracts_created":"3","sanctioned":null,"cybercrime":"yes","data_source":"SlowMist, <b>Evil</b>,,SlowMist"}`
	if err := json.Unmarshal([]byte(raw), &result); err != nil {
		t.Fatalf("numbers, nulls and odd strings must decode: %v", err)
	}
	f := goplusFacts(result)
	codes := map[string]Flag{}
	for _, fl := range f.flags {
		codes[fl.Code] = fl
	}
	for _, code := range []string{FlagPhishing, FlagMixer, FlagMaliciousCreator} {
		if _, ok := codes[code]; !ok {
			t.Errorf("flag %s missing from %+v", code, f.flags)
		}
	}
	for _, code := range []string{FlagSanctioned, FlagCybercrime, FlagHoneypot} {
		if _, ok := codes[code]; ok {
			t.Errorf("flag %s raised without the indicator being exactly 1", code)
		}
	}
	if d := codes[FlagMaliciousCreator].Detail; d != "created 3 contracts marked malicious, reported by SlowMist, bEvil/b" {
		t.Errorf("creator detail = %q", d)
	}
	if strings.ContainsAny(codes[FlagPhishing].Detail, "<>") {
		t.Errorf("vendor list was not sanitized: %q", codes[FlagPhishing].Detail)
	}
}

func TestQueryGoPlusNetworkCoverage(t *testing.T) {
	fn := newWorld(t)
	ctx := context.Background()

	_, err := queryGoPlus(ctx, &query{chain: "mantle", family: famEVM, subjects: []subject{classify("mantle", addrRonin)}})
	if !errors.Is(err, errNotCovered) {
		t.Errorf("an unsupported network must be skipped, got %v", err)
	}
	if fn.count(rtGoPlus) != 0 {
		t.Error("no request may be sent for an unsupported network")
	}

	var asked string
	flagged := fixture(t, "goplus_flagged.json")
	fn.set(rtGoPlus, func(req *http.Request, _ []byte) (int, []byte) {
		asked = req.URL.Query().Get("chain_id")
		return http.StatusOK, flagged
	})
	got, err := queryGoPlus(ctx, &query{chain: "bsc", family: famEVM, subjects: []subject{classify("bsc", addrRonin)}})
	if err != nil || asked != "56" || got[strings.ToLower(addrRonin)] == nil {
		t.Errorf("bsc lookup: chain_id %q, err %v, facts %v", asked, err, got)
	}

	fn.set(rtGoPlus, static([]byte(`{"code":5000,"message":"system error","result":null}`)))
	if _, err := queryGoPlus(ctx, &query{chain: "ethereum", family: famEVM, subjects: []subject{classify("", addrRonin)}}); err == nil || !strings.Contains(err.Error(), "system error") {
		t.Errorf("a service level failure must surface, got %v", err)
	}
}
