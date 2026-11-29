package bridge

import "strings"

// hashKind - shape of a transaction reference, decides which providers are asked
type hashKind int

const (
	hashInvalid hashKind = iota
	hashEVM              // 0x followed by 64 hex digits
	hashHex64            // 64 bare hex digits: bitcoin family, tron, cosmos, thorchain
	hashSolana           // base58 signature of a solana transaction
	hashDigest           // base58 32-byte digest used by sui and near
)

// addrKind - shape of a wallet address
type addrKind int

const (
	addrInvalid addrKind = iota
	addrEVM              // 0x followed by 40 hex digits
	addrSolana           // base58 public key
	addrTron             // base58check starting with T
	addrBitcoin          // legacy, script or bech32 bitcoin address
	addrOther            // bech32 accounts, 32-byte hex accounts, xrp and similar
)

const base58Alphabet = "123456789ABCDEFGHJKLMNPQRSTUVWXYZabcdefghijkmnopqrstuvwxyz"

// classifyHash - recognize the transaction hash format
func classifyHash(s string) hashKind {
	switch n := len(s); {
	case n == 66 && has0x(s) && isHex(s[2:]):
		return hashEVM
	case n == 64 && isHex(s):
		return hashHex64
	case n >= 80 && n <= 90 && isBase58(s):
		return hashSolana
	case (n == 43 || n == 44) && isBase58(s):
		return hashDigest
	}
	return hashInvalid
}

// classifyAddr - recognize the wallet address format
func classifyAddr(s string) addrKind {
	n := len(s)
	switch {
	case n == 42 && has0x(s) && isHex(s[2:]):
		return addrEVM
	case n == 66 && has0x(s) && isHex(s[2:]):
		return addrOther // aptos, sui, starknet accounts
	case n == 34 && s[0] == 'T' && isBase58(s):
		return addrTron
	case isBitcoinAddr(s):
		return addrBitcoin
	case isBech32Like(s):
		return addrOther
	case n >= 25 && n <= 35 && s[0] == 'r' && isBase58(s):
		return addrOther // xrp ledger account
	case n >= 32 && n <= 44 && isBase58(s):
		return addrSolana
	}
	return addrInvalid
}

func has0x(s string) bool {
	return len(s) >= 2 && s[0] == '0' && (s[1] == 'x' || s[1] == 'X')
}

func isHex(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f' || c >= 'A' && c <= 'F') {
			return false
		}
	}
	return true
}

func isBase58(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if strings.IndexByte(base58Alphabet, s[i]) < 0 {
			return false
		}
	}
	return true
}

func isBitcoinAddr(s string) bool {
	n := len(s)
	if n >= 14 && n <= 90 && strings.HasPrefix(s, "bc1") && isLowerAlnum(s[3:]) {
		return true
	}
	return n >= 26 && n <= 35 && (s[0] == '1' || s[0] == '3') && isBase58(s)
}

// isBech32Like - human readable part, separator 1, lowercase alphanumeric payload
func isBech32Like(s string) bool {
	if len(s) < 39 || len(s) > 90 {
		return false
	}
	sep := strings.IndexByte(s, '1')
	if sep < 2 || sep > 12 {
		return false
	}
	for i := 0; i < sep; i++ {
		if s[i] < 'a' || s[i] > 'z' {
			return false
		}
	}
	return isLowerAlnum(s[sep+1:])
}

func isLowerAlnum(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'z') {
			return false
		}
	}
	return true
}

// normHash - comparison form of a hash: hex is case-insensitive and may lose its prefix
func normHash(s string) string {
	t := s
	if has0x(t) {
		t = t[2:]
	}
	if isHex(t) {
		return strings.ToLower(t)
	}
	return s
}

// sameHash - two references to one transaction, tolerant to prefix and hex case
func sameHash(a, b string) bool {
	return a != "" && b != "" && normHash(a) == normHash(b)
}

// sameAddr - two references to one account, hex is compared case-insensitively
func sameAddr(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	if has0x(a) && has0x(b) {
		return strings.EqualFold(a, b)
	}
	return a == b
}

// bareHex - hex digits without the 0x prefix, upper case, the form midgard indexes
func bareHex(s string) string {
	if has0x(s) {
		s = s[2:]
	}
	return strings.ToUpper(s)
}
