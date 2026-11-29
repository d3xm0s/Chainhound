package intel

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"math/big"
	"regexp"
	"strconv"
	"strings"

	"github.com/d3xm0s/chainhound/internal/chainreg"
)

// address families the sources are keyed by
const (
	famEVM     = chainreg.FamilyEVM
	famBitcoin = "bitcoin"
	famUTXO    = chainreg.FamilyUTXO // litecoin, dogecoin, bitcoin cash
	famTron    = chainreg.FamilyTron
	famSolana  = chainreg.FamilySolana
	famTON     = chainreg.FamilyTON
	famXRP     = chainreg.FamilyXRP
	famUnknown = "unknown"
)

var (
	reEVM    = regexp.MustCompile(`^0[xX][0-9a-fA-F]{40}$`)
	reBTC    = regexp.MustCompile(`^((?i:bc1)[a-zA-Z0-9]{25,90}|[13][1-9A-HJ-NP-Za-km-z]{25,34})$`)
	reTron   = regexp.MustCompile(`^T[1-9A-HJ-NP-Za-km-z]{33}$`)
	reXRP    = regexp.MustCompile(`^r[1-9A-HJ-NP-Za-km-z]{24,34}$`)
	reTON    = regexp.MustCompile(`^[EUk0][Qf][A-Za-z0-9_\-+/]{46}$`)
	reTONRaw = regexp.MustCompile(`^-?[0-9]{1,3}:[0-9a-fA-F]{64}$`)
	reLTC    = regexp.MustCompile(`^((?i:ltc1)[a-zA-Z0-9]{25,90}|[LM][1-9A-HJ-NP-Za-km-z]{25,34})$`)
	reDOGE   = regexp.MustCompile(`^[DA9][1-9A-HJ-NP-Za-km-z]{25,34}$`)
	reBCH    = regexp.MustCompile(`^(bitcoincash:)?[qp][a-z0-9]{38,45}$`)
	reSolana = regexp.MustCompile(`^[1-9A-HJ-NP-Za-km-z]{32,44}$`)
)

// subject - one address resolved to a family and a chain
type subject struct {
	input  string // exactly as the caller passed it
	addr   string // trimmed form sent to sources
	canon  string // comparison key: lowercase where the encoding is case-insensitive
	family string
	chain  string // chainreg key
}

// classify - decide which family and chain an address belongs to
// the chain hint wins when the address fits it, the address format decides otherwise
func classify(chainHint, address string) subject {
	addr := strings.TrimSpace(address)
	s := subject{input: address, addr: addr}
	hint := strings.ToLower(strings.TrimSpace(chainHint))

	if c, ok := chainreg.ByKey(hint); ok {
		if fam := familyOfChain(c); fits(fam, c.Key, addr) {
			s.family, s.chain = fam, c.Key
		}
	}
	if s.family == "" {
		s.family, s.chain = detect(addr)
	}
	if s.family == famEVM {
		s.addr = "0x" + addr[2:] // a shouted prefix is tolerated, sources get the usual form
	}
	s.canon = canonical(addr)
	return s
}

// familyOfChain - source family for a registered chain
func familyOfChain(c chainreg.Chain) string {
	if c.Key == "bitcoin" {
		return famBitcoin
	}
	return c.Family
}

// fits - cheap format check of an address against a family
func fits(family, chain, addr string) bool {
	switch family {
	case famEVM:
		return reEVM.MatchString(addr)
	case famBitcoin:
		return reBTC.MatchString(addr)
	case famTron:
		return reTron.MatchString(addr)
	case famXRP:
		return reXRP.MatchString(addr)
	case famTON:
		return reTON.MatchString(addr) || reTONRaw.MatchString(addr)
	case famSolana:
		return reSolana.MatchString(addr)
	case famUTXO:
		switch chain {
		case "litecoin":
			return reLTC.MatchString(addr)
		case "dogecoin":
			return reDOGE.MatchString(addr)
		case "bitcoin-cash":
			return reBCH.MatchString(addr) || reBTC.MatchString(addr)
		}
	}
	return false
}

