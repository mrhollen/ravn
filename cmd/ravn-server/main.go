// Command ravn-server is composition root 1 for ravn (ARCHITECTURE §2):
// env/flag config → SQLite open + migrations → shared Clock/IDGenerator/
// UnitOfWork → ALL use cases → the HTTP adapter (internal/interface/http) on
// a stdlib net/http ServeMux.
//
// This is the ONLY place that imports infrastructure; the http layer receives
// ready-made use-case structs and never sees the database. Slice 3a routes
// Projects + Task-core + the board snapshot; Comments/Artifacts/Acceptance/
// Relations are already constructed so slice 3b only adds routes. RAVN_TOKEN
// gates the /api/v1 routes AND root /metrics with bearer auth when set (auth
// is disabled when unset); RAVN_PUBLIC_METRICS=true opts root /metrics back out
// of that gate for public Prometheus scraping. Slice 5a
// serves the built web UI from RAVN_STATIC_DIR (stdlib fs, SPA fallback);
// a missing dist degrades to the placeholder root instead of failing to boot.
package main

import (
	"context"
	"database/sql"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/mrhollen/ravn/internal/application"
	"github.com/mrhollen/ravn/internal/env"
	"github.com/mrhollen/ravn/internal/infrastructure/clock"
	"github.com/mrhollen/ravn/internal/infrastructure/idgen"
	"github.com/mrhollen/ravn/internal/infrastructure/pubsub"
	"github.com/mrhollen/ravn/internal/infrastructure/pwhash"
	"github.com/mrhollen/ravn/internal/infrastructure/sqlite"
	httpapi "github.com/mrhollen/ravn/internal/interface/http"
)

// version is stamped at build time: -ldflags "-X main.version=..." (see the
// Dockerfile blueprint in ARCHITECTURE §8).
var version = "dev"

func main() {
	os.Exit(run(os.Args[1:], os.Stderr))
}

