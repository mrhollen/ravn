// server.go holds the transport-level pieces the composition root wires up:
// the /healthz handler, the admin backup handler, the SPA static fallback,
// the root /metrics bearer gate, the one-shot backup/integrity-check mode, and
// the *http.Server construction. All functions here avoid infrastructure
// imports — database/filesystem capabilities arrive as injected closures from
// the composition root (cmd/ravn-server), which keeps the onion clean.
package httpapi

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// HealthResponse is the /healthz body (ARCHITECTURE §8): 200 with db "ok" when
// the SELECT 1 ping succeeds, 503 degraded otherwise.
type HealthResponse struct {
	Status string `json:"status"` // "ok" | "degraded"
	DB     string `json:"db"`     // "ok" | "error: …"
}

// HealthzCheck is the injected database-liveness probe: returns "ok" or
// "error: <reason>" (see sqlite.HealthPool/Health). The composition root wires
// it so the adapter never imports a persistence driver.
type HealthzCheck func(ctx context.Context) string

// HealthzHandler serves GET /healthz. A nil check degrades the response to
// "error: database pool is nil" — the same nil-pool semantics the composition
// root's probe produced before the handler was extracted.
func HealthzHandler(check HealthzCheck) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		dbStatus := check(r.Context())
		res := HealthResponse{Status: "ok", DB: dbStatus}
		code := http.StatusOK
		if strings.HasPrefix(dbStatus, "error:") {
			res.Status = "degraded"
			code = http.StatusServiceUnavailable
		}
		writeJSON(w, code, res)
	}
}

// BackupError is the typed failure the injected backup capability returns for
// a destination rejected by policy (invalid/missing base, existing target).
// StatusCode carries the HTTP status (400 invalid_input or 409 conflict);
// Message is the caller-visible reason. Any other error is treated as an
// internal failure by the handler.
type BackupError struct {
	StatusCode int
	Message    string
}

func (e *BackupError) Error() string { return e.Message }

// BackupRunner performs the hot-backup capability against the live database.
// On success it returns the written path and size in bytes. On failure it
// returns either a *BackupError (policy rejection → 400/409) or a plain error
// (internal failure → 500). A nil runner answers 500 ("no database connected").
type BackupRunner func(ctx context.Context, dest string) (out string, n int64, err error)

