package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	mcpsrv "github.com/mark3labs/mcp-go/server"

	"github.com/mrhollen/ravn/internal/env"
	"github.com/mrhollen/ravn/internal/httpkit"
	"github.com/mrhollen/ravn/internal/infrastructure/apiclient"
	"github.com/mrhollen/ravn/internal/mcp"
)

func TestStatusRecorder_Flush(t *testing.T) {
	rec := httptest.NewRecorder()
	sr := httpkit.NewResponseRecorder(rec)
	if _, ok := any(sr).(http.Flusher); !ok {
		t.Fatal("expected httpkit.ResponseRecorder to implement http.Flusher")
	}
	sr.Flush()
	if !rec.Flushed {
		t.Fatal("expected Flush() to propagate to wrapped ResponseWriter")
	}
}

func TestMessageHandlerWithSessionFallback(t *testing.T) {
	tests := []struct {
		name          string
		url           string
		header        string
		wantSessionID string
	}{
		{
			name:          "standard sessionId in query",
			url:           "/message?sessionId=session-1",
			wantSessionID: "session-1",
		},
		{
			name:          "fallback from Mcp-Session-Id header",
			url:           "/message",
			header:        "session-header-1",
			wantSessionID: "session-header-1",
		},
		{
			name:          "fallback from session_id query param",
			url:           "/message?session_id=session-param-1",
			wantSessionID: "session-param-1",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var gotSessionID string
			innerHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				gotSessionID = r.URL.Query().Get("sessionId")
				w.WriteHeader(http.StatusOK)
			})

			handler := mcp.MessageHandlerWithSessionFallback(innerHandler)

			req := httptest.NewRequest(http.MethodPost, tc.url, nil)
			if tc.header != "" {
				req.Header.Set("Mcp-Session-Id", tc.header)
			}
			rec := httptest.NewRecorder()

			handler.ServeHTTP(rec, req)

			if gotSessionID != tc.wantSessionID {
				t.Fatalf("expected sessionId %q, got %q", tc.wantSessionID, gotSessionID)
			}
		})
	}
}

