package intel

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	maxNameRunes   = 64
	maxDetailRunes = 240
)

// cleanName - display name safe to render: one line, no markup, bounded
func cleanName(s string) string { return clean(s, maxNameRunes) }

// cleanDetail - free text safe to render: one line, no markup, bounded
func cleanDetail(s string) string { return clean(s, maxDetailRunes) }

// clean - strip everything an attacker could use to break a renderer or a
// terminal: control and format characters, markup metacharacters, long runs
// of whitespace. Remote strings are data, never structure.
func clean(s string, limit int) string {
	if s == "" {
		return ""
	}
	var b strings.Builder
	b.Grow(len(s))
	space := false
	count := 0
	for len(s) > 0 {
		r, size := utf8.DecodeRuneInString(s)
		s = s[size:]
		if r == utf8.RuneError && size == 1 {
			continue // invalid byte
		}
		switch {
		case unicode.IsSpace(r):
			space = b.Len() > 0
			continue
		case unicode.IsControl(r), unicode.Is(unicode.Cf, r), unicode.Is(unicode.Co, r), !unicode.IsPrint(r):
			continue
		case r == '<' || r == '>' || r == '"' || r == '\'' || r == '&' || r == '`':
			continue
		}
		if space {
			if count+1 >= limit {
				break
			}
			b.WriteByte(' ')
			count++
			space = false
		}
		if count >= limit {
			break
		}
		b.WriteRune(r)
		count++
	}
	return b.String()
}

// joinClean - sanitized, deduplicated list rendered as one line
func joinClean(parts []string, sep string, limit int) string {
	seen := make(map[string]bool, len(parts))
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		c := clean(p, limit)
		k := strings.ToLower(c)
		if c == "" || seen[k] {
			continue
		}
		seen[k] = true
		out = append(out, c)
	}
	return clean(strings.Join(out, sep), limit)
}
