// Package tonaddr normalizes TON mainnet account addresses for lookups and comparisons.
package tonaddr

import (
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"strings"
)

// Canonical maps raw and mainnet user-friendly addresses to the same bounceable
// base64url representation. A testnet-only tag is never rewritten as mainnet.
func Canonical(address string) (string, bool) {
	var data [36]byte
	switch len(address) {
	case 48:
		n, err := base64.RawURLEncoding.Decode(data[:], []byte(address))
		if err != nil {
			n, err = base64.RawStdEncoding.Decode(data[:], []byte(address))
		}
		if err != nil || n != len(data) || (data[0] != 0x11 && data[0] != 0x51) ||
			(data[1] != 0 && data[1] != 0xff) || binary.BigEndian.Uint16(data[34:]) != crc16(data[:34]) {
			return "", false
		}
	case 66, 67:
		workchain, body, ok := strings.Cut(address, ":")
		if !ok || len(body) != 64 || (workchain != "0" && workchain != "-1") {
			return "", false
		}
		if workchain == "-1" {
			data[1] = 0xff
		}
		if _, err := hex.Decode(data[2:34], []byte(body)); err != nil {
			return "", false
		}
	default:
		return "", false
	}
	data[0] = 0x11
	binary.BigEndian.PutUint16(data[34:], crc16(data[:34]))
	return base64.RawURLEncoding.EncodeToString(data[:]), true
}

// crc16 - CRC-16/XMODEM, the checksum of user-friendly TON addresses
func crc16(data []byte) uint16 {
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
