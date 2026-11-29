package safe

import (
	"strconv"
	"strings"
	"unicode"
)

// TerminalText prints controls from remote metadata literally, preserving the
// record boundary and the direction of the surrounding terminal output.
func TerminalText(text string) string {
	text = strings.ToValidUTF8(text, "\uFFFD")
	var b strings.Builder
	start := 0
	for i, r := range text {
		if !unicode.IsControl(r) && !unicode.In(r, unicode.Cf, unicode.Zl, unicode.Zp) {
			continue
		}
		b.WriteString(text[start:i])
		quoted := strconv.QuoteRuneToASCII(r)
		b.WriteString(quoted[1 : len(quoted)-1])
		start = i + len(string(r))
	}
	if start == 0 {
		return text
	}
	b.WriteString(text[start:])
	return b.String()
}
