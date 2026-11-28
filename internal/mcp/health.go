package mcp

import (
	"context"
	"encoding/json"
	"net/http"

	"github.com/mrhollen/ravn/internal/infrastructure/apiclient"
)

// UpstreamHealth is the subset of *apiclient.Client the MCP container's
// /healthz needs. It exists so the handler is testable without a full client.
type UpstreamHealth interface {
	BaseURL() string
	Health(ctx context.Context) (*apiclient.Health, error)
}

// HealthzHandler implements GET /healthz for the MCP container: it proxies the
// main server's /healthz so docker `depends_on: service_healthy` chains through
// ravn-mcp. 200 only when upstream is healthy; an upstream 503 (degraded DB)
// is re-emitted verbatim with its status; an unreachable upstream maps to a
// fresh 503 degraded body (never 200 — that would let compose start dependents
// against a dead backend).
func HealthzHandler(up UpstreamHealth) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		h, err := up.Health(r.Context())
		switch {
		case err == nil:
			writeJSON(w, http.StatusOK, h)
		default:
			if e, ok := apiclient.AsAPIError(err); ok { // upstream answered (e.g. 503 degraded) → proxy verbatim
				w.Header().Set("Content-Type", "application/json; charset=utf-8")
				w.WriteHeader(e.StatusCode)
				_, _ = w.Write(e.Body)
				return
			}
			writeJSON(w, http.StatusServiceUnavailable, apiclient.Health{
				Status: "degraded",
				DB:     "error: ravn-server unreachable at " + up.BaseURL(),
			})
		}
	}
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}
