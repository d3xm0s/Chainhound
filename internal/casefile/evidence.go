package casefile

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/url"
	"strings"
	"time"

	"github.com/d3xm0s/chainhound/internal/netx"
	"github.com/d3xm0s/chainhound/internal/osint"
	"github.com/d3xm0s/chainhound/internal/safe"
)

// Snapshot - one archived copy of a page
type Snapshot struct {
	URL  string `json:"url"`  // link to the archived copy
	Time string `json:"time"` // capture time, RFC 3339
}

// History - what the archive holds for a page
type History struct {
	URL          string    `json:"url"`
	First        *Snapshot `json:"first,omitempty"`
	Last         *Snapshot `json:"last,omitempty"`
	Months       []string  `json:"months"`        // months with at least one capture, YYYY-MM
	Calendar     string    `json:"calendar"`      // archive page listing every capture
	ArchiveToday string    `json:"archive_today"` // lookup link on the second archive
	SubmitToday  string    `json:"submit_today"`  // manual capture link on the second archive
}

// Archiver - the web archive behind evidence capture
type Archiver interface {
	Latest(ctx context.Context, pageURL string) (*Snapshot, error) // nil snapshot when nothing is archived
	Save(ctx context.Context, pageURL string) (*Snapshot, error)
	History(ctx context.Context, pageURL string) (*History, error)
}

// Wayback - Archiver over the Internet Archive
type Wayback struct{}

const waybackStamp = "20060102150405"

// captureTimeout - Save Page Now renders the page before answering
const captureTimeout = 100 * time.Second

// Latest - most recent capture of a page, nil when the archive has none
func (Wayback) Latest(ctx context.Context, pageURL string) (*Snapshot, error) {
	replay, err := osint.FindSnapshotContext(ctx, pageURL)
	if err != nil || replay == "" {
		return nil, err
	}
	return replaySnapshot(replay)
}

func replaySnapshot(replay string) (*Snapshot, error) {
	u, err := url.Parse(replay)
	if err != nil {
		return nil, err
	}
	stamp, _, ok := strings.Cut(strings.TrimPrefix(u.Path, "/web/"), "/")
	captured := stampToRFC3339(stamp)
	if !ok || captured == "" {
		return nil, fmt.Errorf("archive returned a replay without a capture time")
	}
	return &Snapshot{URL: replay, Time: captured}, nil
}

// Save returns the archive's confirmed replay for this submission.
func (Wayback) Save(ctx context.Context, pageURL string) (*Snapshot, error) {
	ev := osint.SnapshotContext(ctx, pageURL)
	if !ev.Saved {
		return nil, fmt.Errorf("%s", ev.CaptureError)
	}
	return replaySnapshot(ev.Wayback)
}

// History - first and last capture plus the months that have captures
func (w Wayback) History(ctx context.Context, pageURL string) (*History, error) {
	h := &History{
		URL:          pageURL,
		Months:       []string{},
		Calendar:     "https://web.archive.org/web/*/" + pageURL,
		ArchiveToday: ArchiveTodayLookup(pageURL),
		SubmitToday:  ArchiveTodaySubmit(pageURL),
	}
	api := "https://web.archive.org/cdx/search/cdx?output=json&fl=timestamp&filter=statuscode:200&collapse=timestamp:6&limit=600&url=" +
		url.QueryEscape(pageURL)
	body, err := netx.GetBytes(ctx, api, netx.WithTimeout(40*time.Second), netx.WithCache(5*time.Minute))
	if err != nil {
		return h, err
	}
	var rows [][]string
	if len(strings.TrimSpace(string(body))) > 0 {
		if err := json.Unmarshal(body, &rows); err != nil {
			return h, fmt.Errorf("archive index returned an unexpected answer")
		}
	}
	var stamps []string
	for i, r := range rows {
		if i == 0 || len(r) == 0 || len(r[0]) < 14 {
			continue // the first row is the column header
		}
		stamps = append(stamps, r[0])
	}
	if len(stamps) == 0 {
		return h, nil
	}
	first, last := stamps[0], stamps[len(stamps)-1]
	h.First = &Snapshot{URL: snapshotURL(first, pageURL), Time: stampToRFC3339(first)}
	h.Last = &Snapshot{URL: snapshotURL(last, pageURL), Time: stampToRFC3339(last)}
	for _, s := range stamps {
		h.Months = append(h.Months, s[:4]+"-"+s[4:6])
	}
	return h, nil
}

