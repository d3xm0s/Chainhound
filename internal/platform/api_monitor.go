package platform

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"time"

	"github.com/d3xm0s/chainhound/internal/monitor"
)

func (h *Hub) registerMonitor() {
	h.handle("GET", "/api/v1/watch", h.needMonitor(h.apiWatchList))
	h.handle("POST", "/api/v1/watch", h.needMonitor(h.apiWatchAdd))
	h.handle("PATCH", "/api/v1/watch/{id}", h.needMonitor(h.apiWatchPatch))
	h.handle("DELETE", "/api/v1/watch/{id}", h.needMonitor(h.apiWatchRemove))
	h.handle("POST", "/api/v1/watch/{id}/poll", h.needMonitor(h.apiWatchPoll))
	h.handle("GET", "/api/v1/alerts", h.needMonitor(h.apiAlerts))
	h.handle("DELETE", "/api/v1/alerts", h.needMonitor(h.apiAlertsClear))
	h.handle("GET", "/api/v1/alerts/stream", h.needMonitor(h.apiAlertStream))
	h.handle("GET", "/api/v1/notify", h.needMonitor(h.apiNotifyGet))
	h.handle("PUT", "/api/v1/notify", h.needMonitor(h.apiNotifySet))
	h.handle("POST", "/api/v1/notify/test", h.needMonitor(h.apiNotifyTest))
}

// needMonitor - answer 503 with the reason when the watchlist could not start
func (h *Hub) needMonitor(fn handler) handler {
	return func(w http.ResponseWriter, r *http.Request, p params) {
		if h.monitor == nil {
			fail(w, http.StatusServiceUnavailable, h.unavailable("watchlist"))
			return
		}
		fn(w, r, p)
	}
}

func (h *Hub) unavailable(what string) string {
	if h.dataErr != "" {
		return what + " is off: " + h.dataErr
	}
	return what + " is off"
}

func (h *Hub) watchState() map[string]any {
	return map[string]any{"watches": h.monitor.List(), "stats": h.monitor.Stats()}
}

func (h *Hub) apiWatchList(w http.ResponseWriter, _ *http.Request, _ params) {
	reply(w, http.StatusOK, h.watchState())
}

func (h *Hub) apiWatchAdd(w http.ResponseWriter, r *http.Request, _ params) {
	var in struct {
		Address   string  `json:"address"`
		Label     string  `json:"label"`
		Direction string  `json:"direction"`
		MinAmount float64 `json:"min_amount"`
		Interval  int     `json:"interval"`
	}
	if !readJSON(w, r, &in, bodyLimit) {
		return
	}
	watch, err := h.monitor.Add(in.Address, in.Label, in.Direction, in.MinAmount, in.Interval)
	if err != nil {
		failErr(w, err)
		return
	}
	reply(w, http.StatusOK, map[string]any{"watch": watch, "stats": h.monitor.Stats()})
}

func (h *Hub) apiWatchPatch(w http.ResponseWriter, r *http.Request, p params) {
	var patch monitor.Patch
	if !readJSON(w, r, &patch, bodyLimit) {
		return
	}
	watch, err := h.monitor.Update(p["id"], patch)
	if err != nil {
		failErr(w, err)
		return
	}
	reply(w, http.StatusOK, map[string]any{"watch": watch})
}

func (h *Hub) apiWatchRemove(w http.ResponseWriter, _ *http.Request, p params) {
	if err := h.monitor.Remove(p["id"]); err != nil {
		failErr(w, err)
		return
	}
	reply(w, http.StatusOK, h.watchState())
}

// apiWatchPoll - check one address right now instead of waiting for its interval
func (h *Hub) apiWatchPoll(w http.ResponseWriter, r *http.Request, p params) {
	ctx, cancel := context.WithTimeout(r.Context(), apiTimeout)
	defer cancel()
	raised, err := h.monitor.PollNow(ctx, p["id"])
	if err != nil {
		failErr(w, err)
		return
	}
	if raised == nil {
		raised = []monitor.Alert{}
	}
	out := h.watchState()
	out["raised"] = raised
	reply(w, http.StatusOK, out)
}

