package platform

import (
	"net/http"

	"github.com/d3xm0s/chainhound/internal/keys"
)

// registerKeys - personal credentials and private endpoints of the investigator
func (h *Hub) registerKeys() {
	h.handle("GET", "/api/v1/keys", h.apiKeysGet)
	h.handle("PUT", "/api/v1/keys", h.apiKeysSet)
}

func (h *Hub) apiKeysGet(w http.ResponseWriter, _ *http.Request, _ params) {
	reply(w, http.StatusOK, keys.ViewOut())
}

func (h *Hub) apiKeysSet(w http.ResponseWriter, r *http.Request, _ params) {
	var patch keys.Patch
	if !readJSON(w, r, &patch, bodyLimit) {
		return
	}
	view, err := keys.Save(patch)
	if err != nil {
		failErr(w, err)
		return
	}
	reply(w, http.StatusOK, view)
}
