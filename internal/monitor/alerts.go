package monitor

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/d3xm0s/chainhound/internal/safe"
	"github.com/d3xm0s/chainhound/internal/store"
)

// loadAlerts - restore the tail of the alert log into memory
func (s *Service) loadAlerts() error {
	var all []Alert
	err := store.ReadLines(s.path("alerts.jsonl"), func(line []byte) {
		var a Alert
		if json.Unmarshal(line, &a) == nil && a.ID != "" {
			all = append(all, a)
		}
	})
	if err != nil {
		return err
	}
	if len(all) > maxAlerts {
		all = all[len(all)-maxAlerts:]
	}
	s.alerts = all
	if n := len(all); n > 0 {
		// continue the id sequence where the log ends
		fmt.Sscanf(all[n-1].ID, "%d-%d", &s.lastMs, &s.lastSeq)
	}
	return nil
}

// publishLocked - store, stream and deliver one alert; the caller holds the lock
func (s *Service) publishLocked(ctx context.Context, a Alert) {
	s.alerts = append(s.alerts, a)
	if len(s.alerts) > maxAlerts {
		s.alerts = append([]Alert(nil), s.alerts[len(s.alerts)-maxAlerts:]...)
	}
	if s.dir != "" {
		_ = store.AppendLine(s.path("alerts.jsonl"), a)
	}
	for ch := range s.subs {
		select {
		case ch <- a:
		default: // a slow subscriber misses the push and catches up through Alerts
		}
	}
	if cfg := s.notify; cfg.Enabled() {
		safe.Go(func() { s.deliverAndRecord(detach(ctx), cfg, a) })
	}
}

// detach - delivery must not die with the request or poll that triggered it
func detach(context.Context) context.Context { return context.Background() }

// Alerts - alerts after the given id (empty means from the start), newest first
func (s *Service) Alerts(after string, limit int) []Alert {
	s.mu.Lock()
	defer s.mu.Unlock()
	if limit <= 0 || limit > maxAlerts {
		limit = 200
	}
	out := make([]Alert, 0, limit)
	for i := len(s.alerts) - 1; i >= 0 && len(out) < limit; i-- {
		if after != "" && s.alerts[i].ID <= after {
			break
		}
		out = append(out, s.alerts[i])
	}
	return out
}

// ClearAlerts - drop the alert history from memory and disk
func (s *Service) ClearAlerts() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.alerts = nil
	for _, w := range s.watches {
		w.Alerts = 0
	}
	if s.dir == "" {
		return nil
	}
	if err := store.WriteFile(s.path("alerts.jsonl"), nil); err != nil {
		return err
	}
	return s.saveLocked()
}

// Subscribe - live alert stream; call the returned function to stop
func (s *Service) Subscribe() (<-chan Alert, func()) {
	ch := make(chan Alert, 32)
	s.mu.Lock()
	s.subs[ch] = struct{}{}
	s.mu.Unlock()
	return ch, func() {
		s.mu.Lock()
		delete(s.subs, ch)
		s.mu.Unlock()
	}
}

// Stats - counters for the interface header
type Stats struct {
	Watches int `json:"watches"`
	Active  int `json:"active"`
	Failing int `json:"failing"`
	Partial int `json:"partial"` // watches whose last poll could not read every source
	Alerts  int `json:"alerts"`
}

// Stats - current watchlist counters
func (s *Service) Stats() Stats {
	s.mu.Lock()
	defer s.mu.Unlock()
	st := Stats{Watches: len(s.watches), Alerts: len(s.alerts)}
	for _, w := range s.watches {
		if !w.Paused {
			st.Active++
		}
		if w.LastError != "" {
			st.Failing++
		}
		if w.LastGap != "" {
			st.Partial++
		}
	}
	return st
}
