// Package casefile is the investigator's notebook: a case holds the subjects
// under investigation, the links between them, notes split into facts and
// hypotheses, and archived web evidence. Cases live as plain JSON files and
// export to Markdown and to an Obsidian Canvas board.
package casefile

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/d3xm0s/chainhound/internal/chainreg"
	"github.com/d3xm0s/chainhound/internal/chains"
	"github.com/d3xm0s/chainhound/internal/store"
)

// Subject kinds
const (
	KindAddress = "address"
	KindTx      = "tx"
)

// Subject roles
const (
	RoleVictim       = "victim"
	RoleSuspect      = "suspect"
	RoleIntermediary = "intermediary"
	RoleExchange     = "exchange"
	RoleService      = "service"
	RoleOther        = "other"
)

// Note kinds - facts and hypotheses never share a list
const (
	NoteFact       = "fact"
	NoteHypothesis = "hypothesis"
	NoteTodo       = "todo"
)

// Case status values
const (
	StatusOpen   = "open"
	StatusClosed = "closed"
)

// Evidence status values
const (
	EvidencePending = "pending" // capture is running
	EvidenceSaved   = "saved"   // a fresh snapshot was made
	EvidenceFound   = "found"   // an earlier snapshot exists, a new one was not made
	EvidenceFailed  = "failed"  // no snapshot could be made or found
)

const (
	maxTitle   = 160
	maxText    = 8000
	maxLabel   = 120
	maxItems   = 2000
	maxCases   = 500
	fileSuffix = ".json"
)

// Subject - an address or a transaction under investigation
type Subject struct {
	ID         string `json:"id"`
	Kind       string `json:"kind"`
	Value      string `json:"value"`
	Chain      string `json:"chain"`
	Label      string `json:"label"`
	Role       string `json:"role"`
	Note       string `json:"note"`
	Added      int64  `json:"added"`
	Unverified bool   `json:"unverified,omitempty"` // manual address reference with no validated network encoding
}

// Relation - a directed link between two subjects
type Relation struct {
	ID    string `json:"id"`
	From  string `json:"from"` // subject id
	To    string `json:"to"`   // subject id
	Label string `json:"label"`
}

// Note - one statement of the investigator
type Note struct {
	ID   string `json:"id"`
	Kind string `json:"kind"`
	Text string `json:"text"`
	Time int64  `json:"time"`
}

// Evidence - a web page preserved for the case
type Evidence struct {
	ID           string `json:"id"`
	URL          string `json:"url"`
	Title        string `json:"title"`
	Status       string `json:"status"`
	Wayback      string `json:"wayback,omitempty"`       // snapshot link
	Captured     string `json:"captured,omitempty"`      // snapshot time, RFC 3339
	ArchiveToday string `json:"archive_today,omitempty"` // lookup link, snapshots there are made by hand
	Detail       string `json:"detail,omitempty"`        // outcome of the capture attempt
	Added        int64  `json:"added"`
}

// Case - one investigation file
type Case struct {
	ID        string     `json:"id"`
	Title     string     `json:"title"`
	Summary   string     `json:"summary"`
	Source    string     `json:"source"` // where the original report came from
	Status    string     `json:"status"`
	Created   int64      `json:"created"`
	Updated   int64      `json:"updated"`
	Subjects  []Subject  `json:"subjects"`
	Relations []Relation `json:"relations"`
	Notes     []Note     `json:"notes"`
	Evidence  []Evidence `json:"evidence"`
	Movements []Movement `json:"movements"`
}

// Brief - list entry of a case
type Brief struct {
	ID        string `json:"id"`
	Title     string `json:"title"`
	Status    string `json:"status"`
	Created   int64  `json:"created"`
	Updated   int64  `json:"updated"`
	Subjects  int    `json:"subjects"`
	Notes     int    `json:"notes"`
	Evidence  int    `json:"evidence"`
	Movements int    `json:"movements"`
}

// Errors returned to callers
var (
	ErrNotFound    = errors.New("case not found")
	ErrNoItem      = errors.New("item not found in the case")
	ErrCaptureBusy = errors.New("archive capture limit reached; retry after a pending capture finishes")
)

