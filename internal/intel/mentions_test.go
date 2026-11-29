package intel

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
)

func TestMentionsRequireExactChainAndAddressRecords(t *testing.T) {
	ctx := context.Background()
	net := newWorld(t)
	s := classify("base", addrRonin)
	net.set(rtMetadata, static([]byte(`{"addresses":{"`+addrGate+`":{"tags":[{"tagType":"name","name":"Different wallet"}]}}}`)))
	if rows, err := blockscoutMentions(ctx, s); err == nil || len(rows) != 0 {
		t.Fatalf("unrelated record: %+v, %v", rows, err)
	}
	net.set(rtMetadata, static([]byte(`{"addresses":{"`+addrRonin+`":{"tags":[{"tagType":"generic","name":"Contract"},{"tagType":"name","name":"Published name"}]}}}`)))
	rows, err := blockscoutMentions(ctx, s)
	if err != nil || len(rows) != 1 || rows[0].Kind != "public_label" ||
		rows[0].Label != "Published name" || !strings.Contains(rows[0].URL, "chainId=8453") ||
		!strings.Contains(rows[0].Excerpt, addrRonin) {
		t.Fatalf("chain-specific label: %+v, %v", rows, err)
	}
	for _, tc := range []struct{ chain, addr string }{{"ethereum", "not a wallet"}, {"bitcoin", addrRonin}, {"bad-chain", addrRonin}, {"bitcoin", "BC1qm34lsc65zpw79lxes69zkqmk6ee3ewf0j77s3h"}} {
		if _, err := WalletMentions(ctx, tc.chain, tc.addr); err == nil {
			t.Fatalf("accepted incompatible input: %+v", tc)
		}
	}
}

func TestMentionsRejectChecksumTypoBeforeQuery(t *testing.T) {
	const typo = "0x51e9d833Ecae4E8D9D8Be17300AEE6D3398C135D"
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	for _, chain := range []string{"", "ethereum", "base"} {
		report, err := WalletMentions(ctx, chain, typo)
		if err == nil || errors.Is(err, context.Canceled) || report != nil {
			t.Fatalf("accepted mixed-case typo for %q: %+v, %v", chain, report, err)
		}
	}
}

func TestMentionsRejectMistypedMainnetAddressesBeforeQuery(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	for chain, addr := range map[string]string{
		"bitcoin":      "1A1zP1eP5QGefi2DMPTfTL5SLmv7DivfNb",
		"litecoin":     "ltc1qenf7zag3wk5cje5rtxha8wpa8gxdend67mqrup",
		"dogecoin":     "DH5yaieqoZN36fDVciNyRueRGvGLR3mr7M",
		"bitcoin-cash": "bitcoincash:qpm2qsznhks23z7629mms6s4cwef74vcwvy22gdx6q",
		"tron":         "TR7NHqjeKQxGTCi8q8ZY4pL8otSzgjLj6u",
		"xrp":          "rHb9CJAWyB4rj91VRWn96DkukG4bwdtyTi",
		"ton":          "EQAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAM9d",
		"solana":       strings.Repeat("1", 33),
	} {
		if report, err := WalletMentions(ctx, chain, addr); report != nil || err == nil || errors.Is(err, context.Canceled) {
			t.Errorf("invalid %s address reached sources", chain)
		}
	}
}

