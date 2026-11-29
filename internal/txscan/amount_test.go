package txscan

import (
	"encoding/json"
	"testing"
)

func TestProviderIntegerPrecision(t *testing.T) {
	for _, text := range []string{`1234567890123456789.0`, `"12345678901234567890e-1"`} {
		var v flexInt
		if err := json.Unmarshal([]byte(text), &v); err != nil || v.big().String() != "1234567890123456789" {
			t.Fatalf("%s lost precision: %v %v", text, v, err)
		}
	}
	for _, text := range []string{`"NaN"`, `"+Inf"`, `12.5`, `1e80`} {
		var v flexInt
		if json.Unmarshal([]byte(text), &v) == nil {
			t.Fatalf("accepted %s", text)
		}
	}
	var account solTokenBalance
	if json.Unmarshal([]byte(`{"uiTokenAmount":{"decimals":256}}`), &account) == nil {
		t.Fatal("accepted decimals outside SPL mint range")
	}
}
