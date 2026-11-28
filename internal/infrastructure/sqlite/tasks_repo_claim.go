package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/mrhollen/ravn/internal/domain"
)

// Claim acquires or renews actor's lease atomically — the core of ravn's
// duplicate-work prevention (ARCHITECTURE §4–5, ADR 2026-09-26). One single
// UPDATE whose WHERE covers ALL winning conditions at once:
//
//	claimed_by_name IS NULL          → lease free (fresh claim)
//	OR claim_expires_at < now        → any EXPIRED lease (takeover / zombie-heal, by anyone)
//	OR claimed_by_name = actor       → actor's own ACTIVE lease (idempotent re-claim)
//
// …with RETURNING; exactly one racer per lease window can match the WHERE, and
// under the single-connection pool (SetMaxOpenConns(1)) UPDATEs are fully
// serialized, so concurrent claims resolve deterministically. A 0-row outcome
// means a DIFFERENT live holder holds the lease: read the row back and return
// *domain.ClaimConflictError{Holder, ExpiresAt} — the body is the loser's
// recovery instruction. Each successful claim starts a NEW lease period:
// claimed_at/claim_expires_at are re-stamped to now/now+ttl even on renewal
// (the event log carries the full history). Status is forced to doing and the
// version bumped; the durable assignee columns are deliberately untouched
// (claim ≠ assignment). Lease-holder identity is the NAME alone — the unified
// NAME identity model defined by sameLeaseHolder in internal/application/
// tasks.go (single-tenant MVP, self-declared names): claimed_by_type is stored
// for display/audit only and deliberately does NOT participate in this CAS, so
// a human-typed and an agent-typed actor sharing a name are the same holder.
// Change here and there together if that model ever changes.
func (r *taskRepo) Claim(ctx context.Context, taskID domain.ID, actor domain.Actor, ttlSec int, now time.Time) (domain.Task, error) {
	expiry := now.Add(time.Duration(ttlSec) * time.Second)
	row := r.q.QueryRowContext(ctx, `
		UPDATE task SET
			claimed_by_type = ?, claimed_by_name = ?,
			claimed_at = ?, claim_expires_at = ?, claim_ttl_sec = ?,
			status = 'doing', version = version + 1, updated_at = ?
		WHERE id = ?
		  AND archived = 0
		  AND status != 'done'
		  AND (claimed_by_name IS NULL
		       OR claim_expires_at < ?
		       OR claimed_by_name = ?)
		RETURNING `+taskSelect, // RETURNING evaluates post-update rows; the derived subqueries see the fresh updated_at
		string(actor.Type), actor.Name,
		formatTS(now), formatTS(expiry), ttlSec,
		formatTS(now),
		string(taskID), formatTS(now), actor.Name)
	t, err := scanTask(row)
	if errors.Is(err, sql.ErrNoRows) { // CAS lost: a different live holder won or task is done/archived
		current, gerr := r.Get(ctx, taskID)
		if gerr != nil {
			return domain.Task{}, gerr // ErrNotFound if the row vanished entirely
		}
		if current.Archived {
			return domain.Task{}, fmt.Errorf("%w: cannot claim archived task %s", domain.ErrInvalid, taskID)
		}
		if current.Status == domain.StatusDone {
			return domain.Task{}, fmt.Errorf("%w: cannot claim completed task %s", domain.ErrInvalid, taskID)
		}
		if !current.Claim.Present() { // ClaimFromStored on read already guarantees all-or-nothing
			// Unreachable: a 0-row claim requires a non-expired different holder.
			return domain.Task{}, fmt.Errorf("claim task %s: CAS matched no row but the stored lease is empty (internal invariant)", taskID)
		}
		holder, exp := current.Claim.By(), current.Claim.Expiry()
		return domain.Task{}, &domain.ClaimConflictError{Holder: *holder, ExpiresAt: exp}
	}
	if err != nil {
		return domain.Task{}, fmt.Errorf("claim task %s: %w", taskID, err)
	}
	return t, nil // the RETURNING row IS the stored result of the CAS
}

