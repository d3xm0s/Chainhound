package bridge

import (
	"os"
	"path/filepath"
	"testing"
)

// seedDocuments - recorded provider answers plus the shapes that most often
// break a decoder: wrong types, missing objects, truncated documents
func seedDocuments(f *testing.F) {
	f.Helper()
	files, _ := filepath.Glob(filepath.Join("testdata", "*.json"))
	for _, name := range files {
		if data, err := os.ReadFile(name); err == nil {
			f.Add(data)
		}
	}
	for _, doc := range []string{
		``, `null`, `[]`, `{}`, `[null]`, `{"data":null}`, `{"data":[null]}`, `{"result":{}}`, `"text"`, `0`,
		`{"messages":[{"decodedMessage":null}]}`, `{"actions":[{"in":[],"out":[]}]}`, `{"transfers":[{}]}`,
		`{"data":[{"source":{},"destination":null}]}`, `[{"originChainId":"x","depositId":-1}]`,
	} {
		f.Add([]byte(doc))
	}
}

// FuzzProviderDocuments - no document a bridge indexer could send may crash a
// decoder. The answer is either transfers or an error.
func FuzzProviderDocuments(f *testing.F) {
	seedDocuments(f)
	meta := &acrossMeta{
		tokens: map[string]acrossToken{},
		chains: map[int64]string{1: "ethereum", 8453: "base"},
	}
	f.Fuzz(func(t *testing.T, body []byte) {
		const hash = "0x3ea0b30f7a0f83a414596f284e6e9a1270fcbcabab1c55426934320f1ac6055e"
		_, _ = parseSocket(body, hash)
		_, _ = parseCCTP(body, hash)
		_, _ = parseSymbiosis(body)
		_, _ = parseMayanSwap(body)
		_, _ = parseMayanList(body)
		_ = parseDeBridgeChains(body)
		_, _ = parseAxelar(body)
		_, _ = parseAcrossSingle(body, meta)
		_, _ = parseAcrossList(body, meta)
		_, _ = parseAcrossSingle(body, nil)
		_ = parseAcrossTokens(body)
		_ = parseAcrossChains(body)
		_, _ = parseWormhole(body)
		_, _ = parseLiFiList(body)
		_, _ = parseRelay(body, hash)
		_, _ = parseChainflip(body)
		_, _ = parseLayerZero(body)
	})
}

// FuzzTransferCleanup - whatever a decoder produced goes through the same
// normalization before it reaches the interface
func FuzzTransferCleanup(f *testing.F) {
	f.Add("Across", "note", "https://example.org/x", "0xabc", "12.5", "1000000")
	f.Add("", "", "javascript:alert(1)", "", "", "")
	f.Add("<b>x</b>", "line\nbreak", "http://[::1", "0x", "NaN", "-1")
	f.Fuzz(func(t *testing.T, protocol, note, link, address, amount, raw string) {
		tr := Transfer{Protocol: protocol, Note: note, ExplorerURL: link,
			Source: Leg{Address: address, AmountRaw: raw}, Dest: Leg{Address: address, TxHash: raw}}
		finalize(&tr, ProviderInfo{Key: "fuzz", Name: "Fuzz"})
		_ = dropEmpty([]Transfer{tr})
		_ = parseInt(amount)
		_ = parseFloat(amount)
		_ = parseTime(amount)
		_, _, _ = decodeOFTPayload(raw, chainRef{Key: "ethereum", Name: "Ethereum"})
		_, _, _ = decodeOFTPayload(note, chainRef{Key: "solana", Name: "Solana"})
	})
}
