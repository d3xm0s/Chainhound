package intel

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestCleanStripsMarkupAndControls(t *testing.T) {
	cases := []struct{ in, want string }{
		{"  Binance   14 ", "Binance 14"},
		{"<script>alert('x')</script>", "scriptalert(x)/script"},
		{"line1\nline2\ttab\r\nend", "line1 line2 tab end"},
		{"name\x00with\x1b[31mescape", "namewith[31mescape"},
		{"rtl\xe2\x80\xaeoverride\xe2\x80\x8bzero\xef\xbb\xbfwidth", "rtloverridezerowidth"},
		{"a & b `c` \"d\"", "a b c d"},
		{"\xff\xfeinvalid bytes", "invalid bytes"},
		{"кириллица и 日本語", "кириллица и 日本語"},
		{"", ""},
		{" \t\n ", ""},
	}
	for _, tc := range cases {
		if got := cleanName(tc.in); got != tc.want {
			t.Errorf("cleanName(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestCleanCapsLength(t *testing.T) {
	long := strings.Repeat("я", 500)
	if n := utf8.RuneCountInString(cleanName(long)); n != maxNameRunes {
		t.Errorf("name capped at %d runes, want %d", n, maxNameRunes)
	}
	if n := utf8.RuneCountInString(cleanDetail(long)); n != maxDetailRunes {
		t.Errorf("detail capped at %d runes, want %d", n, maxDetailRunes)
	}
	words := strings.Repeat("word ", 100)
	got := cleanName(words)
	if utf8.RuneCountInString(got) > maxNameRunes || strings.HasSuffix(got, " ") {
		t.Errorf("capped text must stay within the limit and never end with a space: %q", got)
	}
}

func TestJoinCleanDeduplicates(t *testing.T) {
	got := joinClean([]string{" SlowMist", "BlockSec", "slowmist", "", "<b>"}, ", ", maxDetailRunes)
	if got != "SlowMist, BlockSec, b" {
		t.Errorf("joinClean = %q", got)
	}
}
