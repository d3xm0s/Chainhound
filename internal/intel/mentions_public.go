package intel

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"io"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/d3xm0s/chainhound/internal/chains"
	"github.com/d3xm0s/chainhound/internal/netx"
)

const (
	fpfDonationURL = "https://freedom.press/donate/cryptocurrency/"
	ic3BybitURL    = "https://www.ic3.gov/PSA/2025/PSA250226"
)

// Each source covers a specific document and only the networks it publishes.
func publicationSources(s subject) []mentionSource {
	var sources []mentionSource
	switch s.chain {
	case "ethereum", "bitcoin", "litecoin":
		sources = append(sources, mentionSource{name: "Freedom of the Press Foundation", read: readFPFDonation})
	}
	if s.chain == "ethereum" {
		sources = append(sources, mentionSource{name: "FBI IC3 · I-022625-PSA", read: readIC3Bybit})
	}
	return sources
}

func readFPFDonation(ctx context.Context, s subject) ([]Mention, error) {
	doc, err := client.GetBytes(ctx, fpfDonationURL, netx.WithTimeout(8*time.Second), netx.WithRetries(0))
	if err != nil {
		return nil, err
	}
	return fpfDonation(doc, s)
}

var mainElement = regexp.MustCompile(`(?is)<main\b[^>]*>.*?</main\s*>`)
var walletFieldID = regexp.MustCompile(`^wallet-address-[0-9]+$`)

var errPublicationFormat = errors.New("public address record unavailable")

func publicationDecoder(main []byte) *xml.Decoder {
	decoder := xml.NewDecoder(bytes.NewReader(main))
	decoder.Strict = false // published HTML includes boolean attributes such as readonly
	decoder.AutoClose = xml.HTMLAutoClose
	decoder.Entity = xml.HTMLEntity
	return decoder
}

func fpfDonation(doc []byte, s subject) ([]Mention, error) {
	network := map[string]string{"bitcoin": "Bitcoin", "ethereum": "Ethereum", "litecoin": "Litecoin"}[s.chain]
	main := mainElement.Find(doc)
	if network == "" || !bytes.Contains(main, []byte("Support Freedom of the Press Foundation")) ||
		!bytes.Contains(main, []byte("You can send cryptocurrency to any of our wallets listed below.")) {
		return nil, errPublicationFormat
	}

	decoder := publicationDecoder(main)
	var card string
	seen := false
	var matches []Mention
	for {
		token, err := decoder.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, errPublicationFormat
		}
		switch el := token.(type) {
		case xml.StartElement:
			switch el.Name.Local {
			case "script", "style", "template", "noscript":
				if err := decoder.Skip(); err != nil {
					return nil, errPublicationFormat
				}
			case "wallet-card":
				card = publicationAttr(el, "data-wallet-name")
			case "input":
				if card != network || publicationAttr(el, "aria-label") != network+" wallet address" {
					continue
				}
				id := publicationAttr(el, "id")
				published := publicationAttr(el, "value")
				value := chains.UserAddressOnNetwork(published, s.chain)
				if !walletFieldID.MatchString(id) || value == "" {
					return nil, errPublicationFormat
				}
				seen = true
				if value == s.canon {
					matches = append(matches, Mention{
						Kind: "published_address", Label: "Freedom of the Press Foundation",
						Address: published, Excerpt: "You can send cryptocurrency to any of our wallets listed below.\n" + network + " wallet address: " + published,
						URL: fpfDonationURL + "#" + id,
					})
				}
			}
		case xml.EndElement:
			if el.Name.Local == "wallet-card" {
				card = ""
			}
		}
	}
	if !seen {
		return nil, errPublicationFormat
	}
	return matches, nil
}

func publicationAttr(el xml.StartElement, key string) string {
	for _, attr := range el.Attr {
		if attr.Name.Local == key {
			return attr.Value
		}
	}
	return ""
}

func readIC3Bybit(ctx context.Context, s subject) ([]Mention, error) {
	doc, err := client.GetBytes(ctx, ic3BybitURL, netx.WithTimeout(8*time.Second), netx.WithRetries(0))
	if err != nil {
		return nil, err
	}
	return ic3Bybit(doc, s)
}

// Read only the list identified by the advisory's original scope. A different
// section mentioning the same address would not support this specific claim.
func ic3Bybit(doc []byte, s subject) ([]Mention, error) {
	const lead = "The following Ethereum addresses are holding or have held assets from the theft, and are operated by or closely connected to North Korean TraderTraitor actors:"
	main := mainElement.Find(doc)
	if s.chain != "ethereum" || !bytes.Contains(doc, []byte("Alert Number: I-022625-PSA")) ||
		!bytes.Contains(doc, []byte("North Korea Responsible for $1.5 Billion Bybit Hack")) {
		return nil, errPublicationFormat
	}
	decoder := publicationDecoder(main)
	var entries struct {
		Addresses []string `xml:"li"`
	}
	afterScope := false
	for {
		token, err := decoder.Token()
		if err != nil {
			return nil, errPublicationFormat
		}
		start, ok := token.(xml.StartElement)
		if !ok {
			continue
		}
		if afterScope && start.Name.Local == "ul" && publicationAttr(start, "class") == "addresses" {
			decoder.Strict = true // a truncated list cannot establish a negative result
			if err := decoder.DecodeElement(&entries, &start); err != nil || len(entries.Addresses) == 0 {
				return nil, errPublicationFormat
			}
			break
		}
		afterScope = false
		switch start.Name.Local {
		case "script", "style", "template", "noscript":
			if err := decoder.Skip(); err != nil {
				return nil, errPublicationFormat
			}
		case "p":
			var text string
			if err := decoder.DecodeElement(&text, &start); err != nil {
				return nil, errPublicationFormat
			}
			afterScope = strings.Join(strings.Fields(text), " ") == lead
		}
	}
	var match string
	for _, address := range entries.Addresses {
		address = strings.TrimSpace(address)
		if !reEVM.MatchString(address) {
			return nil, errPublicationFormat
		}
		if canonical(address) == s.canon {
			match = address
		}
	}
	if match == "" {
		return nil, nil
	}
	return []Mention{{Kind: "mention", Label: "Bybit / TraderTraitor (2025-02-26)", Address: match,
		Excerpt: "operated by or closely connected to North Korean TraderTraitor actors: " + match,
		URL:     ic3BybitURL + "#:~:text=" + url.QueryEscape(match)}}, nil
}
