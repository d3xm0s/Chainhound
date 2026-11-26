// Chainhound - multi-chain investigation engine
// Author: d3xm0s <null0x1sec@proton.me>

package chains

import (
	"crypto/sha256"
	"encoding/hex"
	"math/big"
)

const b58Alphabet = "123456789ABCDEFGHJKLMNPQRSTUVWXYZabcdefghijkmnopqrstuvwxyz"

// b58encode - raw base58 encoding (bitcoin alphabet)
func b58encode(b []byte) string {
	x := new(big.Int).SetBytes(b)
	base := big.NewInt(58)
	zero := big.NewInt(0)
	mod := new(big.Int)
	var out []byte
	for x.Cmp(zero) > 0 {
		x.DivMod(x, base, mod)
		out = append([]byte{b58Alphabet[mod.Int64()]}, out...)
	}
	for _, c := range b {
		if c != 0 {
			break
		}
		out = append([]byte{'1'}, out...)
	}
	return string(out)
}

func sha256d(b []byte) []byte {
	h1 := sha256.Sum256(b)
	h2 := sha256.Sum256(h1[:])
	return h2[:]
}

// tronAddr - convert tron hex address (41...) to base58check T-address
func tronAddr(hexAddr string) string {
	b, err := hex.DecodeString(hexAddr)
	if err != nil || len(b) != 21 {
		return hexAddr
	}
	sum := sha256d(b)
	full := append(append([]byte{}, b...), sum[:4]...)
	return b58encode(full)
}
