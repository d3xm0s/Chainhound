package txscan

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math/big"
	"regexp"
	"strconv"
	"strings"

	"github.com/d3xm0s/chainhound/internal/evmx"
	"github.com/d3xm0s/chainhound/internal/quantity"
)

// maxNoteParties - addresses listed in one note before the rest is counted
const maxNoteParties = 12

const b58Alphabet = "123456789ABCDEFGHJKLMNPQRSTUVWXYZabcdefghijkmnopqrstuvwxyz"

// b58encode - base58 with the bitcoin alphabet
func b58encode(b []byte) string {
	x := new(big.Int).SetBytes(b)
	base := big.NewInt(58)
	mod := new(big.Int)
	var out []byte
	for x.Sign() > 0 {
		x.DivMod(x, base, mod)
		out = append(out, b58Alphabet[mod.Int64()])
	}
	for _, c := range b {
		if c != 0 {
			break
		}
		out = append(out, '1')
	}
	for i, j := 0, len(out)-1; i < j; i, j = i+1, j-1 {
		out[i], out[j] = out[j], out[i]
	}
	return string(out)
}

// units - base units to human units without losing integer precision on the way
func units(raw *big.Int, decimals int) float64 {
	if raw == nil {
		return 0
	}
	return evmx.Units(raw, decimals)
}

// unitsInt - units for values that fit a signed 64-bit integer
func unitsInt(raw int64, decimals int) float64 {
	return units(big.NewInt(raw), decimals)
}

// parseBig - decimal string to an integer, false when it is not one
func parseBig(s string) (*big.Int, bool) {
	s = strings.TrimSpace(s)
	if s == "" || len(s) > 79 {
		return nil, false
	}
	n, ok := new(big.Int).SetString(s, 10)
	if !ok || n.BitLen() > 256 {
		return nil, false
	}
	return n, true
}

// hexBig - bare or 0x-prefixed hex to an integer
func hexBig(s string) (*big.Int, bool) {
	s = strings.TrimPrefix(strings.TrimPrefix(s, "0x"), "0X")
	if s == "" {
		return nil, false
	}
	return quantity.Uint256(s, 16)
}

// flexInt - integer that sources send either as a number or as a string
type flexInt struct{ v *big.Int }

// Some providers encode whole numbers using a decimal point or a small exponent.
var decimalAmount = regexp.MustCompile(`^-?[0-9]+(\.[0-9]+)?([eE][+-]?[0-9]{1,2})?$`)

// UnmarshalJSON - accept 12, "12" and null
func (f *flexInt) UnmarshalJSON(b []byte) error {
	s := strings.Trim(strings.TrimSpace(string(b)), `"`)
	if s == "" || s == "null" {
		f.v = nil
		return nil
	}
	if len(s) > 96 {
		return fmt.Errorf("amount exceeds the supported precision")
	}
	v, ok := parseBig(s)
	if !ok {
		if !decimalAmount.MatchString(s) {
			return fmt.Errorf("invalid integer amount")
		}
		n, ok := new(big.Rat).SetString(s)
		if !ok || !n.IsInt() {
			return fmt.Errorf("invalid integer amount")
		}
		v = n.Num()
	}
	if v.BitLen() > 256 {
		return fmt.Errorf("amount exceeds 256 bits")
	}
	f.v = v
	return nil
}

// big - the value, zero when absent
func (f flexInt) big() *big.Int {
	if f.v == nil {
		return new(big.Int)
	}
	return f.v
}

func (f flexInt) int64() int64 { return f.big().Int64() }

// shorten - middle-elided identifier used when an asset has no symbol
func shorten(s string) string {
	if len(s) <= 12 {
		return s
	}
	return s[:4] + ".." + s[len(s)-4:]
}

// symbolOr - sanitized symbol, or the shortened contract when nothing printable is left
func symbolOr(symbol, contract string) string {
	if s := evmx.SanitizeSymbol(symbol); s != "" {
		return s
	}
	return shorten(contract)
}

// amountText - compact amount for notes
func amountText(v float64, asset string) string {
	return strconv.FormatFloat(v, 'f', -1, 64) + " " + asset
}

// listNote - "prefix: a, b, c and N more"
func listNote(prefix string, items []string) string {
	extra := 0
	if len(items) > maxNoteParties {
		extra = len(items) - maxNoteParties
		items = items[:maxNoteParties]
	}
	s := prefix + ": " + strings.Join(items, ", ")
	if extra > 0 {
		s += fmt.Sprintf(" and %d more", extra)
	}
	return s
}

// sha256d - double SHA-256, the checksum of base58check
func sha256d(b []byte) []byte {
	h1 := sha256.Sum256(b)
	h2 := sha256.Sum256(h1[:])
	return h2[:]
}

// decodeJSON - unmarshal with the source named in the error
func decodeJSON(source string, body []byte, out any) error {
	if err := json.Unmarshal(body, out); err != nil {
		return fmt.Errorf("%s: malformed answer: %w", source, err)
	}
	return nil
}

// isHex - s is a non-empty even-length hex string
func isHex(s string) bool {
	if s == "" || len(s)%2 != 0 {
		return false
	}
	_, err := hex.DecodeString(s)
	return err == nil
}

// mustJSON - marshal a value built from plain maps and strings
func mustJSON(v any) []byte {
	b, err := json.Marshal(v)
	if err != nil {
		return nil
	}
	return b
}
