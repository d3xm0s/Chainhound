// Package quantity validates integers received from blockchain data providers.
package quantity

import "math/big"

// Uint256 reads bare decimal or hexadecimal digits within one unsigned chain word.
func Uint256(digits string, base int) (*big.Int, bool) {
	var maxDigits int
	switch base {
	case 10:
		maxDigits = 78
	case 16:
		maxDigits = 64
	default:
		return nil, false
	}
	if len(digits) == 0 || len(digits) > maxDigits || digits[0] == '+' || digits[0] == '-' {
		return nil, false
	}
	n, ok := new(big.Int).SetString(digits, base)
	if !ok || n.BitLen() > 256 {
		return nil, false
	}
	return n, true
}
