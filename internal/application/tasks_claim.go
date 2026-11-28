package application

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/mrhollen/ravn/internal/domain"
)

// Claim acquires — or idempotently renews — actor's TTL lease on the task in
// ONE unit of work: the atomic CAS write (TaskRepository.Claim) plus exactly one
// `claimed` event. Winning conditions (ARCHITECTURE §4–5, ADR 2026-09-26):
// the lease is free, EXPIRED (takeover / zombie-heal), or already held by actor
// (idempotent re-claim). Each win re-stamps claimed_at/claim_expires_at to
// now/now+ttl, forces status→doing, and bumps version; the `claimed` event's
// After JSON tags the outcome as "fresh", "takeover", or "renewal". Losing to a
// DIFFERENT live holder propagates *domain.ClaimConflictError{Holder, ExpiresAt}
// untouched — its body is the agent's recovery instruction ("wait until X, or
// work another task") — and no event is appended (nothing was mutated). Claim
// NEVER touches the durable Assignee: claimed_by is a separate ephemeral lease
// field; assignment stays in Update (which emits `assigned`).
//
// ttlSec: 0 = DefaultClaimTTL (or the WithDefaultClaimTTL override), >max clamps
// to max, <0 → domain.ErrInvalid.
//
// Blocker gate: a FRESH claim or a takeover of an EXPIRED lease is rejected
// with *domain.TaskBlockedError while the task has open blockers — outgoing
// blocked-by edges whose targets are not done and not archived (BlockersOf's
// exact contract, i.e. the same predicate List's UnblockedOnly guard encodes).
// overrideBlockers bypasses the gate for emergency unblocking; it never
// affects any other check. RENEWALS by the current active holder are exempt so
// a working agent's re-claim/heartbeat can never break if a blocked-by edge
// lands mid-task, and an ACTIVE foreign lease keeps its existing
// *domain.ClaimConflictError (surfaced by the CAS below). Residual race: gate
// read and CAS write share ONE transaction, so no concurrent writer can
// interleave between them — but a blocked-by edge committed by another unit of
// work AFTER this read could slip past the gate on THIS attempt only (the next
// claim sees it), and a blocker completing concurrently makes us fail closed —
// the retry succeeds.
func (s *Tasks) Claim(ctx context.Context, actor domain.Actor, id domain.ID, ttlSec int, overrideBlockers bool) (domain.Task, error) {
	a, err := normalizeActor(actor)
	if err != nil {
		return domain.Task{}, err
	}
	if ttlSec < 0 {
		return domain.Task{}, fmt.Errorf("%w: claim ttl %d must be >= 0 seconds (0 = default)", domain.ErrInvalid, ttlSec)
	}
	ttl := s.claimTTL
	if ttlSec > 0 {
		ttl = time.Duration(ttlSec) * time.Second
		if ttl > maxClaimTTL { // clamp oversized overrides, don't reject them
			ttl = maxClaimTTL
		}
	}

	now := s.clock.Now()
	var stored domain.Task
	var r Repos
	err = s.uow.Run(ctx, &r, func() error {
		cur, gerr := r.Tasks.Get(ctx, id) // pre-state for the event payload + outcome tag
		if gerr != nil {
			return gerr // ErrNotFound for unknown IDs; read and CAS share this one tx
		}
		if cur.Archived {
			return fmt.Errorf("%w: cannot claim archived task %s", domain.ErrInvalid, id)
		}
		if cur.Status == domain.StatusDone {
			return fmt.Errorf("%w: cannot claim completed task %s", domain.ErrInvalid, id)
		}
		outcome := claimOutcome(cur, a, now)
		// Blocker gate (see Claim doc): only FRESH starts are guarded — an
		// active lease (renewal by the holder or conflict for a rival) skips it
		// so refresh stays retry-safe and the foreign-lease 409 is unchanged.
		leaseActive := cur.Claim.Present() && !cur.Claim.Expiry().Before(now) // Present ⇒ expiry is set (all-or-nothing)
		if !leaseActive && !overrideBlockers {
			blks, berr := r.Tasks.BlockersOf(ctx, id) // already filtered to open blockers
			if berr != nil {
				return berr
			}
			if len(blks) > 0 {
				ids := make([]domain.ID, 0, len(blks))
				for _, b := range blks {
					ids = append(ids, b.ID)
				}
				return &domain.TaskBlockedError{TaskID: id, BlockerIDs: ids} // no CAS attempt, no event, no mutation
			}
		}
		st, cerr := r.Tasks.Claim(ctx, id, a, int(ttl.Seconds()), now)
		if cerr != nil {
			return cerr // *domain.ClaimConflictError — propagate verbatim, no event (no mutation)
		}
		ev := domain.Event{
			ID:        s.idgen.NewID(),
			ProjectID: &st.ProjectID,
			TaskID:    &st.ID,
			Actor:     a,
			Kind:      domain.EventClaimed, // the claimed event implies doing — no separate status-changed
			Before: compactJSON(map[string]any{
				"status": string(cur.Status),
				"holder": actorJSON(cur.Claim.By()),
			}),
			After: compactJSON(map[string]any{
				"status":           string(st.Status),
				"holder":           map[string]string{"type": string(a.Type), "name": a.Name},
				"claim_expires_at": dueAtJSON(claimExpiryPtr(st)), // a won CAS always carries the fresh lease
				"ttl_sec":          int(ttl.Seconds()),
				"claim":            outcome, // fresh | takeover | renewal
			}),
			At: now,
		}
		stored = st
		return r.Events.Append(ctx, ev)
	})
	if err != nil {
		return domain.Task{}, err
	}
	return stored, nil
}

