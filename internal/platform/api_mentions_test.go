package platform

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func TestMentionsRejectsUnsupportedInput(t *testing.T) {
	for _, input := range []struct{ address, network string }{
		{"", ""}, {"https://example.org/test", ""}, {"hackatao.eth", ""},
		{strings.Repeat("x", 129), ""}, {"0xd43e25cc32a0abdb3928fea6dfec436af8f77cd2", "bitcoin"},
		{"0xd43e25cc32a0abdb3928fea6dfec436af8f77cd2", "unknown-network"},
	} {
		query := url.Values{"address": {input.address}, "chain": {input.network}}
		req := httptest.NewRequest(http.MethodGet, "/api/v1/mentions?"+query.Encode(), nil)
		res := httptest.NewRecorder()
		new(Hub).apiMentions(res, req, nil)
		if res.Code != http.StatusBadRequest {
			t.Errorf("address %q network %q: HTTP %d", input.address, input.network, res.Code)
		}
	}
}
