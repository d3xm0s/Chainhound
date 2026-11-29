package chains

import (
	"bytes"
	"math/big"
	"strings"

	"github.com/d3xm0s/chainhound/internal/chainreg"
	"github.com/d3xm0s/chainhound/internal/evmx"
	"github.com/d3xm0s/chainhound/internal/tonaddr"
)

// UserAddress returns the canonical address for an automatically recognized mainnet encoding.
func UserAddress(raw string) string { return UserAddressOnNetwork(raw, "") }

// UserAddressOnNetwork validates the encoding for the requested network before normalizing it.
// A valid encoding alone cannot establish activity, an owner, or control of a private key.
func UserAddressOnNetwork(raw, network string) string {
	addr := strings.TrimSpace(raw)
	network = strings.ToLower(strings.TrimSpace(network))
	if network != "" && network != chainreg.FamilyEVM {
		c, ok := chainreg.ByKey(network)
		if !ok {
			return ""
		}
		network = c.Key
		if c.Family == chainreg.FamilyEVM {
			network = chainreg.FamilyEVM
		}
	}
	if evmx.IsUserAddress(addr) {
		if network == "" || network == chainreg.FamilyEVM {
			return strings.ToLower(addr)
		}
		return ""
	}
	if network == chainreg.FamilyEVM {
		return ""
	}
	value, family := nonEVMAddress(addr, network)
	if network != "" && family != network {
		return ""
	}
	return value
}

const rippleAlphabet = "rpshnaf39wBUDNEGHJKLM4PQRST7VWXYZ2bcdeCg65jkm8oFqi1tuvAxyz"

func nonEVMAddress(addr, network string) (string, string) {
	if len(addr) < 14 || len(addr) > 128 {
		return "", ""
	}
	lower := strings.ToLower(addr)
	if network != "solana" {
		if strings.HasPrefix(lower, "bc1") && validWitness(addr, "bc") {
			return lower, "bitcoin"
		}
		if strings.HasPrefix(lower, "ltc1") && validWitness(addr, "ltc") {
			return lower, "litecoin"
		}
		if canonical, ok := cashAddress(addr); ok {
			return canonical, "bitcoin-cash"
		}
		if canonical, ok := tonaddr.Canonical(addr); ok {
			return canonical, "ton"
		}
		if addr[0] == 'r' {
			if payload := checkedPayload(addr, rippleAlphabet); len(payload) == 21 && payload[0] == 0 {
				return addr, "xrp"
			}
		}
		if payload := checkedPayload(addr, b58Alphabet); len(payload) == 21 {
			switch payload[0] {
			case 0, 5:
				if network == "bitcoin-cash" {
					version := byte(0)
					if payload[0] == 5 {
						version = 8
					}
					return encodeCashAddress(version, payload[1:]), "bitcoin-cash"
				}
				if network == "litecoin" && payload[0] == 5 {
					payload[0] = 50
					return b58encode(append(payload, sha256d(payload)[:4]...)), "litecoin"
				}
				return addr, "bitcoin"
			case 48, 50:
				return addr, "litecoin"
			case 30, 22:
				return addr, "dogecoin"
			case 0x41:
				return addr, "tron"
			}
		}
	}
	// Solana keys, including program-derived addresses, are raw 32-byte values.
	// In particular the system program's string of '1's is not a Bitcoin address.
	if (network == "" || network == "solana") && len(addr) >= 32 && len(addr) <= 44 && len(decode58(addr, b58Alphabet)) == 32 {
		// With no network hint, reserve mainnet witness prefixes for their checksum
		// format. A same-spelling Solana key can still be selected explicitly.
		if network == "" && (strings.HasPrefix(lower, "bc1") || strings.HasPrefix(lower, "ltc1")) {
			return "", ""
		}
		return addr, "solana"
	}
	return "", ""
}

func decode58(s, alphabet string) []byte {
	n := new(big.Int)
	base, digit := big.NewInt(58), new(big.Int)
	for i := 0; i < len(s); i++ {
		v := strings.IndexByte(alphabet, s[i])
		if v < 0 {
			return nil
		}
		n.Mul(n, base)
		n.Add(n, digit.SetInt64(int64(v)))
	}
	zeros := 0
	for zeros < len(s) && s[zeros] == alphabet[0] {
		zeros++
	}
	return append(make([]byte, zeros), n.Bytes()...)
}

func checkedPayload(s, alphabet string) []byte {
	if len(s) > 35 {
		return nil
	}
	data := decode58(s, alphabet)
	if len(data) != 25 || !bytes.Equal(sha256d(data[:21])[:4], data[21:]) {
		return nil
	}
	return data[:21]
}

const addr32 = "qpzry9x8gf2tvdw0s3jn54khce6mua7l"