// Release clears actor's lease and moves the task back to todo in ONE unit of
// work: the holder-only CAS write (TaskRepository.Release) plus one `released`
// event. The holder of an active or expired lease may release; a foreign holder
// gets *domain.ClaimConflictError{Holder, ExpiresAt} with nothing mutated (chosen
// over domain.ErrInvalid on purpose: this is a coordination collision whose body
// carries the live holder + expiry as the recovery instruction, not malformed input).
// When force is true, administrative force-release clears any lease without takeover.
// Releasing a task with NO lease at all is an idempotent no-op returning the fresh
// row (retry-safe), emitting no event and bumping nothing. The note (if any) lands
// in the event summary, not in the task row. The durable Assignee is untouched —
// like claim, release deals only with the ephemeral lease.
func (s *Tasks) Release(ctx context.Context, actor domain.Actor, id domain.ID, note string, force ...bool) (domain.Task, error) {
	isForce := len(force) > 0 && force[0]
	a, err := normalizeActor(actor)
	if err != nil {
		return domain.Task{}, err
	}
	note = strings.TrimSpace(note)

	now := s.clock.Now()
	var stored domain.Task
	var r Repos
	err = s.uow.Run(ctx, &r, func() error {
		cur, gerr := r.Tasks.Get(ctx, id) // pre-state for the event payload
		if gerr != nil {
			return gerr
		}
		st, rerr := r.Tasks.Release(ctx, id, a, now, isForce)
		if rerr != nil {
			return rerr // *domain.ClaimConflictError — propagate verbatim, no event (no mutation)
		}
		if !cur.Claim.Present() {
			stored = st // no-op release of an unclaimed task: nothing to record
			return nil
		}
		after := map[string]any{
			"status": string(st.Status),
			"holder": actorJSON(st.Claim.By()), // null — the lease is cleared
		}
		if note != "" {
			after["note"] = note
		}
		if isForce {
			after["force"] = true
		}
		ev := domain.Event{
			ID:        s.idgen.NewID(),
			ProjectID: &st.ProjectID,
			TaskID:    &st.ID,
			Actor:     a,
			Kind:      domain.EventReleased,
			Before: compactJSON(map[string]any{
				"status":           string(cur.Status),
				"holder":           actorJSON(cur.Claim.By()),
				"claim_expires_at": dueAtJSON(claimExpiryPtr(cur)),
			}),
			After: compactJSON(after),
			At:    now,
		}
		stored = st
		return r.Events.Append(ctx, ev)
	})
	if err != nil {
		return domain.Task{}, err
	}
	return stored, nil
}

