package evmx

import (
	"encoding/json"
	"math/big"
)

// replyString - JSON string carried by a reply, false on error, null or another type
func replyString(r Reply) (string, bool) {
	if r.Err != nil || r.Null() {
		return "", false
	}
	var s string
	if err := json.Unmarshal(r.Result, &s); err != nil {
		return "", false
	}
	return s, true
}

// replyBig reads a nonempty, 0x-prefixed uint256 value.
func replyBig(r Reply) (*big.Int, bool) {
	s, ok := replyString(r)
	if !ok || len(s) < 3 || len(s) > 66 || !isHexOfLen(s, len(s)-2) {
		return nil, false
	}
	return hexBig(s)
}