func TestMuxRouting_StreamableAndSSE(t *testing.T) {
	client := apiclient.New("http://ravn-server:8080", "")
	defaultActor := apiclient.Actor{Type: "agent", Name: "test-agent"}

	mcs := mcpsrv.NewMCPServer("ravn", "test", mcp.ServerOptions()...)
	mcp.RegisterTools(mcs, client, defaultActor)
	mcp.RegisterPrompts(mcs, client, defaultActor)
	mcp.RegisterResources(mcs, client)

	streamable := mcpsrv.NewStreamableHTTPServer(mcs,
		mcpsrv.WithStateLess(true),
		mcpsrv.WithEndpointPath("/mcp"),
		mcpsrv.WithDisableLocalhostProtection(true),
	)

	sse := mcpsrv.NewSSEServer(mcs,
		mcpsrv.WithKeepAlive(false),
		mcpsrv.WithSSEDisableLocalhostProtection(true),
	)

	mux := http.NewServeMux()
	mux.Handle("/mcp", streamable)
	mux.Handle("/sse", sse.SSEHandler())
	mux.Handle("/message", mcp.MessageHandlerWithSessionFallback(sse.MessageHandler()))

	ts := httptest.NewServer(mcp.WithLogging(nil, mcp.WithModernMCPCompat(mux)))
	defer ts.Close()

	// 1. POST /mcp handles initialize
	initPayload := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2024-11-05","capabilities":{},"clientInfo":{"name":"test","version":"1.0"}}}`
	resp, err := http.Post(ts.URL+"/mcp", "application/json", strings.NewReader(initPayload))
	if err != nil {
		t.Fatalf("POST /mcp failed: %v", err)
	}
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected POST /mcp to return 200, got %d", resp.StatusCode)
	}
	var initResp struct {
		Result struct {
			ServerInfo struct {
				Name string `json:"name"`
			} `json:"serverInfo"`
		} `json:"result"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&initResp); err != nil {
		t.Fatalf("failed to decode initialize response: %v", err)
	}
	resp.Body.Close()
	if initResp.Result.ServerInfo.Name != "ravn" {
		t.Fatalf("expected serverInfo.name %q, got %q", "ravn", initResp.Result.ServerInfo.Name)
	}

	// 2. POST /mcp handles notifications/roots/list_changed without 400 Bad Request
	notifPayload := `{"jsonrpc":"2.0","method":"notifications/roots/list_changed"}`
	resp, err = http.Post(ts.URL+"/mcp", "application/json", strings.NewReader(notifPayload))
	if err != nil {
		t.Fatalf("POST /mcp notification failed: %v", err)
	}
	if resp.StatusCode != http.StatusAccepted {
		t.Fatalf("expected POST /mcp notification to return 202 Accepted, got %d", resp.StatusCode)
	}
	resp.Body.Close()

	// 3. POST /mcp with Mcp-Protocol-Version: 2026-07-28 header and NO _meta in body
	// (exactly what modelcontextprotocol/go_sdk sends) is accepted via withModernMCPCompat
	reqModern, _ := http.NewRequest(http.MethodPost, ts.URL+"/mcp", strings.NewReader(notifPayload))
	reqModern.Header.Set("Content-Type", "application/json")
	reqModern.Header.Set("Mcp-Protocol-Version", "2026-07-28")
	reqModern.Header.Set("Mcp-Method", "notifications/roots/list_changed")
	respModern, err := http.DefaultClient.Do(reqModern)
	if err != nil {
		t.Fatalf("POST /mcp modern notification failed: %v", err)
	}
	if respModern.StatusCode != http.StatusAccepted {
		t.Fatalf("expected POST /mcp modern notification to return 202 Accepted, got %d", respModern.StatusCode)
	}
	respModern.Body.Close()

	// 4. GET /mcp provides listening streamable SSE stream (does not return legacy endpoint event)
	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, ts.URL+"/mcp", nil)
	req.Header.Set("Accept", "text/event-stream")
	resp, err = http.DefaultClient.Do(req)
	if err == nil {
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("expected GET /mcp to return 200 OK, got %d", resp.StatusCode)
		}
		ct := resp.Header.Get("Content-Type")
		if !strings.HasPrefix(ct, "text/event-stream") {
			t.Fatalf("expected Content-Type text/event-stream, got %q", ct)
		}
	}

	// 4. GET /sse provides legacy SSE endpoint
	ctxSSE, cancelSSE := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancelSSE()
	reqSSE, _ := http.NewRequestWithContext(ctxSSE, http.MethodGet, ts.URL+"/sse", nil)
	reqSSE.Header.Set("Accept", "text/event-stream")
	respSSE, err := http.DefaultClient.Do(reqSSE)
	if err == nil {
		defer respSSE.Body.Close()
		if respSSE.StatusCode != http.StatusOK {
			t.Fatalf("expected GET /sse to return 200 OK, got %d", respSSE.StatusCode)
		}
	}

	// 5. POST /mcp handles prompts/list
	promptListPayload := `{"jsonrpc":"2.0","id":5,"method":"prompts/list"}`
	respPrompt, err := http.Post(ts.URL+"/mcp", "application/json", strings.NewReader(promptListPayload))
	if err != nil {
		t.Fatalf("POST /mcp prompts/list failed: %v", err)
	}
	if respPrompt.StatusCode != http.StatusOK {
		t.Fatalf("expected POST /mcp prompts/list to return 200, got %d", respPrompt.StatusCode)
	}
	respPrompt.Body.Close()

	// 6. POST /mcp handles resources/list
	resListPayload := `{"jsonrpc":"2.0","id":6,"method":"resources/list"}`
	respRes, err := http.Post(ts.URL+"/mcp", "application/json", strings.NewReader(resListPayload))
	if err != nil {
		t.Fatalf("POST /mcp resources/list failed: %v", err)
	}
	if respRes.StatusCode != http.StatusOK {
		t.Fatalf("expected POST /mcp resources/list to return 200, got %d", respRes.StatusCode)
	}
	respRes.Body.Close()
}

func TestWithAuth_DisabledWhenTokenEmpty(t *testing.T) {
	innerCalled := false
	inner := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		innerCalled = true
		w.WriteHeader(http.StatusOK)
	})

	handler := mcp.WithAuth("", inner)

	for _, p := range []string{"/mcp", "/sse", "/message", "/healthz"} {
		innerCalled = false
		req := httptest.NewRequest(http.MethodPost, p, nil)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("expected path %s with empty token to return 200, got %d", p, rec.Code)
		}
		if !innerCalled {
			t.Fatalf("expected inner handler to be called for %s", p)
		}
	}
}

// TestWithAuth_RejectsMissingOrInvalidToken pins the gate's T6 contract: when
// RAVN_TOKEN is set, MISSING and MALFORMED credentials are rejected here (401).
// A well-formed Bearer whose VALUE differs from RAVN_TOKEN is no longer a
// gate-level rejection — the adapter forwards it to the upstream ravn-server,
// which is the identity authority (T6 per-agent tokens; see
// TestWithAuth_AcceptsWellFormedPerAgentTokens).
func TestWithAuth_RejectsMissingOrInvalidToken(t *testing.T) {
	const secret = "mcp-secret-token-123"
	innerCalled := false
	inner := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		innerCalled = true
		w.WriteHeader(http.StatusOK)
	})
	handler := mcp.WithAuth(secret, inner)

	cases := []struct {
		name       string
		path       string
		authHeader string
	}{
		{"missing auth header /mcp", "/mcp", ""},
		{"missing auth header /sse", "/sse", ""},
		{"missing auth header /message", "/message", ""},
		{"empty bearer", "/mcp", "Bearer "},
		{"whitespace bearer", "/mcp", "Bearer    "},
		{"basic auth scheme", "/mcp", "Basic dXNlcjpwYXNz"},
		{"custom scheme", "/mcp", "Token " + secret},
		{"missing space in bearer", "/mcp", "Bearer" + secret},
		{"invalid query token", "/mcp?token=wrong-token", ""},
		{"empty query token", "/mcp?token=", ""},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			innerCalled = false
			req := httptest.NewRequest(http.MethodPost, tc.path, nil)
			if tc.authHeader != "" {
				req.Header.Set("Authorization", tc.authHeader)
			}
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, req)

			if rec.Code != http.StatusUnauthorized {
				t.Fatalf("expected 401 Unauthorized, got %d", rec.Code)
			}
			if innerCalled {
				t.Fatalf("inner handler was called on unauthorized request")
			}
			if ct := rec.Header().Get("Content-Type"); ct != "application/json" {
				t.Errorf("expected Content-Type application/json, got %q", ct)
			}
			var body map[string]any
			if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
				t.Fatalf("failed to decode error body: %v", err)
			}
			if body["error"] != "unauthorized" {
				t.Errorf("expected error field to be 'unauthorized', got %v", body["error"])
			}
			if body["message"] != "missing or invalid auth token" {
				t.Errorf("expected message 'missing or invalid auth token', got %v", body["message"])
			}
		})
	}
}

func TestWithAuth_AcceptsValidBearerToken(t *testing.T) {
	const secret = "mcp-secret-token-123"
	inner := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	handler := mcp.WithAuth(secret, inner)

	headers := []string{
		"Bearer " + secret,
		"bearer " + secret,
		"BEARER " + secret,
		"Bearer  " + secret + " ",
		"  Bearer " + secret + "  ",
	}

	for _, p := range []string{"/mcp", "/sse", "/message"} {
		for _, h := range headers {
			t.Run(p+"_"+h, func(t *testing.T) {
				req := httptest.NewRequest(http.MethodPost, p, nil)
				req.Header.Set("Authorization", h)
				rec := httptest.NewRecorder()
				handler.ServeHTTP(rec, req)
				if rec.Code != http.StatusOK {
					t.Fatalf("expected 200 OK for %s with header %q, got %d", p, h, rec.Code)
				}
			})
		}
	}
}

// TestWithAuth_AcceptsWellFormedPerAgentTokens pins T6: with RAVN_TOKEN set,
// ANY well-formed "Bearer <non-empty>" header passes the gate — including one
// whose value differs from RAVN_TOKEN (a per-agent API token) — and is
// forwarded verbatim. The upstream ravn-server (RAVN_AUTH=multiuser) is the
// identity authority: it validates the presented credential and 401s anything
// invalid, which every tool result surfaces verbatim. The gate itself only
// rejects missing or malformed credentials.
func TestWithAuth_AcceptsWellFormedPerAgentTokens(t *testing.T) {
	const secret = "mcp-secret-token-123"
	innerHit := 0
	seenHeader := ""
	inner := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		innerHit++
		seenHeader = r.Header.Get("Authorization")
		w.WriteHeader(http.StatusOK)
	})
	handler := mcp.WithAuth(secret, inner)

	for _, p := range []string{"/mcp", "/sse", "/message"} {
		t.Run(p, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, p, nil)
			req.Header.Set("Authorization", "Bearer some-agent-per-token")
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, req)
			if rec.Code != http.StatusOK {
				t.Fatalf("%s: well-formed per-agent bearer must pass the gate, got %d (body %s)", p, rec.Code, rec.Body.String())
			}
			if seenHeader != "Bearer some-agent-per-token" {
				t.Errorf("Authorization header not forwarded verbatim: %q", seenHeader)
			}
		})
	}
	if innerHit != 3 {
		t.Fatalf("inner handler called %d times, want 3", innerHit)
	}
}

func TestWithAuth_AcceptsQueryParamFallback(t *testing.T) {
	const secret = "mcp-secret-token-123"
	inner := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	handler := mcp.WithAuth(secret, inner)

	for _, p := range []string{"/sse?token=" + secret, "/mcp?token=" + secret, "/message?sessionId=123&token=" + secret} {
		t.Run(p, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, p, nil)
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, req)
			if rec.Code != http.StatusOK {
				t.Fatalf("expected 200 OK for %s, got %d", p, rec.Code)
			}
		})
	}
}

func TestWithAuth_HealthzNeverGated(t *testing.T) {
	const secret = "mcp-secret-token-123"
	inner := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	handler := mcp.WithAuth(secret, inner)

	cases := []struct {
		name   string
		header string
	}{
		{"no auth", ""},
		{"invalid auth", "Bearer wrong-token"},
		{"valid auth", "Bearer " + secret},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/healthz", nil)
			if tc.header != "" {
				req.Header.Set("Authorization", tc.header)
			}
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, req)
			if rec.Code != http.StatusOK {
				t.Fatalf("expected /healthz to return 200 OK, got %d", rec.Code)
			}
		})
	}
}

func TestValidBearerToken(t *testing.T) {
	const secret = "mysecret"
	tests := []struct {
		header   string
		expected string
		want     bool
	}{
		{"Bearer mysecret", secret, true},
		{"bearer mysecret", secret, true},
		{"BEARER mysecret", secret, true},
		{"Bearer  mysecret ", secret, true},
		{"Bearer wrong", secret, false},
		{"Bearer", secret, false},
		{"Bearer ", secret, false},
		{"", secret, false},
		{"Bearer mysecret", "", false},
		{"Basic mysecret", secret, false},
		{"Bearer mysecret extra", secret, false},
	}

	for _, tt := range tests {
		got := mcp.ValidBearerToken(tt.header, tt.expected)
		if got != tt.want {
			t.Errorf("mcp.ValidBearerToken(%q, %q) = %v, want %v", tt.header, tt.expected, got, tt.want)
		}
	}
}

func TestIsMCPRoute(t *testing.T) {
	tests := []struct {
		path string
		want bool
	}{
		{"/mcp", true},
		{"/mcp/", true},
		{"/sse", true},
		{"/sse/", true},
		{"/message", true},
		{"/message/", true},
		{"/healthz", false},
		{"/healthz/", false},
		{"/", false},
		{"/random", false},
		{"/healthz/../mcp", true},
		{"/mcp/subpath", false},
	}

	for _, tt := range tests {
		got := mcp.IsMCPRoute(tt.path)
		if got != tt.want {
			t.Errorf("mcp.IsMCPRoute(%q) = %v, want %v", tt.path, got, tt.want)
		}
	}
}

func TestWithAuth_EndToEndStack(t *testing.T) {
	const secret = "stack-secret-xyz"
	client := apiclient.New("http://ravn-server:8080", secret)
	defaultActor := apiclient.Actor{Type: "agent", Name: "test-agent"}

	mcs := mcpsrv.NewMCPServer("ravn", "test", mcp.ServerOptions()...)
	mcp.RegisterTools(mcs, client, defaultActor)

	streamable := mcpsrv.NewStreamableHTTPServer(mcs,
		mcpsrv.WithStateLess(true),
		mcpsrv.WithEndpointPath("/mcp"),
		mcpsrv.WithDisableLocalhostProtection(true),
	)

	sse := mcpsrv.NewSSEServer(mcs,
		mcpsrv.WithKeepAlive(false),
		mcpsrv.WithSSEDisableLocalhostProtection(true),
		mcpsrv.WithAppendQueryToMessageEndpoint(),
	)

	mux := http.NewServeMux()
	mux.Handle("/mcp", streamable)
	mux.Handle("/sse", sse.SSEHandler())
	mux.Handle("/message", mcp.MessageHandlerWithSessionFallback(sse.MessageHandler()))
	mux.HandleFunc("GET /healthz", mcp.HealthzHandler(client))

	ts := httptest.NewServer(mcp.WithLogging(nil, mcp.WithAuth(secret, mcp.WithModernMCPCompat(mux))))
	defer ts.Close()

	// 1. Unauthenticated POST /mcp -> 401
	initPayload := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2024-11-05","capabilities":{},"clientInfo":{"name":"test","version":"1.0"}}}`
	resp, err := http.Post(ts.URL+"/mcp", "application/json", strings.NewReader(initPayload))
	if err != nil {
		t.Fatalf("POST /mcp failed: %v", err)
	}
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 Unauthorized for unauthenticated POST /mcp, got %d", resp.StatusCode)
	}
	resp.Body.Close()

	// 2. Unauthenticated GET /sse -> 401
	resp, err = http.Get(ts.URL + "/sse")
	if err != nil {
		t.Fatalf("GET /sse failed: %v", err)
	}
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 Unauthorized for unauthenticated GET /sse, got %d", resp.StatusCode)
	}
	resp.Body.Close()

	// 3. Authenticated POST /mcp with Bearer header -> 200
	req, _ := http.NewRequest(http.MethodPost, ts.URL+"/mcp", strings.NewReader(initPayload))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+secret)
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("authenticated POST /mcp failed: %v", err)
	}
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK for authenticated POST /mcp, got %d", resp.StatusCode)
	}
	var authInitResp struct {
		Result struct {
			ServerInfo struct {
				Name string `json:"name"`
			} `json:"serverInfo"`
		} `json:"result"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&authInitResp); err != nil {
		t.Fatalf("failed to decode authenticated initialize response: %v", err)
	}
	resp.Body.Close()
	if authInitResp.Result.ServerInfo.Name != "ravn" {
		t.Fatalf("expected serverInfo.name %q, got %q", "ravn", authInitResp.Result.ServerInfo.Name)
	}

	// 4. Authenticated GET /sse with ?token= query param -> 200
	ctxSSE, cancelSSE := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancelSSE()
	reqSSE, _ := http.NewRequestWithContext(ctxSSE, http.MethodGet, ts.URL+"/sse?token="+secret, nil)
	reqSSE.Header.Set("Accept", "text/event-stream")
	respSSE, err := http.DefaultClient.Do(reqSSE)
	if err == nil {
		defer respSSE.Body.Close()
		if respSSE.StatusCode != http.StatusOK {
			t.Fatalf("expected 200 OK for GET /sse?token=..., got %d", respSSE.StatusCode)
		}
	}

	// 5. GET /healthz without auth -> 200 or 503 (HealthzHandler checks upstream, but never 401)
	respHealth, err := http.Get(ts.URL + "/healthz")
	if err != nil {
		t.Fatalf("GET /healthz failed: %v", err)
	}
	if respHealth.StatusCode == http.StatusUnauthorized {
		t.Fatalf("expected /healthz to NOT be 401 Unauthorized, got 401")
	}
	respHealth.Body.Close()
}

type infiniteReader struct{}

func (infiniteReader) Read(p []byte) (int, error) {
	for i := range p {
		p[i] = 'a'
	}
	return len(p), nil
}

func TestWithModernMCPCompat_PayloadLimits(t *testing.T) {
	innerCalled := false
	var capturedBody []byte
	inner := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		innerCalled = true
		if r.Body != nil {
			capturedBody, _ = io.ReadAll(r.Body)
		}
		w.WriteHeader(http.StatusOK)
	})

	handler := mcp.WithModernMCPCompat(inner)

	t.Run("normal request within limit has protocolVersion backfilled", func(t *testing.T) {
		innerCalled = false
		capturedBody = nil
		payload := `{"jsonrpc":"2.0","method":"notifications/roots/list_changed"}`
		req := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(payload))
		req.Header.Set("Mcp-Protocol-Version", "2026-07-28")
		rec := httptest.NewRecorder()

		handler.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("expected 200 OK, got %d", rec.Code)
		}
		if !innerCalled {
			t.Fatal("expected inner handler to be called")
		}
		var parsed map[string]any
		if err := json.Unmarshal(capturedBody, &parsed); err != nil {
			t.Fatalf("failed to parse backfilled body: %v", err)
		}
		params := parsed["params"].(map[string]any)
		meta := params["_meta"].(map[string]any)
		if meta["io.modelcontextprotocol/protocolVersion"] != "2026-07-28" {
			t.Fatalf("expected protocolVersion '2026-07-28', got %v", meta["io.modelcontextprotocol/protocolVersion"])
		}
	})

	t.Run("content length exceeding limit is rejected with 413", func(t *testing.T) {
		innerCalled = false
		t.Setenv("MCP_MAX_PAYLOAD_BYTES", "1024")
		req := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(strings.Repeat("x", 2048)))
		req.Header.Set("Mcp-Protocol-Version", "2026-07-28")
		rec := httptest.NewRecorder()

		handler.ServeHTTP(rec, req)

		if rec.Code != http.StatusRequestEntityTooLarge {
			t.Fatalf("expected 413 Payload Too Large, got %d", rec.Code)
		}
		if innerCalled {
			t.Fatal("inner handler should not be called on 413")
		}
		var resp map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
			t.Fatalf("failed to unmarshal 413 response: %v", err)
		}
		if resp["error"] != "payload_too_large" {
			t.Fatalf("expected error 'payload_too_large', got %v", resp["error"])
		}
	})

	t.Run("infinite streaming body bounded by MaxBytesReader and rejected with 413", func(t *testing.T) {
		innerCalled = false
		t.Setenv("MCP_MAX_PAYLOAD_BYTES", "512")
		// Unknown Content-Length (-1) with infinite stream
		req := httptest.NewRequest(http.MethodPost, "/mcp", infiniteReader{})
		req.ContentLength = -1
		req.Header.Set("Mcp-Protocol-Version", "2026-07-28")
		rec := httptest.NewRecorder()

		handler.ServeHTTP(rec, req)

		if rec.Code != http.StatusRequestEntityTooLarge {
			t.Fatalf("expected 413 Payload Too Large, got %d", rec.Code)
		}
		if innerCalled {
			t.Fatal("inner handler should not be called on 413")
		}
	})

	t.Run("request exceeding default limit without env var is rejected with 413", func(t *testing.T) {
		innerCalled = false
		// Large payload (> 4MB)
		req := httptest.NewRequest(http.MethodPost, "/mcp", nil)
		req.ContentLength = int64(mcp.DefaultMaxMCPPayloadBytes + 1)
		req.Header.Set("Mcp-Protocol-Version", "2026-07-28")
		rec := httptest.NewRecorder()

		handler.ServeHTTP(rec, req)

		if rec.Code != http.StatusRequestEntityTooLarge {
			t.Fatalf("expected 413 Payload Too Large, got %d", rec.Code)
		}
		if innerCalled {
			t.Fatal("inner handler should not be called on 413")
		}
	})
}

func TestUpstreamAndAgentDefaults(t *testing.T) {
	if got := env.EnvOr("RAVN_API_URL", "http://ravn-server:8080"); got != "http://ravn-server:8080" {
		t.Fatalf("expected default RAVN_API_URL %q, got %q", "http://ravn-server:8080", got)
	}
	if got := env.EnvOr("RAVN_AGENT_NAME", "agent"); got != "agent" {
		t.Fatalf("expected default RAVN_AGENT_NAME %q, got %q", "agent", got)
	}

	t.Setenv("RAVN_API_URL", "http://custom-ravn-server:8080")
	if got := env.EnvOr("RAVN_API_URL", "http://ravn-server:8080"); got != "http://custom-ravn-server:8080" {
		t.Fatalf("expected overridden RAVN_API_URL %q, got %q", "http://custom-ravn-server:8080", got)
	}
}

// TestResolveIdentityOpen pins the startup identity-policy seam: every alias
// the canonical parser accepts maps to the right strict-vs-auto policy (the
// flag default already env-fallbacks RAVN_IDENTITY_OPEN before this runs),
// and a typo is an error carrying the valid values for the fail-fast log.
func TestResolveIdentityOpen(t *testing.T) {
	cases := []struct {
		name      string
		value     string
		wantOpen  bool
		wantErr   bool
		wantValid []string
	}{
		{"default auto is open", "auto", true, false, nil},
		{"empty defers to open (pre-T6 behavior)", "", true, false, nil},
		{"true family", "true", true, false, nil},
		{"1 alias", "1", true, false, nil},
		{"yes alias", "yes", true, false, nil},
		{"on alias", "on", true, false, nil},
		{"case-insensitive AUTO", "AUTO", true, false, nil},
		{"surrounding whitespace trimmed", "  strict  ", false, false, nil},
		{"strict is closed", "strict", false, false, nil},
		{"closed alias", "closed", false, false, nil},
		{"false family", "false", false, false, nil},
		{"0 alias", "0", false, false, nil},
		{"no alias", "no", false, false, nil},
		{"off alias", "off", false, false, nil},
		{"typo is an error with valid values", "STRICTLY", false, true, []string{"auto", "strict", "true", "false"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			open, valid, err := mcp.ResolveIdentityOpen(tc.value)
			if (err != nil) != tc.wantErr {
				t.Fatalf("mcp.ResolveIdentityOpen(%q) error = %v, want error %v", tc.value, err, tc.wantErr)
			}
			if open != tc.wantOpen {
				t.Errorf("mcp.ResolveIdentityOpen(%q) open = %v, want %v", tc.value, open, tc.wantOpen)
			}
			if tc.wantErr {
				if len(valid) != len(tc.wantValid) || valid[0] != tc.wantValid[0] {
					t.Errorf("valid values = %v, want %v", valid, tc.wantValid)
				}
				if !strings.Contains(err.Error(), "not one of") {
					t.Errorf("error should name the valid set, got %q", err.Error())
				}
			} else if valid != nil {
				t.Errorf("valid values on success = %v, want nil", valid)
			}
		})
	}
}

// TestWithModernMCPCompat_OversizedUndeclaredBodyRejected exercises the io.LimitReader read
// path (not the declared-ContentLength fast path): an oversized body whose Content-Length is
// hidden (-1) must be bounded by the cap, rejected with 413, never reach the inner handler,
// and cause no panic or unbounded allocation.
func TestWithModernMCPCompat_OversizedUndeclaredBodyRejected(t *testing.T) {
	innerCalled := false
	var captured []byte
	inner := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		innerCalled = true
		if r.Body != nil {
			captured, _ = io.ReadAll(r.Body)
		}
		w.WriteHeader(http.StatusOK)
	})
	handler := mcp.WithModernMCPCompat(inner)

	t.Setenv("MCP_MAX_PAYLOAD_BYTES", "64") // cap the read at 64+1 bytes
	req := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(strings.Repeat("y", 128)))
	req.ContentLength = -1 // hide declared length so the LimitReader path must bound it
	req.Header.Set("Mcp-Protocol-Version", "2026-07-28")
	rec := httptest.NewRecorder()

	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("expected 413 for oversized undeclared body, got %d", rec.Code)
	}
	if innerCalled {
		t.Fatal("inner handler must not be called on 413")
	}
	var resp map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("failed to decode 413 body: %v", err)
	}
	if resp["error"] != "payload_too_large" {
		t.Fatalf("expected error 'payload_too_large', got %v", resp["error"])
	}
	if len(captured) != 0 {
		t.Fatalf("downstream must not receive a body on 413, got %d bytes", len(captured))
	}
}

// TestWithModernMCPCompat_BatchArrayBackfilledPerMessage verifies that a JSON-RPC 2.0 batch
// (top-level array) is detected and the protocolVersion backfill is applied to every element,
// without overwriting an already-present value, and that a re-readable body is restored for
// the downstream handler.
func TestWithModernMCPCompat_BatchArrayBackfilledPerMessage(t *testing.T) {
	serve := func(body string) []byte {
		var captured []byte
		inner := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Body != nil {
				captured, _ = io.ReadAll(r.Body)
			}
			w.WriteHeader(http.StatusOK)
		})
		handler := mcp.WithModernMCPCompat(inner)
		req := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(body))
		req.Header.Set("Mcp-Protocol-Version", "2026-07-28")
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("expected 200 for batch body, got %d (body=%q)", rec.Code, body)
		}
		return captured
	}

	t.Run("both messages backfilled", func(t *testing.T) {
		captured := serve(`[{"jsonrpc":"2.0","method":"notifications/roots/list_changed"},{"jsonrpc":"2.0","id":7,"method":"tools/list"}]`)
		var msgs []map[string]any
		if err := json.Unmarshal(captured, &msgs); err != nil {
			t.Fatalf("downstream body is not a JSON array: %v (body=%q)", err, string(captured))
		}
		if len(msgs) != 2 {
			t.Fatalf("expected 2 messages preserved in the batch, got %d", len(msgs))
		}
		for i, m := range msgs {
			params, _ := m["params"].(map[string]any)
			meta, _ := params["_meta"].(map[string]any)
			if meta == nil {
				t.Fatalf("message %d: expected _meta to be present", i)
			}
			if v, ok := meta["io.modelcontextprotocol/protocolVersion"]; !ok || v != "2026-07-28" {
				t.Fatalf("message %d: expected protocolVersion '2026-07-28', got %v (present=%v)", i, v, ok)
			}
		}
	})

	t.Run("existing value preserved, missing one filled", func(t *testing.T) {
		captured := serve(`[{"jsonrpc":"2.0","method":"notifications/initialized","params":{"_meta":{"io.modelcontextprotocol/protocolVersion":"2025-11-05"}}},{"jsonrpc":"2.0","id":9,"method":"prompts/list"}]`)
		var msgs []map[string]any
		if err := json.Unmarshal(captured, &msgs); err != nil {
			t.Fatalf("downstream body is not a JSON array: %v (body=%q)", err, string(captured))
		}
		params0, _ := msgs[0]["params"].(map[string]any)
		meta0, _ := params0["_meta"].(map[string]any)
		if meta0["io.modelcontextprotocol/protocolVersion"] != "2025-11-05" {
			t.Fatalf("message 0: pre-existing protocolVersion was overwritten, got %v", meta0["io.modelcontextprotocol/protocolVersion"])
		}
		params1, _ := msgs[1]["params"].(map[string]any)
		meta1, _ := params1["_meta"].(map[string]any)
		if v, ok := meta1["io.modelcontextprotocol/protocolVersion"]; !ok || v != "2026-07-28" {
			t.Fatalf("message 1: expected protocolVersion '2026-07-28', got %v (present=%v)", v, ok)
		}
	})
}

// TestWithModernMCPCompat_MalformedArrayBodyDoesNotPanicAndRestores guards against a body that
// is a top-level array but whose elements are not objects: the middleware must not panic and
// must restore a re-readable, byte-identical body for the downstream handler to reject.
func TestWithModernMCPCompat_MalformedArrayBodyDoesNotPanicAndRestores(t *testing.T) {
	original := `[1,"not-an-object",3.5]`
	var captured []byte
	innerCalled := false
	inner := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		innerCalled = true
		if r.Body != nil {
			captured, _ = io.ReadAll(r.Body)
		}
		w.WriteHeader(http.StatusOK)
	})
	handler := mcp.WithModernMCPCompat(inner)

	req := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(original))
	req.Header.Set("Mcp-Protocol-Version", "2026-07-28")
	rec := httptest.NewRecorder()

	handler.ServeHTTP(rec, req) // must not panic

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 (pass-through of an in-limit malformed body), got %d", rec.Code)
	}
	if !innerCalled {
		t.Fatal("inner handler should be called for a malformed but in-limit body")
	}
	if string(captured) != original {
		t.Fatalf("downstream body was altered:\n got  %q\n want %q", captured, original)
	}
}

// TestWithModernMCPCompat_EmptyBodyRestoredReadable verifies the empty-body edge: after the
// middleware reads (and consumes) the request body to EOF, it must unconditionally restore a
// fresh, non-nil, re-readable reader so downstream can Read without error (clean EOF for an
// empty payload).
func TestWithModernMCPCompat_EmptyBodyRestoredReadable(t *testing.T) {
	innerCalled := false
	var readErr error
	var gotLen int
	var bodyNil bool
	inner := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		innerCalled = true
		bodyNil = (r.Body == nil)
		if !bodyNil {
			got, err := io.ReadAll(r.Body)
			readErr = err
			gotLen = len(got)
		}
		w.WriteHeader(http.StatusOK)
	})
	handler := mcp.WithModernMCPCompat(inner)

	req := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(""))
	req.Header.Set("Mcp-Protocol-Version", "2026-07-28")
	rec := httptest.NewRecorder()

	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 for empty body, got %d", rec.Code)
	}
	if !innerCalled {
		t.Fatal("inner handler should be called")
	}
	if bodyNil {
		t.Fatal("r.Body must not be nil downstream after an empty-body pass through the middleware")
	}
	if readErr != nil {
		t.Fatalf("downstream ReadAll of the restored empty body returned an error: %v", readErr)
	}
	if gotLen != 0 {
		t.Fatalf("expected 0 bytes for an empty body, got %d", gotLen)
	}
}

// TestWithModernMCPCompat_SingleObjectBodyRestoredAndBackfilled is a self-contained regression:
// the normal single-object path must still backfill _meta.protocolVersion AND restore the full
// re-readable body (original fields intact) for the downstream handler.
func TestWithModernMCPCompat_SingleObjectBodyRestoredAndBackfilled(t *testing.T) {
	var captured []byte
	inner := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Body != nil {
			captured, _ = io.ReadAll(r.Body)
		}
		w.WriteHeader(http.StatusOK)
	})
	handler := mcp.WithModernMCPCompat(inner)

	payload := `{"jsonrpc":"2.0","method":"notifications/roots/list_changed"}`
	req := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(payload))
	req.Header.Set("Mcp-Protocol-Version", "2026-07-28")
	rec := httptest.NewRecorder()

	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 for single object, got %d", rec.Code)
	}
	var parsed map[string]any
	if err := json.Unmarshal(captured, &parsed); err != nil {
		t.Fatalf("downstream body is not a JSON object: %v (body=%q)", err, string(captured))
	}
	params, _ := parsed["params"].(map[string]any)
	meta, _ := params["_meta"].(map[string]any)
	if meta == nil {
		t.Fatal("expected _meta to be present in the downstream body")
	}
	if meta["io.modelcontextprotocol/protocolVersion"] != "2026-07-28" {
		t.Fatalf("expected protocolVersion '2026-07-28', got %v", meta["io.modelcontextprotocol/protocolVersion"])
	}
	if parsed["jsonrpc"] != "2.0" || parsed["method"] != "notifications/roots/list_changed" {
		t.Fatalf("original message fields were corrupted downstream: %v", parsed)
	}
}

// nonEmptyLines splits a stream on newlines and drops the empty entries
// (response framing is one JSON-RPC document per line).
func nonEmptyLines(s string) []string {
	var out []string
	for _, ln := range strings.Split(s, "\n") {
		if strings.TrimSpace(ln) != "" {
			out = append(out, ln)
		}
	}
	return out
}

// TestRunStdio_HandshakeServesJSONRPC drives the stdio run path exactly like a
// standard MCP client (Claude Desktop, Cursor, IDE extensions) does: JSON-RPC
// on stdin/stdout of a subprocess — no port is bound. It asserts that
// initialize yields a well-formed response (jsonrpc 2.0, matching id,
// serverInfo.name "ravn", non-empty capabilities) and that tools/list returns
// the registered tool names, proving the shared MCPServer object is fully
// wired in stdio mode just as it is behind HTTP.
func TestRunStdio_HandshakeServesJSONRPC(t *testing.T) {
	mcs := newMCPServer("http://ravn-server:8080", "", "test-agent", true)

	stdin := strings.NewReader(strings.Join([]string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2024-11-05","capabilities":{},"clientInfo":{"name":"stdio-test","version":"1.0"}}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/list","params":{}}`,
	}, "\n") + "\n")

	var stdout bytes.Buffer
	if err := runStdio(context.Background(), stdin, &stdout, mcs); err != nil {
		t.Fatalf("runStdio returned error: %v (stdout=%q)", err, stdout.String())
	}

	lines := nonEmptyLines(stdout.String())
	if len(lines) == 0 {
		t.Fatal("expected JSON-RPC responses on stdout, got none")
	}

	var initResp, toolsResp map[string]any
	for _, line := range lines {
		var msg map[string]any
		if err := json.Unmarshal([]byte(line), &msg); err != nil {
			t.Fatalf("stdout carried non-JSON text %q: %v", line, err)
		}
		id, _ := msg["id"].(float64)
		switch id {
		case 1:
			initResp = msg
		case 2:
			toolsResp = msg
		}
	}

	if initResp == nil {
		t.Fatalf("no response for initialize (id=1) on stdout: %q", stdout.String())
	}
	if initResp["jsonrpc"] != "2.0" {
		t.Errorf("initialize response jsonrpc = %v, want %q", initResp["jsonrpc"], "2.0")
	}
	result, _ := initResp["result"].(map[string]any)
	if result == nil {
		t.Fatalf("initialize response missing result: %v", initResp)
	}
	info, _ := result["serverInfo"].(map[string]any)
	if info["name"] != "ravn" {
		t.Errorf("initialize serverInfo.name = %v, want %q", result["serverInfo"], "ravn")
	}
	caps, ok := result["capabilities"].(map[string]any)
	if !ok || len(caps) == 0 {
		t.Errorf("initialize capabilities missing or empty: %v", result["capabilities"])
	}

	if toolsResp == nil {
		t.Fatalf("no response for tools/list (id=2) on stdout: %q", stdout.String())
	}
	tres, _ := toolsResp["result"].(map[string]any)
	var tools []any
	if tres != nil {
		tools, _ = tres["tools"].([]any)
	}
	if len(tools) == 0 {
		t.Fatalf("tools/list returned no tools: %v", toolsResp)
	}
	names := map[string]bool{}
	for _, raw := range tools {
		tool, _ := raw.(map[string]any)
		name, _ := tool["name"].(string)
		names[name] = true
	}
	for _, want := range []string{"list_projects", "create_task", "get_task"} {
		if !names[want] {
			t.Errorf("tools/list over stdio missing %q; got %v", want, names)
		}
	}
}

