package txscan

import (
	"os"
	"path/filepath"
	"testing"
)

// FuzzExplorerDocuments - no document an explorer could send for a
// transaction may crash its decoder: the answer is a transaction or an error.
// The content of a transaction is written by whoever sent it, so these
// decoders read hostile input by design.
func FuzzExplorerDocuments(f *testing.F) {
	files, _ := filepath.Glob(filepath.Join("testdata", "*.json"))
	for _, name := range files {
		if data, err := os.ReadFile(name); err == nil {
			f.Add(data)
		}
	}
	for _, doc := range []string{
		``, `null`, `[]`, `{}`, `[null]`, `{"result":null}`, `{"vin":[null],"vout":[null]}`, `{"data":{"events":{}}}`,
		`{"meta":null,"transaction":{"message":{"accountKeys":[]}}}`, `{"raw_data":{"contract":[{}]}}`,
		`{"raw_data":{"contract":[{"parameter":{"value":{"data":"a9059cbb"}}}]}}`, `{"in_msg":null,"out_msgs":[null]}`,
		`{"Account":1,"meta":{"AffectedNodes":[{}]}}`, `{"inputs":[{"addresses":null}],"outputs":[{"addresses":[]}]}`,
	} {
		f.Add([]byte(doc))
	}
	lookup := func(string) tronToken { return tronToken{} }
	f.Fuzz(func(t *testing.T, body []byte) {
		const id = "5a3d2f1e"
		_, _ = parseTonCenter(body, id, false)
		_, _ = parseTonAPI(body)
		_, _ = parseXRP(body)
		_, _ = parseEsplora("bitcoin", body)
		_, _ = parseEsplora("litecoin", body)
		_, _ = parseHaskoin("bitcoin-cash", body)
		_, _ = parseBlockcypher("dogecoin", body)
		_, _ = parse3xpl("dogecoin", "dogecoin-main", body)
		_, _ = parseSolana(id, body)
		_, _ = parseTron(body, body, lookup)
		_, _ = parseTron(body, nil, lookup)
	})
}

// FuzzQueries - whatever is typed into the inspector is classified without a crash
func FuzzQueries(f *testing.F) {
	for _, q := range []string{
		"", "0x", "0x3ea0b30f7a0f83a414596f284e6e9a1270fcbcabab1c55426934320f1ac6055e",
		"5VERv8NMvzbJMEkV8xnrLkEaWRtSz9CosKDYjCJjBRnbJLgp8uirBgmQpjKhoR4tjF3ZpRzrFmBV6UjKdiSZkQUW",
		"E3B0C44298FC1C149AFBF4C8996FB92427AE41E4649B934CA495991B7852B855", " tx ", "https://etherscan.io/tx/0xabc",
	} {
		f.Add(q, "")
		f.Add(q, "ethereum")
	}
	f.Fuzz(func(t *testing.T, query, chain string) {
		_, _ = parseBig(query)
		_, _ = makePlan(query, chain)
		_ = ValidHashForChain(query, chain)
	})
}
