// middleware.go holds the transport middleware and helpers the MCP HTTP
// front door needs: CORS (preflight-aware), auth gating, modern-MCP protocol
// compat (_meta.protocolVersion backfill + bounded reads) and the session-id
// query fallback for the legacy SSE transport. Everything here is transport
// policy — no tools, no apiclient business logic.
package mcp

import (
	"bytes"
	"crypto/subtle"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path"
	"strconv"
	"strings"
	"time"

	mcpsrv "github.com/mark3labs/mcp-go/server"

	"github.com/mrhollen/ravn/internal/httpkit"
	"github.com/mrhollen/ravn/internal/infrastructure/apiclient"
)

// WithLogging is a minimal slog request logger. Healthy /healthz polls are
// suppressed so compose healthchecks don't drown the log; everything else logs
// method, path, status and duration.
func WithLogging(logger *slog.Logger, next http.Handler) http.Handler {
	if logger == nil {
		logger = slog.Default()
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		rec := httpkit.NewResponseRecorder(w)
		next.ServeHTTP(rec, r)
		if r.URL.Path == "/healthz" && rec.Status < http.StatusBadRequest {
			return
		}
		logger.Info("http request",
			"method", r.Method, "path", r.URL.Path,
			"status", rec.Status, "duration_ms", time.Since(start).Milliseconds())
	})
}

// MessageHandlerWithSessionFallback ensures that if a client forwards sessionId
// via Mcp-Session-Id header or session_id query param instead of sessionId query param,
// it is mapped into the query param so mark3labs SSEServer accepts it.
func MessageHandlerWithSessionFallback(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("sessionId") == "" {
			if sid := r.Header.Get("Mcp-Session-Id"); sid != "" {
				q := r.URL.Query()
				q.Set("sessionId", sid)
				r.URL.RawQuery = q.Encode()
			} else if sid := r.URL.Query().Get("session_id"); sid != "" {
				q := r.URL.Query()
				q.Set("sessionId", sid)
				r.URL.RawQuery = q.Encode()
			}
		}
		next.ServeHTTP(w, r)
	})
}

// CORS policy for the HTTP transports. Browsers (the MCP Inspector web UI,
// browser extensions) refuse cross-origin responses that carry no
// Access-Control-* headers, and they probe with an OPTIONS preflight before
// the first real request — so both the SDK transports and this process'
// middleware chain must speak CORS (see WithCORS and MCPCORSOptions).

const CORSOriginsEnv = "RAVN_MCP_CORS_ORIGINS" // comma-separated origin list; absent/blank → "*"

var (
	// CORSAllowedMethods are advertised in preflight responses. DELETE is the
	// streamable transport's session-termination method; HEAD is served by no
	// route, so it is deliberately omitted.
	CORSAllowedMethods = []string{http.MethodGet, http.MethodPost, http.MethodDelete, http.MethodOptions}

	// CORSAllowedHeaders are headers a browser MCP client sends on
	// cross-origin calls and preflights: JSON-RPC bodies (Content-Type),
	// Bearer auth (Authorization), streamable session tracking
	// (Mcp-Session-Id), modern protocol negotiation (Mcp-Protocol-Version)
	// and SSE reconnect bookkeeping (Last-Event-ID).
	CORSAllowedHeaders = []string{
		"Content-Type", "Authorization", "Mcp-Session-Id", "Mcp-Protocol-Version", "Last-Event-ID",
	}
)

// CORSAllowedOrigins resolves the allowed cross-origin origins from
// RAVN_MCP_CORS_ORIGINS (comma-separated, entries trimmed of whitespace). An
// absent or blank value falls back to "*" — allow any origin. The default is
// safe because ravn-mcp deliberately never allows credentialed CORS responses
// (see MCPCORSOptions), so an Access-Control-Allow-Origin of "*" exposes no
// data a local/LAN client could not already reach by dialing the port
// directly. When operators pin explicit origins, only those exact origins are
// echoed back — never "*".
func CORSAllowedOrigins() []string {
	raw := strings.TrimSpace(os.Getenv(CORSOriginsEnv))
	if raw == "" {
		return []string{"*"}
	}
	var out []string
	for _, part := range strings.Split(raw, ",") {
		if p := strings.TrimSpace(part); p != "" {
			out = append(out, p)
		}
	}
	if len(out) == 0 {
		return []string{"*"}
	}
	return out
}