func TestMentionENSRequiresMatchingForwardAndReverse(t *testing.T) {
	net := newWorld(t)
	ctx := context.Background()
	s := classify("ethereum", addrNobody)
	const name = "example.eth"
	const base = "api.ensideas.com/ens/resolve/"
	pair := func(addr string) []byte { return []byte(fmt.Sprintf(`{"name":%q,"address":%q}`, name, addr)) }
	net.set(base+s.canon, static(pair(addrGate)))
	if rows, err := ensMentions(ctx, s); err == nil || len(rows) > 0 || net.count(base+name) != 0 {
		t.Fatalf("accepted unrelated reverse response: %+v, %v", rows, err)
	}
	net.set(base+s.canon, static(pair(s.addr)))
	net.set(base+name, static(pair(addrGate)))
	if rows, err := ensMentions(ctx, s); err != nil || len(rows) > 0 {
		t.Fatalf("published mismatched forward address: %+v, %v", rows, err)
	}
	net.set(base+name, static(pair(s.addr)))
	rows, err := ensMentions(ctx, s)
	if err != nil || len(rows) != 1 || rows[0].Label != name || rows[0].URL != ensRecordBase+name || rows[0].Address != s.addr || !strings.Contains(rows[0].Excerpt, s.addr) {
		t.Fatalf("missing verified name: %+v, %v", rows, err)
	}
	net.set(base+name, static([]byte("<html>Sign in</html>")))
	if rows, err := ensMentions(ctx, s); err == nil || len(rows) > 0 {
		t.Fatal("published login screen")
	}
	net.set(base+s.canon, static([]byte(fmt.Sprintf(`{"address":%q,"name":null}`, s.addr))))
	if rows, err := ensMentions(ctx, s); err != nil || len(rows) > 0 {
		t.Fatalf("null ENS: %v %v", rows, err)
	}
}

func TestDatedBulletinMatchesInsideReplacementEntry(t *testing.T) {
	s := classify("ethereum", addrRonin)
	paragraph := "<p>LAZARUS GROUP (aliases); Digital Currency Address - ETH " + addrGate + "; -to- LAZARUS GROUP (aliases); Digital Currency Address - ETH " + s.addr + "; further information</p>"
	prefix := `<article id="node-965541" class="node"><div>04/22/2022</div><h4>The following changes have been made to OFAC's SDN List:</h4>`
	body := []byte(prefix + paragraph + "<p>Unrelated entity: " + addrGate + "</p></article>")
	rows, err := parseOFACBulletin(body, s)
	if err != nil || len(rows) != 1 || rows[0].Address != s.addr || rows[0].Kind != "mention" {
		t.Fatalf("dated mention: %+v, %v", rows, err)
	}
	for _, other := range []string{addrGate, addrNobody} {
		rows, err = parseOFACBulletin(body, classify("ethereum", other))
		if len(rows) != 0 || err != nil {
			t.Fatalf("unexpected %s mention: %+v,%v", other, rows, err)
		}
	}
	for _, doc := range []string{prefix + "<template>" + paragraph + "</template></article>", "<html>Sign in " + s.addr + "</html>", prefix + strings.Replace(paragraph, s.addr, s.addr+"1", 1) + "</article>"} {
		if rows, err := parseOFACBulletin([]byte(doc), s); err == nil || len(rows) > 0 {
			t.Fatalf("published malformed records: %+v,%v", rows, err)
		}
	}
}

func TestMentionsPreserveSourceCoverage(t *testing.T) {
	ctx := context.Background()
	s := classify("ethereum", addrRonin)
	read := func(kind string, err error) func(context.Context, subject) ([]Mention, error) {
		return func(context.Context, subject) ([]Mention, error) {
			if kind == "" {
				return nil, err
			}
			return []Mention{{Kind: kind, Address: s.addr}}, err
		}
	}
	unavailable := errors.New("unavailable")
	report, err := collectMentions(ctx, s, []mentionSource{
		{"one", read("mention", nil)}, {"two", read("", nil)}, {"three", read("", unavailable)},
		{"four", read("public_label", unavailable)}, {"five", read("", errGitHubWindow)}})
	if err != nil || len(report.Mentions) != 2 || report.Mentions[1].Source != "four" || report.CheckedAt.IsZero() {
		t.Fatalf("invalid report: %+v %v", report, err)
	}
	for i, want := range []string{"matched", "no_match", "unavailable", "partial", "limited"} {
		if report.Checks[i].Status != want {
			t.Fatalf("check %d: %+v", i, report.Checks[i])
		}
	}
}
