package webui

import (
	"net/http"

	"github.com/d3xm0s/chainhound/internal/platform"
)

// withPlatform - mount the investigation hub around the graph dashboard:
// the graph keeps serving / and /api, the hub adds /hub and /api/v1 and
// puts the same security headers and host check in front of both
func withPlatform(graph http.Handler) http.Handler {
	return platform.Wrap(graph)
}

// SetDataDir - where the hub keeps watchlists, case files and cached lists;
// empty means $CHAINHOUND_HOME or ~/.chainhound
func SetDataDir(dir string) {
	platform.SetDataDir(dir)
}
