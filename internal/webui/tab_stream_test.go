package webui

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strconv"
	"testing"

	"github.com/d3xm0s/chainhound/internal/workprogress"
)

const tabFixtureSOL = "So11111111111111111111111111111111111111112"

type tabFrame struct {
	Progress *workprogress.Event `json:"progress"`
	Report   json.RawMessage     `json:"report"`
	Error    string              `json:"error"`
}

func tabFixture(t *testing.T, historyStatus int) {
	t.Helper()
	rpc := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		var call struct {
			Method string
			ID     int
		}
		if err := json.NewDecoder(req.Body).Decode(&call); err != nil || call.ID != 1 {
			t.Errorf("unexpected Solana JSON-RPC request %+v: %v", call, err)
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch call.Method {
		case "getBalance":
			io.WriteString(w, `{"jsonrpc":"2.0","id":1,"result":{"value":1000000000}}`)
		case "getSignaturesForAddress":
			w.WriteHeader(historyStatus)
			io.WriteString(w, `{"jsonrpc":"2.0","id":1,"result":[]}`)
		default:
			t.Errorf("unexpected RPC method %s", call.Method)
			http.Error(w, "unknown method", http.StatusBadRequest)
		}
	}))
	t.Cleanup(rpc.Close)
	t.Setenv("CHAINHOUND_SOLANA_RPC", rpc.URL)
}

func readTabFrames(t *testing.T, handler http.HandlerFunc, query string) []tabFrame {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/?address="+tabFixtureSOL+query, nil)
	req.Header.Set("Accept", "application/x-ndjson")
	w := httptest.NewRecorder()
	handler(w, req)
	if w.Code != 200 || w.Header().Get("Content-Type") != "application/x-ndjson" || !w.Flushed {
		t.Fatalf("invalid stream headers %d %v flushed=%t", w.Code, w.Header(), w.Flushed)
	}
	var frames []tabFrame
	decode := json.NewDecoder(w.Body)
	for {
		var frame tabFrame
		err := decode.Decode(&frame)
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		frames = append(frames, frame)
	}
	if len(frames) < 2 {
		t.Fatalf("missing stream frames: %+v", frames)
	}
	return frames
}

func TestTabReadsAnnounceAndCompleteActualWork(t *testing.T) {
	tabFixture(t, http.StatusOK)
	for _, tc := range []struct {
		name      string
		handler   http.HandlerFunc
		query     string
		completed []string
	}{
		{"scan", handleScan, "", []string{"balance"}},
		{"profile", handleProfile, "", []string{"balance", "transfers", "analysis"}},
		{"dossier", handleDeanon, "", []string{"balance", "transfers", "analysis", "flows", "funding", "pivots"}},
		{"fingerprint", handleFingerprint, "", []string{"transfers", "fingerprint"}},
		{"compare", handleFingerprint, "&compare=" + tabFixtureSOL, []string{"transfers", "fingerprint", "transfers", "fingerprint", "compare"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			frames := readTabFrames(t, tc.handler, tc.query)
			last := frames[len(frames)-1]
			if last.Error != "" || len(last.Report) == 0 || last.Progress != nil || frames[0].Progress == nil || frames[0].Progress.Completed != 0 {
				t.Fatalf("bad stream boundary %+v", frames)
			}
			var stages []string
			for _, frame := range frames[:len(frames)-1] {
				p := frame.Progress
				if p == nil || len(frame.Report) != 0 || p.Total != len(tc.completed) || p.Completed < len(stages) || p.Completed > len(stages)+1 {
					t.Fatalf("bad progress %+v", p)
				}
				if p.Completed > len(stages) {
					stages = append(stages, p.Stage)
				}
			}
			if !reflect.DeepEqual(stages, tc.completed) {
				t.Fatalf("completed %v, want %v", stages, tc.completed)
			}
		})
	}
}

func TestProfileAdvertisesFollowupFingerprintWork(t *testing.T) {
	tabFixture(t, http.StatusOK)
	req := httptest.NewRequest(http.MethodGet, "/?address="+tabFixtureSOL, nil)
	req.Header.Set("Accept", "application/x-ndjson")
	w := httptest.NewRecorder()
	handleProfile(w, req)
	frames := readTabFrames(t, handleFingerprint, "")
	if got := w.Header().Get("X-Chainhound-Fingerprint-Units"); got != strconv.Itoa(frames[0].Progress.Total) {
		t.Fatalf("advertised %q follow-up units for a %d-unit fingerprint", got, frames[0].Progress.Total)
	}
}

func TestTabReadsKeepPartialProfileAndStopOnMissingHistory(t *testing.T) {
	tabFixture(t, http.StatusServiceUnavailable)
	frames := readTabFrames(t, handleProfile, "")
	var partial struct {
		Address, Error string
		Coverage       struct{ Failed int }
	}
	last := frames[len(frames)-1]
	if err := json.Unmarshal(last.Report, &partial); err != nil || partial.Address != tabFixtureSOL || partial.Error == "" || partial.Coverage.Failed != 1 {
		t.Fatalf("missing partial result %s: %v", last.Report, err)
	}
	if p := frames[len(frames)-2].Progress; p == nil || p.Completed == p.Total {
		t.Fatalf("marked unexecuted analysis complete: %+v", p)
	}
	w := httptest.NewRecorder()
	handleProfile(w, httptest.NewRequest(http.MethodGet, "/?address="+tabFixtureSOL, nil))
	var legacy struct {
		Error   string
		Profile struct{ Address string }
	}
	if err := json.Unmarshal(w.Body.Bytes(), &legacy); err != nil || w.Code != 502 || legacy.Profile.Address != tabFixtureSOL || legacy.Error == "" {
		t.Fatalf("unexpected legacy response %d %s", w.Code, w.Body.String())
	}
	frames = readTabFrames(t, handleFingerprint, "")
	last = frames[len(frames)-1]
	if last.Error == "" || len(last.Report) != 0 {
		t.Fatalf("expected terminal error, got %+v", last)
	}
}
