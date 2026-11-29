package safe

import "testing"

func TestTerminalTextPreservesPrintableDataAndEscapesControls(t *testing.T) {
	const label = "Пример币"
	if got := TerminalText(label + "\r\n\x1b\u202e\u2028E"); got != label+`\r\n\x1b\u202e\u2028E` {
		t.Fatalf("unexpected display %q", got)
	}
	if got := TerminalText(label); got != label {
		t.Fatalf("changed printable label %q", got)
	}
}
