package platform

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/d3xm0s/chainhound/internal/intel"
)

func (h *Hub) apiMentions(w http.ResponseWriter, r *http.Request, _ params) {
	query := r.URL.Query()
	address := strings.TrimSpace(query.Get("address"))
	if len(address) == 0 || len(address) > 128 || len(query.Get("chain")) > 40 {
		fail(w, http.StatusBadRequest, "expected a full wallet address")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 22*time.Second)
	defer cancel()
	report, err := intel.WalletMentions(ctx, query.Get("chain"), address)
	if err != nil {
		if r.Context().Err() != nil {
			return
		}
		if errors.Is(err, context.DeadlineExceeded) {
			fail(w, http.StatusGatewayTimeout, "source checks timed out")
			return
		}
		fail(w, http.StatusBadRequest, "invalid address or network")
		return
	}
	reply(w, http.StatusOK, report)
}