// TestRunStdio_StdoutCarriesOnlyJSONRPC asserts stream isolation in stdio mode:
// every non-empty line written to stdout is a valid JSON-RPC message — no stray
// log or banner text may corrupt the protocol stream — and even error paths
// stay inside the protocol (malformed input → PARSE_ERROR -32700, unknown
// method → METHOD_NOT_FOUND -32601, both on stdout). os.Stderr is captured in
// parallel to prove no protocol line ever leaks into it.
func TestRunStdio_StdoutCarriesOnlyJSONRPC(t *testing.T) {
	// The SDK builds its StdioServer error logger from os.Stderr at
	// construction time (NewStdioServer), so the capture must be installed
	// before runStdio is called.
	stderrPipeR, stderrPipeW, err := os.Pipe()
	if err != nil {
		t.Fatalf("os.Pipe: %v", err)
	}
	oldStderr := os.Stderr
	os.Stderr = stderrPipeW
	defer func() { os.Stderr = oldStderr }()

	mcs := newMCPServer("http://ravn-server:8080", "", "test-agent", true)
	stdin := strings.NewReader(strings.Join([]string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2024-11-05","capabilities":{},"clientInfo":{"name":"stdio-test","version":"1.0"}}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`this is not json at all`,
		`{"jsonrpc":"2.0","id":9,"method":"no/such/method","params":{}}`,
	}, "\n") + "\n")

	var stdout bytes.Buffer
	if err := runStdio(context.Background(), stdin, &stdout, mcs); err != nil {
		t.Fatalf("runStdio returned error: %v (stdout=%q)", err, stdout.String())
	}
	stderrPipeW.Close()
	stderrCaptured, _ := io.ReadAll(stderrPipeR)
	stderrPipeR.Close()

	out := stdout.String()
	lines := nonEmptyLines(out)
	if len(lines) == 0 {
		t.Fatal("expected JSON-RPC responses on stdout")
	}

	var parseErrSeen, unknownMethodSeen bool
	for _, line := range lines {
		var msg map[string]any
		if err := json.Unmarshal([]byte(line), &msg); err != nil {
			t.Fatalf("stdout carried non-JSON text (stray log?): %q: %v", line, err)
		}
		if _, ok := msg["jsonrpc"]; !ok {
			t.Fatalf("stdout line is not a JSON-RPC message (stray log?): %q", line)
		}
		errObj, _ := msg["error"].(map[string]any)
		if errObj == nil {
			continue
		}
		code, _ := errObj["code"].(float64)
		switch {
		case msg["id"] == nil && code == -32700:
			parseErrSeen = true
		case msg["id"] != nil && code == -32601:
			unknownMethodSeen = true
		}
	}

	if !parseErrSeen {
		t.Errorf("malformed input line did not produce a PARSE_ERROR (-32700) response on stdout: %q", out)
	}
	if !unknownMethodSeen {
		t.Errorf("unknown method did not produce a METHOD_NOT_FOUND (-32601) response on stdout: %q", out)
	}

	for _, line := range lines {
		if strings.Contains(string(stderrCaptured), line) {
			t.Errorf("JSON-RPC protocol line leaked into stderr: %q", line)
		}
	}
}

