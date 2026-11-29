package intel

import (
	"sort"
	"strings"
)

// name weights - which display name wins when several sources offer one
const (
	weightBuiltin    = 1000 // curated label shipped with the engine
	weightBlockscout = 500  // public name tag, the tag ordinal is added on top
	weightVerified   = 460  // names the source marks as verified
	weightPublic     = 440  // public tags of chain explorers
	weightCrossChain = 400  // name tag seen for the same address on Ethereum
	weightSanction   = 350  // entity the address is listed under
	weightProtocol   = 300  // organization or protocol behind the address
	weightUnverified = 250  // community supplied, not verified
	weightENS        = 100  // chosen by the holder
)

// categoryRank - the more severe category wins when sources disagree
var categoryRank = map[string]int{
	CatSanctioned: 8,
	CatExploit:    7,
	CatScam:       6,
	CatMixer:      5,
	CatExchange:   4,
	CatBridge:     3,
	CatDeFi:       2,
	CatService:    1,
}

var severityRank = map[string]int{SeverityHigh: 3, SeverityMedium: 2, SeverityLow: 1}

var tagKindRank = map[string]int{TagName: 0, TagCategory: 1, TagNote: 2}

// nameHint - a candidate display name with its preference weight
type nameHint struct {
	value  string
	weight int
}

// facts - what one source says about one address
type facts struct {
	names  []nameHint
	cats   []string
	tags   []Tag
	flags  []Flag
	ens    string
	listed bool // present on a government sanctions list
}

func (f *facts) empty() bool {
	return f == nil || (len(f.names) == 0 && len(f.cats) == 0 && len(f.tags) == 0 &&
		len(f.flags) == 0 && f.ens == "" && !f.listed)
}

// name - record a display name candidate together with its tag
func (f *facts) name(value string, weight int, source, detail string) {
	v := cleanName(value)
	if v == "" {
		return
	}
	f.names = append(f.names, nameHint{value: v, weight: weight})
	f.tags = append(f.tags, Tag{Kind: TagName, Value: v, Source: source, Detail: cleanDetail(detail)})
}

// category - record a normalized category hint
func (f *facts) category(cat string) {
	if _, ok := categoryRank[cat]; ok {
		f.cats = append(f.cats, cat)
	}
}

// tag - record a free-form statement of the source
func (f *facts) tag(kind, value, source, detail string) {
	v := cleanDetail(value)
	if kind != TagNote {
		v = cleanName(value)
	}
	if v == "" {
		return
	}
	f.tags = append(f.tags, Tag{Kind: kind, Value: v, Source: source, Detail: cleanDetail(detail)})
}

// flag - record a risk indicator
func (f *facts) flag(code, severity, source, detail string) {
	f.flags = append(f.flags, Flag{Code: code, Severity: severity, Source: source, Detail: cleanDetail(detail)})
}

// flagged - the source already raised this flag for the address
func (f *facts) flagged(code string) bool {
	for _, fl := range f.flags {
		if fl.Code == code {
			return true
		}
	}
	return false
}

// builder - folds the answers of every source into one entity
type builder struct {
	entity     *Entity
	names      []nameHint
	cats       []string
	builtinCat string
	listed     bool
	answered   map[string]bool
}

func newBuilder(address, chain string) *builder {
	return &builder{
		entity:   &Entity{Address: address, Chain: chain},
		answered: map[string]bool{},
	}
}

// ok - the source answered, with or without data
func (b *builder) ok(source string) { b.answered[source] = true }

// fail - the source could not be asked or broke while answering
func (b *builder) fail(source, reason string) {
	if b.entity.Errors == nil {
		b.entity.Errors = map[string]string{}
	}
	b.entity.Errors[source] = cleanDetail(reason)
}

// absorb - merge the facts of one source
func (b *builder) absorb(source string, f *facts) {
	if f.empty() {
		return
	}
	b.names = append(b.names, f.names...)
	if source == srcBuiltin {
		if len(f.cats) > 0 {
			b.builtinCat = f.cats[0]
		}
	} else {
		b.cats = append(b.cats, f.cats...)
	}
	b.listed = b.listed || f.listed
	b.entity.Tags = append(b.entity.Tags, f.tags...)
	b.entity.Flags = append(b.entity.Flags, f.flags...)
	if b.entity.ENS == "" {
		b.entity.ENS = f.ens
	}
}

// finish - pick the name and category, order and deduplicate everything else
func (b *builder) finish() *Entity {
	e := b.entity

	best := -1
	for _, n := range b.names {
		if n.weight > best {
			best, e.Name = n.weight, n.value
		}
	}

	// a curated category wins, except that a government sanctions listing
	// is never shown as anything milder
	switch {
	case b.listed:
		e.Category = CatSanctioned
	case b.builtinCat != "":
		e.Category = b.builtinCat
	default:
		e.Category = worstCategory(b.cats)
	}

	e.Tags = dedupeTags(e.Tags)
	e.Flags = dedupeFlags(e.Flags)

	e.Sources = e.Sources[:0]
	for _, info := range sourceInfos {
		if b.answered[info.Key] {
			e.Sources = append(e.Sources, info.Key)
		}
	}
	if len(e.Sources) == 0 {
		e.Sources = nil
	}
	if len(e.Errors) == 0 {
		e.Errors = nil
	}
	return e
}

// worstCategory - most severe category among the hints, empty when there are none
func worstCategory(cats []string) string {
	out, rank := "", 0
	for _, c := range cats {
		if r := categoryRank[c]; r > rank {
			out, rank = c, r
		}
	}
	return out
}

// dedupeTags - one tag per kind, value and source; names first, notes last
func dedupeTags(tags []Tag) []Tag {
	if len(tags) == 0 {
		return nil
	}
	seen := make(map[string]bool, len(tags))
	out := make([]Tag, 0, len(tags))
	for _, t := range tags {
		k := t.Kind + "|" + strings.ToLower(t.Value) + "|" + t.Source
		if seen[k] {
			continue
		}
		seen[k] = true
		out = append(out, t)
	}
	sort.SliceStable(out, func(i, j int) bool {
		return tagKindRank[out[i].Kind] < tagKindRank[out[j].Kind]
	})
	return out
}

// dedupeFlags - one flag per code and source, the gravest first
func dedupeFlags(flags []Flag) []Flag {
	if len(flags) == 0 {
		return nil
	}
	index := make(map[string]int, len(flags))
	out := make([]Flag, 0, len(flags))
	for _, f := range flags {
		k := f.Code + "|" + f.Source
		if i, dup := index[k]; dup {
			if severityRank[f.Severity] > severityRank[out[i].Severity] {
				out[i].Severity = f.Severity
			}
			if f.Detail != "" && !strings.Contains(out[i].Detail, f.Detail) {
				out[i].Detail = cleanDetail(strings.TrimPrefix(out[i].Detail+"; "+f.Detail, "; "))
			}
			continue
		}
		index[k] = len(out)
		out = append(out, f)
	}
	sort.SliceStable(out, func(i, j int) bool {
		si, sj := severityRank[out[i].Severity], severityRank[out[j].Severity]
		if si != sj {
			return si > sj
		}
		if out[i].Code != out[j].Code {
			return out[i].Code < out[j].Code
		}
		return sourceOrder[out[i].Source] < sourceOrder[out[j].Source]
	})
	return out
}
