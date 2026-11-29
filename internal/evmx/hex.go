package evmx

import (
	"encoding/hex"
	"math/big"
	"strings"

	"github.com/d3xm0s/chainhound/internal/quantity"
)

// IsAddress - true for a 0x-prefixed 20-byte hex address
func IsAddress(s string) bool { return isHexOfLen(s, 40) }

// IsUserAddress accepts unchecksummed addresses in either uniform case and
// verifies EIP-55 before a mixed-case address entered by a user is normalized.
func IsUserAddress(s string) bool {
	if !IsAddress(s) {
		return false
	}
	body := s[2:]
	lower := strings.ToLower(body)
	if body == lower || body == strings.ToUpper(body) {
		return true
	}
	hash := keccak256([]byte(lower))
	hashHex := hex.EncodeToString(hash[:])
	for i := range lower {
		if lower[i] < 'a' {
			continue
		}
		wantUpper := hashHex[i] >= '8'
		isUpper := body[i] >= 'A' && body[i] <= 'F'
		if isUpper != wantUpper {
			return false
		}
	}
	return true
}

// IsHash - true for a 0x-prefixed 32-byte hex hash
func IsHash(s string) bool { return isHexOfLen(s, 64) }

func isHexOfLen(s string, digits int) bool {
	if len(s) != digits+2 || s[0] != '0' || (s[1] != 'x' && s[1] != 'X') {
		return false
	}
	for i := 2; i < len(s); i++ {
		c := s[i]
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f' || c >= 'A' && c <= 'F') {
			return false
		}
	}
	return true
}

// trim0x - drop the hex prefix when present
func trim0x(s string) string {
	if len(s) >= 2 && s[0] == '0' && (s[1] == 'x' || s[1] == 'X') {
		return s[2:]
	}
	return s
}

// hexBig - parse a hex quantity, an empty quantity counts as zero
func hexBig(s string) (*big.Int, bool) {
	s = trim0x(s)
	if s == "" {
		return new(big.Int), true
	}
	v, ok := quantity.Uint256(s, 16)
	return v, ok
}

// hexUint64 - parse a hex quantity that must fit 64 bits
func hexUint64(s string) (uint64, bool) {
	v, ok := hexBig(s)
	if !ok || !v.IsUint64() {
		return 0, false
	}
	return v.Uint64(), true
}

// hexBytes - decode hex data, odd lengths and stray characters are rejected
func hexBytes(s string) ([]byte, bool) {
	s = trim0x(s)
	if len(s)%2 != 0 {
		return nil, false
	}
	b, err := hex.DecodeString(s)
	if err != nil {
		return nil, false
	}
	return b, true
}

// topicAddress - address packed into a 32-byte topic, lowercase with prefix
func topicAddress(topic string) (string, bool) {
	t := trim0x(topic)
	if len(t) != 64 || !strings.HasPrefix(t, "000000000000000000000000") {
		return "", false
	}
	for i := 0; i < len(t); i++ {
		c := t[i]
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f' || c >= 'A' && c <= 'F') {
			return "", false
		}
	}
	return "0x" + strings.ToLower(t[24:]), true
}

// word - the i-th 32-byte word of ABI data, nil when out of range
func word(data []byte, i int) []byte {
	if i < 0 || (i+1)*32 > len(data) {
		return nil
	}
	return data[i*32 : (i+1)*32]
}

// wordInt - small non-negative integer stored in an ABI word, false when it does not fit
func wordInt(w []byte) (int, bool) {
	if len(w) != 32 {
		return 0, false
	}
	for _, b := range w[:28] {
		if b != 0 {
			return 0, false
		}
	}
	v := int(w[28])<<24 | int(w[29])<<16 | int(w[30])<<8 | int(w[31])
	if v < 0 {
		return 0, false
	}
	return v, true
}

// Units - scale a base-unit integer by decimals into human units
func Units(v *big.Int, decimals int) float64 {
	if v == nil || v.Sign() == 0 || decimals < 0 || decimals > 255 {
		return 0
	}
	if decimals <= 0 {
		f, _ := new(big.Float).SetInt(v).Float64()
		return f
	}
	den := new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(decimals)), nil)
	f, _ := new(big.Float).Quo(new(big.Float).SetInt(v), new(big.Float).SetInt(den)).Float64()
	return f
}

// lowerAddr - canonical lowercase form of an address, empty input stays empty
func lowerAddr(s string) string { return strings.ToLower(strings.TrimSpace(s)) }

// shortAddr - compact form used when a token has no usable symbol
func shortAddr(addr string) string {
	if len(addr) <= 12 {
		return addr
	}
	return addr[:6] + ".." + addr[len(addr)-4:]
}