// AdminBackupHandler serves POST /api/v1/admin/backup — zero-downtime hot
// backup (VACUUM INTO). The composition root passes backupBase + a runner that
// performs the backup; the handler owns the JSON contract only.
func AdminBackupHandler(backupBase string, backup BackupRunner) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Dest string `json:"dest"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{
				"error":   ErrCodeInvalidInput,
				"message": fmt.Sprintf("expected JSON body {\"dest\":\"<absolute path inside the backup base directory %s>\"} — e.g. {\"dest\":\"%s\"}", backupBase, filepath.Join(backupBase, "ravn-2026.db")),
			})
			return
		}
		if backup == nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{
				"error":   ErrCodeInternal,
				"message": "no database connected to this server",
			})
			return
		}
		out, n, err := backup(r.Context(), req.Dest)
		// Each branch writes EXACTLY ONE response (no fall-through — the first
		// WriteHeader of a request is the only legal one).
		switch {
		case err == nil:
			writeJSON(w, http.StatusOK, map[string]any{"path": out, "bytes": n})
		default:
			var berr *BackupError
			if errors.As(err, &berr) {
				if berr.StatusCode == http.StatusBadRequest {
					writeJSON(w, http.StatusBadRequest, map[string]any{
						"error":   ErrCodeInvalidInput,
						"message": berr.Message,
					})
					return
				}
				writeJSON(w, http.StatusConflict, map[string]any{
					"error":   ErrCodeConflict,
					"message": berr.Message,
				})
				return
			}
			slog.Error("admin hot backup failed", "err", err)
			writeJSON(w, http.StatusInternalServerError, map[string]any{
				"error":   ErrCodeInternal,
				"message": "hot backup failed (VACUUM INTO error — see server log)",
			})
		}
	}
}

// hasIndexHTML reports whether dir exists and directly contains an index.html
// file — the marker that a built web UI is present to serve.
func HasIndexHTML(dir string) bool {
	info, err := os.Stat(filepath.Join(dir, "index.html"))
	return err == nil && !info.IsDir()
}

// SPAFallback serves the built web UI from static via stdlib (FileServerFS).
// A GET/HEAD whose path maps to a real file is served as-is with its content
// type; any other request that is NOT under /api or /healthz falls back to
// index.html so client-side routing deep links work. Paths under /api,
// /healthz, or /metrics that still reach this handler are unknown routes — 404,
// never index.html (the real patterns for them are more specific than "GET /"
// and win first).
//
// Only real files are delegated to FileServer. Directories are deliberately NOT
// served as-is: for any subdirectory without an index.html the stdlib emits an
// auto-generated HTML listing — information disclosure of the asset tree.
// Directory requests therefore fall through like any other unmatched route:
// /api, /healthz, /metrics, or /artifacts prefixes 404; everything else gets
// the SPA root index (client-side routing). This is intentional even if a
// future subdirectory contains its own index.html — this handler never surfaces
// subdirectory content via the file server.
//
// The fallback rewrites the path to "/" rather than "/index.html": FileServer
// itself redirects any request whose path ends in "/index.html" to "./" (see
// serveFile in net/http/fs.go), which would loop on deep links. Serving the
// dist root is how FileServer delivers index.html anyway — 200, no redirect.
func SPAFallback(static fs.FS) http.Handler {
	fileServer := http.FileServerFS(static)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Real files only — never directories: delegating a directory to
		// FileServer would let the stdlib emit an auto-generated HTML listing
		// for any subdirectory lacking index.html (information disclosure).
		if info, err := fs.Stat(static, strings.TrimPrefix(r.URL.Path, "/")); err == nil && !info.IsDir() {
			fileServer.ServeHTTP(w, r) // real file: served as-is with its content type
			return
		}
		p := r.URL.Path
		if p == "/api" || strings.HasPrefix(p, "/api/") || p == "/healthz" || strings.HasPrefix(p, "/healthz/") || p == "/metrics" || strings.HasPrefix(p, "/metrics/") || p == "/artifacts" || strings.HasPrefix(p, "/artifacts/") {
			http.NotFound(w, r)
			return
		}
		spa := r.Clone(r.Context())
		u := *spa.URL
		u.Path = "/" // no file here: serve the dist index and let the app route client-side
		spa.URL = &u
		fileServer.ServeHTTP(w, spa)
	})
}

// GateRootMetrics returns the middleware applied to root /metrics: bearer auth
// (the same 401 contract as AuthMiddleware) whenever a token is configured,
// unless RAVN_PUBLIC_METRICS explicitly opted the route in for public scraping.
// With no token it returns next untouched — the zero-config local default keeps
// /metrics openly scrapable, preserving existing local Prometheus setups.
func GateRootMetrics(token string, publicMetrics bool) func(http.Handler) http.Handler {
	if token == "" || publicMetrics {
		return func(next http.Handler) http.Handler { return next }
	}
	return BearerGate(token)
}

// ResolveBackupBase returns the directory hot backups may be written into:
// env RAVN_BACKUP_DIR wins; otherwise a "backups" subdirectory of the data
// directory (RAVN_DATA=/data/ravn.db → /data/backups, i.e. on the ravn-data
// volume in Docker). When no data path is known (raw *sql.DB pools built in
// tests) it degrades to CWD-relative "backups" — still absolute-anchored and
// validated by sqlite.ResolveBackupDest before any write.
func ResolveBackupBase(dataPath string) string {
	if v := strings.TrimSpace(os.Getenv("RAVN_BACKUP_DIR")); v != "" {
		return filepath.Clean(v)
	}
	if dataPath != "" && dataPath != ":memory:" {
		return filepath.Join(filepath.Dir(dataPath), "backups")
	}
	return "backups"
}

// OneShotDeps is the injected capability set for the one-shot maintenance modes.
// The composition root wires the sqlite-backed implementations; keeping the
// database code out of this adapter keeps the onion clean.
type OneShotDeps struct {
	// Open opens the database at path; returns the close func. Only used by -backup.
	Open func(ctx context.Context, path string) (*sql.DB, func() error, error)
	// BackupTo writes a zero-downtime hot backup of db to dest inside the base dir.
	BackupTo func(ctx context.Context, db *sql.DB, baseDir, dest string) (string, int64, error)
	// IntegrityCheck runs PRAGMA integrity_check on file (nil → always ok is NOT
	// allowed: this is the verification gate; the composition root passes sqlite.IntegrityCheck).
	IntegrityCheck func(ctx context.Context, file string) error
}

// RunBackupOrIntegrityCheck implements the one-shot maintenance modes and
// returns the process exit code. Exactly one of backupDest / checkPath must be
// non-empty (enforced before the call). Each mode prints EXACTLY ONE line of
// result to w and never starts the HTTP server:
//
//	-backup <dest>            open the DB, VACUUM INTO a hot snapshot at dest
//	                          (validated against the backup base dir), verify it
//	                          with PRAGMA integrity_check → 0 on ok.
//	-integrity-check <file>   fresh read-only PRAGMA integrity_check → 0 on "ok".
func RunBackupOrIntegrityCheck(dataPath, backupDest, checkPath string, w io.Writer, deps OneShotDeps) int {
	if backupDest != "" && checkPath != "" {
		fmt.Fprintln(w, "ravn-server: -backup and -integrity-check are mutually exclusive")
		return 2
	}
	ctx := context.Background()

	if checkPath != "" {
		if err := deps.IntegrityCheck(ctx, checkPath); err != nil {
			fmt.Fprintf(w, "integrity_check FAIL: %v\n", err)
			return 1
		}
		fmt.Fprintf(w, "integrity_check ok: %s\n", checkPath)
		return 0
	}

	db, closeDB, err := deps.Open(ctx, dataPath)
	if err != nil {
		fmt.Fprintf(w, "backup failed: open database %q: %v\n", dataPath, err)
		return 1
	}
	defer func() { _ = closeDB() }()

	out, n, err := deps.BackupTo(ctx, db, ResolveBackupBase(dataPath), backupDest)
	if err != nil {
		fmt.Fprintf(w, "backup failed: %v\n", err)
		return 1
	}
	if iErr := deps.IntegrityCheck(ctx, out); iErr != nil {
		fmt.Fprintf(w, "backup written but integrity_check FAIL: %s (%d bytes) — %v\n", out, n, iErr)
		return 1
	}
	fmt.Fprintf(w, "backup ok: %s (%d bytes) integrity_check=ok\n", out, n)
	return 0
}

const (
	DefaultReadHeaderTimeout = 5 * time.Second
	DefaultReadTimeout       = 15 * time.Second
	DefaultIdleTimeout       = 60 * time.Second
)

// NewHTTPServer creates an *http.Server configured with robust timeouts to prevent
// connection exhaustion attacks (Slowloris headers/body and indefinite idle keep-alives).
func NewHTTPServer(addr string, handler http.Handler) *http.Server {
	return NewHTTPServerWithTimeouts(addr, handler, DefaultReadHeaderTimeout, DefaultReadTimeout, DefaultIdleTimeout)
}

// NewHTTPServerWithTimeouts allows constructing an *http.Server with custom timeout durations (e.g. for testing).
func NewHTTPServerWithTimeouts(addr string, handler http.Handler, readHeaderTimeout, readTimeout, idleTimeout time.Duration) *http.Server {
	return &http.Server{
		Addr:              addr,
		Handler:           handler,
		ReadHeaderTimeout: readHeaderTimeout,
		ReadTimeout:       readTimeout,
		IdleTimeout:       idleTimeout,
	}
}
