package bridge

import (
	"strings"
	"unicode"
)

const (
	maxLabelRunes = 32
	maxNoteRunes  = 200
)

// cleanLabel - make a provider supplied name safe to print and render
// token symbols and protocol names are attacker controlled: anyone can deploy a token
func cleanLabel(s string) string { return cleanText(s, maxLabelRunes) }

// cleanNote - same hygiene for longer free text
func cleanNote(s string) string { return cleanText(s, maxNoteRunes) }

func cleanText(s string, limit int) string {
	var b strings.Builder
	count := 0
	lastSpace := true
	for _, r := range s {
		if count >= limit {
			break
		}
		switch {
		case r == '<' || r == '>' || r == '"' || r == '\'' || r == '&' || r == '`':
			continue
		case unicode.IsSpace(r):
			if lastSpace {
				continue
			}
			r = ' '
		case unicode.IsControl(r) || !unicode.IsPrint(r) || isInvisible(r):
			continue
		}
		lastSpace = r == ' '
		b.WriteRune(r)
		count++
	}
	return strings.TrimSpace(b.String())
}

// isInvisible - zero width and bidirectional controls used to spoof labels
func isInvisible(r rune) bool {
	switch {
	case r >= 0x200B && r <= 0x200F, r >= 0x202A && r <= 0x202E, r >= 0x2060 && r <= 0x2069, r == 0xFEFF:
		return true
	}
	return false
}

// cleanRef - keep a hash or address only when it looks like one
// anything outside the reference alphabet is dropped, links are built from these values
func cleanRef(s string) string {
	s = strings.TrimSpace(s)
	if s == "" || len(s) > 128 {
		return ""
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		ok := c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' ||
			c == '.' || c == '_' || c == '-' || c == ':'
		if !ok {
			return ""
		}
	}
	return s
}

// cleanURL - accept only https links, everything else is dropped
func cleanURL(s string) string {
	s = strings.TrimSpace(s)
	if !strings.HasPrefix(s, "https://") || len(s) > 512 {
		return ""
	}
	if strings.ContainsAny(s, "\"'<>` \t\r\n\\") {
		return ""
	}
	return s
}

// titleWords - turn SNAKE_CASE identifiers into readable words
func titleWords(s string) string {
	parts := strings.FieldsFunc(strings.ToLower(s), func(r rune) bool { return r == '_' || r == '-' || r == ' ' })
	for i, p := range parts {
		if p == "" {
			continue
		}
		r := []rune(p)
		r[0] = unicode.ToUpper(r[0])
		parts[i] = string(r)
	}
	return strings.Join(parts, " ")
}
