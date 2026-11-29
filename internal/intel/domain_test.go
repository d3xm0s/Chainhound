package intel

import (
	"context"
	"net/http"
	"strings"
	"testing"
)

func TestNormalizeHost(t *testing.T) {
	cases := map[string]string{
		"Example.COM":                            "example.com",
		"https://www.Example.com/path?q=1#frag":  "example.com",
		"http://user:pass@sub.example.com:8443/": "sub.example.com",
		"example.com.":                           "example.com",
		" claim-airdrop.example ":                "claim-airdrop.example",
		"xn--80ak6aa92e.com":                     "xn--80ak6aa92e.com",
		"localhost":                              "",
		"":                                       "",
		"exa mple.com":                           "",
		"exam<ple.com":                           "",
		"javascript:alert(1)":                    "",
	}
	for in, want := range cases {
		if got := normalizeHost(in); got != want {
			t.Errorf("normalizeHost(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestHostChain(t *testing.T) {
	got := strings.Join(hostChain("a.b.evil.example"), " ")
	if got != "a.b.evil.example b.evil.example evil.example" {
		t.Errorf("hostChain = %q", got)
	}
	if got := hostChain("evil.example"); len(got) != 1 {
		t.Errorf("a registrable domain has no parents worth checking: %v", got)
	}
}

func TestCheckDomain(t *testing.T) {
	newWorld(t)
	ctx := context.Background()

	rep := CheckDomain(ctx, "https://www.claim-airdrop.example/claim?ref=1")
	if rep.Domain != "claim-airdrop.example" || !rep.Listed || len(rep.Matches) != 2 || rep.Allowlisted {
		t.Errorf("listed on both lists: %+v", rep)
	}
	if strings.Join(rep.Sources, ",") != srcMetaMaskList+","+srcScamSnifferWeb {
		t.Errorf("sources = %v", rep.Sources)
	}

	rep = CheckDomain(ctx, "login.wallet.drainer-site.example")
	if !rep.Listed || len(rep.Matches) != 1 || rep.Matches[0].Entry != "drainer-site.example" || rep.Matches[0].Source != srcScamSnifferWeb {
		t.Errorf("a listed parent covers its subdomains: %+v", rep)
	}

	rep = CheckDomain(ctx, "upper-case.example")
	if !rep.Listed {
		t.Errorf("list entries are matched case-insensitively and without www: %+v", rep)
	}

	rep = CheckDomain(ctx, "app.uniswap.org")
	if !rep.Allowlisted || !rep.Listed {
		t.Errorf("a disagreement between lists must show both facts: %+v", rep)
	}

	rep = CheckDomain(ctx, "nothing-known.example")
	if rep.Listed || rep.Allowlisted || rep.Matches != nil || rep.Errors != nil {
		t.Errorf("unknown host: %+v", rep)
	}

	rep = CheckDomain(ctx, "not a host")
	if rep.Errors["input"] == "" || rep.Listed {
		t.Errorf("malformed input: %+v", rep)
	}
}

func TestCheckDomainWithOneListDown(t *testing.T) {
	fn := newWorld(t)
	fn.set(rtMetaMask, failing(http.StatusServiceUnavailable))
	rep := CheckDomain(context.Background(), "drainer-site.example")
	if !rep.Listed || rep.Errors[srcMetaMaskList] == "" {
		t.Errorf("the working list still answers and the broken one is reported: %+v", rep)
	}
	if strings.Join(rep.Sources, ",") != srcScamSnifferWeb {
		t.Errorf("sources = %v", rep.Sources)
	}
	if rep.Allowlisted {
		t.Error("no allowlist verdict without the allowlist")
	}
}
