package casefile

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/d3xm0s/chainhound/internal/chainreg"
)

// Export formats
const (
	FormatMarkdown = "md"
	FormatCanvas   = "canvas"
	FormatJSON     = "json"
)

// Export - a rendered case ready to download
type Export struct {
	Name        string
	ContentType string
	Data        []byte
}

// Render - produce the case in the requested format
func Render(c *Case, format string) (*Export, error) {
	switch format {
	case FormatMarkdown, "markdown":
		return &Export{Name: c.ID + ".md", ContentType: "text/markdown; charset=utf-8", Data: []byte(Markdown(c))}, nil
	case FormatCanvas:
		data, err := Canvas(c)
		if err != nil {
			return nil, err
		}
		return &Export{Name: c.ID + ".canvas", ContentType: "application/json", Data: data}, nil
	case FormatJSON:
		data, err := json.MarshalIndent(c, "", "  ")
		if err != nil {
			return nil, err
		}
		return &Export{Name: c.ID + ".json", ContentType: "application/json", Data: append(data, '\n')}, nil
	}
	return nil, fmt.Errorf("unknown export format %q", format)
}

// roleOrder - reading order of a case: who lost, who took, where it went
var roleOrder = []string{RoleVictim, RoleSuspect, RoleIntermediary, RoleExchange, RoleService, RoleOther}

var roleTitle = map[string]string{
	RoleVictim: "Victims", RoleSuspect: "Suspects", RoleIntermediary: "Intermediaries",
	RoleExchange: "Exchanges", RoleService: "Services", RoleOther: "Other subjects",
}

// SubjectURL - explorer page of a subject, empty when the network is unknown
func SubjectURL(s Subject) string {
	s.checkReference()
	if s.Unverified {
		return ""
	}
	if s.Kind == KindTx {
		return chainreg.TxURL(s.Chain, s.Value)
	}
	return chainreg.AddressURL(s.Chain, s.Value)
}

func stamp(unix int64) string {
	if unix <= 0 {
		return "-"
	}
	return time.Unix(unix, 0).UTC().Format("2006-01-02 15:04 UTC")
}

func displayName(s Subject) string {
	if s.Label != "" {
		return s.Label
	}
	return shorten(s.Value)
}

func shorten(v string) string {
	if len(v) <= 20 {
		return v
	}
	return v[:10] + "..." + v[len(v)-6:]
}

// mdCell - text inside a table cell: no pipes, no line breaks
func mdCell(s string) string {
	s = strings.ReplaceAll(s, "|", "\\|")
	return strings.Join(strings.Fields(s), " ")
}

// A report is opened in viewers that render Markdown and fetch what it embeds.
// Labels and names come from the chain and from public tags, that is from
// whoever is being investigated, and notes are often pasted from their pages.
// An image or a tag in such text would call the host of a suspect the moment
// the report is opened, and a link would lead wherever its author wanted.