// ---- CORS (browser MCP clients: MCP Inspector web UI, browser extensions) ----

// corsHeaderSet splits a comma-separated header value into a trimmed set so the
// tests can assert exact membership instead of substring luck.
func corsHeaderSet(value string) map[string]bool {
	set := map[string]bool{}
	for _, part := range strings.Split(value, ",") {
		if p := strings.TrimSpace(part); p != "" {
			set[p] = true
		}
	}
	return set
}

// assertCORSOptionContract verifies a preflight response carries the full
// contract a browser needs to proceed with real /mcp and /sse requests.
func assertCORSOptionContract(t *testing.T, resp *http.Response, targetPath string) {
	t.Helper()
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("OPTIONS %s: expected 204 No Content, got %d", targetPath, resp.StatusCode)
	}
	if got := resp.Header.Get("Access-Control-Allow-Origin"); got == "" {
		t.Fatalf("OPTIONS %s: missing Access-Control-Allow-Origin header", targetPath)
	}
	methods := corsHeaderSet(resp.Header.Get("Access-Control-Allow-Methods"))
	for _, m := range []string{"GET", "POST", "OPTIONS"} {
		if !methods[m] {
			t.Errorf("OPTIONS %s: Access-Control-Allow-Methods (%v) does not include %q", targetPath, methods, m)
		}
	}
	headers := corsHeaderSet(resp.Header.Get("Access-Control-Allow-Headers"))
	for _, h := range []string{"Content-Type", "Authorization", "Mcp-Session-Id", "Mcp-Protocol-Version"} {
		if !headers[h] {
			t.Errorf("OPTIONS %s: Access-Control-Allow-Headers (%v) does not include %q", targetPath, headers, h)
		}
	}
}