// run is the injectable server entry point: argv + a stderr writer in, exit code
// out. It is split from main so flag/env resolution, DB-open and artifacts-dir
// failure paths, static-dir detection and the graceful-shutdown wiring can be
// tested without os.Exit or real process stdio. Behavior (defaults, env/flag
// precedence, log messages, exit codes) is unchanged from the former inline
// main body; the only structural difference is that flag parsing uses a
// dedicated FlagSet writing to errW instead of the global flag package.
func run(args []string, errW io.Writer) int {
	fs := flag.NewFlagSet("ravn-server", flag.ContinueOnError)
	fs.SetOutput(errW)

	var (
		addr  = fs.String("addr", env.EnvOr("RAVN_ADDR", ":8080"), "listen address, e.g. :8080")
		data  = fs.String("data", env.EnvOr("RAVN_DATA", "/data/ravn.db"), "path of the SQLite database file")
		token = fs.String("token", os.Getenv("RAVN_TOKEN"),
			"bearer token gating /api/v1 routes and root /metrics (opt the latter back out with RAVN_PUBLIC_METRICS=true); empty disables auth (dev default)")
		static = fs.String("static", env.EnvOr("RAVN_STATIC_DIR", "./web/dist"),
			"directory holding the built web UI (Vite dist); placeholder root is served when it has no index.html")
		artifacts = fs.String("artifacts-dir", env.EnvOr("RAVN_ARTIFACTS_DIR", defaultArtifactsDir()),
			"directory holding stored artifact uploads")
		logLevel = fs.String("log-level", env.EnvOr("LOG_LEVEL", env.EnvOr("RAVN_LOG_LEVEL", "info")),
			"log level: debug, info, warn, error")
		corsOrigins = fs.String("cors-origins", env.EnvOr("RAVN_CORS_ORIGINS", "*"),
			"comma-separated list of allowed CORS origins or '*' for any origin")
		backup = fs.String("backup", "",
			"one-shot mode: write a zero-downtime hot backup (VACUUM INTO) of the database to <path> — must be an absolute path inside RAVN_BACKUP_DIR (default <data dir>/backups) — print a one-line result and exit WITHOUT starting the HTTP server; mutually exclusive with -integrity-check")
		integrityCheck = fs.String("integrity-check", "",
			"one-shot mode: run PRAGMA integrity_check on <db file> with a fresh read-only connection, print ok/FAIL and exit 0/1 without starting the HTTP server; mutually exclusive with -backup")
	)

	if err := fs.Parse(args); err != nil { // bad flag value / unknown flag: usage already printed to errW
		return 2
	}

	// One-shot maintenance modes: -backup and -integrity-check operate on the
	// database file directly and exit — no HTTP server, no artifacts dir. They
	// are checked before any server wiring so a misconfigured deployment still
	// answers to the operator with exactly one line of result.
	if *backup != "" || *integrityCheck != "" {
		return httpapi.RunBackupOrIntegrityCheck(*data, *backup, *integrityCheck, errW, httpapi.OneShotDeps{
			Open:           sqlite.Open,
			BackupTo:       sqlite.BackupTo,
			IntegrityCheck: sqlite.IntegrityCheck,
		})
	}

	lvl := parseLogLevel(*logLevel)
	logger := slog.New(slog.NewTextHandler(errW, &slog.HandlerOptions{
		Level: lvl,
	}))
	slog.SetDefault(logger)
	logger.Info("ravn-server starting",
		"version", version, "addr", *addr, "data", *data, "token_set", *token != "",
		"public_metrics", env.EnvBool("RAVN_PUBLIC_METRICS"), "static_dir", *static, "artifacts_dir", *artifacts, "log_level", lvl.String(), "cors_origins", *corsOrigins)

	// Multi-user auth config (T3): validate RAVN_AUTH + its dependencies up front so a
	// misconfigured deployment fails fast with one clear line instead of booting into an
	// inconsistent gate. RAVN_AUTH=token requires a non-empty token; the session TTL and
	// identity-open knobs must parse. The resolved values are re-derived in
	// newRouterWithPoolAndCORS (env is the single source of truth, so nothing crosses over).
	am, err := httpapi.ResolveAuthMode(os.Getenv("RAVN_AUTH"), *token != "")
	if err != nil {
		logger.Error("invalid RAVN_AUTH", "err", err)
		return 1
	}
	if am == httpapi.AuthModeToken && *token == "" {
		logger.Error("RAVN_AUTH=token requires a non-empty token (flag -token or env RAVN_TOKEN)")
		return 1
	}
	if _, err := httpapi.ParseSessionTTL(os.Getenv("RAVN_SESSION_TTL")); err != nil {
		logger.Error("invalid RAVN_SESSION_TTL", "err", err)
		return 1
	}
	if _, err := httpapi.ParseIdentityOpen(os.Getenv("RAVN_IDENTITY_OPEN")); err != nil {
		logger.Error("invalid RAVN_IDENTITY_OPEN", "err", err)
		return 1
	}

	// Multi-user scoping (T4): RAVN_SCOPING=global|membership must parse, and membership
	// scoping is meaningless without an auth mode that can resolve who is asking — with
	// auth off every request is anonymous, and under membership the fail-closed policy
	// would lock out EVERYONE (including operators of scripts built for auth-off).
	scopingCfg, err := httpapi.ParseScopingMode(os.Getenv("RAVN_SCOPING"))
	if err != nil {
		logger.Error("invalid RAVN_SCOPING", "err", err)
		return 1
	}
	if scopingCfg.MembershipScoped && am == httpapi.AuthModeOff {
		logger.Error("RAVN_SCOPING=membership requires RAVN_AUTH=token or multiuser — with auth off every request is anonymous and the fail-closed policy locks all of them out")
		return 1
	}
	if scopingCfg.MembershipScoped && am == httpapi.AuthModeToken {
		logger.Warn("RAVN_SCOPING=membership with RAVN_AUTH=token: every shared-token request acts as the bypassing OPERATOR, so per-identity scoping is a no-op until identities authenticate via multiuser credentials")
	}

	if err := os.MkdirAll(*artifacts, 0o755); err != nil {
		logger.Error("failed to create artifacts dir", "dir", *artifacts, "err", err)
		return 1
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	pool, closePool, err := sqlite.OpenPool(ctx, *data)
	if err != nil {
		logger.Error("database open failed", "err", err)
		return 1
	}
	defer func() {
		if err := closePool(); err != nil {
			logger.Error("closing database", "err", err)
		}
	}()

	broker := pubsub.NewBroker()
	srv := httpapi.NewHTTPServer(*addr, newRouterWithPoolAndCORS(pool, *static, *token, *artifacts, broker, *corsOrigins))

	errCh := make(chan error, 1)
	go func() {
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
	}()

	select {
	case <-ctx.Done():
		logger.Info("shutdown signal received")
	case err := <-errCh:
		logger.Error("server error", "err", err)
	}

	// Close the event broker immediately upon shutdown signal to unblock active SSE streaming loops.
	if err := broker.Close(); err != nil {
		logger.Error("closing broker", "err", err)
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		logger.Error("graceful shutdown failed; forcing close", "err", err)
		srv.Close()
	}
	logger.Info("stopped")
	return 0
}

// newRouter builds the stdlib ServeMux with Go 1.22 method+wildcard patterns.
// It composes the shared Clock/IDGenerator/UnitOfWork and every use case,
// hands them to the HTTP adapter (internal/interface/http), and mounts the
// /api/v1 routes alongside /healthz and — when staticDir holds a built UI
// (an index.html) — the static assets at "/" with an SPA fallback. The API
// and healthz patterns are exact paths, therefore MORE SPECIFIC than the
// "GET /" catch-all; Go 1.22 mux resolution always prefers the specific one
// regardless of registration order, so static serving can never shadow them
// (proved by TestStaticServingDoesNotShadowAPIAndHealthz).
func newRouter(db *sql.DB, staticDir, token, artifactsDir string) http.Handler {
	return newRouterWithBroker(db, staticDir, token, artifactsDir, pubsub.NewBroker())
}

func newRouterWithBroker(db *sql.DB, staticDir, token, artifactsDir string, broker application.EventBroker) http.Handler {
	corsOrigins := os.Getenv("RAVN_CORS_ORIGINS")
	if corsOrigins == "" {
		corsOrigins = "*"
	}
	return newRouterWithBrokerAndCORS(db, staticDir, token, artifactsDir, broker, corsOrigins)
}

func newRouterWithBrokerAndCORS(db *sql.DB, staticDir, token, artifactsDir string, broker application.EventBroker, corsOrigins string) http.Handler {
	var pool *sqlite.DBPool
	if db != nil {
		pool = &sqlite.DBPool{Writer: db, Reader: db}
	}
	return newRouterWithPoolAndCORS(pool, staticDir, token, artifactsDir, broker, corsOrigins)
}

func newRouterWithPool(pool *sqlite.DBPool, staticDir, token, artifactsDir string) http.Handler {
	return newRouterWithPoolAndBroker(pool, staticDir, token, artifactsDir, pubsub.NewBroker())
}

func newRouterWithPoolAndBroker(pool *sqlite.DBPool, staticDir, token, artifactsDir string, broker application.EventBroker) http.Handler {
	corsOrigins := os.Getenv("RAVN_CORS_ORIGINS")
	if corsOrigins == "" {
		corsOrigins = "*"
	}
	return newRouterWithPoolAndCORS(pool, staticDir, token, artifactsDir, broker, corsOrigins)
}

func newRouterWithPoolAndCORS(pool *sqlite.DBPool, staticDir, token, artifactsDir string, broker application.EventBroker, corsOrigins string) http.Handler {
	mux := http.NewServeMux()

	if broker == nil {
		broker = pubsub.NewBroker()
	}

	// RAVN_PUBLIC_METRICS=true opts root /metrics back out of the bearer gate
	// when a token is set (Prometheus scrapers that cannot send Authorization
	// headers). Empty/false/unset → default: gated whenever a token is set.
	publicMetrics := env.EnvBool("RAVN_PUBLIC_METRICS")

	var (
		writerDB *sql.DB
		readerDB *sql.DB
	)
	if pool != nil {
		writerDB = pool.Writer
		readerDB = pool.Reader
		if readerDB == nil {
			readerDB = writerDB
		}
	}

	var uow application.UnitOfWork
	if writerDB != nil {
		uow = sqlite.NewUnitOfWork(writerDB, sqlite.WithPublisher(broker))
	}
	now := clock.New()
	mint := idgen.New()

	// Multi-user auth (T3): resolve the gate mode + session TTL from env. run() already
	// validated these and exits on error, so the errors here are non-fatal — on any surprise
	// we fall back to safe defaults (token mode / 24h sessions) rather than fail to boot.
	// The auth use case is only built when a writer DB exists; otherwise Deps.Auth stays nil
	// and the /auth/* routes answer 404 ("not enabled").
	authMode := httpapi.AuthModeToken
	if m, e := httpapi.ResolveAuthMode(os.Getenv("RAVN_AUTH"), token != ""); e == nil {
		authMode = m
	}
	sessionTTL, _ := httpapi.ParseSessionTTL(os.Getenv("RAVN_SESSION_TTL")) // 0/invalid → NewAuth default 24h
	var auth *application.Auth
	if uow != nil {
		auth = application.NewAuth(uow, now, mint, pwhash.New(pwhash.DefaultParams()), sessionTTL)
	}

	// Multi-user scoping (T4): RAVN_SCOPING → Deps.Scoping (nil for global/default —
	// every gate short-circuits with zero behavior change), RAVN_IDENTITY_OPEN →
	// Deps.IdentityOpen. run() validated both + their auth-mode combination up front,
	// so the fallbacks in ScopingFromEnv are defense in depth only. The identity
	// resolver is wired whenever a database exists: it performs no I/O until used,
	// and beyond gating it powers the created_by → owner display on rows that carry
	// attribution (multiuser-mode creates); legacy unattributed rows never touch it.
	scopingCfg, identityOpen := httpapi.ScopingFromEnv(os.Getenv("RAVN_SCOPING"), os.Getenv("RAVN_IDENTITY_OPEN"))
	var identity *application.IdentityResolver
	if uow != nil {
		identity = application.NewIdentityResolver(uow)
	}

	// Multi-user membership management (T9): wired whenever a database exists, exactly
	// like the identity resolver — it performs no I/O until used, and its endpoints
	// refuse with 403/404 on deployments where scoping is off or wiring is absent.
	var memberships *application.Memberships
	if uow != nil {
		memberships = application.NewMemberships(uow)
	}

	metrics := httpapi.NewMetrics()
	var events application.EventStore // SSE Last-Event-ID replay (nil = live-only)
	if readerDB != nil {
		events = sqlite.NewEventStore(readerDB)
		metrics.SetTaskStatsFunc(func(ctx context.Context) (map[string]int64, int64, error) {
			return sqlite.CollectTaskMetrics(ctx, readerDB, time.Now())
		})
	} else if writerDB != nil {
		events = sqlite.NewEventStore(writerDB)
		metrics.SetTaskStatsFunc(func(ctx context.Context) (map[string]int64, int64, error) {
			return sqlite.CollectTaskMetrics(ctx, writerDB, time.Now())
		})
	}

	app := httpapi.NewApp(httpapi.Deps{
		Projects:     application.NewProjects(uow, now, mint),
		Tasks:        application.NewTasks(uow, now, mint),
		Comments:     application.NewComments(uow, now, mint),
		Artifacts:    application.NewArtifacts(uow, now, mint),
		Acceptance:   application.NewAcceptance(uow, now, mint),
		Relations:    application.NewRelations(uow, now, mint),
		Memberships:  memberships,
		Auth:         auth,
		Broker:       broker,
		Events:       events,
		Scoping:      scopingCfg,
		Identity:     identity,
		IdentityOpen: identityOpen,
		ArtifactsDir: artifactsDir,
	})
	httpapi.RegisterRoutes(mux, app)

	metricsHandler := metrics.Handler()
	// Root /metrics lives OUTSIDE the /api prefix, so AuthMiddleware never sees
	// it: gate it explicitly with the same bearer requirement as /api/v1/metrics
	// whenever a token is set. RAVN_PUBLIC_METRICS=true (explicit opt-in) keeps
	// it publicly scrapable for Prometheus clients that cannot send an
	// Authorization header; the empty-token local default stays open, as before.
	mux.Handle("GET /metrics", httpapi.GateRootMetrics(token, publicMetrics)(metricsHandler))
	mux.Handle("GET /api/v1/metrics", metricsHandler)

	mux.HandleFunc("GET /healthz", httpapi.HealthzHandler(func(ctx context.Context) string {
		return sqlite.HealthPool(ctx, pool)
	}))

	// POST /api/v1/admin/backup — zero-downtime hot backup (VACUUM INTO).
	// Security: the route sits under the /api prefix, so the standard
	// AuthMiddleware bearer-gates it whenever RAVN_TOKEN is set (401 on
	// missing/mismatched token) — same posture as every other API route. The
	// destination is additionally restricted by sqlite.ResolveBackupDest to an
	// absolute path strictly inside the backup base directory
	// (RAVN_BACKUP_DIR, default <data dir>/backups) — traversal and symlink
	// escapes are rejected with 400, existing targets with 409 (never
	// overwritten). Body: {"dest":"<absolute path>"}. Answer:
	// 200 {"path":...,"bytes":...}; 400 invalid_input; 409 conflict; 500 on DB failure.
	var poolPath string
	if pool != nil {
		poolPath = pool.Path
	}
	backupBase := httpapi.ResolveBackupBase(poolPath)
	var backupRunner httpapi.BackupRunner
	if writerDB != nil {
		backupRunner = func(ctx context.Context, dest string) (string, int64, error) {
			out, n, err := sqlite.BackupTo(ctx, writerDB, backupBase, dest)
			if err != nil {
				switch {
				case errors.Is(err, sqlite.ErrBackupPathInvalid):
					return "", 0, &httpapi.BackupError{StatusCode: http.StatusBadRequest, Message: err.Error()}
				case errors.Is(err, sqlite.ErrBackupExists):
					return "", 0, &httpapi.BackupError{StatusCode: http.StatusConflict, Message: err.Error()}
				}
			}
			return out, n, err
		}
	}
	mux.HandleFunc("POST /api/v1/admin/backup", httpapi.AdminBackupHandler(backupBase, backupRunner))

	if httpapi.HasIndexHTML(staticDir) {
		// Slice 5a (ARCHITECTURE §7): the Go binary serves the Vite build with
		// stdlib only — no web container. "GET /" is the least specific pattern
		// on this mux, so it only ever sees GET/HEAD requests that no API or
		// healthz pattern claimed.
		public := os.DirFS(staticDir)
		mux.Handle("GET /", httpapi.SPAFallback(public))
		slog.Info("serving built web UI", "static_dir", staticDir)
	} else {
		// Graceful degradation (backend-only run, no built UI): keep the
		// placeholder root; never fail to boot.
		slog.Warn("no index.html in static dir; serving placeholder root instead of the web UI", "static_dir", staticDir)
		mux.HandleFunc("GET /", func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			fmt.Fprintln(w, "ravn server ok — API is up; no built web UI found (set RAVN_STATIC_DIR to a Vite dist)")
		})
	}

	corsOpts := httpapi.DefaultCORSOptions()
	corsOpts.AllowedOrigins = httpapi.ParseCORSOrigins(corsOrigins)

	apiHandler := httpapi.AuthGate(authMode, token, auth)(mux)
	meteredHandler := metrics.Middleware(apiHandler)
	corsHandler := httpapi.CORSMiddleware(corsOpts)(meteredHandler)
	return httpapi.SecurityHeadersMiddleware()(corsHandler)
}

// defaultArtifactsDir returns "/artifacts" if present as a directory (e.g. In Docker),
// else "./artifacts" for local development.
func defaultArtifactsDir() string {
	if fi, err := os.Stat("/artifacts"); err == nil && fi.IsDir() {
		return "/artifacts"
	}
	return "./artifacts"
}

// parseLogLevel parses a log level string into a slog.Level.
// Supported values (case-insensitive): debug, info, warn, error.
// Defaults to slog.LevelInfo on unrecognized input.
func parseLogLevel(s string) slog.Level {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "debug":
		return slog.LevelDebug
	case "info":
		return slog.LevelInfo
	case "warn", "warning":
		return slog.LevelWarn
	case "error":
		return slog.LevelError
	default:
		return slog.LevelInfo
	}
}