var (
	inertMarkdown = strings.NewReplacer(`\`, `\\`, "`", "\\`", "*", `\*`, "_", `\_`, "[", `\[`, "]", `\]`,
		"<", "&lt;", ">", "&gt;", "|", `\|`, "!", `\!`, "#", `\#`, "~", `\~`)
	quietMarkdown = strings.NewReplacer("![", `!\[`, "<", "&lt;")
)

// inert - one line that renders as the characters it is made of: nothing in
// it becomes a link, an image or markup
func inert(s string) string {
	return inertMarkdown.Replace(strings.Join(strings.Fields(s), " "))
}

// quiet - text of the investigator, kept as written except for what a viewer
// would load on its own: embedded images and raw HTML
func quiet(s string) string { return quietMarkdown.Replace(s) }

// Markdown readers interpret punctuation in raw URLs, including in nested links.
var escapeURLText = strings.NewReplacer("(", "%28", ")", "%29", "[", "%5B", "]", "%5D", "!", "%21",
	"<", "%3C", ">", "%3E", "\\", "%5C", " ", "%20", "\n", "%0A", "\r", "%0D", "\t", "%09", "\"", "%22", "`", "%60")

// code - a value as inline code that cannot end the code span early
func code(s string) string { return "`" + strings.ReplaceAll(s, "`", "'") + "`" }

// mdBlock - multi-line text as list continuation lines
func mdBlock(s, indent string) string {
	return strings.ReplaceAll(s, "\n", "\n"+indent)
}

// Markdown - the case as a report: header, subjects, flow, notes, evidence
func Markdown(c *Case) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# %s\n\n", quiet(c.Title))
	fmt.Fprintf(&b, "- Status: %s\n", c.Status)
	fmt.Fprintf(&b, "- Opened: %s\n", stamp(c.Created))
	fmt.Fprintf(&b, "- Updated: %s\n", stamp(c.Updated))
	if c.Source != "" {
		fmt.Fprintf(&b, "- Source: %s\n", quiet(c.Source))
	}
	b.WriteString("\n")

	if c.Summary != "" {
		b.WriteString("## Summary\n\n" + quiet(c.Summary) + "\n\n")
	}

	b.WriteString("## Subjects\n\n")
	if len(c.Subjects) == 0 {
		b.WriteString("No subjects recorded.\n\n")
	} else {
		b.WriteString("| Role | Kind | Label | Value | Network | Note |\n|---|---|---|---|---|---|\n")
		for _, role := range roleOrder {
			for _, s := range c.Subjects {
				if s.Role != role {
					continue
				}
				value := code(s.Value)
				if u := SubjectURL(s); u != "" {
					value = "[" + code(s.Value) + "](" + u + ")"
				}
				fmt.Fprintf(&b, "| %s | %s | %s | %s | %s | %s |\n",
					s.Role, subjectKindLabel(s), inert(s.Label), value, inert(chainreg.Name(s.Chain)), mdCell(quiet(s.Note)))
			}
		}
		b.WriteString("\n")
	}

	if len(c.Movements) > 0 {
		b.WriteString("## Transfers\n\n")
		for _, m := range c.Movements {
			b.WriteString(m.movementText() + "\n\n")
			if u := m.explorerURL(); u != "" {
				fmt.Fprintf(&b, "[Transaction](%s)\n\n", u)
			}
		}
	}
	if len(c.Relations) > 0 {
		b.WriteString("## Flow\n\n")
		byID := map[string]Subject{}
		for _, s := range c.Subjects {
			byID[s.ID] = s
		}
		for _, r := range c.Relations {
			from, okFrom := byID[r.From]
			to, okTo := byID[r.To]
			if !okFrom || !okTo {
				continue
			}
			line := fmt.Sprintf("- %s -> %s", inert(displayName(from)), inert(displayName(to)))
			if r.Label != "" {
				line += ": " + inert(r.Label)
			}
			b.WriteString(line + "\n")
		}
		b.WriteString("\n")
	}

	section := func(title, kind string, checkbox bool) {
		var items []Note
		for _, n := range c.Notes {
			if n.Kind == kind {
				items = append(items, n)
			}
		}
		if len(items) == 0 {
			return
		}
		b.WriteString("## " + title + "\n\n")
		for _, n := range items {
			prefix := "- "
			if checkbox {
				prefix = "- [ ] "
			}
			fmt.Fprintf(&b, "%s%s (%s)\n", prefix, mdBlock(quiet(n.Text), "  "), stamp(n.Time))
		}
		b.WriteString("\n")
	}
	section("Facts", NoteFact, false)
	section("Hypotheses", NoteHypothesis, false)
	section("Open tasks", NoteTodo, true)

	if len(c.Evidence) > 0 {
		b.WriteString("## Evidence\n\n")
		for _, ev := range c.Evidence {
			title := ev.Title
			if title == "" {
				title = ev.URL
			}
			fmt.Fprintf(&b, "- %s\n  - Original: %s\n", inert(title), escapeURLText.Replace(ev.URL))
			switch {
			case ev.Wayback != "" && ev.Captured != "":
				fmt.Fprintf(&b, "  - Wayback Machine: %s (captured %s)\n", escapeURLText.Replace(ev.Wayback), inert(ev.Captured))
			case ev.Wayback != "":
				fmt.Fprintf(&b, "  - Wayback Machine: %s\n", escapeURLText.Replace(ev.Wayback))
			default:
				fmt.Fprintf(&b, "  - Wayback Machine: no snapshot (%s)\n", inert(ev.Status))
			}
			if ev.ArchiveToday != "" {
				fmt.Fprintf(&b, "  - Archive.today: %s\n", escapeURLText.Replace(ev.ArchiveToday))
			}
		}
		b.WriteString("\n")
	}

	return strings.TrimSuffix(b.String(), "\n")
}

