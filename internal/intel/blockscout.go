package intel

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/d3xm0s/chainhound/internal/chainreg"
	"github.com/d3xm0s/chainhound/internal/netx"
	"github.com/d3xm0s/chainhound/internal/safe"
)

const (
	metadataURL   = "https://metadata.services.blockscout.com/api/v1/metadata"
	ensBatchURL   = "https://bens.services.blockscout.com/api/v1/1/addresses:batch-resolve-names"
	metadataChunk = 50
	ensChunk      = 100
	ethereumID    = 1
	crossChainTip = "seen on Ethereum mainnet for the same address"
)

// looseString - JSON value read as text whatever its type, decoding never fails
type looseString string

func (s *looseString) UnmarshalJSON(b []byte) error {
	var str string
	if json.Unmarshal(b, &str) == nil {
		*s = looseString(str)
		return nil
	}
	t := strings.TrimSpace(string(b))
	if t == "null" || strings.HasPrefix(t, "{") || strings.HasPrefix(t, "[") {
		*s = ""
		return nil
	}
	*s = looseString(t)
	return nil
}

// looseInt - JSON number or numeric string read as an integer, zero otherwise
type looseInt int

func (n *looseInt) UnmarshalJSON(b []byte) error {
	t := strings.Trim(strings.TrimSpace(string(b)), `"`)
	if f, err := strconv.ParseFloat(t, 64); err == nil && f > -1e9 && f < 1e9 {
		*n = looseInt(f)
		return nil
	}
	*n = 0
	return nil
}

// bsTag - one public tag of the metadata service
type bsTag struct {
	Slug    looseString     `json:"slug"`
	Name    looseString     `json:"name"`
	TagType looseString     `json:"tagType"`
	Ordinal looseInt        `json:"ordinal"`
	Meta    json.RawMessage `json:"meta"`
}

type bsMetadata struct {
	Addresses map[string]struct {
		Tags []bsTag `json:"tags"`
	} `json:"addresses"`
}

// bsMeta - the parts of a tag's free-form meta object worth showing
type bsMeta struct {
	info       []string
	tooltip    string
	data       string
	entity     string
	mainEntity string
	cexDeposit bool
}