// Heartbeat extends actor's ACTIVE lease to now + the STORED TTL and returns
// the fresh row — one call doubles as a health check. Deliberately NO version
// bump, NO updated_at change, and NO event: a keep-alive is not a state change,
// must never cause 409s against a working agent's stale read (version-bump
// policy), and would only be noise in the activity feed. Only the current
// holder of an ACTIVE (unexpired) lease succeeds; a foreign holder or an expired
// lease — including actor's own zombie lease — propagates
// *domain.ClaimConflictError{Holder, ExpiresAt} untouched. A task with no lease
// at all is NOT a claim conflict (there is nobody to wait for): it surfaces as
// domain.ErrNotClaimed wrapped with the task id — the recovery instruction is
// "claim it first".
func (s *Tasks) Heartbeat(ctx context.Context, actor domain.Actor, id domain.ID) (domain.Task, error) {
	a, err := normalizeActor(actor)
	if err != nil {
		return domain.Task{}, err
	}

	now := s.clock.Now()
	var stored domain.Task
	var r Repos
	err = s.uow.Run(ctx, &r, func() error {
		cur, gerr := r.Tasks.Get(ctx, id)
		if gerr != nil {
			return gerr
		}
		if cur.Archived {
			return fmt.Errorf("%w: cannot heartbeat archived task %s", domain.ErrInvalid, id)
		}
		if cur.Status == domain.StatusDone {
			return fmt.Errorf("%w: cannot heartbeat completed task %s", domain.ErrInvalid, id)
		}
		st, herr := r.Tasks.Heartbeat(ctx, id, a, now)
		if herr != nil {
			return herr // *domain.ClaimConflictError — propagate verbatim; never append events here
		}
		stored = st
		return nil
	})
	if err != nil {
		return domain.Task{}, err
	}
	return stored, nil
}

// sameLeaseHolder reports whether actor holds cur's current lease.
//
// Lease-holder identity model — UNIFIED NAME IDENTITY (explicit, per
// ADR 2026-09-26): the NAME is the ENTIRE lease principal. claimed_by_type is
// display/audit metadata only and deliberately does NOT participate in holder
// comparison: a human-typed and an agent-typed actor that share a name are the
// SAME lease holder, so either may idempotently re-claim, heartbeat, or release
// the other's lease.
//
// This is a deliberate choice for ravn's single-tenant MVP, not an
// oversight:
//   - Principals SELF-DECLARE identity through unauthenticated API calls
//     (docs/API.md "Actor convention" — "the server trusts it"), so the type
//     carries no trust signal. Adding type to the CAS key would not close the
//     impersonation vector: the holder's full (type, name) pair is already
//     exposed to ANY caller in task rows and in *domain.ClaimConflictError
//     bodies, so an actor that can read the board can always know both halves.
//   - The documented HTTP contract defaults an omitted type to "human"
//     (actorInput.toDomain), and MCP tooling documents claims keyed on NAME.
//     A type-sensitive comparison would turn a client that omits type on one
//     call and sends it on the next into a 409 conflict — breaking observable
//     behavior that docs/API.md, ARCHITECTURE.md, and E2E specs encode.
//
// This helper is the single source of truth for lease-holder equality in Go
// code (claim outcome classification + the in-memory test adapter). It must
// stay in lockstep with the SQL CAS's `claimed_by_name = ?` conditions in
// internal/infrastructure/sqlite/tasks_repo.go (Claim / Release / Heartbeat) —
// that is what keeps the fake adapter, the real adapter, and the event
// classification agreeing on "who is home". If ravn ever gains
// authenticated identities, this helper AND both adapters must change together.
func sameLeaseHolder(cur *domain.Task, actor domain.Actor) bool {
	by := cur.Claim.By()
	return by != nil && by.Name == actor.Name // NAME key — see doc comment above
}

// claimOutcome tags a successful claim for the `claimed` event summary (ADR
// 2026-09-26): "fresh" when no prior holder exists; "renewal" when the same
// named actor re-claimed its own ACTIVE lease (idempotent); "takeover" whenever
// a prior lease had EXPIRED — zombie-heal by another actor or the previous
// holder reclaiming their own lapsed lease alike. Classification reads cur at
// the start of the same transaction as the CAS, so under serialized writes it
// can never disagree with the winner the CAS actually elects.
func claimOutcome(cur domain.Task, actor domain.Actor, now time.Time) string {
	if !cur.Claim.Present() {
		return "fresh"
	}
	exp := cur.Claim.Expiry()                             // Present ⇒ set (all-or-nothing)
	if !exp.Before(now) && sameLeaseHolder(&cur, actor) { // active self-lease (name key)
		return "renewal"
	}
	return "takeover"
}
