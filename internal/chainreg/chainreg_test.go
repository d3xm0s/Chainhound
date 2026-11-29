package chainreg

import (
	"strings"
	"testing"
)

func TestExplorerLinksCannotBeShapedByTheValue(t *testing.T) {
	const address = "0x28C6c06298d514Db089934071355E5743bf21d60"
	plain := AddressURL("ethereum", address)
	if !strings.HasPrefix(plain, "https://") || !strings.HasSuffix(plain, address) {
		t.Fatalf("an ordinary address must link as before: %q", plain)
	}
	const hash = "0x3ea0b30f7a0f83a414596f284e6e9a1270fcbcabab1c55426934320f1ac6055e"
	if link := TxURL("ethereum", hash); !strings.HasSuffix(link, hash) {
		t.Fatalf("an ordinary transaction must link as before: %q", link)
	}
	// identifiers of other networks keep the characters they are made of
	for _, value := range []string{"bitcoincash:qp3wjpa3tjlj042z2wv7hahsldgwhwy0rq9sywjpyy", "EQCD39VS5jcptHL8vMjEXrzGaRcCVYto7HUn4bpAOg8xqB2N", "0:83dfd552e63729b4"} {
		if segment, ok := linkSegment(value); !ok || segment != value {
			t.Errorf("linkSegment(%q) = %q, %v", value, segment, ok)
		}
	}
	// a base64 transaction id stays inside its path segment
	if segment, ok := linkSegment("aBc+/dEf="); !ok || strings.Contains(segment, "/") {
		t.Errorf("a slash must not open a new path segment: %q, %v", segment, ok)
	}

	for _, hostile := range []string{
		"", " ", "0xabc def", "0xabc\n", "0xabc\t", "ｆｕｌｌｗｉｄｔｈ", strings.Repeat("a", 300), "0x\x00",
	} {
		if link := AddressURL("ethereum", hostile); link != "" {
			t.Errorf("AddressURL(%q) = %q, want no link", hostile, link)
		}
		if link := TxURL("ethereum", hostile); link != "" {
			t.Errorf("TxURL(%q) = %q, want no link", hostile, link)
		}
	}
	for _, shaping := range []string{`0x") onmouseover="x`, "x](https://evil.example)", "../../login?next=//evil.example", "a`b", "a<b>", "x#frag", "x?y=1"} {
		// no link at all is fine too, what matters is that nothing leaves the segment
		link := AddressURL("ethereum", shaping)
		rest := strings.TrimPrefix(link, strings.TrimSuffix(plain, address))
		if strings.ContainsAny(rest, "\"`<>()[] /?#") {
			t.Errorf("AddressURL(%q) = %q: the value escaped its segment", shaping, link)
		}
	}
	if AddressURL("no-such-network", address) != "" || TxURL("no-such-network", hash) != "" {
		t.Error("an unknown network must give no link")
	}
}

func TestRegistryIsConsistent(t *testing.T) {
	seen := map[string]bool{}
	ids := map[int64]string{}
	for _, c := range All() {
		if c.Key == "" || c.Name == "" || c.Family == "" || c.Native == "" {
			t.Errorf("incomplete network: %+v", c)
		}
		if seen[c.Key] {
			t.Errorf("network %q is listed twice", c.Key)
		}
		seen[c.Key] = true
		if got, ok := ByKey(c.Key); !ok || got.Key != c.Key {
			t.Errorf("ByKey(%q) does not find its own network", c.Key)
		}
		if c.Family == FamilyEVM {
			if c.EVMID == 0 {
				t.Errorf("%s: an EVM network needs a chain id", c.Key)
			}
			if other, dup := ids[c.EVMID]; dup {
				t.Errorf("%s and %s share chain id %d", c.Key, other, c.EVMID)
			}
			ids[c.EVMID] = c.Key
		}
		for _, template := range []string{c.AddrURL, c.TxLinkURL} {
			if template != "" && (!strings.HasPrefix(template, "https://") || strings.Count(template, "%s") != 1) {
				t.Errorf("%s: explorer link %q must be https with one placeholder", c.Key, template)
			}
		}
		for _, endpoint := range c.RPC {
			if !strings.HasPrefix(endpoint, "https://") {
				t.Errorf("%s: RPC endpoint %q must be https", c.Key, endpoint)
			}
		}
	}
	if len(seen) < 20 {
		t.Errorf("only %d networks registered", len(seen))
	}
}
