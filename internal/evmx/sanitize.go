package evmx

import (
	"strings"
	"unicode"
)

// maxSymbolRunes - longest symbol the interface will ever have to render
const maxSymbolRunes = 32

// SanitizeSymbol - make an on-chain token symbol safe to print and render.
// Token symbols are attacker controlled: markup characters, control codes and
// invisible formatting (bidi overrides, zero-width marks) are removed, spaces
// are collapsed and the result is capped. An empty result means the symbol
// carried nothing printable and the caller should fall back to the address.
func SanitizeSymbol(s string) string {
	var b strings.Builder
	space := false
	n := 0
	for _, r := range s {
		if unicode.IsSpace(r) { // tabs and line breaks included
			space = n > 0
			continue
		}
		switch {
		case r == '\u20ae': // tugrik sign, used as a T in USD-T style tickers
			r = 'T'
		case r == unicode.ReplacementChar:
			continue
		case unicode.IsControl(r), unicode.Is(unicode.Cf, r), unicode.Is(unicode.Co, r), unicode.Is(unicode.Cs, r):
			continue
		case r == '<', r == '>', r == '"', r == '\'', r == '&', r == '`':
			continue
		}
		if space {
			if n+1 >= maxSymbolRunes {
				break
			}
			b.WriteByte(' ')
			n++
			space = false
		}
		if n >= maxSymbolRunes {
			break
		}
		b.WriteRune(r)
		n++
	}
	return b.String()
}