// corsDoPreflight issues a browser-shaped preflight (OPTIONS + Origin +
// Access-Control-Request-Method/-Headers, NO Authorization — exactly what a
// cross-origin fetch() sends before its first real request).
func corsDoPreflight(t *testing.T, tsURL, targetPath, origin string) *http.Response {
	t.Helper()
	req, err := http.NewRequest(http.MethodOptions, tsURL+targetPath, nil)
	if err != nil {
		t.Fatalf("building preflight request: %v", err)
	}
	req.Header.Set("Origin", origin)
	req.Header.Set("Access-Control-Request-Method", "POST")
	req.Header.Set("Access-Control-Request-Headers",
		"Content-Type, Authorization, Mcp-Session-Id, Mcp-Protocol-Version")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("preflight OPTIONS %s failed: %v", targetPath, err)
	}
	return resp
}

// TestCORSPreflight_McpAndSSEEndpoints verifies the default policy ("*"): a
// browser-shaped preflight to BOTH /mcp and /sse is answered 204 with
// Access-Control-Allow-Origin plus methods/headers covering everything the MCP
// Inspector sends. This stands in for "the Inspector can connect without CORS
// errors" on the default local configuration.
func TestCORSPreflight_McpAndSSEEndpoints(t *testing.T) {
	t.Setenv(mcp.CORSOriginsEnv, "") // blank → default "*" policy
	handler, _, _ := buildHandlerStack(nil, "http://ravn-server:8080", "", "test-agent", true)
	ts := httptest.NewServer(handler) // ephemeral port; never a fixed one
	defer ts.Close()

	for _, p := range []string{"/mcp", "/sse"} {
		t.Run(p, func(t *testing.T) {
			resp := corsDoPreflight(t, ts.URL, p, "http://localhost:6274") // typical Inspector origin
			defer resp.Body.Close()

			assertCORSOptionContract(t, resp, p)

			if got := resp.Header.Get("Access-Control-Allow-Origin"); got != "*" {
				t.Errorf("default policy: expected Access-Control-Allow-Origin %q, got %q", "*", got)
			}
			if got := resp.Header.Get("Access-Control-Allow-Credentials"); got != "" {
				t.Errorf("credentials must not be allowed by default, got %q", got)
			}
		})
	}
}