// MCPCORSOptions builds the shared CORS configuration for both SDK transports.
//
// Credentials are deliberately NOT enabled: ravn-mcp authenticates with a Bearer
// token in the Authorization header — which a browser fetch() may send on a
// cross-origin request as soon as the preflight advertises the header — and
// never with cookies or other HTTP credentials. Omitting
// Access-Control-Allow-Credentials keeps the default "*" policy spec-compliant
// (wildcard + credentials is forbidden) and avoids any cookie-exposed
// cross-site surface. When explicit origins are configured they are echoed back
// verbatim — the only form a credentialed request would ever need — so enabling
// WithCORSAllowCredentials later would require no other change here.
func MCPCORSOptions(allowedOrigins []string) []mcpsrv.CORSOption {
	return []mcpsrv.CORSOption{
		mcpsrv.WithCORSAllowedOrigins(allowedOrigins...),
		mcpsrv.WithCORSAllowedMethods(CORSAllowedMethods...),
		mcpsrv.WithCORSAllowedHeaders(CORSAllowedHeaders...),
	}
}

// CORSResolveOrigin returns the value to advertise in Access-Control-Allow-Origin
// for a request from origin, given allowedOrigins, or "" when the origin is not
// permitted. It mirrors the SDK's CORSConfig.resolveOrigin (non-credentials mode):
// "*" permits every origin; explicit entries permit exactly that origin, echoed
// back verbatim. A request without an Origin header is same-origin — nothing is
// advertised for it.
func CORSResolveOrigin(allowedOrigins []string, origin string) string {
	if origin == "" {
		return ""
	}
	for _, allowed := range allowedOrigins {
		if allowed == "*" || allowed == origin {
			return allowed // "*" stays "*"; an exact match returns that origin
		}
	}
	return ""
}

// WithCORS answers CORS preflight (OPTIONS + Access-Control-Request-Method)
// requests at the front of the chain — before WithAuth, WithModernMCPCompat or
// the routing mux can reject them — so browsers complete their handshake to
// /mcp, /sse and /message even when RAVN_TOKEN is set: a preflight carries no
// Authorization header and would otherwise die with 401 before the transports'
// own CORS handling ever ran.
//
// Non-preflight cross-origin requests pass through untouched; their
// Access-Control-Allow-* headers are emitted by the transport handlers
// themselves (WithStreamableHTTPCORS / WithSSECORS, built from the SAME origin
// policy), so no response ever carries duplicate CORS headers. Preflights from
// a disallowed origin still get 204 but without Access-Control-Allow-Origin —
// the browser then rejects the preflight itself (same semantics as the SDK).
func WithCORS(allowedOrigins []string, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodOptions || r.Header.Get("Access-Control-Request-Method") == "" {
			next.ServeHTTP(w, r) // not a CORS preflight — ordinary request/probe
			return
		}
		h := w.Header()
		// Vary: Origin — caches must not serve this 204 to another origin.
		h.Add("Vary", "Origin")
		if origin := CORSResolveOrigin(allowedOrigins, r.Header.Get("Origin")); origin != "" {
			h.Set("Access-Control-Allow-Origin", origin)
		}
		h.Set("Access-Control-Allow-Methods", strings.Join(CORSAllowedMethods, ", "))
		h.Set("Access-Control-Allow-Headers", strings.Join(CORSAllowedHeaders, ", "))
		w.WriteHeader(http.StatusNoContent)
	})
}

const DefaultMaxMCPPayloadBytes = 4 << 20 // 4MB

// MaxMCPPayloadBytes reports the request body cap: MCP_MAX_PAYLOAD_BYTES when
// set to a positive integer, else the 4 MiB default.
func MaxMCPPayloadBytes() int64 {
	if v := os.Getenv("MCP_MAX_PAYLOAD_BYTES"); v != "" {
		if n, err := strconv.ParseInt(v, 10, 64); err == nil && n > 0 {
			return n
		}
	}
	return DefaultMaxMCPPayloadBytes
}