// canvasNode - JSON Canvas node, the open format Obsidian Canvas reads
type canvasNode struct {
	ID     string `json:"id"`
	Type   string `json:"type"`
	X      int    `json:"x"`
	Y      int    `json:"y"`
	Width  int    `json:"width"`
	Height int    `json:"height"`
	Text   string `json:"text,omitempty"`
	Label  string `json:"label,omitempty"`
	Color  string `json:"color,omitempty"`
}

type canvasEdge struct {
	ID       string `json:"id"`
	FromNode string `json:"fromNode"`
	FromSide string `json:"fromSide,omitempty"`
	ToNode   string `json:"toNode"`
	ToSide   string `json:"toSide,omitempty"`
	ToEnd    string `json:"toEnd,omitempty"`
	Label    string `json:"label,omitempty"`
}

type canvasDoc struct {
	Nodes []canvasNode `json:"nodes"`
	Edges []canvasEdge `json:"edges"`
}

// roleColor - canvas preset colors: 1 red, 2 orange, 3 yellow, 4 green, 5 cyan, 6 purple
var roleColor = map[string]string{
	RoleVictim: "5", RoleSuspect: "1", RoleIntermediary: "2", RoleExchange: "4", RoleService: "6",
}

const (
	cardW   = 400
	cardGap = 24
	colGap  = 90
	pad     = 24
	headerH = 46
)

