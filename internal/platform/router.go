package platform

import (
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"log"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/d3xm0s/chainhound/internal/casefile"
	"github.com/d3xm0s/chainhound/internal/monitor"
)

// params - values captured from {name} path segments
type params map[string]string

type handler func(w http.ResponseWriter, r *http.Request, p params)

type route struct {
	method string
	segs   []string
	fn     handler
}

// handle - register a handler for a method and a path pattern like /api/v1/cases/{id}
func (h *Hub) handle(method, pattern string, fn handler) {
	h.routes = append(h.routes, route{method: method, segs: split(pattern), fn: fn})
}

func split(path string) []string {
	return strings.Split(strings.Trim(path, "/"), "/")
}

// dispatch - find the route for a request; a known path with a wrong method is a 405
func (h *Hub) dispatch(w http.ResponseWriter, r *http.Request) {
	segs := split(r.URL.Path)
	method := r.Method
	if method == http.MethodHead {
		method = http.MethodGet
	}
	pathKnown := false
	for _, rt := range h.routes {
		p, ok := match(rt.segs, segs)
		if !ok {
			continue
		}
		pathKnown = true
		if rt.method != method {
			continue
		}
		rt.fn(w, r, p)
		return
	}
	if pathKnown {
		fail(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	fail(w, http.StatusNotFound, "unknown endpoint")
}

func match(pattern, segs []string) (params, bool) {
	if len(pattern) != len(segs) {
		return nil, false
	}
	var p params
	for i, want := range pattern {
		if len(want) > 2 && want[0] == '{' && want[len(want)-1] == '}' {
			if segs[i] == "" {
				return nil, false
			}
			if p == nil {
				p = params{}
			}
			p[want[1:len(want)-1]] = segs[i]
			continue
		}
		if want != segs[i] {
			return nil, false
		}
	}
	return p, true
}

// reply - JSON answer with a status code
func reply(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(true)
	_ = enc.Encode(v)
}

// fail - JSON error answer
func fail(w http.ResponseWriter, code int, msg string) {
	reply(w, code, map[string]string{"error": msg})
}

// failErr - map a domain error to the right status
func failErr(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, monitor.ErrPolling):
		fail(w, http.StatusConflict, err.Error())
	case errors.Is(err, casefile.ErrCaptureBusy):
		fail(w, http.StatusTooManyRequests, err.Error())
	case errors.Is(err, casefile.ErrNotFound), errors.Is(err, casefile.ErrNoItem), errors.Is(err, monitor.ErrNotFound):
		fail(w, http.StatusNotFound, err.Error())
	case storageFault(err):
		// the request was fine, the data directory was not: the reason holds
		// paths of this machine and belongs in the log, not in the answer
		faultLog.Printf("storage: %v", err)
		fail(w, http.StatusInternalServerError, "the data directory could not be read or written, see the server log")
	default:
		fail(w, http.StatusBadRequest, err.Error())
	}
}

var faultLog = log.New(os.Stderr, "[chainhound] ", 0)

// storageFault - true when an operation failed on the files of the data
// directory: an unwritable directory, a full disk, a damaged file
func storageFault(err error) bool {
	var (
		path    *fs.PathError
		link    *os.LinkError
		syntax  *json.SyntaxError
		badType *json.UnmarshalTypeError
	)
	return errors.As(err, &path) || errors.As(err, &link) || errors.As(err, &syntax) || errors.As(err, &badType) ||
		errors.Is(err, io.ErrUnexpectedEOF)
}

const (
	bodyLimit   = 1 << 20
	importLimit = 8 << 20
)

// bodyTimeout - longest wait for a request body. A client that trickles bytes
// to keep a connection busy is cut off, streamed answers are not affected.
var bodyTimeout = 30 * time.Second

// readJSON - decode a bounded JSON body; answers the client itself on failure
func readJSON(w http.ResponseWriter, r *http.Request, out any, limit int64) bool {
	if ct := r.Header.Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
		fail(w, http.StatusUnsupportedMediaType, "send application/json")
		return false
	}
	rc := http.NewResponseController(w)
	_ = rc.SetReadDeadline(time.Now().Add(bodyTimeout)) // not every writer has one, a test recorder for instance
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, limit))
	if err == nil {
		// The body is in: the handler may now take its time. After a failed
		// read the deadline stays, because the server drains what is left of
		// the body before it answers and would wait on the same slow client.
		_ = rc.SetReadDeadline(time.Time{})
	}
	var tooLarge *http.MaxBytesError
	switch {
	case errors.As(err, &tooLarge):
		fail(w, http.StatusRequestEntityTooLarge, "request body is too large")
		return false
	case err != nil:
		fail(w, http.StatusBadRequest, "request body could not be read")
		return false
	}
	if err := json.Unmarshal(body, out); err != nil {
		fail(w, http.StatusBadRequest, "malformed JSON body")
		return false
	}
	return true
}
