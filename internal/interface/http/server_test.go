package httpapi

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// --- JSON writer (promoted from cmd/ravn-server) ----------------------------

func TestWriteJSONMarshalFailure(t *testing.T) {
	rec := httptest.NewRecorder()
	writeJSON(rec, http.StatusOK, make(chan int))
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("writeJSON(marshal-failing value) status = %d, want 500 (body %s)", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "failed to encode response") {
		t.Errorf("error body = %q, want it to name the marshal failure", rec.Body.String())
	}
	if ct := rec.Header().Get("Content-Type"); ct != "application/json" {
		t.Errorf("marshal-fallback Content-Type = %q, want application/json (every response body is JSON)", ct)
	}

	ok := httptest.NewRecorder()
	writeJSON(ok, http.StatusOK, HealthResponse{Status: "ok", DB: "ok"})
	if ok.Code != http.StatusOK || ok.Body.String() != `{"status":"ok","db":"ok"}` {
		t.Errorf("writeJSON(happy path) = %d %q, want 200 %q", ok.Code, ok.Body.String(), `{"status":"ok","db":"ok"}`)
	}
	if ct := ok.Header().Get("Content-Type"); ct != "application/json" {
		t.Errorf("Content-Type = %q, want application/json", ct)
	}
}

// --- healthz ----------------------------------------------------------------

func TestHealthzHandler(t *testing.T) {
	cases := []struct {
		name     string
		check    HealthzCheck
		wantCode int
		wantBody string
	}{
		{name: "ok", check: func(context.Context) string { return "ok" }, wantCode: http.StatusOK,
			wantBody: `{"status":"ok","db":"ok"}`},
		{name: "degraded", check: func(context.Context) string { return "error: database unreachable" }, wantCode: http.StatusServiceUnavailable,
			wantBody: `{"status":"degraded","db":"error: database unreachable"}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			HealthzHandler(tc.check)(rec, httptest.NewRequest(http.MethodGet, "/healthz", nil))
			if rec.Code != tc.wantCode {
				t.Fatalf("status = %d, want %d (body %s)", rec.Code, tc.wantCode, rec.Body.String())
			}
			if rec.Body.String() != tc.wantBody {
				t.Errorf("body = %q, want %q", rec.Body.String(), tc.wantBody)
			}
		})
	}
}

// --- admin backup -----------------------------------------------------------

func TestAdminBackupHandler(t *testing.T) {
	t.Run("success", func(t *testing.T) {
		run := func(context.Context, string) (string, int64, error) {
			return "/backups/out.db", 123, nil
		}
		rec := httptest.NewRecorder()
		AdminBackupHandler("/backups", run)(rec, httptest.NewRequest(http.MethodPost, "/api/v1/admin/backup",
			strings.NewReader(`{"dest":"/backups/out.db"}`)))
		if rec.Code != http.StatusOK || rec.Body.String() != `{"bytes":123,"path":"/backups/out.db"}` {
			t.Errorf("got %d %q", rec.Code, rec.Body.String())
		}
	})

	t.Run("no database", func(t *testing.T) {
		rec := httptest.NewRecorder()
		AdminBackupHandler("/backups", nil)(rec, httptest.NewRequest(http.MethodPost, "/api/v1/admin/backup",
			strings.NewReader(`{"dest":"/backups/out.db"}`)))
		if rec.Code != http.StatusInternalServerError || !strings.Contains(rec.Body.String(), "no database connected") {
			t.Errorf("got %d %q, want 500 no database connected", rec.Code, rec.Body.String())
		}
	})

	t.Run("invalid destination", func(t *testing.T) {
		run := func(context.Context, string) (string, int64, error) {
			return "", 0, &BackupError{StatusCode: http.StatusBadRequest, Message: "dest is relative"}
		}
		rec := httptest.NewRecorder()
		AdminBackupHandler("/backups", run)(rec, httptest.NewRequest(http.MethodPost, "/api/v1/admin/backup",
			strings.NewReader(`{"dest":"relative.db"}`)))
		if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "invalid_input") {
			t.Errorf("got %d %q, want 400 invalid_input", rec.Code, rec.Body.String())
		}
	})

	t.Run("existing target", func(t *testing.T) {
		run := func(context.Context, string) (string, int64, error) {
			return "", 0, &BackupError{StatusCode: http.StatusConflict, Message: "already exists"}
		}
		rec := httptest.NewRecorder()
		AdminBackupHandler("/backups", run)(rec, httptest.NewRequest(http.MethodPost, "/api/v1/admin/backup",
			strings.NewReader(`{"dest":"/backups/out.db"}`)))
		if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "conflict") {
			t.Errorf("got %d %q, want 409 conflict", rec.Code, rec.Body.String())
		}
	})

	t.Run("internal failure", func(t *testing.T) {
		run := func(context.Context, string) (string, int64, error) {
			return "", 0, errors.New("vacuum exploded")
		}
		rec := httptest.NewRecorder()
		AdminBackupHandler("/backups", run)(rec, httptest.NewRequest(http.MethodPost, "/api/v1/admin/backup",
			strings.NewReader(`{"dest":"/backups/out.db"}`)))
		if rec.Code != http.StatusInternalServerError || !strings.Contains(rec.Body.String(), "hot backup failed") {
			t.Errorf("got %d %q, want 500 hot backup failed", rec.Code, rec.Body.String())
		}
	})

	t.Run("malformed body", func(t *testing.T) {
		rec := httptest.NewRecorder()
		AdminBackupHandler("/backups", nil)(rec, httptest.NewRequest(http.MethodPost, "/api/v1/admin/backup",
			strings.NewReader("not-json")))
		if rec.Code != http.StatusBadRequest {
			t.Errorf("got %d %q, want 400 invalid_input", rec.Code, rec.Body.String())
		}
	})
}

// --- root /metrics gate -----------------------------------------------------

func TestGateRootMetrics(t *testing.T) {
	inner := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	t.Run("empty token passes", func(t *testing.T) {
		rec := httptest.NewRecorder()
		GateRootMetrics("", false)(inner).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
		if rec.Code != http.StatusOK {
			t.Errorf("status = %d, want 200", rec.Code)
		}
	})
	t.Run("public metrics passes", func(t *testing.T) {
		rec := httptest.NewRecorder()
		GateRootMetrics("secret", true)(inner).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
		if rec.Code != http.StatusOK {
			t.Errorf("status = %d, want 200", rec.Code)
		}
	})
	t.Run("token set, missing header → 401", func(t *testing.T) {
		rec := httptest.NewRecorder()
		GateRootMetrics("secret", false)(inner).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
		if rec.Code != http.StatusUnauthorized {
			t.Errorf("status = %d, want 401", rec.Code)
		}
	})
	t.Run("token set, valid bearer → 200", func(t *testing.T) {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/metrics", nil)
		req.Header.Set("Authorization", "Bearer secret")
		GateRootMetrics("secret", false)(inner).ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Errorf("status = %d, want 200", rec.Code)
		}
	})
}