// parseBsMeta - meta arrives as a JSON document packed into a string and may be broken
func parseBsMeta(raw json.RawMessage) bsMeta {
	var m bsMeta
	if len(raw) == 0 {
		return m
	}
	doc := []byte(raw)
	var packed string
	if json.Unmarshal(raw, &packed) == nil {
		doc = []byte(packed)
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal(doc, &fields) != nil {
		return m
	}
	text := func(key string) string {
		var s looseString
		if v, ok := fields[key]; ok {
			_ = json.Unmarshal(v, &s)
		}
		return string(s)
	}
	if v, ok := fields["info"]; ok {
		var list []looseString
		if json.Unmarshal(v, &list) == nil {
			for _, it := range list {
				m.info = append(m.info, string(it))
			}
		} else if one := text("info"); one != "" {
			m.info = []string{one}
		}
	}
	m.tooltip = text("tooltipDescription")
	m.data = text("data")
	_ = json.Unmarshal(fields["main_entity"], &m.mainEntity)
	m.entity = m.mainEntity
	if m.entity == "" {
		m.entity = text("projectName")
	}
	if v, ok := fields["cexDeposit"]; ok {
		var b bool
		_ = json.Unmarshal(v, &b)
		m.cexDeposit = b
	}
	return m
}

// line - meta condensed into one sentence for a tag or flag detail
func (m bsMeta) line() string {
	if len(m.info) > 0 {
		return joinClean(m.info, "; ", maxDetailRunes)
	}
	return cleanDetail(m.tooltip)
}

// tagClass - what a generic tag means in the engine's vocabulary
type tagClass struct {
	category string
	flag     string
	severity string
}

// keyword sets of the tag vocabulary, matched against slug tokens
var (
	wordsExploit  = wordSet("exploit exploiter exploiters attacker attackers hacker hackers hack heist thief stolen")
	wordsScam     = wordSet("scam scams scammer fraud fraudulent drainer drainers rugpull rug ponzi honeypot malicious impersonator")
	wordsNuisance = wordSet("fake spam")
	wordsMixer    = wordSet("mixer mixers mixing tumbler tornado")
	wordsDEX      = wordSet("dex dexes amm")
	wordsBridge   = wordSet("bridge bridges crosschain")
	wordsExchange = wordSet("exchange exchanges cex otc")
	wordsDeFi     = wordSet("defi lending yield staking restaking aggregator dao perpetuals perps router swap vault farming launchpad stablecoin synthetics options liquidity cdp borrowing")
	wordsService  = wordSet("token nft nfts gaming donate donation wallet multisig safe mev builder validator oracle payments infrastructure genesis burn deployer foundation treasury fund miner mining pool marketplace gambling casino merchant custody custodian relayer bot contract registrar charity airdrop faucet team vesting governance")
	exchangePairs = []string{"hot-wallet", "cold-wallet", "deposit-address", "deposit-wallet", "fiat-gateway"}
)

func wordSet(words string) map[string]bool {
	set := map[string]bool{}
	for _, w := range strings.Fields(words) {
		set[w] = true
	}
	return set
}

// classifyTag - map a source tag onto category and risk flag; order matters:
// the gravest reading of an ambiguous tag wins
func classifyTag(slug, name string) tagClass {
	s := strings.ToLower(strings.TrimSpace(slug))
	if s == "" {
		s = strings.ToLower(strings.TrimSpace(name))
	}
	tokens := strings.FieldsFunc(s, func(r rune) bool {
		return !(r >= 'a' && r <= 'z') && !(r >= '0' && r <= '9')
	})
	joined := strings.Join(tokens, "")
	dashed := strings.Join(tokens, "-")
	has := func(set map[string]bool) bool {
		for _, t := range tokens {
			if set[t] {
				return true
			}
		}
		return false
	}
	word := func(w string) bool {
		for _, t := range tokens {
			if t == w {
				return true
			}
		}
		return false
	}
	prefixed := func(p string) bool {
		for _, t := range tokens {
			if strings.HasPrefix(t, p) {
				return true
			}
		}
		return false
	}

	if word("victim") || word("victims") {
		return tagClass{} // the tag names who was robbed, not who did it
	}
	switch {
	case word("blocked") || word("frozen") || word("blacklisted"):
		// a custodial issuer froze the address; not the same as a sanctions listing
		return tagClass{"", FlagBlockedByIssuer, SeverityHigh}
	case strings.Contains(joined, "sanction") || word("ofac"):
		return tagClass{CatSanctioned, FlagSanctioned, SeverityHigh}
	case has(wordsExploit):
		return tagClass{CatExploit, FlagExploit, SeverityHigh}
	case prefixed("phish"):
		return tagClass{CatScam, FlagPhishing, SeverityHigh}
	case has(wordsScam):
		return tagClass{CatScam, FlagScam, SeverityHigh}
	case has(wordsNuisance):
		return tagClass{CatScam, FlagScam, SeverityMedium}
	case has(wordsMixer) || strings.HasPrefix(joined, "tornadocash"):
		return tagClass{CatMixer, FlagMixer, SeverityMedium}
	case has(wordsDEX) || (word("decentralized") && has(wordsExchange)):
		return tagClass{category: CatDeFi}
	case has(wordsBridge) || (word("cross") && word("chain")):
		return tagClass{category: CatBridge}
	case has(wordsExchange):
		return tagClass{category: CatExchange}
	}
	for _, pair := range exchangePairs {
		if strings.Contains(dashed, pair) {
			return tagClass{category: CatExchange}
		}
	}
	switch {
	case has(wordsDeFi):
		return tagClass{category: CatDeFi}
	case has(wordsService):
		return tagClass{category: CatService}
	}
	return tagClass{}
}

// absorbBsTags - translate metadata tags into facts
// cross marks tags found on Ethereum while another EVM chain was asked.
// Class tags are read before name tags: a risk a class tag already states is
// not repeated just because a name mentions it too.
func absorbBsTags(f *facts, tags []bsTag, cross bool) {
	note := func(detail string) string {
		if !cross {
			return detail
		}
		if detail == "" {
			return crossChainTip
		}
		return detail + " - " + crossChainTip
	}

	type parsed struct {
		kind  string
		name  string
		class tagClass
		meta  bsMeta
		ord   int
	}
	items := make([]parsed, 0, len(tags))
	for _, t := range tags {
		p := parsed{
			kind: strings.ToLower(string(t.TagType)),
			name: cleanName(string(t.Name)),
			meta: parseBsMeta(t.Meta),
			ord:  int(t.Ordinal),
		}
		p.class = classifyTag(string(t.Slug), p.name)
		if p.kind == "name" && (p.class.flag == FlagSanctioned || p.class.flag == FlagBlockedByIssuer) {
			p.kind = "generic" // a list membership dressed up as a name tag
		}
		items = append(items, p)
	}

	for _, p := range items {
		switch p.kind {
		case "name":
			// second pass
		case "note":
			f.tag(TagNote, p.meta.data, srcBlockscout, note(""))
		case "token_reputation":
			verdict := strings.ToLower(cleanName(p.meta.data))
			if verdict == "" || verdict == "ok" {
				continue
			}
			f.flag(FlagScam, SeverityMedium, srcBlockscout, note("token reputation: "+verdict))
			f.category(CatScam)
		default:
			if p.name == "" {
				continue
			}
			detail := p.meta.line()
			if detail == "" && p.meta.entity != "" {
				detail = "entity " + cleanDetail(p.meta.entity)
			}
			if p.class.category == "" && p.class.flag == "" && p.kind == "protocol" {
				f.name(p.name, weightProtocol, srcBlockscout, note("protocol or organization behind the address"))
				continue
			}
			f.tag(TagCategory, p.name, srcBlockscout, note(detail))
			f.category(p.class.category)
			if p.class.flag != "" {
				if detail == "" {
					detail = "tagged " + p.name
				}
				f.flag(p.class.flag, p.class.severity, srcBlockscout, note(detail))
			}
		}
	}

	for _, p := range items {
		if p.kind != "name" || p.name == "" {
			continue
		}
		weight := weightBlockscout
		if cross {
			weight = weightCrossChain
		}
		if p.ord > 0 {
			if p.ord > 99 {
				p.ord = 99
			}
			weight += p.ord
		}
		detail := p.meta.line()
		if p.meta.entity != "" {
			detail = strings.TrimSuffix("entity "+cleanName(p.meta.entity)+"; "+detail, "; ")
		}
		f.name(p.name, weight, srcBlockscout, note(detail))
		f.category(p.class.category)
		if p.class.flag != "" && !f.flagged(p.class.flag) {
			f.flag(p.class.flag, p.class.severity, srcBlockscout, note("name tag "+p.name))
		}
		if p.meta.cexDeposit {
			f.category(CatExchange)
		}
	}
}

// bsChainID - chain id the metadata service is asked for
func bsChainID(chain string) int64 {
	if c, ok := chainreg.ByKey(chain); ok && c.EVMID != 0 {
		return c.EVMID
	}
	return ethereumID
}

// fetchBsTags - public tags for a set of addresses on one chain, keyed by canonical address
func fetchBsTags(ctx context.Context, chainID int64, addrs []string, extra ...netx.Option) (map[string][]bsTag, error) {
	out := make(map[string][]bsTag, len(addrs))
	var firstErr error
	opts := append([]netx.Option{netx.WithTimeout(8 * time.Second), netx.WithRetries(remoteRetries)}, extra...)
	for start := 0; start < len(addrs); start += metadataChunk {
		if err := ctx.Err(); err != nil {
			return out, err
		}
		end := start + metadataChunk
		if end > len(addrs) {
			end = len(addrs)
		}
		var resp bsMetadata
		err := client.GetJSON(ctx, bsMetadataURL(chainID, strings.Join(addrs[start:end], ",")), &resp, opts...)
		if err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		for addr, entry := range resp.Addresses {
			out[strings.ToLower(addr)] = entry.Tags
		}
	}
	return out, firstErr
}

func bsMetadataURL(chainID int64, addresses string) string {
	v := url.Values{}
	v.Set("addresses", addresses)
	v.Set("chainId", strconv.FormatInt(chainID, 10))
	return metadataURL + "?" + v.Encode()
}

// queryBlockscout - public tags of the Blockscout metadata service
// labels are richest on Ethereum, so other EVM chains also consult mainnet
// for the same address and mark what came from there
func queryBlockscout(ctx context.Context, q *query) (map[string]*facts, error) {
	addrs := q.canons()
	chainID := bsChainID(q.chain)

	var (
		wg               sync.WaitGroup
		primary, mainnet map[string][]bsTag
		errPrimary       error
	)
	wg.Add(1)
	go func() {
		defer wg.Done()
		defer safe.Recover(func(f error) { errPrimary = f })
		primary, errPrimary = fetchBsTags(ctx, chainID, addrs)
	}()
	if chainID != ethereumID {
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer safe.Recover(nil)
			mainnet, _ = fetchBsTags(ctx, ethereumID, addrs)
		}()
	}
	wg.Wait()

	out := map[string]*facts{}
	for _, a := range addrs {
		f := &facts{}
		absorbBsTags(f, primary[a], false)
		if extra := unseenTags(primary[a], mainnet[a]); len(extra) > 0 {
			absorbBsTags(f, extra, true)
		}
		if !f.empty() {
			out[a] = f
		}
	}
	return out, errPrimary
}

