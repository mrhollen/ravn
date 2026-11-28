// setup.go holds RouterConfig — the validated, resolved "server-setup" value
// the composition root builds ONCE in run() and hands to the wiring closure.
// It is a pure-data value object: no env access, no I/O, no infrastructure
// imports, so cmd/ravn-server and its test stacks construct it freely. The
// router builder (newRouter in cmd/ravn-server) takes this struct plus
// injected runtime deps — it never re-reads the environment for any value run()
// already validated, so the two layers cannot drift.
package httpapi

import (
	"time"

	"github.com/mrhollen/ravn/internal/domain"
)

// RouterConfig is everything the router builder needs, resolved once in run().
// The zero value is usable (auth off, default session TTL handled by the
// auth use case, global scoping, wildcard CORS, public metrics off), so test
// stacks can construct it with just the fields they care about. Deps that are
// runtime concerns (database pool, event broker) are passed separately — they
// are infrastructure impls, which this package deliberately does not import.
type RouterConfig struct {
	// StaticDir is the built web UI directory (Vite dist); a directory with no
	// index.html degrades the root route to the placeholder text.
	StaticDir string
	// ArtifactsDir is the directory holding stored artifact uploads (created by
	// the composition root, never here).
	ArtifactsDir string
	// Token is the shared bearer token; empty disables auth (dev default).
	Token string
	// AuthMode is the resolved RAVN_AUTH value (ResolveAuthMode) — never re-read
	// from env by the builder. Token/multiuser gating flows from this; the zero
	// value fails safe to the strictest (multiuser) gate, so composition roots
	// MUST set it via ResolveAuthMode — that is the one mandatory field.
	AuthMode AuthMode
	// SessionTTL is the resolved RAVN_SESSION_TTL (ParseSessionTTL); <= 0 in this
	// value flows through to NewAuth, which applies its 24h default.
	SessionTTL time.Duration
	// Scoping is the resolved RAVN_SCOPING value (ParseScopingMode); nil means
	// global/default — every gate short-circuits, matching zero-config deploys.
	Scoping *domain.ScopingConfig
	// IdentityOpen is the resolved RAVN_IDENTITY_OPEN (ParseIdentityOpen); an
	// authenticated credential principal may create projects.
	IdentityOpen bool
	// CORSOrigins is the resolved RAVN_CORS_ORIGINS, already split into origins
	// (ParseCORSOrigins). Empty means the wildcard default ("*"), matching
	// DefaultCORSOptions.
	CORSOrigins []string
	// PublicMetrics opts root /metrics back out of the bearer gate (RAVN_PUBLIC_METRICS).
	PublicMetrics bool
}
