package bridge

import (
	"bytes"
	"encoding/json"
	"math"
	"math/big"
	"strconv"
	"strings"
	"time"

	"github.com/d3xm0s/chainhound/internal/quantity"
)

// flexString - JSON scalar of any type kept in its textual form
// providers switch between numbers and strings for the same field
type flexString string

func (f *flexString) UnmarshalJSON(b []byte) error {
	b = bytes.TrimSpace(b)
	if len(b) == 0 || bytes.Equal(b, []byte("null")) {
		*f = ""
		return nil
	}
	if b[0] == '"' {
		var s string
		if err := json.Unmarshal(b, &s); err != nil {
			return err
		}
		*f = flexString(s)
		return nil
	}
	if b[0] == '{' || b[0] == '[' {
		*f = "" // structured value where a scalar was expected: treat as absent
		return nil
	}
	*f = flexString(b)
	return nil
}

func (f flexString) String() string { return string(f) }

// flexInt - integer delivered as a number or as a numeric string
type flexInt int64

func (f *flexInt) UnmarshalJSON(b []byte) error {
	var s flexString
	if err := s.UnmarshalJSON(b); err != nil {
		return err
	}
	*f = flexInt(parseInt(string(s)))
	return nil
}

// flexFloat - float delivered as a number or as a numeric string
type flexFloat float64

func (f *flexFloat) UnmarshalJSON(b []byte) error {
	var s flexString
	if err := s.UnmarshalJSON(b); err != nil {
		return err
	}
	*f = flexFloat(parseFloat(string(s)))
	return nil
}

// parseInt - decimal or 0x-prefixed integer, zero on anything else
func parseInt(s string) int64 {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0
	}
	if has0x(s) {
		v, err := strconv.ParseInt(s[2:], 16, 64)
		if err != nil {
			return 0
		}
		return v
	}
	if v, err := strconv.ParseInt(s, 10, 64); err == nil {
		return v
	}
	if f, err := strconv.ParseFloat(s, 64); err == nil && !math.IsNaN(f) && !math.IsInf(f, 0) &&
		f > math.MinInt64 && f < math.MaxInt64 {
		return int64(f)
	}
	return 0
}

// parseFloat - finite non-negative-safe float, zero on anything else
func parseFloat(s string) float64 {
	f, err := strconv.ParseFloat(strings.TrimSpace(s), 64)
	if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
		return 0
	}
	return f
}

// scale - convert base units to human units, zero when the input is not a clean integer
func scale(raw string, decimals int) float64 {
	raw = strings.TrimSpace(raw)
	if raw == "" || decimals < 0 || decimals > 77 {
		return 0
	}
	n, ok := quantity.Uint256(raw, 10)
	if !ok || n.Sign() < 0 {
		return 0
	}
	den := new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(decimals)), nil)
	f, _ := new(big.Rat).SetFrac(n, den).Float64()
	if math.IsInf(f, 0) || math.IsNaN(f) {
		return 0
	}
	return f
}

// subRaw - difference of two base unit amounts as a decimal string, empty when not computable
func subRaw(a, b string) string {
	x, ok1 := quantity.Uint256(strings.TrimSpace(a), 10)
	y, ok2 := quantity.Uint256(strings.TrimSpace(b), 10)
	if !ok1 || !ok2 {
		return ""
	}
	d := new(big.Int).Sub(x, y)
	if d.Sign() < 0 {
		return ""
	}
	return d.String()
}

// rawInt - keep a base unit amount only when it is a plain non-negative integer
func rawInt(s string) string {
	s = strings.TrimSpace(s)
	if s == "" || len(s) > 80 {
		return ""
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return ""
		}
	}
	return s
}

// timeLayouts - timestamp spellings seen across bridge indexers
var timeLayouts = []string{
	time.RFC3339Nano,
	"2006-01-02T15:04:05.999999999",
	"2006-01-02T15:04:05",
	"2006-01-02 15:04:05",
}

// parseTime - textual timestamp to unix seconds, zero when unparseable
// timestamps without a zone are treated as UTC, which is what the indexers emit
func parseTime(s string) int64 {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0
	}
	for _, layout := range timeLayouts {
		if t, err := time.Parse(layout, s); err == nil {
			return t.Unix()
		}
	}
	return 0
}

// unixSeconds - normalize a numeric timestamp given in seconds, milliseconds or nanoseconds
func unixSeconds(v int64) int64 {
	switch {
	case v <= 0:
		return 0
	case v >= 1e17: // nanoseconds
		return v / 1e9
	case v >= 1e14: // microseconds
		return v / 1e6
	case v >= 1e11: // milliseconds
		return v / 1e3
	}
	return v
}
