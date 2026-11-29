package intel

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/d3xm0s/chainhound/internal/tonaddr"
)

// FuzzListDocuments - sanction lists, blocklists and tag documents are
// downloaded from third parties. None of them may crash the loader.
func FuzzListDocuments(f *testing.F) {
	files, _ := filepath.Glob(filepath.Join("testdata", "*"))
	for _, name := range files {
		if data, err := os.ReadFile(name); err == nil {
			f.Add(data)
		}
	}
	for _, doc := range []string{
		``, `null`, `[]`, `{}`, `{"addresses":{"0x":{"tags":[null]}}}`, `{"addresses":{"0x":{"tags":[{"meta":"x","ordinal":"y"}]}}}`,
		"1,\"X\",-0- ,\"-0-\"\n", "\"unterminated", "0x098B716B8Aaf21512996dC57EB0615e2383E2f96\n\n#x\n",
	} {
		f.Add([]byte(doc))
	}
	f.Fuzz(func(t *testing.T, body []byte) {
		_, _ = parseSDN(body, body)
		_, _ = parseSDN(body, nil)
		_ = parseAddressList(body)
		_ = parseBsMeta(body)
		var meta bsMetadata
		if json.Unmarshal(body, &meta) == nil {
			for _, entry := range meta.Addresses {
				fresh := &facts{}
				absorbBsTags(fresh, entry.Tags, false)
				absorbBsTags(fresh, entry.Tags, true)
				_ = fresh.empty()
			}
		}
	})
}

// FuzzSubjects - addresses and host names typed by the investigator or found in a transaction
func FuzzSubjects(f *testing.F) {
	for _, s := range []string{
		"", "0x098B716B8Aaf21512996dC57EB0615e2383E2f96", "TV6MuMXfmLbBqPZvBHdwFsDnQeVfnmiuSi", "bc1qm34lsc65zpw79lxes69zkqmk6ee3ewf0j77s3h",
		"EQCD39VS5jcptHL8vMjEXrzGaRcCVYto7HUn4bpAOg8xqB2N", "0:83dfd552e63729b472fcbcc8c45ebcc6691702558b68ec7527e1ba403a0f31a8", "rEb8TK3gBgk5auZkwc6sHnwrGVJH8DuaLh",
		"wallet.example.org", "https://a.b.c/path?x=1", "xn--80ak6aa92e.com", "..", "a..b", "[::1]:80", "user@host", "\x00", "ＵＳＤＣ",
	} {
		f.Add(s, "")
		f.Add(s, "ethereum")
		f.Add(s, "ton")
	}
	f.Fuzz(func(t *testing.T, text, hint string) {
		_ = classify(hint, text)
		_ = hostChain(text)
		_ = cleanName(text)
		_ = cleanDetail(text)
		_ = classifyTag(text, hint)
		_, _ = tonaddr.Canonical(text)
	})
}
