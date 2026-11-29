package intel

import (
	"strings"
	"testing"
)

const fpfTestETH = "0xC423F8aEDf1753Bc0ab58e455B0b5421CafE949e"

func TestDonationMentionRequiresPublishedWalletField(t *testing.T) {
	input := `<input id="wallet-address-3" readonly aria-label="Ethereum wallet address" value="` + fpfTestETH + `"/>`
	page := `<main><h1>Support Freedom of the Press Foundation</h1><p>You can send cryptocurrency to any of our wallets listed below.</p><wallet-card data-wallet-name="Ethereum">` +
		input + `</wallet-card></main>`
	s := classify("ethereum", strings.ToLower(fpfTestETH))
	rows, err := fpfDonation([]byte(page), s)
	if err != nil || len(rows) != 1 || rows[0].Kind != "published_address" || rows[0].Address != fpfTestETH ||
		rows[0].URL != fpfDonationURL+"#wallet-address-3" {
		t.Fatalf("published record: %+v, %v", rows, err)
	}
	other := "0x1234567890123456789012345678901234567890"
	// A valid page with the subject only in a note has no matching address.
	noteOnly := strings.Replace(page, input, strings.ReplaceAll(input, fpfTestETH, other)+"<p>"+fpfTestETH+"</p>", 1)
	rows, err = fpfDonation([]byte(noteOnly), s)
	if err != nil || len(rows) != 0 {
		t.Fatalf("unrelated mention matched the wallet field: %+v, %v", rows, err)
	}
	for _, doc := range []string{
		`<main>Sign in to read</main>`,
		strings.Replace(page, "Ethereum wallet address", "Bitcoin wallet address", 1),
		strings.Replace(page, "wallet-address-3", "login", 1),
		strings.Replace(page, input, "<template>"+input+"</template>", 1),
		strings.Replace(page, fpfTestETH, fpfTestETH+"1234", 1),
	} {
		if rows, err := fpfDonation([]byte(doc), s); err == nil || len(rows) != 0 {
			t.Fatalf("unverifiable page accepted: %+v, %v", rows, err)
		}
	}
	if sources := publicationSources(classify("base", fpfTestETH)); len(sources) != 0 {
		t.Fatal("Ethereum publication was applied to Base")
	}
}

func TestDonationRejectsMixedCaseBech32Record(t *testing.T) {
	for _, tc := range []struct{ network, address string }{
		{"Bitcoin", addrBTCPlain},
		{"Litecoin", "ltc1qenf7zag3wk5cje5rtxha8wpa8gxdend67mqruc"},
	} {
		s := classify(strings.ToLower(tc.network), tc.address)
		page := func(published string) []byte {
			return []byte(`<main><h1>Support Freedom of the Press Foundation</h1><p>You can send cryptocurrency to any of our wallets listed below.</p><wallet-card data-wallet-name="` +
				tc.network + `"><input id="wallet-address-1" aria-label="` + tc.network + ` wallet address" value="` + published + `"/></wallet-card></main>`)
		}
		rows, err := fpfDonation(page(strings.ToUpper(tc.address)), s)
		if err != nil || len(rows) != 1 {
			t.Fatalf("uniformly uppercase %s record: %v, %v", tc.network, rows, err)
		}
		mixed := strings.ToUpper(tc.address[:1]) + tc.address[1:]
		rows, err = fpfDonation(page(mixed), s)
		if err != errPublicationFormat || len(rows) != 0 {
			t.Fatalf("accepted malformed %s record: %v, %v", tc.network, rows, err)
		}
	}
}

func TestIC3MentionsOnlyAddressesInAdvisoryList(t *testing.T) {
	const address = "0x51E9d833Ecae4E8D9D8Be17300AEE6D3398C135D"
	const other = "0x1234567890123456789012345678901234567890"
	const doc = "<header>Alert Number: I-022625-PSA</header><h1>North Korea Responsible for $1.5 Billion Bybit Hack</h1>" +
		"<main><p>The following Ethereum addresses are holding or have held assets from the theft, and are operated by or closely connected to North Korean TraderTraitor actors:</p>" +
		`<ul class="addresses"><li>` + address + "</li></ul><p>" + other + "</p></main>"
	rows, err := ic3Bybit([]byte(doc), classify("ethereum", strings.ToLower(address)))
	if err != nil || len(rows) != 1 || rows[0].Kind != "mention" || !strings.Contains(rows[0].Excerpt, "or closely connected") ||
		rows[0].URL != ic3BybitURL+"#:~:text="+address {
		t.Fatalf("unexpected IC3 mention: %+v, %v", rows, err)
	}
	rows, err = ic3Bybit([]byte(doc), classify("ethereum", other))
	if err != nil || len(rows) != 0 {
		t.Fatalf("out-of-scope address: %+v, %v", rows, err)
	}
	for _, doc := range []string{
		"", strings.ReplaceAll(doc, "I-022625-PSA", "Archived"),
		strings.Replace(doc, `class="addresses"`, `class="unrelated"`, 1),
		strings.Replace(doc, "<ul", "<!--<ul", 1), strings.Replace(doc, "<p>The following", "<template><p>The following", 1), strings.Replace(doc, "</li></ul>", "</li>", 1), strings.Replace(doc, address, address+"f", 1),
	} {
		if rows, err := ic3Bybit([]byte(doc), classify("ethereum", address)); err == nil || len(rows) != 0 {
			t.Fatalf("unverifiable advisory: %+v, %v", rows, err)
		}
	}
}