// TestCORS_CrossOriginSimpleRequestCarriesAllowOrigin verifies that real
// (non-preflight) cross-origin responses from BOTH transports carry a matching
// Access-Control-Allow-Origin — the SDK transport hooks, not just the early
// preflight layer — and that they deliberately carry no
// Access-Control-Allow-Credentials.
func TestCORS_CrossOriginSimpleRequestCarriesAllowOrigin(t *testing.T) {
	t.Setenv(mcp.CORSOriginsEnv, "") // blank → default "*" policy
	handler, _, _ := buildHandlerStack(nil, "http://ravn-server:8080", "", "test-agent", true)
	ts := httptest.NewServer(handler)
	defer ts.Close()

	const origin = "http://localhost:6274"

	t.Run("POST /mcp initialize", func(t *testing.T) {
		initPayload := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2024-11-05","capabilities":{},"clientInfo":{"name":"inspector","version":"1.0"}}}`
		req, _ := http.NewRequest(http.MethodPost, ts.URL+"/mcp", strings.NewReader(initPayload))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Origin", origin)

		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("cross-origin POST /mcp failed: %v", err)
		}
		defer resp.Body.Close()

		if resp.StatusCode != http.StatusOK {
			t.Fatalf("expected 200 OK for cross-origin POST /mcp, got %d", resp.StatusCode)
		}
		if got := resp.Header.Get("Access-Control-Allow-Origin"); got == "" {
			t.Fatal("cross-origin POST /mcp response is missing Access-Control-Allow-Origin")
		}
		if got := resp.Header.Get("Access-Control-Allow-Credentials"); got != "" {
			t.Errorf("credentials must not be allowed, got %q", got)
		}
	})

	t.Run("GET /sse stream open", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
		defer cancel()
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, ts.URL+"/sse", nil)
		req.Header.Set("Accept", "text/event-stream")
		req.Header.Set("Origin", origin)

		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("cross-origin GET /sse failed: %v", err)
		}
		defer resp.Body.Close()

		if resp.StatusCode != http.StatusOK {
			t.Fatalf("expected 200 OK for cross-origin GET /sse, got %d", resp.StatusCode)
		}
		if got := resp.Header.Get("Access-Control-Allow-Origin"); got == "" {
			t.Fatal("cross-origin GET /sse response is missing Access-Control-Allow-Origin")
		}
	})
}