// Store - case files on disk
type Store struct {
	mu       sync.Mutex
	dir      string
	now      func() time.Time
	archiver Archiver
	captures map[[2]string]bool
}

// Open - case store under the data directory
func Open(dataDir string) (*Store, error) {
	dir, err := store.Sub(dataDir, "cases")
	if err != nil {
		return nil, err
	}
	return &Store{dir: dir, now: time.Now, captures: make(map[[2]string]bool)}, nil
}

func (s *Store) file(id string) (string, error) {
	if !store.SafeName(id) {
		return "", ErrNotFound
	}
	return filepath.Join(s.dir, id+fileSuffix), nil
}

// load - read one case, the caller holds the lock
func (s *Store) load(id string) (*Case, error) {
	path, err := s.file(id)
	if err != nil {
		return nil, err
	}
	var c Case
	found, err := store.ReadJSON(path, &c)
	if err != nil {
		return nil, err
	}
	if !found {
		return nil, ErrNotFound
	}
	c.ID = id
	for i := range c.Subjects {
		c.Subjects[i].checkReference()
	}
	for i := range c.Evidence {
		ev := &c.Evidence[i]
		if ev.Status == EvidencePending && s.captures[[2]string{id, ev.ID}] {
			continue
		}
		if ev.Status == EvidencePending {
			ev.Detail = "capture interrupted; retry to check the archive"
		}
		ev.validateReplay()
	}
	c.normalize()
	return &c, nil
}

// save - write one case, the caller holds the lock
func (s *Store) save(c *Case) error {
	path, err := s.file(c.ID)
	if err != nil {
		return err
	}
	c.Updated = s.now().Unix()
	return store.WriteJSON(path, c)
}

// normalize - nil slices become empty so the interface never sees null
func (c *Case) normalize() {
	if c.Subjects == nil {
		c.Subjects = []Subject{}
	}
	if c.Relations == nil {
		c.Relations = []Relation{}
	}
	if c.Movements == nil {
		c.Movements = []Movement{}
	}
	if c.Notes == nil {
		c.Notes = []Note{}
	}
	if c.Evidence == nil {
		c.Evidence = []Evidence{}
	}
	if c.Status != StatusClosed {
		c.Status = StatusOpen
	}
}

// List - every case, most recently updated first
func (s *Store) List() ([]Brief, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	entries, err := os.ReadDir(s.dir)
	if err != nil {
		return nil, err
	}
	out := []Brief{}
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, fileSuffix) || strings.HasPrefix(name, ".") {
			continue
		}
		c, err := s.load(strings.TrimSuffix(name, fileSuffix))
		if err != nil {
			continue // a damaged file must not hide the healthy ones
		}
		out = append(out, Brief{
			ID: c.ID, Title: c.Title, Status: c.Status, Created: c.Created, Updated: c.Updated,
			Subjects: len(c.Subjects), Notes: len(c.Notes), Evidence: len(c.Evidence), Movements: len(c.Movements),
		})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Updated != out[j].Updated {
			return out[i].Updated > out[j].Updated
		}
		return out[i].ID < out[j].ID
	})
	return out, nil
}

// Create - start a new case
func (s *Store) Create(title, summary, source string) (*Case, error) {
	return s.create(Case{Title: title, Summary: summary, Source: source}, "")
}

