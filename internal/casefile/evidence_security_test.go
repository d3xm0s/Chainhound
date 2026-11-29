package casefile

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"
)

func TestImportLimitsAndEvidenceReferences(t *testing.T) {
	s := newStore(t)
	if _, err := s.Import(Case{Title: "oversize", Notes: make([]Note, maxItems+1)}); err == nil {
		t.Fatal("oversized import accepted")
	}
	list, err := s.List()
	if err != nil || len(list) != 0 {
		t.Fatalf("partial import: %#v, %v", list, err)
	}
	const original = "https://example.org/page"
	const replay = "https://web.archive.org/web/20240101000000/" + original
	in := Case{Title: "evidence", Evidence: []Evidence{
		{URL: original, Wayback: replay, Status: EvidenceFound, Captured: "incorrect"},
		{URL: "https://other.example/page", Wayback: replay, Status: EvidenceSaved},
	}}
	c, err := s.Import(in)
	if err != nil {
		t.Fatal(err)
	}
	if c.Evidence[0].Captured != "2024-01-01T00:00:00Z" || c.Evidence[1].Status != EvidenceFailed || c.Evidence[1].Wayback != "" {
		t.Fatalf("replay validation: %#v", c.Evidence)
	}
}

type busyArchive struct {
	fakeArchive
	started chan struct{}
	release chan struct{}
}

func (b *busyArchive) Save(ctx context.Context, _ string) (*Snapshot, error) {
	select {
	case b.started <- struct{}{}:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	select {
	case <-b.release:
		return nil, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func TestCaptureConcurrencyAndRetry(t *testing.T) {
	s := newStore(t)
	arch := &busyArchive{started: make(chan struct{}, maxCaptures+1), release: make(chan struct{})}
	var once sync.Once
	unblock := func() { once.Do(func() { close(arch.release) }) }
	c, err := s.Create("captures", "", "")
	if err != nil {
		t.Fatal(err)
	}
	s.SetArchiver(arch)
	var ids []string
	defer func() {
		unblock()
		for _, id := range ids {
			waitEvidence(t, s, c.ID, id)
		}
	}()
	for i := 0; i < maxCaptures; i++ {
		_, id, err := s.AddEvidence(c.ID, fmt.Sprintf("https://example.org/page%d", i), "")
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, id)
		select {
		case <-arch.started:
		case <-time.After(time.Second):
			t.Fatal("capture did not start")
		}
	}
	if _, err := s.Recapture(c.ID, ids[0]); err != nil {
		t.Fatalf("duplicate capture: %v", err)
	}
	if _, _, err := s.AddEvidence(c.ID, "https://example.org/next", ""); !errors.Is(err, ErrCaptureBusy) {
		t.Fatalf("busy: %v", err)
	}
	unblock()
	for _, id := range ids {
		waitEvidence(t, s, c.ID, id)
	}
	select {
	case <-arch.started:
		t.Fatal("a duplicate was submitted")
	default:
	}
	if _, id, err := s.AddEvidence(c.ID, "https://example.org/next", ""); err != nil {
		t.Fatalf("new capture blocked: %v", err)
	} else {
		ids = append(ids, id)
	}
}
