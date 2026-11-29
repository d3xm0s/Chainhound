package bridge

import (
	"encoding/json"
	"math"
	"testing"
)

func TestScale(t *testing.T) {
	cases := []struct {
		raw      string
		decimals int
		want     float64
	}{
		{"15059009054696818", 18, 0.015059009054696818},
		{"18992402342", 6, 18992.402342},
		{"990714556765298592695", 18, 990.714556765298592695},
		{"1", 0, 1},
		{"0", 6, 0},
		{"", 6, 0},
		{"-5", 2, 0},
		{"12.5", 2, 0},
		{"0x10", 2, 0},
		{"abc", 6, 0},
		{"100", -1, 0},
		{"100", 400, 0},
	}
	for _, c := range cases {
		got := scale(c.raw, c.decimals)
		if math.Abs(got-c.want) > math.Abs(c.want)*1e-12 {
			t.Errorf("scale(%q, %d) = %v, want %v", c.raw, c.decimals, got, c.want)
		}
	}
}

func TestSubRaw(t *testing.T) {
	cases := []struct{ a, b, want string }{
		{"287555134", "28755", "287526379"},
		{"100", "0", "100"},
		{"1", "5", ""},
		{"x", "1", ""},
		{"1", "", ""},
	}
	for _, c := range cases {
		if got := subRaw(c.a, c.b); got != c.want {
			t.Errorf("subRaw(%q, %q) = %q, want %q", c.a, c.b, got, c.want)
		}
	}
}

func TestRawInt(t *testing.T) {
	for in, want := range map[string]string{
		"12345": "12345", " 77 ": "77", "": "", "1.5": "", "-1": "", "1e9": "", "0x10": "",
	} {
		if got := rawInt(in); got != want {
			t.Errorf("rawInt(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestParseTime(t *testing.T) {
	cases := map[string]int64{
		"2026-11-26T16:33:40.000Z":    1795710820,
		"2026-11-26T15:19:01Z":        1795706341,
		"2026-11-26T17:04:44":         1795712684,
		"2026-11-26T17:00:35.135613Z": 1795712435,
		"":                            0,
		"yesterday":                   0,
	}
	for in, want := range cases {
		if got := parseTime(in); got != want {
			t.Errorf("parseTime(%q) = %d, want %d", in, got, want)
		}
	}
}

func TestUnixSeconds(t *testing.T) {
	cases := map[int64]int64{
		1795710820:          1795710820,
		1795710840769:       1795710840,
		1795712180353187917: 1795712180,
		0:                   0,
		-5:                  0,
	}
	for in, want := range cases {
		if got := unixSeconds(in); got != want {
			t.Errorf("unixSeconds(%d) = %d, want %d", in, got, want)
		}
	}
}

func TestFlexTypes(t *testing.T) {
	const doc = `{"a":"137","b":137,"c":null,"d":"1.5","e":1.5,"f":{"x":1},"g":"0x18f258a","h":true,"i":"n/a"}`
	var v struct {
		A flexInt    `json:"a"`
		B flexInt    `json:"b"`
		C flexInt    `json:"c"`
		D flexFloat  `json:"d"`
		E flexFloat  `json:"e"`
		F flexString `json:"f"`
		G flexInt    `json:"g"`
		H flexString `json:"h"`
		I flexFloat  `json:"i"`
	}
	if err := json.Unmarshal([]byte(doc), &v); err != nil {
		t.Fatalf("mixed scalar types must decode: %v", err)
	}
	if v.A != 137 || v.B != 137 || v.C != 0 {
		t.Errorf("flexInt decoded %d %d %d", v.A, v.B, v.C)
	}
	if v.D != 1.5 || v.E != 1.5 || v.I != 0 {
		t.Errorf("flexFloat decoded %v %v %v", v.D, v.E, v.I)
	}
	if v.F != "" || v.H != "true" {
		t.Errorf("flexString decoded %q %q", v.F, v.H)
	}
	if v.G != 0x18f258a {
		t.Errorf("hex integer decoded as %d", v.G)
	}
}

func TestParseFloatRejectsNonFinite(t *testing.T) {
	for _, in := range []string{"NaN", "Inf", "-Inf", "+Inf", "1e999", "abc"} {
		if got := parseFloat(in); got != 0 {
			t.Errorf("parseFloat(%q) = %v, want 0", in, got)
		}
	}
}
