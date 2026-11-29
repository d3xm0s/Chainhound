package webui

import (
	"encoding/json"
	"net/http"

	"github.com/d3xm0s/chainhound/internal/workprogress"
)

// A partial result carries its own error and coverage so the client can
// render the data that actually arrived. Validation happens before streaming.
func serveTabRead(w http.ResponseWriter, r *http.Request, total int,
	run func(*workprogress.Counter) (any, error), jsonFailure func(any, error) any) {
	stream := r.Header.Get("Accept") == "application/x-ndjson"
	var notify func(workprogress.Event) error
	encoder := json.NewEncoder(w)
	if stream {
		w.Header().Set("Content-Type", "application/x-ndjson")
		w.Header().Set("Cache-Control", "no-store")
		controller := http.NewResponseController(w)
		notify = func(event workprogress.Event) error {
			if err := encoder.Encode(map[string]any{"progress": event}); err != nil {
				return err
			}
			return controller.Flush()
		}
	}
	counter := workprogress.New(r.Context(), total, notify)
	report, err := run(counter)
	if counter.Err() != nil {
		return
	}
	if stream {
		if err != nil && report == nil {
			_ = encoder.Encode(map[string]string{"error": err.Error()})
		} else {
			_ = encoder.Encode(map[string]any{"report": report})
		}
		return
	}
	if err != nil {
		failure := report
		if jsonFailure != nil {
			failure = jsonFailure(report, err)
		}
		if failure == nil {
			failure = map[string]string{"error": err.Error()}
		}
		writeJSON(w, http.StatusBadGateway, failure)
		return
	}
	writeJSON(w, http.StatusOK, report)
}
