package application

import (
	"strings"
	"time"

	"github.com/mrhollen/ravn/internal/domain"
)

// List pagination constants. They match the REST contract (ARCHITECTURE §5):
// pages of 20 by default, at most 100 rows per page. Values above the max are
// clamped here; TaskRepository.List applies whatever limit it is given.
const (
	defaultListLimit = 20
	maxListLimit     = 100

	// Resume-payload tail limits (GetDetail). Comment limits follow §5's
	// comment_limit contract (default 10, max 50); the event tail defaults to
	// 20 (the slice-2B spec) with a generous 100 cap.
	defaultCommentLimit = 10
	maxCommentLimit     = 50
	defaultEventLimit   = 20
	maxEventLimit       = 100

	// Duplicate-candidate limits (FindDuplicateCandidates, slice 2D2b). A
	// request for 0 asks for the default advisory set; requests above the list
	// max are clamped to it. The SCAN itself is unbounded — every open task of
	// the project is scored from a titles-only read (TaskRepository.OpenTitles,
	// no full rows materialized); only this returned advisory list is capped,
	// and Tier 2 can add FTS-backed matching (ARCHITECTURE §3).
	defaultDuplicateLimit = 5
	maxDuplicateLimit     = maxListLimit
)

// Claim-lease TTL constants (slice 2C). DefaultClaimTTL applies when a caller
// passes ttlSec = 0 to Claim; maxClaimTTL caps per-call overrides (clamped, not
// rejected) so a misbehaving agent cannot pin a lease open-ended. The default
// is overridable via Tasks.WithDefaultClaimTTL so tests can inject tiny TTLs.
const (
	DefaultClaimTTL = 900 * time.Second // 15 minutes — the documented claim default
	maxClaimTTL     = 3600 * time.Second
)

// Tasks implements the task use cases: create, update, list, get, the one-call
// resume payload (GetDetail), and the atomic TTL-lease lifecycle (Claim,
// Release, Heartbeat). It depends only on the ports in this package; concrete
// wiring happens in the cmd/* composition roots.
type Tasks struct {
	uow   UnitOfWork
	clock Clock
	idgen IDGenerator

	// claimTTL is the default lease duration applied when Claim's ttlSec is 0.
	claimTTL time.Duration
}

// NewTasks returns the Tasks use case bound to uow, clock, and idgen. Use
// cases mint IDs and stamp timestamps before calling ports (ADR); adapters
// store values exactly as given. The default claim TTL is DefaultClaimTTL.
func NewTasks(uow UnitOfWork, clock Clock, idgen IDGenerator) *Tasks {
	return &Tasks{uow: uow, clock: clock, idgen: idgen, claimTTL: DefaultClaimTTL}
}

// WithDefaultClaimTTL returns a copy of s that applies ttl whenever Claim is
// called with ttlSec = 0. Production wiring keeps the DefaultClaimTTL default;
// tests use this to inject tiny TTLs without real time passing.
func (s *Tasks) WithDefaultClaimTTL(ttl time.Duration) *Tasks {
	c := *s
	c.claimTTL = ttl
	return &c
}

// --- helpers shared by the task use cases ---------------------------------------

// normalizeActor trims the actor name and then validates the whole principal
// through domain.Actor.Validate (known type, non-empty trimmed name, at most
// domain.MaxActorNameLen runes, no control characters); it returns a copy so
// callers' inputs are never mutated. Every write-path use case funnels its
// acting actor — and any assignee it accepts — through here, so an invalid
// actor is rejected with domain.ErrInvalid BEFORE anything is stored or an
// event is recorded. Validation lives at the WRITE edge on purpose: read paths
// never re-validate, so legacy rows stored before the cap keep working.
func normalizeActor(a domain.Actor) (domain.Actor, error) {
	a.Name = strings.TrimSpace(a.Name)
	if err := a.Validate(); err != nil {
		return domain.Actor{}, err // Validate already wraps domain.ErrInvalid
	}
	return a, nil
}

func copyTime(t *time.Time) *time.Time {
	if t == nil {
		return nil
	}
	tc := *t
	return &tc
}

func timesEqual(a, b *time.Time) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return a.Equal(*b)
}

func actorEqual(a, b *domain.Actor) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return a.Type == b.Type && a.Name == b.Name
}

// dueAtJSON renders an optional deadline for event payloads: RFC3339 or null.
func dueAtJSON(t *time.Time) any {
	if t == nil {
		return nil
	}
	return t.UTC().Format(time.RFC3339)
}

// actorJSON renders an optional assignee for event payloads: {"type","name"}
// or null when unassigned.
func actorJSON(a *domain.Actor) any {
	if a == nil {
		return nil
	}
	return map[string]string{"type": string(a.Type), "name": a.Name}
}

// claimExpiryPtr renders an attached lease's expiry for event payloads: a
// pointer to the stored instant, or nil when the task carries no lease at all.
func claimExpiryPtr(t domain.Task) *time.Time {
	if !t.Claim.Present() {
		return nil
	}
	e := t.Claim.Expiry() // Present ⇒ set (all-or-nothing)
	return &e
}