func snapshotURL(stamp, pageURL string) string {
	return "https://web.archive.org/web/" + stamp + "/" + pageURL
}

func stampToRFC3339(stamp string) string {
	t, err := time.Parse(waybackStamp, stamp)
	if err != nil {
		return ""
	}
	return t.UTC().Format(time.RFC3339)
}

// ArchiveTodayLookup - newest snapshot of a page on archive.today
func ArchiveTodayLookup(pageURL string) string { return "https://archive.ph/newest/" + pageURL }

// ArchiveTodaySubmit - manual capture form on archive.today; the service
// throttles automated requests, so the investigator opens this in a browser
func ArchiveTodaySubmit(pageURL string) string {
	return "https://archive.ph/?run=1&url=" + url.QueryEscape(pageURL)
}

// NormalizeURL - accept only absolute http(s) URLs, a bare domain gets https
func NormalizeURL(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" || len(raw) > 2000 || strings.ContainsAny(raw, " \r\n\t<>\"'`") {
		return ""
	}
	if !strings.Contains(raw, "://") {
		raw = "https://" + raw
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil {
		return ""
	}
	if !strings.Contains(u.Hostname(), ".") {
		return ""
	}
	// A page on this machine or a private network is in no public archive, and
	// asking for it would only tell the archive what the investigator runs.
	host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	if host == "localhost" || strings.HasSuffix(host, ".localhost") {
		return ""
	}
	if ip := net.ParseIP(host); ip != nil && !netx.PublicIP(ip) {
		return ""
	}
	return u.String()
}

// SetArchiver - replace the web archive, tests plug a fake in here
func (s *Store) SetArchiver(a Archiver) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.archiver = a
}

const maxCaptures = 4

// A slot covers the entire background submission and fallback lookup.
func (s *Store) reserveCapture(id, evidenceID string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	key := [2]string{id, evidenceID}
	if s.captures[key] {
		return false, nil
	}
	if len(s.captures) >= maxCaptures {
		return false, ErrCaptureBusy
	}
	s.captures[key] = true
	return true, nil
}

func (s *Store) releaseCapture(id, evidenceID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.captures, [2]string{id, evidenceID})
}

// Only the replay URL supplies the capture date. Imported metadata can describe any document.
func (ev *Evidence) validateReplay() {
	if ev.Status == EvidenceSaved || ev.Status == EvidenceFound {
		replay := osint.ValidateReplay(ev.URL, ev.Wayback)
		if snapshot, err := replaySnapshot(replay); err == nil {
			ev.Wayback, ev.Captured = snapshot.URL, snapshot.Time
			return
		}
	}
	ev.Status, ev.Wayback, ev.Captured = EvidenceFailed, "", ""
}

// AddEvidence - attach a page to the case and preserve it in the background;
// the returned id lets the interface follow the capture
func (s *Store) AddEvidence(id, pageURL, title string) (*Case, string, error) {
	norm := NormalizeURL(pageURL)
	if norm == "" {
		return nil, "", fmt.Errorf("evidence needs an http or https URL of a public page")
	}
	evID := randomID(8)
	reserved, err := s.reserveCapture(id, evID)
	if err != nil {
		return nil, "", err
	}
	if !reserved {
		return nil, "", ErrCaptureBusy
	}
	c, err := s.edit(id, func(c *Case) error {
		return c.addEvidence(Evidence{ID: evID, URL: norm, Title: clean(title, maxLabel), Status: EvidencePending,
			ArchiveToday: ArchiveTodayLookup(norm), Added: s.now().Unix()})
	})
	if err != nil {
		s.releaseCapture(id, evID)
		return nil, "", err
	}
	go s.capture(id, evID, norm)
	return c, evID, nil
}

