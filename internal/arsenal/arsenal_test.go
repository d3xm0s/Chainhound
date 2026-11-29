package arsenal

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/d3xm0s/chainhound/internal/chainreg"
)

const fixture = `{"version":1,"categories":[{"key":"sample","name":{"en":"Sample","ru":"Пример"}}],"tools":[{"id":"fixture","name":"Fixture","category":"sample","url":"https://resource.example","templates":[{"kind":"address","pattern":"https://resource.example/{slug}/{address}","slugs":{"ethereum":"eth","solana":""}},{"kind":"tx","explorer":true},{"kind":"url","pattern":"https://archive.example/path/{url}"},{"kind":"query","pattern":"https://query.example/ip?q={q}","selector":"ip"},{"kind":"query","pattern":"https://query.example/number?q={q}","selector":"numeric_id"}]}]}`

func writeFixture(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "catalog.json")
	if err := os.WriteFile(path, []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestLoadAndResolve(t *testing.T) {
	c, err := Load(writeFixture(t, fixture))
	if err != nil {
		t.Fatal(err)
	}
	if c.Categories[0].Name.RU != "Пример" || c.Tools[0].URL != "https://resource.example" {
		t.Fatal("catalog text and landing URL did not round-trip")
	}
	addr := "0x" + strings.Repeat("a", 40)
	tx := "0x" + strings.Repeat("1", 64)
	tests := []struct {
		ctx  Context
		want []Link
	}{
		{Context{Address: addr, Chain: "evm"}, []Link{{KindAddress, "https://resource.example/eth/" + addr}}},
		{Context{Address: addr, Chain: "base"}, []Link{}},
		{Context{Address: strings.Repeat("Z", 32), Chain: "solana"}, []Link{{KindAddress, "https://resource.example//" + strings.Repeat("Z", 32)}}},
		{Context{Tx: tx, Chain: "base"}, []Link{{KindTx, chainreg.TxURL("base", tx)}}},
		{Context{URL: "subject.example/path?q=1"}, []Link{{KindURL, "https://archive.example/path/https://subject.example/path?q=1"}}},
		{Context{Query: "192.0.2.10"}, []Link{{KindQuery, "https://query.example/ip?q=192.0.2.10"}}},
		{Context{Query: "123456789012345678"}, []Link{{KindQuery, "https://query.example/number?q=123456789012345678"}}},
		{Context{Query: "12345"}, []Link{}},
	}
	for _, test := range tests {
		rows := c.Resolve(test.ctx)
		if len(rows) != 1 || !reflect.DeepEqual(rows[0].Links, test.want) {
			t.Errorf("Resolve(%+v) = %+v, want %+v", test.ctx, rows, test.want)
		}
	}
}

func TestEmptyChainMaskAndRepeatedURLs(t *testing.T) {
	const addr = "0x1111111111111111111111111111111111111111"
	link := Template{Kind: KindAddress, Pattern: "https://resource.example/{address}"}
	deny := link
	deny.Slugs = map[string]string{}
	data, err := json.Marshal(deny)
	if err != nil {
		t.Fatal(err)
	}
	var restored Template
	if err := json.Unmarshal(data, &restored); err != nil || restored.Slugs == nil {
		t.Fatal("empty chain mask must remain distinct from no chain mask")
	}
	if got := linksFor(Tool{Templates: []Template{restored}}, Context{Address: addr}); len(got) != 0 {
		t.Fatalf("empty chain mask accepted a subject: %+v", got)
	}
	if got := linksFor(Tool{Templates: []Template{link, link}}, Context{Address: addr}); len(got) != 1 {
		t.Fatalf("duplicate links were not removed: %+v", got)
	}
}

func TestInvalidCatalog(t *testing.T) {
	for _, raw := range []string{
		"", "{", "null", fixture + "{}",
		strings.Replace(fixture, `"version":1`, `"version":2`, 1),
		strings.Replace(fixture, `"category":"sample"`, `"category":"missing"`, 1),
		strings.Replace(fixture, "https://resource.example", "file://resource.example", 1),
		strings.Replace(fixture, "https://resource.example/{slug}", "http://resource.example/{slug}", 1),
		strings.Replace(fixture, "{address}", "{misspelled}", 1),
		strings.Replace(fixture, `"selector":"ip"`, `"selector":"unknown"`, 1),
		strings.Replace(fixture, `"selector":"ip"`, `"private-unexpected-field":"sample"`, 1),
		strings.Replace(fixture, `"tools":[`, `"tools":[{"id":"fixture","name":"Another","category":"sample"},`, 1),
		strings.Replace(fixture, `"categories":[`, `"categories":[{"key":"sample","name":{"en":"Another"}},`, 1),
	} {
		if c, err := Load(writeFixture(t, raw)); err == nil || c != nil {
			t.Errorf("invalid catalog accepted: %s", raw)
		} else if strings.Contains(err.Error(), "private-unexpected-field") || strings.Contains(err.Error(), "resource.example") {
			t.Errorf("error exposed catalog text: %v", err)
		}
	}
	missing := filepath.Join(t.TempDir(), "missing.json")
	if _, err := Load(missing); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("missing catalog error = %v", err)
	}
}

func TestCleanAndEscape(t *testing.T) {
	for _, raw := range []string{"javascript:alert(1)", "file:///etc/passwd", "http://user:pw@host.example/", "https://localonly"} {
		if got := NormalizeURL(raw); got != "" {
			t.Errorf("NormalizeURL(%q) = %q", raw, got)
		}
	}
	ctx := Context{Address: "bad address", Tx: "../../bad", Query: "a\nb"}.Clean()
	if ctx != (Context{}) {
		t.Fatalf("invalid subject survived cleaning: %+v", ctx)
	}
	got := linksFor(Tool{Templates: []Template{{Kind: KindQuery, Pattern: "https://query.example/?q={q}"}}}, Context{Query: "a & b"})
	if len(got) != 1 || got[0].URL != "https://query.example/?q=a+%26+b" {
		t.Fatalf("query was not escaped: %+v", got)
	}
}