// WithModernMCPCompat ensures that incoming requests carrying an Mcp-Protocol-Version
// header have the corresponding _meta protocolVersion populated in params when missing,
// so strict mark3labs/mcp-go modern validation does not reject client notifications
// (such as notifications/roots/list_changed from modelcontextprotocol/go_sdk) with 400.
// It applies this backfill to a single JSON-RPC message and to every message in a
// JSON-RPC 2.0 batch (a top-level array of messages).
//
// Hardening guarantees:
//   - Bounded reads: the body is never buffered beyond MaxMCPPayloadBytes()+1 bytes. We
//     read through io.LimitReader capped at limit+1; landing on exactly limit+1 bytes means
//     the body exceeded the cap and we reject with 413 instead of passing a truncated
//     payload downstream. This is what prevents an unbounded/oversized body from exhausting
//     memory — there is no io.ReadAll on the raw, uncapped request body.
//   - Body always restored: after capturing the bytes we unconditionally re-set r.Body to a
//     fresh in-memory reader (including for empty bodies), so the downstream mcp-go handler
//     can always read the request again. Requests that carry no Mcp-Protocol-Version header
//     are streamed through untouched behind http.MaxBytesReader (still capped, never buffered).
func WithModernMCPCompat(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.Body == nil {
			next.ServeHTTP(w, r)
			return
		}

		limit := MaxMCPPayloadBytes() // policy limit; drives 413 responses (env MCP_MAX_PAYLOAD_BYTES, default 4 MiB)

		// Declared-oversize fast path: reject before allocating or reading anything.
		if r.ContentLength > limit {
			WriteMCPError(w, http.StatusRequestEntityTooLarge, "payload_too_large",
				fmt.Sprintf("request payload exceeds limit of %d bytes", limit))
			return
		}

		protoVer := r.Header.Get("Mcp-Protocol-Version")
		if protoVer == "" {
			// Nothing to backfill. Cap downstream reads against an undeclared oversized body
			// (streamed through, not buffered here) and pass the request on untouched.
			r.Body = http.MaxBytesReader(w, r.Body, limit)
			next.ServeHTTP(w, r)
			return
		}

		// Bounded read: io.LimitReader caps the buffered allocation at limit+1 bytes no matter
		// what the client declared or chunked. Reading exactly limit+1 bytes proves the body was
		// larger than `limit` → 413 (we must not hand a truncated/corrupt payload downstream).
		bodyBytes, err := io.ReadAll(io.LimitReader(r.Body, limit+1))
		if err != nil {
			WriteMCPError(w, http.StatusBadRequest, "bad_request", "failed to read request body")
			return
		}
		if int64(len(bodyBytes)) > limit {
			WriteMCPError(w, http.StatusRequestEntityTooLarge, "payload_too_large",
				fmt.Sprintf("request payload exceeds limit of %d bytes", limit))
			return
		}

		// Backfill _meta.protocolVersion (single message, or each message of a JSON-RPC batch).
		bodyBytes = ApplyProtocolCompat(bodyBytes, protoVer)

		// Unconditionally restore a re-readable body for the downstream handler — including the
		// empty-body case, where the read above already consumed r.Body to EOF.
		r.ContentLength = int64(len(bodyBytes))
		r.Header.Set("Content-Length", strconv.Itoa(len(bodyBytes)))
		r.Body = io.NopCloser(bytes.NewReader(bodyBytes))

		next.ServeHTTP(w, r)
	})
}

// ApplyProtocolCompat backfills _meta["io.modelcontextprotocol/protocolVersion"] into params when
// missing. It handles a single JSON-RPC message (top-level object) and a JSON-RPC 2.0 batch
// (top-level array of messages), applying the same per-message logic to each element so the
// middleware's intent is preserved for every request in a batch. Malformed JSON, or an array
// whose elements are not objects, is returned unchanged (the downstream handler decides how to
// reject it) — it never panics.
func ApplyProtocolCompat(body []byte, protoVer string) []byte {
	trimmed := bytes.TrimSpace(body)
	if len(trimmed) == 0 || trimmed[0] != '[' {
		// Single JSON-RPC message (or a non-JSON payload).
		var msg map[string]any
		if err := json.Unmarshal(body, &msg); err != nil {
			return body // not a JSON object; leave untouched for downstream rejection
		}
		if BackfillProtocolVersion(msg, protoVer) {
			if modified, err := json.Marshal(msg); err == nil {
				return modified
			}
		}
		return body
	}

	// JSON-RPC 2.0 batch: top-level array of messages.
	var msgs []map[string]any
	if err := json.Unmarshal(body, &msgs); err != nil {
		return body // malformed batch; leave untouched for downstream rejection
	}
	changed := false
	for _, m := range msgs {
		if BackfillProtocolVersion(m, protoVer) {
			changed = true
		}
	}
	if changed {
		if modified, err := json.Marshal(msgs); err == nil {
			return modified
		}
	}
	return body
}

// BackfillProtocolVersion adds _meta["io.modelcontextprotocol/protocolVersion"] to a single
// JSON-RPC message when it is missing. It returns true only when the message was actually
// changed (i.e., the protocolVersion key was absent), so callers know they must re-marshal. It
// never overrides an existing value, matching the prior single-message behavior.
func BackfillProtocolVersion(msg map[string]any, protoVer string) bool {
	params, _ := msg["params"].(map[string]any)
	if params == nil {
		params = make(map[string]any)
		msg["params"] = params
	}
	meta, _ := params["_meta"].(map[string]any)
	if meta == nil {
		meta = make(map[string]any)
		params["_meta"] = meta
	}
	const key = "io.modelcontextprotocol/protocolVersion"
	if _, ok := meta[key]; !ok {
		meta[key] = protoVer
		return true
	}
	return false
}