// Canvas - the case as a board: one column per role, notes and evidence below.
// Evidence is written as text with links, never as an embedded page: the board
// must not load a hostile site when the investigator opens it.
func Canvas(c *Case) ([]byte, error) {
	doc := canvasDoc{Nodes: []canvasNode{}, Edges: []canvasEdge{}}

	head := "# " + quiet(c.Title) + "\n\nstatus: " + c.Status + " - opened " + stamp(c.Created)
	if c.Source != "" {
		head += "\n\nsource: " + quiet(c.Source)
	}
	if c.Summary != "" {
		head += "\n\n" + quiet(c.Summary)
	}
	headH := 120 + 22*strings.Count(head, "\n")
	doc.Nodes = append(doc.Nodes, canvasNode{ID: "case", Type: "text", X: 0, Y: -headH - 80, Width: 2*cardW + colGap, Height: headH, Text: head})

	x, bottom := 0, 0
	for _, role := range roleOrder {
		var members []Subject
		for _, s := range c.Subjects {
			if s.Role == role {
				members = append(members, s)
			}
		}
		if len(members) == 0 {
			continue
		}
		y := headerH + pad
		var cards []canvasNode
		for _, s := range members {
			text, h := subjectCard(s)
			cards = append(cards, canvasNode{
				ID: "s-" + s.ID, Type: "text", X: x + pad, Y: y, Width: cardW, Height: h,
				Text: text, Color: roleColor[role],
			})
			y += h + cardGap
		}
		groupH := y - cardGap + pad
		doc.Nodes = append(doc.Nodes, canvasNode{
			ID: "g-" + role, Type: "group", X: x, Y: 0, Width: cardW + 2*pad, Height: groupH,
			Label: roleTitle[role], Color: roleColor[role],
		})
		doc.Nodes = append(doc.Nodes, cards...)
		if groupH > bottom {
			bottom = groupH
		}
		x += cardW + 2*pad + colGap
	}

	have := map[string]bool{}
	for _, s := range c.Subjects {
		have[s.ID] = true
	}
	for _, r := range c.Relations {
		if !have[r.From] || !have[r.To] {
			continue
		}
		doc.Edges = append(doc.Edges, canvasEdge{
			ID: "r-" + r.ID, FromNode: "s-" + r.From, FromSide: "right",
			ToNode: "s-" + r.To, ToSide: "left", ToEnd: "arrow", Label: inert(r.Label),
		})
	}

	// notes and evidence sit under the subject columns
	y := bottom + 120
	nx := 0
	if len(c.Movements) > 0 {
		my := y
		for _, m := range c.Movements {
			text := "## Transfer\n\n" + m.movementText()
			height := 115 + 26*strings.Count(text, "\n") + 14*len(text)/50
			doc.Nodes = append(doc.Nodes, canvasNode{ID: "m-" + m.ID, Type: "text", X: nx, Y: my, Width: cardW + 2*pad, Height: height, Text: text, Color: "5"})
			my += height + cardGap
		}
		nx += cardW + 2*pad + colGap
	}
	for _, grp := range []struct{ title, kind, color string }{
		{"Facts", NoteFact, "4"}, {"Hypotheses", NoteHypothesis, "3"}, {"Open tasks", NoteTodo, "6"},
	} {
		var lines []string
		for _, n := range c.Notes {
			if n.Kind == grp.kind {
				lines = append(lines, "- "+mdBlock(quiet(n.Text), "  ")+" ("+stamp(n.Time)+")")
			}
		}
		if len(lines) == 0 {
			continue
		}
		text := "## " + grp.title + "\n\n" + strings.Join(lines, "\n")
		h := 110 + 26*strings.Count(text, "\n") + 14*len(text)/52
		doc.Nodes = append(doc.Nodes, canvasNode{
			ID: "n-" + grp.kind, Type: "text", X: nx, Y: y, Width: cardW + 2*pad, Height: h, Text: text, Color: grp.color,
		})
		nx += cardW + 2*pad + colGap
	}

	if len(c.Evidence) > 0 {
		var lines []string
		for _, ev := range c.Evidence {
			title := ev.Title
			if title == "" {
				title = ev.URL
			}
			line := "- **" + inert(title) + "**\n  - original: " + escapeURLText.Replace(ev.URL)
			if ev.Wayback != "" {
				line += "\n  - [Wayback Machine](" + escapeURLText.Replace(ev.Wayback) + ")"
				if ev.Captured != "" {
					line += " captured " + inert(ev.Captured)
				}
			}
			if ev.ArchiveToday != "" {
				line += "\n  - [Archive.today](" + escapeURLText.Replace(ev.ArchiveToday) + ")"
			}
			lines = append(lines, line)
		}
		text := "## Evidence\n\n" + strings.Join(lines, "\n")
		h := 110 + 26*strings.Count(text, "\n")
		doc.Nodes = append(doc.Nodes, canvasNode{
			ID: "evidence", Type: "text", X: nx, Y: y, Width: cardW + 2*pad + 120, Height: h, Text: text,
		})
	}

	return json.MarshalIndent(doc, "", "  ")
}

// subjectCard - text and height of one subject on the board
func subjectCard(s Subject) (string, int) {
	var b strings.Builder
	if s.Label != "" {
		b.WriteString("**" + inert(s.Label) + "**\n")
	}
	b.WriteString(code(s.Value) + "\n")
	meta := subjectKindLabel(s)
	if name := chainreg.Name(s.Chain); name != "" {
		meta += " - " + inert(name)
	}
	b.WriteString(meta)
	if u := SubjectURL(s); u != "" {
		b.WriteString(" - [explorer](" + u + ")")
	}
	if s.Note != "" {
		b.WriteString("\n\n" + quiet(s.Note))
	}
	text := b.String()
	h := 96 + 24*strings.Count(text, "\n") + 22*(len(s.Value)/40) + 14*len(s.Note)/48
	return text, h
}

func subjectKindLabel(s Subject) string {
	s.checkReference()
	if s.Unverified {
		return "unverified address"
	}
	return s.Kind
}
