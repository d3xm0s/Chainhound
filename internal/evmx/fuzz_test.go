package evmx

import (
	"encoding/json"
	"math/big"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/d3xm0s/chainhound/internal/chainreg"
)

// FuzzReceiptDocuments - logs, call traces and indexer rows of a transaction
// are written by the contracts it touched, that is by whoever is being
// investigated. No such document may crash the decoder.
func FuzzReceiptDocuments(f *testing.F) {
	files, _ := filepath.Glob(filepath.Join("testdata", "*.json"))
	for _, name := range files {
		if data, err := os.ReadFile(name); err == nil {
			f.Add(data)
		}
	}
	for _, doc := range []string{
		``, `null`, `[]`, `{}`, `[null]`, `[{"topics":null}]`, `[{"topics":[""],"data":"0x"}]`,
		`[{"address":"0x","topics":["0xddf252ad1be2c89b69c2b068fc378daa952ba7f163c4a11628f55a4df523b3ef","0x","0x"],"data":"0x00"}]`,
		`{"type":"CALL","calls":[{"calls":[{"value":"0x1","error":"reverted"}]}]}`,
		`[{"type":"suicide","action":{"balance":"0xffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffff"},"traceAddress":[0,-1]}]`,
		`[{"type":"call","from":{},"to":null,"value":"-1","index":-5}]`,
	} {
		f.Add([]byte(doc))
	}
	eth, _ := chainreg.ByKey("ethereum")
	top := Transfer{From: "0x00000000000000000000000000000000000000aa", To: "0x00000000000000000000000000000000000000bb"}
	f.Fuzz(func(t *testing.T, body []byte) {
		var logs []rpcLog
		if json.Unmarshal(body, &logs) == nil {
			_, _ = decodeLogs(logs, func(string) bool { return true })
			_, _ = decodeLogs(logs, func(string) bool { return false })
		}
		var frame callFrame
		if json.Unmarshal(body, &frame) == nil {
			_ = callTraceMoves(eth, frame)
		}
		var flat []flatTrace
		if json.Unmarshal(body, &flat) == nil {
			_ = flatTraceMoves(eth, flat)
		}
		var rows []bsInternal
		if json.Unmarshal(body, &rows) == nil {
			_ = indexerMoves(eth, rows, top, big.NewInt(1))
			_ = indexerMoves(eth, rows, top, nil)
		}
		_, _ = decodeSymbol(Reply{Result: body})
		_, _ = decodeDecimals(Reply{Result: body})
		_, _ = replyString(Reply{Result: body})
		_, _ = replyBig(Reply{Result: body})
	})
}

// FuzzEventData - event payloads and the words read out of them
func FuzzEventData(f *testing.F) {
	f.Add("0xddf252ad|0x000000000000000000000000aa|0x000000000000000000000000bb", []byte{0x01})
	f.Add("a|b|c|d", make([]byte, 96))
	f.Add("", []byte(nil))
	f.Add("0x"+strings.Repeat("f", 64)+"|0x"+strings.Repeat("0", 64)+"|0x"+strings.Repeat("1", 64)+"|0x"+strings.Repeat("2", 64), make([]byte, 320))
	f.Fuzz(func(t *testing.T, topicList string, data []byte) {
		topics := strings.Split(topicList, "|")
		const token = "0x00000000000000000000000000000000000000cc"
		_, _ = decodeTransfer(token, topics, data)
		_, _ = decodeTransferSingle(token, topics, data)
		_, _ = decodeTransferBatch(token, topics, data)
		_, _ = abiUintArray(data, 0)
		_, _ = abiUintArray(data, len(data))
		_ = abiString(data)
		_, _ = wordInt(word(data, 0))
		for _, s := range topics {
			_, _ = hexBig(s)
			_, _ = hexUint64(s)
			_, _ = hexBytes(s)
			_, _ = topicAddress(s)
			_ = IsAddress(s)
			_ = IsHash(s)
			_ = SelectorOf(s)
			_ = MethodName(s)
			_ = MethodSignature(s)
			_ = shortAddr(s)
		}
	})
}