// unseenTags - tags of the second set the first one does not already carry
func unseenTags(have, more []bsTag) []bsTag {
	if len(more) == 0 {
		return nil
	}
	seen := make(map[string]bool, len(have))
	for _, t := range have {
		seen[string(t.TagType)+"|"+string(t.Slug)] = true
	}
	var out []bsTag
	for _, t := range more {
		if !seen[string(t.TagType)+"|"+string(t.Slug)] {
			out = append(out, t)
		}
	}
	return out
}

// queryENS uses Ethereum's batch reverse lookup to limit forward checks to named accounts.
func queryENS(ctx context.Context, q *query) (map[string]*facts, error) {
	if q.chain != "ethereum" {
		return nil, errNotCovered
	}
	addrs := q.canons()
	names := map[string]string{}
	failed := map[string]error{}
	for start := 0; start < len(addrs); start += ensChunk {
		batch := addrs[start:min(start+ensChunk, len(addrs))]
		var resp struct {
			Names map[string]string `json:"names"`
		}
		err := client.PostJSON(ctx, ensBatchURL, map[string][]string{"addresses": batch}, &resp,
			netx.WithTimeout(6*time.Second), netx.WithRetries(remoteRetries))
		if err == nil && resp.Names == nil {
			err = errors.New("missing ENS batch results")
		}
		if err != nil {
			for _, addr := range batch {
				failed[addr] = err
			}
			continue
		}
		candidates := make(map[string]string, len(resp.Names))
		for addr, name := range resp.Names {
			candidates[strings.ToLower(addr)] = name
		}
		for _, addr := range batch {
			if name := candidates[addr]; name != "" {
				names[addr] = name
			}
		}
	}
	var pending []subject
	for _, s := range q.subjects {
		if names[s.canon] != "" || failed[s.canon] != nil {
			pending = append(pending, s)
		}
	}
	return perAddress(ctx, pending, 5, func(ctx context.Context, s subject) (*facts, error) {
		if err := failed[s.canon]; err != nil {
			return nil, err
		}
		name, err := confirmForwardENS(ctx, names[s.canon], s.canon)
		if err != nil || name == "" {
			return nil, err
		}
		f := &facts{ens: name}
		f.name(name, weightENS, srcENS, "forward-confirmed primary ENS name, set by the holder")
		return f, nil
	})
}
