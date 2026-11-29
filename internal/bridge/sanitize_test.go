package bridge

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestCleanLabel(t *testing.T) {
	cases := []struct{ in, want string }{
		{"USDC", "USDC"},
		{"  axlUSDC \n", "axlUSDC"},
		{"<img src=x onerror=alert(1)>", "img src=x onerror=alert(1)"},
		{`"><script>`, "script"},
		{"US\u200bDT", "USDT"},
		{"evil\u202eGNP", "evilGNP"},
		{"tab\tand\x00null\x1b[31m", "tab andnull[31m"},
		{"USD₮0", "USD₮0"},
		{"a   b", "a b"},
		{"`rm -rf`&", "rm -rf"},
	}
	for _, c := range cases {
		if got := cleanLabel(c.in); got != c.want {
			t.Errorf("cleanLabel(%q) = %q, want %q", c.in, got, c.want)
		}
	}
	long := cleanLabel(strings.Repeat("Ж", 100))
	if n := utf8.RuneCountInString(long); n != maxLabelRunes {
		t.Errorf("label capped at %d runes, got %d", maxLabelRunes, n)
	}
}

func TestCleanRef(t *testing.T) {
	keep := []string{
		"0x12dff6b69e63cfc9f4b79c0007af44cb738507c0409b5d5685e71feadc3819a2",
		"DEtd3yEsfpd1m6PHfsCzaGdeU6sNYmXHBvXKZeMt3rdn",
		"alice.near",
		"0:a1b2c3",
	}
	for _, s := range keep {
		if got := cleanRef(s); got != s {
			t.Errorf("cleanRef(%q) = %q, want it unchanged", s, got)
		}
	}
	drop := []string{"", "has space", "javascript:alert(1)//'", "<b>", "a\"b", strings.Repeat("a", 200), "a/b", "a?b=c"}
	for _, s := range drop {
		if got := cleanRef(s); got != "" {
			t.Errorf("cleanRef(%q) = %q, want empty", s, got)
		}
	}
}

func TestCleanURL(t *testing.T) {
	if got := cleanURL("https://scan.li.fi/tx/0xabc"); got == "" {
		t.Error("https links must pass")
	}
	for _, s := range []string{
		"http://example.org/x", "javascript:alert(1)", "data:text/html,x", "//example.org",
		"https://example.org/\"onmouseover=", "https://example.org/a b", "",
	} {
		if got := cleanURL(s); got != "" {
			t.Errorf("cleanURL(%q) = %q, want empty", s, got)
		}
	}
}

func TestTitleWords(t *testing.T) {
	cases := map[string]string{
		"PORTAL_TOKEN_BRIDGE": "Portal Token Bridge",
		"SWIFT_V2":            "Swift V2",
		"osmosis":             "Osmosis",
		"":                    "",
	}
	for in, want := range cases {
		if got := titleWords(in); got != want {
			t.Errorf("titleWords(%q) = %q, want %q", in, got, want)
		}
	}
}