// TestCORSPreflight_AnsweredBeforeAuthWhenTokenSet proves the middleware
// ordering: with RAVN_TOKEN gating the routes, a preflight (which carries no
// Authorization header) must STILL be answered 204 with CORS headers — it is
// handled by withCORS before withAuth can reject it — while unauthenticated
// real requests are still rejected.
func TestCORSPreflight_AnsweredBeforeAuthWhenTokenSet(t *testing.T) {
	const secret = "cors-auth-secret"
	t.Setenv(mcp.CORSOriginsEnv, "") // blank → default "*" policy
	handler, _, _ := buildHandlerStack(nil, "http://ravn-server:8080", secret, "test-agent", true)
	ts := httptest.NewServer(handler)
	defer ts.Close()

	for _, p := range []string{"/mcp", "/sse"} {
		t.Run(p, func(t *testing.T) {
			resp := corsDoPreflight(t, ts.URL, p, "http://inspector.example")
			defer resp.Body.Close()

			assertCORSOptionContract(t, resp, p) // 204 + full contract despite auth being on
		})
	}

	// A real unauthenticated request is still rejected — CORS did not loosen auth.
	resp, err := http.Post(ts.URL+"/mcp", "application/json", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`))
	if err != nil {
		t.Fatalf("POST /mcp failed: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 for unauthenticated POST /mcp, got %d", resp.StatusCode)
	}
}

// TestCORS_OriginsEnvOverrideHonored verifies RAVN_MCP_CORS_ORIGINS: pinned
// origins are echoed back exactly (never "*") on both the preflight layer and
// the transport handlers, disallowed origins receive no Allow-Origin at all
// (the browser then fails their handshake), and comma-separated entries all
// work.
func TestCORS_OriginsEnvOverrideHonored(t *testing.T) {
	t.Setenv(mcp.CORSOriginsEnv, "https://inspector.example.com , https://lan-ravn.example")
	handler, _, _ := buildHandlerStack(nil, "http://ravn-server:8080", "", "test-agent", true)
	ts := httptest.NewServer(handler)
	defer ts.Close()

	// Both comma-separated entries are honored on prefights.
	for _, origin := range []string{"https://inspector.example.com", "https://lan-ravn.example"} {
		t.Run("preflight_"+origin, func(t *testing.T) {
			resp := corsDoPreflight(t, ts.URL, "/mcp", origin)
			defer resp.Body.Close()

			assertCORSOptionContract(t, resp, "/mcp")
			if got := resp.Header.Get("Access-Control-Allow-Origin"); got != origin {
				t.Errorf("expected echoed origin %q, got %q (must not be *)", origin, got)
			}
		})
	}

	// A disallowed origin gets 204 but NO Access-Control-Allow-Origin.
	t.Run("preflight_disallowed_origin", func(t *testing.T) {
		resp := corsDoPreflight(t, ts.URL, "/sse", "https://evil.example")
		defer resp.Body.Close()

		if resp.StatusCode != http.StatusNoContent {
			t.Fatalf("expected 204 even for a disallowed origin, got %d", resp.StatusCode)
		}
		if got := resp.Header.Get("Access-Control-Allow-Origin"); got != "" {
			t.Errorf("disallowed origin must not receive Allow-Origin, got %q", got)
		}
	})

	// The same policy reaches the transport handlers on real responses.
	initPayload := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2024-11-05","capabilities":{},"clientInfo":{"name":"inspector","version":"1.0"}}}`
	t.Run("POST /mcp allowed origin echoed", func(t *testing.T) {
		req, _ := http.NewRequest(http.MethodPost, ts.URL+"/mcp", strings.NewReader(initPayload))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Origin", "https://inspector.example.com")

		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("POST /mcp failed: %v", err)
		}
		defer resp.Body.Close()

		if resp.StatusCode != http.StatusOK {
			t.Fatalf("expected 200 OK, got %d", resp.StatusCode)
		}
		if got := resp.Header.Get("Access-Control-Allow-Origin"); got != "https://inspector.example.com" {
			t.Errorf("expected echoed origin on transport response, got %q", got)
		}
	})

	t.Run("POST /mcp disallowed origin gets no Allow-Origin", func(t *testing.T) {
		req, _ := http.NewRequest(http.MethodPost, ts.URL+"/mcp", strings.NewReader(initPayload))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Origin", "https://evil.example")

		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("POST /mcp failed: %v", err)
		}
		defer resp.Body.Close()

		if resp.StatusCode != http.StatusOK {
			t.Fatalf("expected 200 OK (transport still serves), got %d", resp.StatusCode)
		}
		if got := resp.Header.Get("Access-Control-Allow-Origin"); got != "" {
			t.Errorf("disallowed origin must not receive Allow-Origin on transport responses, got %q", got)
		}
	})
}