// detect - family and default chain from the address format alone
func detect(addr string) (family, chain string) {
	switch {
	case reEVM.MatchString(addr):
		return famEVM, "ethereum"
	case reBTC.MatchString(addr):
		return famBitcoin, "bitcoin"
	case reTron.MatchString(addr):
		return famTron, "tron"
	case reXRP.MatchString(addr):
		return famXRP, "xrp"
	case reTON.MatchString(addr), reTONRaw.MatchString(addr):
		return famTON, "ton"
	case reLTC.MatchString(addr):
		return famUTXO, "litecoin"
	case reBCH.MatchString(addr):
		return famUTXO, "bitcoin-cash"
	case reDOGE.MatchString(addr):
		return famUTXO, "dogecoin"
	case len(addr) >= 43 && reSolana.MatchString(addr):
		// shorter base58 strings are far more often Zcash or Dash addresses than
		// Solana keys; without a chain hint they stay unclassified
		return famSolana, "solana"
	}
	return famUnknown, ""
}

// canonical - comparison key for an address
// hex, bech32 and cashaddr encodings ignore case, base58 does not
func canonical(addr string) string {
	a := strings.TrimSpace(addr)
	low := strings.ToLower(a)
	switch {
	case strings.HasPrefix(low, "0x"):
		return low
	case strings.HasPrefix(low, "bc1"), strings.HasPrefix(low, "ltc1"), strings.HasPrefix(low, "tb1"):
		return low
	case strings.HasPrefix(low, "bitcoincash:"):
		return strings.TrimPrefix(low, "bitcoincash:")
	}
	return a
}

const b58Alphabet = "123456789ABCDEFGHJKLMNPQRSTUVWXYZabcdefghijkmnopqrstuvwxyz"

var errBadAddress = errors.New("malformed address")

// b58CheckDecode - base58check payload without the 4 checksum bytes
func b58CheckDecode(s string) ([]byte, error) {
	n := new(big.Int)
	radix := big.NewInt(58)
	for i := 0; i < len(s); i++ {
		idx := strings.IndexByte(b58Alphabet, s[i])
		if idx < 0 {
			return nil, errBadAddress
		}
		n.Mul(n, radix)
		n.Add(n, big.NewInt(int64(idx)))
	}
	raw := n.Bytes()
	zeros := 0
	for zeros < len(s) && s[zeros] == '1' {
		zeros++
	}
	full := append(make([]byte, zeros), raw...)
	if len(full) < 5 {
		return nil, errBadAddress
	}
	payload, sum := full[:len(full)-4], full[len(full)-4:]
	h1 := sha256.Sum256(payload)
	h2 := sha256.Sum256(h1[:])
	if !bytes.Equal(h2[:4], sum) {
		return nil, errBadAddress
	}
	return payload, nil
}

// tronHex20 - the 20 byte account id behind a T-address, as hex
func tronHex20(addr string) (string, error) {
	payload, err := b58CheckDecode(addr)
	if err != nil || len(payload) != 21 || payload[0] != 0x41 {
		return "", errBadAddress
	}
	return hex.EncodeToString(payload[1:]), nil
}

// tonRaw - workchain:hash form of a TON address, the form bulk APIs answer in
func tonRaw(addr string) (string, error) {
	if reTONRaw.MatchString(addr) {
		return strings.ToLower(addr), nil
	}
	std := strings.NewReplacer("-", "+", "_", "/").Replace(addr)
	raw, err := base64.StdEncoding.DecodeString(std)
	if err != nil || len(raw) != 36 {
		return "", errBadAddress
	}
	if crc16XModem(raw[:34]) != uint16(raw[34])<<8|uint16(raw[35]) {
		return "", errBadAddress
	}
	wc := int(int8(raw[1]))
	return strconv.Itoa(wc) + ":" + hex.EncodeToString(raw[2:34]), nil
}

// crc16XModem - checksum used by user friendly TON addresses
func crc16XModem(data []byte) uint16 {
	var crc uint16
	for _, b := range data {
		crc ^= uint16(b) << 8
		for i := 0; i < 8; i++ {
			if crc&0x8000 != 0 {
				crc = crc<<1 ^ 0x1021
			} else {
				crc <<= 1
			}
		}
	}
	return crc
}