func (h *Hub) apiAlerts(w http.ResponseWriter, r *http.Request, _ params) {
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	reply(w, http.StatusOK, map[string]any{
		"alerts": h.monitor.Alerts(r.URL.Query().Get("after"), limit),
		"stats":  h.monitor.Stats(),
	})
}

func (h *Hub) apiAlertsClear(w http.ResponseWriter, _ *http.Request, _ params) {
	if err := h.monitor.ClearAlerts(); err != nil {
		fail(w, http.StatusInternalServerError, "could not clear the alert log")
		return
	}
	reply(w, http.StatusOK, map[string]any{"alerts": []monitor.Alert{}, "stats": h.monitor.Stats()})
}

// apiAlertStream - server-sent events: every new alert reaches the open interface at once
func (h *Hub) apiAlertStream(w http.ResponseWriter, r *http.Request, _ params) {
	hdr := w.Header()
	hdr.Set("Cache-Control", "no-store")
	if r.Method == http.MethodHead {
		hdr.Set("Content-Type", "text/event-stream")
		return
	}
	select {
	case h.alertStreamSlots <- struct{}{}:
		defer func() { <-h.alertStreamSlots }()
	default:
		hdr.Set("Retry-After", "5")
		fail(w, http.StatusTooManyRequests, "too many open alert streams")
		return
	}

	controller := http.NewResponseController(w)
	if err := controller.SetWriteDeadline(time.Time{}); err != nil {
		fail(w, http.StatusInternalServerError, "alert streaming requires write deadlines")
		return
	}
	writeFrame := func(frame string) error {
		if err := controller.SetWriteDeadline(time.Now().Add(5 * time.Second)); err != nil {
			return err
		}
		if _, err := fmt.Fprint(w, frame); err != nil {
			return err
		}
		if err := controller.Flush(); err != nil {
			return err
		}
		return controller.SetWriteDeadline(time.Time{})
	}
	requiredAtOpen := h.protected()
	cookie, _ := r.Cookie(sessionCookie)
	allowed := func() bool {
		if requiredAtOpen || h.protected() {
			return cookie != nil && h.guard.Active(cookie.Value)
		}
		return true
	}
	alerts, stop := h.monitor.Subscribe()
	defer stop()
	hdr.Set("Content-Type", "text/event-stream")
	hdr.Set("X-Accel-Buffering", "no")
	if err := writeFrame(": connected\n\n"); err != nil {
		return
	}

	beat := time.NewTicker(25 * time.Second)
	defer beat.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-beat.C:
			if !allowed() {
				return
			}
			if err := writeFrame(": keepalive\n\n"); err != nil {
				return
			}
		case a := <-alerts:
			if !allowed() {
				return
			}
			data, err := json.Marshal(a)
			if err != nil {
				continue
			}
			if err := writeFrame("event: alert\ndata: " + string(data) + "\n\n"); err != nil {
				return
			}
		}
	}
}

func (h *Hub) apiNotifyGet(w http.ResponseWriter, _ *http.Request, _ params) {
	reply(w, http.StatusOK, h.monitor.Notify())
}

func (h *Hub) apiNotifySet(w http.ResponseWriter, r *http.Request, _ params) {
	var patch monitor.ChannelsPatch
	if !readJSON(w, r, &patch, bodyLimit) {
		return
	}
	view, err := h.monitor.SetNotify(patch)
	if err != nil {
		failErr(w, err)
		return
	}
	reply(w, http.StatusOK, view)
}

func (h *Hub) apiNotifyTest(w http.ResponseWriter, r *http.Request, _ params) {
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	result, err := h.monitor.TestNotify(ctx)
	if err != nil {
		failErr(w, err)
		return
	}
	reply(w, http.StatusOK, map[string]any{"result": result, "channels": h.monitor.Notify()})
}
