package platform

import (
	"fmt"
	"net/http"

	"github.com/d3xm0s/chainhound/internal/casefile"
)

func (h *Hub) registerCases() {
	h.handle("GET", "/api/v1/cases", h.needCases(h.apiCaseList))
	h.handle("POST", "/api/v1/cases", h.needCases(h.apiCaseCreate))
	h.handle("POST", "/api/v1/cases/{id}/movements", h.needCases(h.apiMovementAdd))
	h.handle("DELETE", "/api/v1/cases/{id}/movements/{item}", h.needCases(h.apiMovementRemove))
	h.handle("POST", "/api/v1/cases/import", h.needCases(h.apiCaseImport))
	h.handle("GET", "/api/v1/cases/{id}", h.needCases(h.apiCaseGet))
	h.handle("PATCH", "/api/v1/cases/{id}", h.needCases(h.apiCaseUpdate))
	h.handle("DELETE", "/api/v1/cases/{id}", h.needCases(h.apiCaseDelete))
	h.handle("GET", "/api/v1/cases/{id}/export", h.needCases(h.apiCaseExport))
	h.handle("POST", "/api/v1/cases/{id}/subjects", h.needCases(h.apiSubjectAdd))
	h.handle("PATCH", "/api/v1/cases/{id}/subjects/{item}", h.needCases(h.apiSubjectUpdate))
	h.handle("DELETE", "/api/v1/cases/{id}/subjects/{item}", h.needCases(h.apiSubjectRemove))
	h.handle("POST", "/api/v1/cases/{id}/relations", h.needCases(h.apiRelationAdd))
	h.handle("DELETE", "/api/v1/cases/{id}/relations/{item}", h.needCases(h.apiRelationRemove))
	h.handle("POST", "/api/v1/cases/{id}/notes", h.needCases(h.apiNoteAdd))
	h.handle("PATCH", "/api/v1/cases/{id}/notes/{item}", h.needCases(h.apiNoteUpdate))
	h.handle("DELETE", "/api/v1/cases/{id}/notes/{item}", h.needCases(h.apiNoteRemove))
	h.handle("POST", "/api/v1/cases/{id}/evidence", h.needCases(h.apiEvidenceAdd))
	h.handle("POST", "/api/v1/cases/{id}/evidence/{item}/recapture", h.needCases(h.apiEvidenceRecapture))
	h.handle("DELETE", "/api/v1/cases/{id}/evidence/{item}", h.needCases(h.apiEvidenceRemove))
}

// needCases - answer 503 with the reason when case storage could not start
func (h *Hub) needCases(fn handler) handler {
	return func(w http.ResponseWriter, r *http.Request, p params) {
		if h.cases == nil {
			fail(w, http.StatusServiceUnavailable, h.unavailable("case storage"))
			return
		}
		fn(w, r, p)
	}
}

// caseReply - every mutation answers with the fresh case, so the interface never drifts
func caseReply(w http.ResponseWriter, c *casefile.Case, err error) {
	if err != nil {
		failErr(w, err)
		return
	}
	reply(w, http.StatusOK, map[string]any{"case": c})
}

func (h *Hub) apiCaseList(w http.ResponseWriter, _ *http.Request, _ params) {
	list, err := h.cases.List()
	if err != nil {
		fail(w, http.StatusInternalServerError, "could not read the case directory")
		return
	}
	reply(w, http.StatusOK, map[string]any{"cases": list})
}

func (h *Hub) apiCaseCreate(w http.ResponseWriter, r *http.Request, _ params) {
	var in struct {
		Title      string             `json:"title"`
		Summary    string             `json:"summary"`
		Source     string             `json:"source"`
		Movement   *casefile.Movement `json:"movement"`
		RequestKey string             `json:"request_key"`
	}
	if !readJSON(w, r, &in, bodyLimit) {
		return
	}
	if in.Movement != nil {
		c, mid, err := h.cases.CreateWithMovement(in.Title, in.RequestKey, *in.Movement)
		movementReply(w, c, mid, err)
		return
	}
	c, err := h.cases.Create(in.Title, in.Summary, in.Source)
	caseReply(w, c, err)
}

func (h *Hub) apiCaseImport(w http.ResponseWriter, r *http.Request, _ params) {
	var in casefile.Case
	if !readJSON(w, r, &in, importLimit) {
		return
	}
	c, err := h.cases.Import(in)
	caseReply(w, c, err)
}

func (h *Hub) apiCaseGet(w http.ResponseWriter, _ *http.Request, p params) {
	c, err := h.cases.Get(p["id"])
	caseReply(w, c, err)
}

func (h *Hub) apiCaseUpdate(w http.ResponseWriter, r *http.Request, p params) {
	var meta casefile.Meta
	if !readJSON(w, r, &meta, bodyLimit) {
		return
	}
	c, err := h.cases.Update(p["id"], meta)
	caseReply(w, c, err)
}