// TestCORSPreflight_AllowedOriginsParsing verifies the RAVN_MCP_CORS_ORIGINS
// parsing contract: blank/absent → wildcard default, comma-separated entries
// are trimmed and non-empty only, all-comma input falls back to the default.
func TestCORSPreflight_AllowedOriginsParsing(t *testing.T) {
	cases := []struct {
		env  string
		want []string
	}{
		{"", []string{"*"}},
		{"   ", []string{"*"}},
		{"https://a.test", []string{"https://a.test"}},
		{" https://a.test ,https://b.test,", []string{"https://a.test", "https://b.test"}},
		{" , , ", []string{"*"}},
	}
	for _, tc := range cases {
		t.Run("env="+tc.env, func(t *testing.T) {
			t.Setenv(mcp.CORSOriginsEnv, tc.env)
			if got := mcp.CORSAllowedOrigins(); !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("mcp.CORSAllowedOrigins() with env=%q = %v, want %v", tc.env, got, tc.want)
			}
		})
	}
}

// TestCORSPreflight_ResolveOrigin verifies origin resolution: wildcard matches
// everything (staying "*"), explicit entries match exactly and are echoed,
// everything else resolves to "" (no Allow-Origin advertised), and a missing
// Origin header is never matched.
func TestCORSPreflight_ResolveOrigin(t *testing.T) {
	cases := []struct {
		name    string
		allowed []string
		origin  string
		want    string
	}{
		{"wildcard matches any origin", []string{"*"}, "https://any.example", "*"},
		{"wildcard with empty origin", []string{"*"}, "", ""},
		{"exact match echoed", []string{"https://a.test"}, "https://a.test", "https://a.test"},
		{"second of several entries", []string{"https://a.test", "https://b.test"}, "https://b.test", "https://b.test"},
		{"no match", []string{"https://a.test"}, "https://evil.example", ""},
		{"nil list matches nothing", nil, "https://a.test", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := mcp.CORSResolveOrigin(tc.allowed, tc.origin); got != tc.want {
				t.Fatalf("mcp.CORSResolveOrigin(%v, %q) = %q, want %q", tc.allowed, tc.origin, got, tc.want)
			}
		})
	}
}