var witnessGenerators = [5]uint64{0x3b6a57b2, 0x26508e6d, 0x1ea119fa, 0x3d4233dd, 0x2a1462b3}
var cashGenerators = [5]uint64{0x98f2bc8e61, 0x79b76d99e2, 0xf33e5fb3c4, 0xae2eabe2a8, 0x1e4f43e470}

func polymod(values []byte, top uint, generators [5]uint64) uint64 {
	var sum uint64 = 1
	mask := uint64(1)<<top - 1
	for _, v := range values {
		high := sum >> top
		sum = (sum&mask)<<5 ^ uint64(v)
		for bit, generator := range generators {
			if high&(1<<bit) != 0 {
				sum ^= generator
			}
		}
	}
	return sum
}

func decode32(s string) []byte {
	out := make([]byte, len(s))
	for i := range s {
		v := strings.IndexByte(addr32, s[i])
		if v < 0 {
			return nil
		}
		out[i] = byte(v)
	}
	return out
}

// regroup converts bit groups, rejecting excess or nonzero padding on decode.
func regroup(data []byte, from, to uint, pad bool) ([]byte, bool) {
	var acc, bits uint
	mask := uint(1)<<to - 1
	out := make([]byte, 0, (len(data)*int(from)+int(to)-1)/int(to))
	for _, v := range data {
		acc = acc<<from | uint(v)
		bits += from
		for bits >= to {
			bits -= to
			out = append(out, byte(acc>>bits&mask))
		}
	}
	tail := (acc << (to - bits)) & mask
	if pad && bits != 0 {
		out = append(out, byte(tail))
	} else if !pad && (bits >= from || tail != 0) {
		return nil, false
	}
	return out, true
}

// BIP-173 and BIP-350 bind the checksum constant to the witness version.
func validWitness(s, hrp string) bool {
	lower := strings.ToLower(s)
	if len(s) > 90 || (s != lower && s != strings.ToUpper(s)) {
		return false
	}
	words := decode32(lower[len(hrp)+1:])
	if len(words) < 7 || words[0] > 16 {
		return false
	}
	program, ok := regroup(words[1:len(words)-6], 5, 8, false)
	if !ok || len(program) < 2 || len(program) > 40 {
		return false
	}
	want := uint64(0x2bc830a3)
	if words[0] == 0 {
		if len(program) != 20 && len(program) != 32 {
			return false
		}
		want = 1
	}
	var input []byte
	for i := range hrp {
		input = append(input, hrp[i]>>5)
	}
	input = append(input, 0)
	for i := range hrp {
		input = append(input, hrp[i]&31)
	}
	return polymod(append(input, words...), 25, witnessGenerators) == want
}

const mainCashPrefix = "bitcoincash:"

func cashChecksum(words []byte) uint64 {
	input := make([]byte, len(mainCashPrefix), len(mainCashPrefix)+len(words))
	for i := 0; i < len(mainCashPrefix)-1; i++ {
		input[i] = mainCashPrefix[i] & 31
	}
	return polymod(append(input, words...), 35, cashGenerators) ^ 1
}

func encodeCashAddress(version byte, hash []byte) string {
	words, _ := regroup(append([]byte{version}, hash...), 8, 5, true)
	check := cashChecksum(append(words, make([]byte, 8)...))
	var result strings.Builder
	result.WriteString(mainCashPrefix)
	for _, v := range words {
		result.WriteByte(addr32[v])
	}
	for shift := 35; shift >= 0; shift -= 5 {
		result.WriteByte(addr32[(check>>shift)&31])
	}
	return result.String()
}

func cashAddress(addr string) (string, bool) {
	lower := strings.ToLower(addr)
	if addr != lower && addr != strings.ToUpper(addr) {
		return "", false
	}
	payload := strings.TrimPrefix(lower, mainCashPrefix)
	// P2PKH/P2SH, including CashTokens-aware spellings. Other types do not
	// identify a supported locking script. Both prefixed and bare forms occur.
	if len(payload) < 42 || !strings.ContainsRune("qpzr", rune(payload[0])) {
		return "", false
	}
	words := decode32(payload)
	if len(words) < 9 || cashChecksum(words) != 0 {
		return "", false
	}
	raw, ok := regroup(words[:len(words)-8], 5, 8, false)
	if !ok || len(raw) < 2 || raw[0]>>3 > 3 {
		return "", false
	}
	// The wire format reserves other lengths, but current P2PKH scripts
	// use 20-byte hashes and P2SH scripts use 20 or 32 bytes.
	sizeCode := raw[0] & 7
	hash160 := sizeCode == 0 && len(raw) == 21
	scriptHash256 := sizeCode == 3 && (raw[0]>>3)&1 == 1 && len(raw) == 33
	if !hash160 && !scriptHash256 {
		return "", false
	}
	// Token-receiving and ordinary forms specify the same on-chain script.
	if raw[0]>>3 >= 2 {
		return encodeCashAddress(raw[0]-16, raw[1:]), true
	}
	return mainCashPrefix + payload, true
}