func (h *Hub) apiCaseDelete(w http.ResponseWriter, _ *http.Request, p params) {
	if err := h.cases.Delete(p["id"]); err != nil {
		failErr(w, err)
		return
	}
	reply(w, http.StatusOK, map[string]any{"deleted": p["id"]})
}

// apiCaseExport - download the case as Markdown, an Obsidian Canvas board or raw JSON
func (h *Hub) apiCaseExport(w http.ResponseWriter, r *http.Request, p params) {
	c, err := h.cases.Get(p["id"])
	if err != nil {
		failErr(w, err)
		return
	}
	exp, err := casefile.Render(c, r.URL.Query().Get("format"))
	if err != nil {
		failErr(w, err)
		return
	}
	hdr := w.Header()
	hdr.Set("Content-Type", exp.ContentType)
	hdr.Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, exp.Name))
	w.Write(exp.Data)
}

func movementReply(w http.ResponseWriter, c *casefile.Case, mid string, err error) {
	if err != nil {
		failErr(w, err)
		return
	}
	reply(w, http.StatusOK, map[string]string{"case_id": c.ID, "case_title": c.Title, "movement_id": mid})
}

func (h *Hub) apiMovementAdd(w http.ResponseWriter, r *http.Request, p params) {
	var in casefile.Movement
	if !readJSON(w, r, &in, bodyLimit) {
		return
	}
	c, mid, err := h.cases.AddMovement(p["id"], in)
	movementReply(w, c, mid, err)
}

func (h *Hub) apiMovementRemove(w http.ResponseWriter, _ *http.Request, p params) {
	c, err := h.cases.RemoveMovement(p["id"], p["item"])
	caseReply(w, c, err)
}

func (h *Hub) apiSubjectAdd(w http.ResponseWriter, r *http.Request, p params) {
	var in casefile.Subject
	if !readJSON(w, r, &in, bodyLimit) {
		return
	}
	c, err := h.cases.AddSubject(p["id"], in)
	caseReply(w, c, err)
}

func (h *Hub) apiSubjectUpdate(w http.ResponseWriter, r *http.Request, p params) {
	var patch casefile.SubjectPatch
	if !readJSON(w, r, &patch, bodyLimit) {
		return
	}
	c, err := h.cases.UpdateSubject(p["id"], p["item"], patch)
	caseReply(w, c, err)
}

func (h *Hub) apiSubjectRemove(w http.ResponseWriter, _ *http.Request, p params) {
	c, err := h.cases.RemoveSubject(p["id"], p["item"])
	caseReply(w, c, err)
}

func (h *Hub) apiRelationAdd(w http.ResponseWriter, r *http.Request, p params) {
	var in struct {
		From  string `json:"from"`
		To    string `json:"to"`
		Label string `json:"label"`
	}
	if !readJSON(w, r, &in, bodyLimit) {
		return
	}
	c, err := h.cases.AddRelation(p["id"], in.From, in.To, in.Label)
	caseReply(w, c, err)
}

func (h *Hub) apiRelationRemove(w http.ResponseWriter, _ *http.Request, p params) {
	c, err := h.cases.RemoveRelation(p["id"], p["item"])
	caseReply(w, c, err)
}

func (h *Hub) apiNoteAdd(w http.ResponseWriter, r *http.Request, p params) {
	var in struct {
		Kind string `json:"kind"`
		Text string `json:"text"`
	}
	if !readJSON(w, r, &in, bodyLimit) {
		return
	}
	c, err := h.cases.AddNote(p["id"], in.Kind, in.Text)
	caseReply(w, c, err)
}

func (h *Hub) apiNoteUpdate(w http.ResponseWriter, r *http.Request, p params) {
	var in struct {
		Kind *string `json:"kind"`
		Text *string `json:"text"`
	}
	if !readJSON(w, r, &in, bodyLimit) {
		return
	}
	c, err := h.cases.UpdateNote(p["id"], p["item"], in.Kind, in.Text)
	caseReply(w, c, err)
}

func (h *Hub) apiNoteRemove(w http.ResponseWriter, _ *http.Request, p params) {
	c, err := h.cases.RemoveNote(p["id"], p["item"])
	caseReply(w, c, err)
}

func (h *Hub) apiEvidenceAdd(w http.ResponseWriter, r *http.Request, p params) {
	var in struct {
		URL   string `json:"url"`
		Title string `json:"title"`
	}
	if !readJSON(w, r, &in, bodyLimit) {
		return
	}
	c, evID, err := h.cases.AddEvidence(p["id"], in.URL, in.Title)
	if err != nil {
		failErr(w, err)
		return
	}
	reply(w, http.StatusOK, map[string]any{"case": c, "evidence_id": evID})
}

func (h *Hub) apiEvidenceRecapture(w http.ResponseWriter, _ *http.Request, p params) {
	c, err := h.cases.Recapture(p["id"], p["item"])
	caseReply(w, c, err)
}

func (h *Hub) apiEvidenceRemove(w http.ResponseWriter, _ *http.Request, p params) {
	c, err := h.cases.RemoveEvidence(p["id"], p["item"])
	caseReply(w, c, err)
}