func (c *Case) addEvidence(ev Evidence) error {
	for _, existing := range c.Evidence {
		if existing.URL == ev.URL {
			return fmt.Errorf("this page is already in the case")
		}
	}
	if len(c.Evidence) >= maxItems {
		return fmt.Errorf("the case holds the maximum number of evidence items")
	}
	c.Evidence = append(c.Evidence, ev)
	return nil
}

// Recapture - run the capture again for an existing evidence item
func (s *Store) Recapture(id, evidenceID string) (*Case, error) {
	reserved, err := s.reserveCapture(id, evidenceID)
	if err != nil {
		return nil, err
	}
	if !reserved {
		return s.Get(id)
	}
	var pageURL string
	c, err := s.edit(id, func(c *Case) error {
		for i := range c.Evidence {
			if c.Evidence[i].ID == evidenceID {
				c.Evidence[i].Status = EvidencePending
				c.Evidence[i].Detail = ""
				pageURL = c.Evidence[i].URL
				return nil
			}
		}
		return ErrNoItem
	})
	if err != nil {
		s.releaseCapture(id, evidenceID)
		return nil, err
	}
	go s.capture(id, evidenceID, pageURL)
	return c, nil
}

// RemoveEvidence - drop an evidence item from the case
func (s *Store) RemoveEvidence(id, evidenceID string) (*Case, error) {
	return s.edit(id, func(c *Case) error {
		for i, ev := range c.Evidence {
			if ev.ID == evidenceID {
				c.Evidence = append(c.Evidence[:i], c.Evidence[i+1:]...)
				return nil
			}
		}
		return ErrNoItem
	})
}

// capture - make a fresh snapshot, fall back to the newest existing one
func (s *Store) capture(caseID, evidenceID, pageURL string) {
	defer s.releaseCapture(caseID, evidenceID)
	record := func(res Evidence) {
		_, _ = s.edit(caseID, func(c *Case) error {
			for i := range c.Evidence {
				if c.Evidence[i].ID == evidenceID {
					c.Evidence[i].Status = res.Status
					c.Evidence[i].Wayback = res.Wayback
					c.Evidence[i].Captured = res.Captured
					c.Evidence[i].Detail = res.Detail
					return nil
				}
			}
			return ErrNoItem
		})
	}
	// a capture that breaks down must not leave the item pending forever
	defer safe.Recover(func(error) {
		record(Evidence{Status: EvidenceFailed, Detail: "the capture broke down before it finished, run it again"})
	})

	s.mu.Lock()
	arch := s.archiver
	s.mu.Unlock()
	if arch == nil {
		arch = Wayback{}
	}
	ctx, cancel := context.WithTimeout(context.Background(), captureTimeout+60*time.Second)
	defer cancel()

	fresh, saveErr := arch.Save(ctx, pageURL)
	res := Evidence{Status: EvidenceFailed}
	if saveErr == nil && fresh != nil {
		res.Status, res.Wayback, res.Captured = EvidenceSaved, fresh.URL, fresh.Time
	} else {
		res.Detail = "fresh capture was not confirmed"
		if saveErr != nil {
			res.Detail += ": " + shortErr(saveErr)
		}
		latest, err := arch.Latest(ctx, pageURL)
		if err != nil {
			res.Detail += ". Archive lookup failed: " + shortErr(err)
		} else if latest != nil {
			res.Status, res.Wayback, res.Captured = EvidenceFound, latest.URL, latest.Time
		}
	}

	record(res)
}

func shortErr(err error) string {
	if err == nil {
		return ""
	}
	msg := err.Error()
	if len(msg) > 160 {
		msg = msg[:160] + "..."
	}
	return msg
}