func (s *Store) create(c Case, key string) (*Case, error) {
	c.Title = clean(c.Title, maxTitle)
	if c.Title == "" {
		return nil, fmt.Errorf("a case needs a title")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	c.ID = slug(c.Title) + "-" + randomID(12)
	if key != "" {
		c.ID = "case-" + key
		existing, err := s.load(c.ID)
		if err == nil {
			for _, m := range existing.Movements {
				if m.ID == c.Movements[0].ID {
					return existing, nil
				}
			}
			return nil, fmt.Errorf("the create request already belongs to another transfer")
		}
		if !errors.Is(err, ErrNotFound) {
			return nil, err
		}
	}
	entries, err := os.ReadDir(s.dir)
	if err != nil {
		return nil, err
	}
	if len(entries) >= maxCases {
		return nil, fmt.Errorf("case limit reached (%d)", maxCases)
	}
	c.Summary, c.Source = cleanText(c.Summary), clean(c.Source, 500)
	c.Status, c.Created = StatusOpen, s.now().Unix()
	c.normalize()
	if err := s.save(&c); err != nil {
		return nil, err
	}
	return &c, nil
}

// Get - one case by id
func (s *Store) Get(id string) (*Case, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.load(id)
}

// Delete - remove a case file
func (s *Store) Delete(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	path, err := s.file(id)
	if err != nil {
		return err
	}
	if err := os.Remove(path); err != nil {
		if os.IsNotExist(err) {
			return ErrNotFound
		}
		return err
	}
	return nil
}

// Meta - editable header fields of a case, nil keeps the current value
type Meta struct {
	Title   *string `json:"title"`
	Summary *string `json:"summary"`
	Source  *string `json:"source"`
	Status  *string `json:"status"`
}

// Update - change the header of a case
func (s *Store) Update(id string, m Meta) (*Case, error) {
	return s.edit(id, func(c *Case) error {
		if m.Title != nil {
			t := clean(*m.Title, maxTitle)
			if t == "" {
				return fmt.Errorf("a case needs a title")
			}
			c.Title = t
		}
		if m.Summary != nil {
			c.Summary = cleanText(*m.Summary)
		}
		if m.Source != nil {
			c.Source = clean(*m.Source, 500)
		}
		if m.Status != nil {
			switch *m.Status {
			case StatusOpen, StatusClosed:
				c.Status = *m.Status
			default:
				return fmt.Errorf("status must be open or closed")
			}
		}
		return nil
	})
}

// edit - load, mutate and save a case under the lock
func (s *Store) edit(id string, fn func(*Case) error) (*Case, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	c, err := s.load(id)
	if err != nil {
		return nil, err
	}
	if err := fn(c); err != nil {
		return nil, err
	}
	if err := s.save(c); err != nil {
		return nil, err
	}
	return c, nil
}

var (
	reExternalAddr    = regexp.MustCompile(`^[A-Za-z0-9:_-]{24,110}$`)
	reExternalNetwork = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,31}$`)
	reSubjectTx       = regexp.MustCompile(`^(0x)?[A-Za-z0-9+/=_-]{32,128}$`)
)

func subjectAddressNetwork(address, hint string) (string, error) {
	hint = strings.ToLower(strings.TrimSpace(hint))
	if hint == "auto" {
		hint = ""
	}
	network, known := chainreg.ByKey(hint)
	// Case files can keep investigator-supplied references for networks that
	// Chainhound does not query. Never infer a supported network for those.
	if hint != "" && hint != chainreg.FamilyEVM && !known {
		if reExternalNetwork.MatchString(hint) && reExternalAddr.MatchString(address) {
			return hint, nil
		}
		return "", fmt.Errorf("invalid manual address reference")
	}
	value := chains.UserAddressOnNetwork(address, hint)
	if value == "" {
		return "", fmt.Errorf("unrecognized address format")
	}
	if known {
		return network.Key, nil
	}
	return chains.Detect(value), nil
}

func (s *Subject) checkReference() {
	s.Unverified = s.Kind == KindAddress && (s.Chain == "" || chains.UserAddressOnNetwork(s.Value, s.Chain) == "")
}

// AddSubject - put an address or a transaction into the case; a repeat updates it
func (s *Store) AddSubject(id string, in Subject) (*Case, error) {
	if _, err := checkRole(in.Role); err != nil {
		return nil, err
	}
	return s.edit(id, func(c *Case) error {
		_, err := c.addSubject(in, s.now().Unix())
		return err
	})
}

func (c *Case) addSubject(in Subject, now int64) (string, error) {
	in.Value = strings.TrimSpace(in.Value)
	switch in.Kind {
	case KindAddress, "":
		in.Kind = KindAddress
		network, err := subjectAddressNetwork(in.Value, in.Chain)
		if err != nil {
			return "", err
		}
		in.Chain = network
	case KindTx:
		if !reSubjectTx.MatchString(in.Value) {
			return "", fmt.Errorf("unrecognized transaction hash format")
		}
	default:
		return "", fmt.Errorf("subject kind must be address or tx")
	}
	in.Chain = clean(strings.ToLower(in.Chain), 32)
	in.Label = clean(in.Label, maxLabel)
	in.Note = cleanText(in.Note)
	in.Role = normRole(in.Role)
	in.checkReference()

	key := subjectKey(in)
	for i := range c.Subjects {
		if subjectKey(c.Subjects[i]) != key {
			continue
		}
		sub := &c.Subjects[i]
		if in.Label != "" {
			sub.Label = in.Label
		}
		if in.Note != "" {
			sub.Note = in.Note
		}
		if in.Chain != "" {
			sub.Chain = in.Chain
		}
		if in.Role != RoleOther || sub.Role == "" {
			sub.Role = in.Role
		}
		return sub.ID, nil
	}
	if len(c.Subjects) >= maxItems {
		return "", fmt.Errorf("the case holds the maximum number of subjects")
	}
	in.ID = randomID(4)
	in.Added = now
	c.Subjects = append(c.Subjects, in)
	return in.ID, nil
}

// SubjectPatch - editable fields of a subject, nil keeps the current value
type SubjectPatch struct {
	Label *string `json:"label"`
	Role  *string `json:"role"`
	Note  *string `json:"note"`
	Chain *string `json:"chain"`
}

// UpdateSubject - edit one subject
func (s *Store) UpdateSubject(id, subjectID string, p SubjectPatch) (*Case, error) {
	return s.edit(id, func(c *Case) error {
		for i := range c.Subjects {
			if c.Subjects[i].ID != subjectID {
				continue
			}
			if p.Label != nil {
				c.Subjects[i].Label = clean(*p.Label, maxLabel)
			}
			if p.Role != nil {
				role, err := checkRole(*p.Role)
				if err != nil {
					return err
				}
				c.Subjects[i].Role = role
			}
			if p.Note != nil {
				c.Subjects[i].Note = cleanText(*p.Note)
			}
			if p.Chain != nil {
				network := clean(strings.ToLower(*p.Chain), 32)
				if c.Subjects[i].Kind == KindAddress {
					checked, err := subjectAddressNetwork(c.Subjects[i].Value, *p.Chain)
					if err != nil {
						return err
					}
					network = clean(checked, 32)
				}
				c.Subjects[i].Chain = network
				c.Subjects[i].checkReference()
				key := subjectKey(c.Subjects[i])
				for j, other := range c.Subjects {
					if j != i && subjectKey(other) == key {
						return fmt.Errorf("this subject already exists on that network")
					}
				}
			}
			return nil
		}
		return ErrNoItem
	})
}

// RemoveSubject - drop a subject together with its relations
func (s *Store) RemoveSubject(id, subjectID string) (*Case, error) {
	return s.edit(id, func(c *Case) error {
		kept := c.Subjects[:0]
		found := false
		for _, sub := range c.Subjects {
			if sub.ID == subjectID {
				found = true
				continue
			}
			kept = append(kept, sub)
		}
		if !found {
			return ErrNoItem
		}
		c.Subjects = kept
		rels := c.Relations[:0]
		for _, r := range c.Relations {
			if r.From != subjectID && r.To != subjectID {
				rels = append(rels, r)
			}
		}
		c.Relations = rels
		return nil
	})
}

// AddRelation - link two subjects of the case
// checkRole - the role an investigator assigned, empty meaning "other". A
// misspelt role is refused: turned into "other" it would erase the assignment
// it was meant to change.
func checkRole(role string) (string, error) {
	typed := strings.ToLower(strings.TrimSpace(role))
	if typed == "" || typed == RoleOther {
		return RoleOther, nil
	}
	if known := normRole(typed); known != RoleOther {
		return known, nil
	}
	return "", fmt.Errorf("unknown role %q: use victim, suspect, intermediary, exchange, service or other", clean(role, 32))
}

// checkNoteKind - facts and hypotheses are kept apart on purpose, so a kind the
// model does not know is refused instead of being filed as a fact
func checkNoteKind(kind string) (string, error) {
	switch typed := strings.ToLower(strings.TrimSpace(kind)); typed {
	case "":
		return NoteFact, nil
	case NoteFact, NoteHypothesis, NoteTodo:
		return typed, nil
	}
	return "", fmt.Errorf("unknown note kind %q: use fact, hypothesis or todo", clean(kind, 32))
}

func (s *Store) AddRelation(id, from, to, label string) (*Case, error) {
	return s.edit(id, func(c *Case) error { return c.addRelation(from, to, label) })
}

func (c *Case) addRelation(from, to, label string) error {
	if from == to || !c.hasSubject(from) || !c.hasSubject(to) {
		return fmt.Errorf("a relation needs two different subjects of this case")
	}
	label = clean(label, maxLabel)
	for _, existing := range c.Relations {
		if existing.From == from && existing.To == to && existing.Label == label {
			return nil // already recorded: saying it twice adds nothing to the case
		}
	}
	if len(c.Relations) >= maxItems {
		return fmt.Errorf("the case holds the maximum number of relations")
	}
	c.Relations = append(c.Relations, Relation{ID: randomID(4), From: from, To: to, Label: label})
	return nil
}

// RemoveRelation - drop one relation
func (s *Store) RemoveRelation(id, relationID string) (*Case, error) {
	return s.edit(id, func(c *Case) error {
		for i, r := range c.Relations {
			if r.ID == relationID {
				c.Relations = append(c.Relations[:i], c.Relations[i+1:]...)
				return nil
			}
		}
		return ErrNoItem
	})
}

func (c *Case) hasSubject(id string) bool {
	for _, s := range c.Subjects {
		if s.ID == id {
			return true
		}
	}
	return false
}

// AddNote - record a fact, a hypothesis or an open task
func (s *Store) AddNote(id, kind, text string) (*Case, error) {
	kind, err := checkNoteKind(kind)
	if err != nil {
		return nil, err
	}
	return s.edit(id, func(c *Case) error { return c.addNote(kind, text, s.now().Unix()) })
}

func (c *Case) addNote(kind, text string, now int64) error {
	text = cleanText(text)
	if text == "" {
		return fmt.Errorf("a note needs text")
	}
	kind = normNote(kind)

	if len(c.Notes) >= maxItems {
		return fmt.Errorf("the case holds the maximum number of notes")
	}
	c.Notes = append(c.Notes, Note{ID: randomID(4), Kind: kind, Text: text, Time: now})
	return nil
}

// UpdateNote - rewrite a note or move it between facts and hypotheses
func (s *Store) UpdateNote(id, noteID string, kind, text *string) (*Case, error) {
	return s.edit(id, func(c *Case) error {
		for i := range c.Notes {
			if c.Notes[i].ID != noteID {
				continue
			}
			if text != nil {
				t := cleanText(*text)
				if t == "" {
					return fmt.Errorf("a note needs text")
				}
				c.Notes[i].Text = t
			}
			if kind != nil {
				checked, err := checkNoteKind(*kind)
				if err != nil {
					return err
				}
				c.Notes[i].Kind = checked
			}
			return nil
		}
		return ErrNoItem
	})
}

// RemoveNote - drop one note
func (s *Store) RemoveNote(id, noteID string) (*Case, error) {
	return s.edit(id, func(c *Case) error {
		for i, n := range c.Notes {
			if n.ID == noteID {
				c.Notes = append(c.Notes[:i], c.Notes[i+1:]...)
				return nil
			}
		}
		return ErrNoItem
	})
}

// Import - store a case received as a file; ids are regenerated, content is revalidated
func (s *Store) Import(in Case) (*Case, error) {
	if len(in.Subjects) > maxItems || len(in.Relations) > maxItems || len(in.Notes) > maxItems ||
		len(in.Movements) > maxItems || len(in.Evidence) > maxItems {
		return nil, fmt.Errorf("an imported case can hold up to %d items of each kind", maxItems)
	}
	c := Case{Title: in.Title, Summary: in.Summary, Source: in.Source}
	now := s.now().Unix()
	idMap := make(map[string]string, len(in.Subjects))
	for _, sub := range in.Subjects {
		// Older files could store an unscoped manual address. Preserve its
		// links when a re-export explicitly marks it as unverified.
		if sub.Unverified && sub.Kind == KindAddress && sub.Chain == "" && chains.UserAddress(sub.Value) == "" {
			sub.Chain = "unverified"
		}
		if id, err := c.addSubject(sub, now); err == nil {
			idMap[sub.ID] = id
		}
	}
	for _, r := range in.Relations {
		_ = c.addRelation(idMap[r.From], idMap[r.To], r.Label)
	}
	for _, n := range in.Notes {
		_ = c.addNote(n.Kind, n.Text, now)
	}
	for _, m := range in.Movements {
		if m.prepare() == nil {
			_ = c.addMovement(m)
		}
	}
	for _, prior := range in.Evidence {
		url := NormalizeURL(prior.URL)
		if url == "" {
			continue
		}
		ev := Evidence{ID: randomID(8), URL: url, Title: clean(prior.Title, maxLabel), Status: prior.Status,
			Wayback: prior.Wayback, Detail: clean(prior.Detail, 300), ArchiveToday: ArchiveTodayLookup(url), Added: now}
		ev.validateReplay()
		_ = c.addEvidence(ev)
	}
	return s.create(c, "")
}

func subjectKey(s Subject) string {
	value := s.Value
	if s.Kind == KindAddress && !s.Unverified {
		if address := chains.UserAddressOnNetwork(value, s.Chain); address != "" {
			value = address
		}
	} else if s.Kind == KindTx && (strings.HasPrefix(value, "0x") || strings.HasPrefix(value, "0X")) {
		value = strings.ToLower(value)
	}
	return s.Kind + "|" + s.Chain + "|" + value
}

func normRole(r string) string {
	switch strings.ToLower(strings.TrimSpace(r)) {
	case RoleVictim:
		return RoleVictim
	case RoleSuspect:
		return RoleSuspect
	case RoleIntermediary:
		return RoleIntermediary
	case RoleExchange:
		return RoleExchange
	case RoleService:
		return RoleService
	}
	return RoleOther
}

func normNote(k string) string {
	switch strings.ToLower(strings.TrimSpace(k)) {
	case NoteHypothesis:
		return NoteHypothesis
	case NoteTodo:
		return NoteTodo
	}
	return NoteFact
}

// clean - single-line text: no control characters, collapsed spaces, bounded length
func clean(s string, limit int) string {
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, s)
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > limit {
		s = strings.TrimSpace(string(r[:limit]))
	}
	return s
}

// cleanText - multi-line text: line breaks survive, other control characters do not
func cleanText(s string) string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.Map(func(r rune) rune {
		if r == '\n' || r == '\t' {
			return r
		}
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, s)
	s = strings.TrimSpace(s)
	if r := []rune(s); len(r) > maxText {
		s = string(r[:maxText])
	}
	return s
}

// slug - file-name-safe form of a title
func slug(title string) string {
	var b strings.Builder
	dash := false
	for _, r := range strings.ToLower(title) {
		switch {
		case (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9'):
			b.WriteRune(r)
			dash = false
		case b.Len() > 0 && !dash:
			b.WriteByte('-')
			dash = true
		}
		if b.Len() >= 40 {
			break
		}
	}
	out := strings.Trim(b.String(), "-")
	if out == "" {
		return "case"
	}
	return out
}

func randomID(nBytes int) string {
	buf := make([]byte, nBytes)
	if _, err := rand.Read(buf); err != nil {
		return fmt.Sprintf("%x", time.Now().UnixNano())
	}
	return hex.EncodeToString(buf)
}
