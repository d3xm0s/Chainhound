package chains

import (
	"math/big"
	"strconv"
	"strings"
)

// decimalUnits preserves an on-chain integer amount when rendering it in display units.
func decimalUnits(raw string, decimals int) string {
	if decimals < 0 || decimals > 255 {
		return ""
	}
	base := 10
	if strings.HasPrefix(raw, "0x") {
		base = 16
		raw = raw[2:]
	}
	if len(raw) > 100 {
		return ""
	}
	n, ok := new(big.Int).SetString(raw, base)
	if !ok || n.Sign() < 0 {
		return ""
	}
	if n.Sign() == 0 {
		return "0"
	}
	s := n.String()
	if decimals == 0 {
		return s
	}
	if len(s) <= decimals {
		s = strings.Repeat("0", decimals-len(s)+1) + s
	}
	dot := len(s) - decimals
	return strings.TrimRight(strings.TrimRight(s[:dot]+"."+s[dot:], "0"), ".")
}

// exactAmount - an integer amount of base units as an exact decimal and the
// float nearest to it. Scaling a float in steps drifts: 5780000 divided by ten
// six times is 5.779999999999999, and sums of such values drift further, so two
// records of one payment stop matching.
func exactAmount(raw string, decimals int) (amount float64, exact string, ok bool) {
	exact = decimalUnits(raw, decimals)
	if exact == "" {
		return 0, "", false
	}
	amount, err := strconv.ParseFloat(exact, 64)
	if err != nil {
		return 0, "", false
	}
	return amount, exact, true
}

// AddAmount keeps the decimal total while every observed transfer has exact units.
// Start an exact accumulator at "0". An empty decimal total stays approximate.
func (t Transfer) AddAmount(total float64, decimalTotal string) (float64, string) {
	if t.AmountExact != "" && decimalTotal != "" {
		next := sumExactDecimals(decimalTotal, t.AmountExact)
		if value, err := strconv.ParseFloat(next, 64); err == nil {
			return value, next
		}
	}
	return total + t.Amount, ""
}

func sumExactDecimals(a, b string) string {
	x, okX := new(big.Rat).SetString(a)
	y, okY := new(big.Rat).SetString(b)
	if !okX || !okY {
		return ""
	}
	scale := 0
	for _, amount := range []string{a, b} {
		if _, fraction, ok := strings.Cut(amount, "."); ok {
			scale = max(scale, len(fraction))
		}
	}
	sum := x.Add(x, y).FloatString(scale)
	if scale > 0 {
		sum = strings.TrimRight(strings.TrimRight(sum, "0"), ".")
	}
	return sum
}