// Release clears the lease and moves status back to todo (or preserves done), bumping version.
// The WHERE enforces holder-only release against an active or expired lease (unified NAME
// identity — claimed_by_name is the whole principal; see sameLeaseHolder in the application
// layer); a foreign-name holder loses with *domain.ClaimConflictError{Holder, ExpiresAt} and nothing is mutated.
// When force is true, an administrative release clears any lease without requiring the holder key.
// A task with no lease at all is an idempotent no-op returning the fresh row (retry-
// safe: re-releasing after a success must not error). The durable assignee
// columns are never touched.
func (r *taskRepo) Release(ctx context.Context, taskID domain.ID, actor domain.Actor, now time.Time, force bool) (domain.Task, error) {
	var (
		res sql.Result
		err error
	)
	if force {
		res, err = r.q.ExecContext(ctx, `
			UPDATE task SET
				claimed_by_type = NULL, claimed_by_name = NULL,
				claimed_at = NULL, claim_expires_at = NULL, claim_ttl_sec = NULL,
				status = CASE WHEN status = 'done' THEN 'done' ELSE 'todo' END,
				version = version + 1, updated_at = ?
			WHERE id = ? AND claimed_by_name IS NOT NULL`,
			formatTS(now), string(taskID))
	} else {
		res, err = r.q.ExecContext(ctx, `
			UPDATE task SET
				claimed_by_type = NULL, claimed_by_name = NULL,
				claimed_at = NULL, claim_expires_at = NULL, claim_ttl_sec = NULL,
				status = CASE WHEN status = 'done' THEN 'done' ELSE 'todo' END,
				version = version + 1, updated_at = ?
			WHERE id = ? AND claimed_by_name = ?`,
			formatTS(now), string(taskID), actor.Name)
	}
	if err != nil {
		return domain.Task{}, fmt.Errorf("release task %s: %w", taskID, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return domain.Task{}, fmt.Errorf("rows affected after release task %s: %w", taskID, err)
	}
	if n == 0 {
		current, gerr := r.Get(ctx, taskID)
		if gerr != nil {
			return domain.Task{}, gerr // ErrNotFound if the row vanished entirely
		}
		if !current.Claim.Present() { // ClaimFromStored on read already guarantees all-or-nothing
			return current, nil // nothing to release: idempotent no-op, row untouched
		}
		holder, exp := current.Claim.By(), current.Claim.Expiry()
		return domain.Task{}, &domain.ClaimConflictError{Holder: *holder, ExpiresAt: exp}
	}
	fresh, err := r.Get(ctx, taskID) // read back the stored result of the guarded write
	if err != nil {
		return domain.Task{}, fmt.Errorf("re-read task %s after release: %w", taskID, err)
	}
	return fresh, nil
}

// Heartbeat extends actor's ACTIVE lease to now + the STORED TTL (claim_ttl_sec).
// Two statements: the read supplies the stored TTL and proves holder identity,
// the guarded UPDATE re-checks `claimed_by_name = ? AND claim_expires_at >= ?`
// so the extension can never apply to a lost or lapsed lease. Holder identity
// here is the NAME alone (unified NAME identity — see sameLeaseHolder in the
// application layer; claimed_by_type is display-only and not compared). Under the
// single-connection pool the pair is serialized against every other writer (and
// both run inside one tx when called through UnitOfWork), so no lease can move
// between the read and the write. Deliberately does NOT bump version and does
// NOT touch updated_at: a keep-alive is not a state change and must never cause
// 409s against a working agent's stale read (ADR 2026-09-26). A foreign or
// expired holder gets *domain.ClaimConflictError{Holder, ExpiresAt} naming the
// live lease; NO lease at all is NOT a claim conflict — there is nobody to wait
// for — and surfaces as domain.ErrNotClaimed ("claim it first").
// Returns the fresh row; one call doubles as a health check.
func (r *taskRepo) Heartbeat(ctx context.Context, taskID domain.ID, actor domain.Actor, now time.Time) (domain.Task, error) {
	var (
		ttl      *int
		expiry   *string
		holder   *string
		status   string
		archived int
	)
	err := r.q.QueryRowContext(ctx,
		`SELECT claimed_by_name, claim_ttl_sec, claim_expires_at, status, archived FROM task WHERE id = ?`,
		string(taskID)).Scan(&holder, &ttl, &expiry, &status, &archived)
	if errors.Is(err, sql.ErrNoRows) {
		return domain.Task{}, domain.ErrNotFound
	}
	if err != nil {
		return domain.Task{}, fmt.Errorf("read lease for heartbeat on task %s: %w", taskID, err)
	}
	if archived != 0 {
		return domain.Task{}, fmt.Errorf("%w: cannot heartbeat archived task %s", domain.ErrInvalid, taskID)
	}
	if status == string(domain.StatusDone) {
		return domain.Task{}, fmt.Errorf("%w: cannot heartbeat completed task %s", domain.ErrInvalid, taskID)
	}
	if holder == nil || ttl == nil { // row exists but carries no lease at all
		// NOT a claim conflict — nobody holds the lease, there is nothing to wait
		// for. ErrNotClaimed names the recovery: claim it first (REST 409
		// "not_claimed"; MCP propagates the body verbatim).
		return domain.Task{}, fmt.Errorf("%w: task %s has no claim lease — call claim first", domain.ErrNotClaimed, taskID)
	}
	newExpiry := formatTS(now.Add(time.Duration(*ttl) * time.Second))
	res, uerr := r.q.ExecContext(ctx, `
		UPDATE task SET claim_expires_at = ?
		WHERE id = ? AND claimed_by_name = ? AND claim_expires_at >= ? AND archived = 0 AND status != 'done'`,
		newExpiry, string(taskID), actor.Name, formatTS(now))
	if uerr != nil {
		return domain.Task{}, fmt.Errorf("heartbeat task %s: %w", taskID, uerr)
	}
	n, aerr := res.RowsAffected()
	if aerr != nil {
		return domain.Task{}, fmt.Errorf("rows affected after heartbeat on task %s: %w", taskID, aerr)
	}
	if n == 0 { // defensive: the read and write are serialized, so this cannot lose in practice
		current, gerr := r.Get(ctx, taskID)
		if gerr != nil {
			return domain.Task{}, gerr
		}
		if !current.Claim.Present() {
			return domain.Task{}, fmt.Errorf("%w: task %s has no claim lease — call claim first", domain.ErrNotClaimed, taskID)
		}
		holder, exp := current.Claim.By(), current.Claim.Expiry()
		return domain.Task{}, &domain.ClaimConflictError{Holder: *holder, ExpiresAt: exp}
	}
	fresh, err := r.Get(ctx, taskID) // return the stored row — it doubles as a health check
	if err != nil {
		return domain.Task{}, fmt.Errorf("re-read task %s after heartbeat: %w", taskID, err)
	}
	return fresh, nil
}