// WriteMCPError writes a minimal JSON error response with a stable status and fixed keys.
func WriteMCPError(w http.ResponseWriter, status int, code, message string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{"error": code, "message": message})
}

// WithAuth gates endpoints (/mcp, /sse, /message) when expectedToken is
// non-empty. When expectedToken is empty, all requests pass through untouched
// (local dev mode). /healthz is never gated.
//
// T6 (per-agent identities): the gate accepts any WELL-FORMED
// "Bearer <non-empty>" Authorization header — not only the exact RAVN_TOKEN.
// ravn-mcp is a pure protocol adapter with no authority of its own: it cannot
// validate per-agent API tokens issued by the upstream ravn-server
// (RAVN_AUTH=multiuser), and must forward them so the upstream can. The
// upstream remains the identity authority — an unknown/invalid token yields a
// 401 there, which every tool result surfaces verbatim via fail(). What the
// gate still rejects at its door: no credential at all, non-Bearer schemes
// (Basic, custom), and empty/malformed Bearer values. The ?token= query
// fallback (legacy SSE clients) remains an EXACT constant-time match on
// RAVN_TOKEN — it exists for a single shared deployment token, not for
// per-agent credentials.
func WithAuth(expectedToken string, next http.Handler) http.Handler {
	if expectedToken == "" {
		return next
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if IsMCPRoute(r.URL.Path) {
			auth := r.Header.Get("Authorization")
			if !IsWellFormedBearer(auth) {
				qToken := r.URL.Query().Get("token")
				if qToken == "" || subtle.ConstantTimeCompare([]byte(qToken), []byte(expectedToken)) != 1 {
					w.Header().Set("Content-Type", "application/json")
					w.WriteHeader(http.StatusUnauthorized)
					_ = json.NewEncoder(w).Encode(map[string]any{
						"error":   "unauthorized",
						"message": "missing or invalid auth token",
					})
					return
				}
			}
		}
		next.ServeHTTP(w, r)
	})
}

// IsWellFormedBearer reports whether header is a syntactically valid
// "Bearer <token>" — scheme case-insensitive, non-empty token after trimming.
// It deliberately does NOT check the token's VALUE: the upstream ravn-server
// decides whether a presented credential is authorized (see WithAuth).
func IsWellFormedBearer(header string) bool {
	parts := strings.SplitN(strings.TrimSpace(header), " ", 2)
	if len(parts) != 2 || !strings.EqualFold(parts[0], "bearer") {
		return false
	}
	return strings.TrimSpace(parts[1]) != ""
}

// ValidBearerToken reports whether header is a well-formed Bearer whose token
// EXACTLY equals expected (constant-time). Used where the gate must identify
// the deployment's shared RAVN_TOKEN specifically; T6 credential forwarding
// (any well-formed bearer) is IsWellFormedBearer.
func ValidBearerToken(header, expected string) bool {
	if header == "" || expected == "" {
		return false
	}
	parts := strings.SplitN(strings.TrimSpace(header), " ", 2)
	if len(parts) != 2 || !strings.EqualFold(parts[0], "bearer") {
		return false
	}
	token := strings.TrimSpace(parts[1])
	if token == "" {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(token), []byte(expected)) == 1
}

// IsMCPRoute reports whether the cleaned path is one of the MCP-protocol
// endpoints (/mcp, /sse, /message).
func IsMCPRoute(p string) bool {
	cleaned := path.Clean(p)
	return cleaned == "/mcp" || cleaned == "/sse" || cleaned == "/message"
}

// ResolveIdentityOpen maps the raw -identity-open / RAVN_IDENTITY_OPEN value
// (already env-fallback'd by the flag default) to the strict-vs-auto policy.
// It reuses apiclient.ParseIdentityOpen — the single canonical parser shared
// with ravn-server, so the two processes' notion of "strict" cannot drift —
// and returns the valid values for startup diagnostics on a typo. A config
// error here must fail fast (exit 2 in main), exactly like an unknown
// transport: strict-vs-auto must never be ambiguous at runtime.
func ResolveIdentityOpen(value string) (open bool, validValues []string, err error) {
	open, err = apiclient.ParseIdentityOpen(value)
	if err != nil {
		validValues = []string{"auto", "strict", "true", "false"}
	}
	return open, validValues, err
}
