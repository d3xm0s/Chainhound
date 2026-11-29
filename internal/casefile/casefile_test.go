package casefile

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

// fakeArchive - scripted web archive
type fakeArchive struct {
	saveErr error
	latest  *Snapshot
	saved   *Snapshot
	done    chan struct{}
}

func (f *fakeArchive) Latest(context.Context, string) (*Snapshot, error) { return f.latest, nil }
func (f *fakeArchive) Save(context.Context, string) (*Snapshot, error) {
	defer func() {
		if f.done != nil {
			close(f.done)
		}
	}()
	return f.saved, f.saveErr
}
func (f *fakeArchive) History(context.Context, string) (*History, error) { return &History{}, nil }

func newStore(t *testing.T) *Store {
	t.Helper()
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// waitEvidence - poll until the background capture settles
func waitEvidence(t *testing.T, s *Store, id, evID string) Evidence {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		c, err := s.Get(id)
		if err != nil {
			t.Fatal(err)
		}
		for _, ev := range c.Evidence {
			if ev.ID == evID && ev.Status != EvidencePending {
				return ev
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("capture did not finish")
	return Evidence{}
}

func TestCaseLifecycle(t *testing.T) {
	s := newStore(t)
	if _, err := s.Create("   ", "", ""); err == nil {
		t.Fatal("empty title accepted")
	}
	c, err := s.Create("Bridge exploit: 4,200 ETH", "Funds left the bridge\nat 03:14 UTC.", "https://x.com/someone/status/1")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(c.ID, "bridge-exploit-4-200-eth-") || c.Status != StatusOpen {
		t.Fatalf("unexpected case header: %+v", c)
	}

	c, err = s.AddSubject(c.ID, Subject{Value: "0x098B716B8Aaf21512996dC57EB0615e2383E2f96", Label: "Exploiter", Role: "SUSPECT"})
	if err != nil {
		t.Fatal(err)
	}
	c, _ = s.AddSubject(c.ID, Subject{Value: "0x28C6c06298d514Db089934071355E5743bf21d60", Label: "Binance 14", Role: RoleExchange, Chain: "ethereum"})
	c, _ = s.AddSubject(c.ID, Subject{Kind: KindTx, Value: "0xc28fad5e8d5e0ce6a2eaf67b6687be5d58113e16be590824d6cfa1a94467d0b7", Chain: "ethereum"})
	if len(c.Subjects) != 3 || c.Subjects[0].Role != RoleSuspect || c.Subjects[0].Chain != "evm" {
		t.Fatalf("subjects: %+v", c.Subjects)
	}
	// same address in another letter case updates instead of duplicating
	c, _ = s.AddSubject(c.ID, Subject{Value: "0x098b716b8aaf21512996dc57eb0615e2383e2f96", Note: "moved funds within minutes"})
	if len(c.Subjects) != 3 || c.Subjects[0].Note == "" || c.Subjects[0].Label != "Exploiter" || c.Subjects[0].Role != RoleSuspect {
		t.Fatalf("merge on repeat failed: %+v", c.Subjects[0])
	}
	if _, err := s.AddSubject(c.ID, Subject{Value: "<script>alert(1)</script>"}); err == nil {
		t.Error("hostile subject accepted")
	}

	a, b := c.Subjects[0].ID, c.Subjects[1].ID
	if _, err := s.AddRelation(c.ID, a, a, "self"); err == nil {
		t.Error("self relation accepted")
	}
	if _, err := s.AddRelation(c.ID, a, "missing", ""); err == nil {
		t.Error("relation to a missing subject accepted")
	}
	c, err = s.AddRelation(c.ID, a, b, "cashout 1,200 ETH")
	if err != nil {
		t.Fatal(err)
	}

	c, _ = s.AddNote(c.ID, NoteFact, "Funds left the bridge in one transaction.")
	c, _ = s.AddNote(c.ID, NoteHypothesis, "The exchange account belongs to the exploiter.")
	c, _ = s.AddNote(c.ID, "TODO", "Request deposit records.")
	if len(c.Notes) != 3 || c.Notes[2].Kind != NoteTodo {
		t.Fatalf("notes: %+v", c.Notes)
	}

	// removing a subject removes its relations
	c, err = s.RemoveSubject(c.ID, b)
	if err != nil || len(c.Subjects) != 2 || len(c.Relations) != 0 {
		t.Fatalf("remove subject: %v %+v", err, c)
	}

	list, err := s.List()
	if err != nil || len(list) != 1 || list[0].Subjects != 2 || list[0].Notes != 3 {
		t.Fatalf("list: %v %+v", err, list)
	}
	closed := StatusClosed
	if c, err = s.Update(c.ID, Meta{Status: &closed}); err != nil || c.Status != StatusClosed {
		t.Fatalf("close: %v", err)
	}
	if err := s.Delete(c.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Get(c.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("deleted case still loads: %v", err)
	}
}

func TestIDsCannotEscapeTheDirectory(t *testing.T) {
	s := newStore(t)
	outside := filepath.Join(filepath.Dir(s.dir), "secret.json")
	if err := os.WriteFile(outside, []byte(`{"title":"leak"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"../secret", "..", "a/b", `..\secret`, "", ".hidden"} {
		if _, err := s.Get(id); !errors.Is(err, ErrNotFound) {
			t.Errorf("Get(%q) = %v, want ErrNotFound", id, err)
		}
		if err := s.Delete(id); !errors.Is(err, ErrNotFound) {
			t.Errorf("Delete(%q) = %v, want ErrNotFound", id, err)
		}
	}
	if _, err := os.Stat(outside); err != nil {
		t.Errorf("file outside the case directory was touched: %v", err)
	}
}

func TestEvidenceCapture(t *testing.T) {
	s := newStore(t)
	c, _ := s.Create("Phishing site", "", "")

	if _, _, err := s.AddEvidence(c.ID, "javascript:alert(1)", ""); err == nil {
		t.Fatal("hostile url accepted")
	}

	fresh := &Snapshot{URL: "https://web.archive.org/web/20240101000000/https://scam-site.example/claim", Time: "2024-01-01T00:00:00Z"}
	s.SetArchiver(&fakeArchive{saved: fresh})
	c, evID, err := s.AddEvidence(c.ID, "scam-site.example/claim", "Landing page")
	if err != nil {
		t.Fatal(err)
	}
	if c.Evidence[0].Status != EvidencePending || c.Evidence[0].URL != "https://scam-site.example/claim" {
		t.Fatalf("fresh evidence: %+v", c.Evidence[0])
	}
	ev := waitEvidence(t, s, c.ID, evID)
	if ev.Status != EvidenceSaved || ev.Wayback != fresh.URL || ev.Captured != fresh.Time {
		t.Fatalf("saved evidence: %+v", ev)
	}
	if _, _, err := s.AddEvidence(c.ID, "https://scam-site.example/claim", ""); err == nil {
		t.Error("duplicate evidence accepted")
	}

	// capture fails but an older snapshot exists
	old := &Snapshot{URL: "https://web.archive.org/web/20240101000000/https://gone.example/", Time: "2024-01-01T00:00:00Z"}
	s.SetArchiver(&fakeArchive{saveErr: errors.New("blocked by robots"), latest: old})
	_, evID, _ = s.AddEvidence(c.ID, "https://gone.example/", "")
	ev = waitEvidence(t, s, c.ID, evID)
	if ev.Status != EvidenceFound || ev.Wayback != old.URL || !strings.Contains(ev.Detail, "blocked by robots") {
		t.Fatalf("fallback evidence: %+v", ev)
	}

	s.SetArchiver(&fakeArchive{})
	_, evID, _ = s.AddEvidence(c.ID, "https://unconfirmed.example/", "")
	ev = waitEvidence(t, s, c.ID, evID)
	if ev.Status != EvidenceFailed || ev.Wayback != "" || ev.Captured != "" {
		t.Fatalf("unconfirmed request recorded as evidence: %+v", ev)
	}

	// nothing archived and capture fails
	s.SetArchiver(&fakeArchive{saveErr: errors.New("timeout")})
	_, evID, _ = s.AddEvidence(c.ID, "https://never.example/", "")
	ev = waitEvidence(t, s, c.ID, evID)
	if ev.Status != EvidenceFailed || ev.Wayback != "" || ev.Detail == "" {
		t.Fatalf("failed evidence: %+v", ev)
	}
}

func buildCase(t *testing.T, s *Store) *Case {
	t.Helper()
	c, _ := s.Create("Drainer | case", "Two wallets drained.", "")
	c, _ = s.AddSubject(c.ID, Subject{Value: "0x098B716B8Aaf21512996dC57EB0615e2383E2f96", Label: "Drainer", Role: RoleSuspect, Chain: "ethereum", Note: "uses a | pipe"})
	c, _ = s.AddSubject(c.ID, Subject{Value: "bc1qm34lsc65zpw79lxes69zkqmk6ee3ewf0j77s3h", Label: "Cold wallet", Role: RoleExchange})
	c, _ = s.AddRelation(c.ID, c.Subjects[0].ID, c.Subjects[1].ID, "5 BTC")
	c, _ = s.AddNote(c.ID, NoteFact, "First line\nsecond line")
	c, _ = s.AddNote(c.ID, NoteHypothesis, "Same operator as the 2025 case.")
	s.SetArchiver(&fakeArchive{saved: &Snapshot{URL: "https://web.archive.org/web/20240101000000/https://drainer.example/", Time: "2024-01-01T00:00:00Z"}})
	_, evID, _ := s.AddEvidence(c.ID, "https://drainer.example/", "Kit landing")
	waitEvidence(t, s, c.ID, evID)
	c, _ = s.Get(c.ID)
	return c
}

func TestMarkdownExport(t *testing.T) {
	c := buildCase(t, newStore(t))
	md := Markdown(c)
	for _, want := range []string{
		"# Drainer | case",
		"[`0x098B716B8Aaf21512996dC57EB0615e2383E2f96`](https://etherscan.io/address/0x098B716B8Aaf21512996dC57EB0615e2383E2f96)",
		"https://mempool.space/address/bc1qm34lsc65zpw79lxes69zkqmk6ee3ewf0j77s3h",
		"uses a \\| pipe",
		"- Drainer -> Cold wallet: 5 BTC",
		"## Facts", "## Hypotheses", "## Evidence",
		"Wayback Machine: https://web.archive.org/web/",
		"Archive.today: https://archive.ph/newest/https://drainer.example/",
	} {
		if !strings.Contains(md, want) {
			t.Errorf("markdown lacks %q", want)
		}
	}
	if strings.Contains(md, "## Open tasks") {
		t.Error("empty section rendered")
	}
	if strings.ContainsAny(md, "\u2014\u2013") {
		t.Error("long dash in the report")
	}
}

func TestCanvasExport(t *testing.T) {
	c := buildCase(t, newStore(t))
	exp, err := Render(c, FormatCanvas)
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Nodes []map[string]any `json:"nodes"`
		Edges []map[string]any `json:"edges"`
	}
	if err := json.Unmarshal(exp.Data, &doc); err != nil {
		t.Fatalf("canvas is not valid JSON: %v", err)
	}
	ids := map[string]bool{}
	for _, n := range doc.Nodes {
		id, _ := n["id"].(string)
		if id == "" || ids[id] {
			t.Errorf("missing or duplicate node id %q", id)
		}
		ids[id] = true
		switch n["type"] {
		case "text", "group":
		default:
			t.Errorf("node %s has type %v: pages must never be embedded", id, n["type"])
		}
		for _, k := range []string{"x", "y", "width", "height"} {
			if _, ok := n[k].(float64); !ok {
				t.Errorf("node %s lacks %s", id, k)
			}
		}
	}
	if len(doc.Edges) != 1 {
		t.Fatalf("got %d edges, want 1", len(doc.Edges))
	}
	e := doc.Edges[0]
	if !ids[e["fromNode"].(string)] || !ids[e["toNode"].(string)] || e["label"] != "5 BTC" {
		t.Errorf("edge does not connect existing nodes: %v", e)
	}
	for _, want := range []string{"g-suspect", "g-exchange", "n-fact", "n-hypothesis", "evidence", "case"} {
		if !ids[want] {
			t.Errorf("canvas lacks node %q", want)
		}
	}
}

func TestImportRevalidates(t *testing.T) {
	s := newStore(t)
	src := buildCase(t, s)
	raw, _ := Render(src, FormatJSON)
	var in Case
	if err := json.Unmarshal(raw.Data, &in); err != nil {
		t.Fatal(err)
	}
	in.Subjects = append(in.Subjects, Subject{ID: "x", Value: "../../etc/passwd"})
	in.Evidence = append(in.Evidence, Evidence{URL: "javascript:alert(1)"}, Evidence{URL: "https://ok.example/", Wayback: "https://evil.example/x", Status: EvidenceSaved})
	got, err := s.Import(in)
	if err != nil {
		t.Fatal(err)
	}
	if got.ID == src.ID {
		t.Error("import reused the source id")
	}
	if len(got.Subjects) != 2 || len(got.Relations) != 1 || len(got.Notes) != 2 {
		t.Fatalf("imported case: %d subjects, %d relations, %d notes", len(got.Subjects), len(got.Relations), len(got.Notes))
	}
	if len(got.Evidence) != 2 {
		t.Fatalf("imported evidence: %+v", got.Evidence)
	}
	for _, ev := range got.Evidence {
		if ev.Status == EvidencePending {
			t.Errorf("imported evidence started a capture: %+v", ev)
		}
		if strings.Contains(ev.Wayback, "evil.example") {
			t.Errorf("foreign archive link survived the import: %+v", ev)
		}
	}
}

func TestSubjectsRequireScopedAddressesAndKeepLegacyReferences(t *testing.T) {
	s := newStore(t)
	c, err := s.Create("Wallet records", "", "")
	if err != nil {
		t.Fatal(err)
	}
	const invalid = "1A1zP1eP5QGefi2DMPTfTL5SLmv7DivfNb"
	for _, hint := range []string{"", "auto", "bitcoin", "bitcoin\x00"} {
		if _, err := s.AddSubject(c.ID, Subject{Value: invalid, Chain: hint, Unverified: true}); err == nil {
			t.Fatalf("invalid BTC address accepted on %q", hint)
		}
	}
	c, err = s.AddNote(c.ID, NoteHypothesis, "Original unverified reference: "+invalid)
	if err != nil || len(c.Subjects) != 0 || len(c.Notes) != 1 {
		t.Fatalf("unable to keep raw text as a note: %+v %v", c, err)
	}
	// Store an old-format case containing a now-invalid unscoped address.
	c.Subjects = []Subject{{ID: "old", Kind: KindAddress, Value: invalid, Role: RoleOther}}
	if err := s.save(c); err != nil {
		t.Fatal(err)
	}
	c, err = s.Get(c.ID)
	if err != nil || len(c.Subjects) != 1 || !c.Subjects[0].Unverified || SubjectURL(c.Subjects[0]) != "" ||
		!strings.Contains(Markdown(c), "unverified address") {
		t.Fatalf("legacy record lost or treated as verified: %+v %v", c, err)
	}
	copy, err := s.Import(*c)
	if err != nil || len(copy.Subjects) != 1 || !copy.Subjects[0].Unverified || copy.Subjects[0].Value != invalid {
		t.Fatalf("unverified reference failed to round-trip: %+v %v", copy, err)
	}
}

func TestSubjectIdentityIncludesNetwork(t *testing.T) {
	s := newStore(t)
	c, err := s.Create("Cross-chain separation", "", "")
	if err != nil {
		t.Fatal(err)
	}
	const addr = "0x51E9d833Ecae4E8D9D8Be17300AEE6D3398C135D"
	if SubjectURL(Subject{Kind: KindAddress, Value: addr, Chain: "evm"}) != "" {
		t.Fatal("generic EVM subject linked to an unselected network")
	}
	for _, sub := range []Subject{
		{Chain: "base", Value: addr, Role: RoleSuspect, Label: "Base reference"},
		{Chain: "ethereum", Value: strings.ToLower(addr), Role: RoleVictim},
		{Chain: "eth", Value: addr, Note: "On Ethereum"},
	} {
		c, err = s.AddSubject(c.ID, sub)
		if err != nil {
			t.Fatal(err)
		}
	}
	if len(c.Subjects) != 2 || c.Subjects[0].Role != RoleSuspect || c.Subjects[0].Note != "" ||
		c.Subjects[1].Role != RoleVictim || c.Subjects[1].Note != "On Ethereum" || c.Subjects[1].Label != "" {
		t.Fatalf("metadata crossed networks: %+v", c.Subjects)
	}
	dest := "base"
	if _, err := s.UpdateSubject(c.ID, c.Subjects[1].ID, SubjectPatch{Chain: &dest}); err == nil {
		t.Fatal("network edit created duplicate identities")
	}
}

// Labels arrive from the chain and from public tags, notes are pasted from
// the pages of a suspect. Nothing in an exported report may load a remote
// resource on its own or turn into a link its author chose.
func TestExportsCarryForeignTextAsPlainCharacters(t *testing.T) {
	c := &Case{
		ID: "c1", Title: "Drainer ![t](https://tracker.example/title.png)", Status: StatusOpen, Created: 1, Updated: 1,
		Summary: "pasted <img src=https://tracker.example/s.png> text",
		Subjects: []Subject{
			{ID: "s1", Kind: KindAddress, Role: RoleSuspect, Chain: "ethereum", Value: "0x00000000000000000000000000000000000000aa",
				Label: "![x](https://tracker.example/p.png) [Claim refund](https://evil.example)", Note: "seen on <iframe src=//evil.example></iframe>"},
			{ID: "s2", Kind: KindAddress, Role: RoleVictim, Chain: "ethereum", Value: "0x00000000000000000000000000000000000000bb",
				Label: "USDT_fake*token*"},
		},
		Relations: []Relation{{ID: "r1", From: "s1", To: "s2", Label: "[proof](https://evil.example/proof)"}},
		Notes:     []Note{{ID: "n1", Kind: NoteFact, Text: "copied: ![pixel](https://tracker.example/n.gif)\n<script>fetch('//evil.example')</script>", Time: 1}},
		Evidence:  []Evidence{{ID: "e1", URL: "https://example.org/page", Title: "![e](https://tracker.example/e.png) [x](https://evil.example)", Status: EvidenceFailed}},
	}
	board, err := Canvas(c)
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Nodes []struct{ Text string }
		Edges []struct{ Label string }
	}
	if err := json.Unmarshal(board, &doc); err != nil {
		t.Fatal(err)
	}
	texts := map[string]string{"markdown": Markdown(c)}
	for i, n := range doc.Nodes {
		texts["canvas node "+string(rune('a'+i))] = n.Text
	}
	for _, e := range doc.Edges {
		texts["canvas edge"] = e.Label
	}
	image := regexp.MustCompile(`(^|[^\\])!\[`) // an image that is not escaped
	for where, text := range texts {
		for _, tag := range []string{"<img", "<iframe", "<script"} {
			if strings.Contains(text, tag) {
				t.Errorf("%s keeps the tag %q:\n%s", where, tag, text)
			}
		}
		if image.MatchString(text) {
			t.Errorf("%s would load an image when opened:\n%s", where, text)
		}
	}
	// names written by a third party keep their characters and lose their meaning
	for _, escaped := range []string{
		`\[Claim refund\](https://evil.example)`,                             // a label
		`\[proof\](https://evil.example/proof)`,                              // a relation
		`\!\[e\](https://tracker.example/e.png) \[x\](https://evil.example)`, // an evidence title
		`USDT\_fake\*token\*`,
	} {
		if !strings.Contains(texts["markdown"], escaped) {
			t.Errorf("the report must carry %s as plain characters:\n%s", escaped, texts["markdown"])
		}
		if !strings.Contains(string(board), strings.ReplaceAll(escaped, `\`, `\\`)) {
			t.Errorf("the board must carry %s as plain characters", escaped)
		}
	}

	// a value that is not an identifier gets no explorer link and cannot leave its code span
	hostile := *c
	hostile.Subjects = []Subject{{ID: "s9", Kind: KindAddress, Role: RoleSuspect, Chain: "ethereum", Value: "0xbb` ![v](https://tracker.example/v.png) `"}}
	if link := SubjectURL(hostile.Subjects[0]); link != "" {
		t.Errorf("a value with spaces must not be linked: %q", link)
	}
	if md := Markdown(&hostile); !strings.Contains(md, "`0xbb' ![v](https://tracker.example/v.png) '`") {
		t.Errorf("a hostile value escaped its code span:\n%s", md)
	}

	// the investigator still reads what was there
	md := texts["markdown"]
	for _, kept := range []string{"Claim refund", "USDT", "copied:", "pasted", "https://example.org/page"} {
		if !strings.Contains(md, kept) {
			t.Errorf("the report lost %q:\n%s", kept, md)
		}
	}
}

func TestWrongRoleOrNoteKindIsRefusedNotReplaced(t *testing.T) {
	s := newStore(t)
	c, err := s.Create("roles", "", "")
	if err != nil {
		t.Fatal(err)
	}
	const address = "0x098B716B8Aaf21512996dC57EB0615e2383E2f96"
	if _, err := s.AddSubject(c.ID, Subject{Value: address, Role: "suspekt"}); err == nil {
		t.Error("a misspelt role was accepted")
	}
	c, err = s.AddSubject(c.ID, Subject{Value: address, Role: "  Suspect "})
	if err != nil || c.Subjects[0].Role != RoleSuspect {
		t.Fatalf("%+v, %v", c, err)
	}
	subject := c.Subjects[0].ID
	// a typo in a later edit must not erase the role that was assigned
	typo := "intermediarry"
	if _, err := s.UpdateSubject(c.ID, subject, SubjectPatch{Role: &typo}); err == nil {
		t.Error("a misspelt role was accepted in an edit")
	}
	if c, _ = s.Get(c.ID); c.Subjects[0].Role != RoleSuspect {
		t.Errorf("the role was lost to a typo: %q", c.Subjects[0].Role)
	}
	other := ""
	if c, err = s.UpdateSubject(c.ID, subject, SubjectPatch{Role: &other}); err != nil || c.Subjects[0].Role != RoleOther {
		t.Errorf("an empty role resets it on purpose: %+v, %v", c.Subjects, err)
	}

	// a hypothesis must never be filed as a fact because its kind was misspelt
	if _, err := s.AddNote(c.ID, "hypotesis", "maybe the same owner"); err == nil {
		t.Error("an unknown note kind was accepted")
	}
	c, err = s.AddNote(c.ID, "Hypothesis", "maybe the same owner")
	if err != nil || len(c.Notes) != 1 || c.Notes[0].Kind != NoteHypothesis {
		t.Fatalf("%+v, %v", c.Notes, err)
	}
	wrong := "factt"
	if _, err := s.UpdateNote(c.ID, c.Notes[0].ID, &wrong, nil); err == nil {
		t.Error("an unknown note kind was accepted in an edit")
	}
	if c, _ = s.Get(c.ID); c.Notes[0].Kind != NoteHypothesis {
		t.Errorf("the note changed its kind: %q", c.Notes[0].Kind)
	}
	if c, err = s.AddNote(c.ID, "", "no kind given"); err != nil || c.Notes[1].Kind != NoteFact {
		t.Errorf("a note without a kind is a fact: %+v, %v", c.Notes, err)
	}
}

func TestRepeatedRelationIsRecordedOnce(t *testing.T) {
	s := newStore(t)
	c, _ := s.Create("relations", "", "")
	c, _ = s.AddSubject(c.ID, Subject{Value: "0x098B716B8Aaf21512996dC57EB0615e2383E2f96"})
	c, _ = s.AddSubject(c.ID, Subject{Value: "0x3Cffd56B47B7b41c56258D9C7731ABaDc360E073"})
	from, to := c.Subjects[0].ID, c.Subjects[1].ID
	for i := 0; i < 3; i++ {
		var err error
		if c, err = s.AddRelation(c.ID, from, to, "paid 5 ETH"); err != nil {
			t.Fatal(err)
		}
	}
	if len(c.Relations) != 1 {
		t.Fatalf("the same relation is stored %d times", len(c.Relations))
	}
	// another label or another direction is another statement
	c, _ = s.AddRelation(c.ID, from, to, "paid 7 ETH")
	c, _ = s.AddRelation(c.ID, to, from, "paid 5 ETH")
	if len(c.Relations) != 3 {
		t.Errorf("distinct relations: %d", len(c.Relations))
	}
}

func TestPagesOnPrivateAddressesAreNotEvidence(t *testing.T) {
	for raw, want := range map[string]string{
		"https://example.org/page":   "https://example.org/page",
		"example.org/claim":          "https://example.org/claim",
		"http://93.184.216.34/x":     "http://93.184.216.34/x",
		"http://127.0.0.1:8080/hub":  "",
		"http://192.168.1.10/router": "",
		"http://10.0.0.5/":           "",
		"http://169.254.169.254/":    "",
		"http://[::1]/":              "",
		"http://app.localhost/":      "",
		"http://localhost/":          "",
		"ftp://example.org/":         "",
	} {
		if got := NormalizeURL(raw); got != want {
			t.Errorf("NormalizeURL(%q) = %q, want %q", raw, got, want)
		}
	}
}
