package httpapi

import (
	"log/slog"
	"net/http"

	"github.com/mrhollen/ravn/internal/application"
	"github.com/mrhollen/ravn/internal/domain"
)

// --- claim lifecycle ---------------------------------------------------------------

// handleClaimTask → POST /api/v1/tasks/{id}/claim. One atomic CAS in the use
// case: a free, expired (takeover), or same-holder (renewal) lease wins and
// returns 200 with the fresh task (status doing, lease re-stamped); a foreign
// ACTIVE lease loses with 409 whose holder+expiry ARE the recovery
// instruction ("wait until X, or work another task"). A FRESH claim on a task
// with open blockers (outgoing blocked-by edges to not-done, non-archived
// tasks) loses with 409 {"error":"task_blocked"} carrying the blocker IDs —
// override_blockers=true bypasses that gate for emergency unblocking. ttl_sec
// omitted/0 → server default (900s); negative → 400; values above the cap are
// clamped to 3600 by the use case. Claiming never touches the durable assignee.
func (a *App) handleClaimTask(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var req claimReq
	if !decodeJSON(w, r, &req) {
		return
	}
	actor, err := req.Actor.toDomain()
	if err != nil {
		writeAppError(w, err, "task", id)
		return
	}
	actor = a.authoritativeActor(ctx, actor)                            // T4: credential principals act as themselves (spoof prevention)
	if _, ok := a.gateTask(w, r, actor.Name, id, domain.OpWrite); !ok { // T4 scoping gate
		return
	}
	ttl := 0
	if req.TTLSec != nil {
		ttl = *req.TTLSec
	}
	if req.OverrideBlockers {
		slog.Warn("claim with override_blockers — open-blocker gate bypassed",
			"task", id, "actor_type", string(actor.Type), "actor_name", actor.Name)
	}
	fresh, err := a.Tasks.Claim(ctx, actor, id, ttl, req.OverrideBlockers)
	if err != nil {
		writeAppError(w, err, "task", id) // TaskBlockedError → 409 blocker IDs; ClaimConflictError → 409 holder+expiry
		return
	}
	writeJSON(w, http.StatusOK, toSummary(fresh))
}

// handleReleaseTask → POST /api/v1/tasks/{id}/release. Holder-only against an
// active or expired lease — a foreign holder gets 409 with the real holder's
// identity and expiry; releasing a task with no lease at all is an idempotent
// no-op (retry-safe). An administrative force-release (?force=true or force: true in body)
// clears any lease without takeover. Success clears the lease, moves status→todo,
// bumps the version and appends a released event carrying the optional note.
func (a *App) handleReleaseTask(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var req releaseReq
	if _, ok := decodeOptionalJSON(w, r, &req); !ok {
		return
	}
	actorIn, hasActor := extractActor(r, req.Actor)
	var actor domain.Actor
	if hasActor {
		var err error
		actor, err = actorIn.toDomain()
		if err != nil {
			writeAppError(w, err, "task", id)
			return
		}
	} else {
		var err error
		actor, err = req.Actor.toDomain()
		if err != nil {
			writeAppError(w, err, "task", id)
			return
		}
	}
	actor = a.authoritativeActor(ctx, actor)                            // T4: credential principals act as themselves (spoof prevention)
	if _, ok := a.gateTask(w, r, actor.Name, id, domain.OpWrite); !ok { // T4 scoping gate
		return
	}
	force := req.Force || parseBoolFlag(r.URL.Query(), "force")
	fresh, err := a.Tasks.Release(ctx, actor, id, req.Note, force)
	if err != nil {
		writeAppError(w, err, "task", id) // ClaimConflictError → 409 holder+expiry
		return
	}
	writeJSON(w, http.StatusOK, toSummary(fresh))
}

// handleHeartbeat → POST /api/v1/tasks/{id}/heartbeat. Keep-alive for the
// active self-holder: extends claim_expires_at by the STORED ttl without
// bumping the version and without touching updated_at — a heartbeat is not a
// state change, so it never disturbs a working agent's read base. Foreign or
// expired holder → 409 claim_conflict (holder + expiry); no lease at all →
// 409 "not_claimed" (domain.ErrNotClaimed — the recovery is "claim first",
// and there is nobody to wait for). The fresh row doubles as the liveness
// answer.
func (a *App) handleHeartbeat(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var req heartbeatReq
	if !decodeJSON(w, r, &req) {
		return
	}
	actor, err := req.Actor.toDomain()
	if err != nil {
		writeAppError(w, err, "task", id)
		return
	}
	actor = a.authoritativeActor(ctx, actor)                            // T4: credential principals act as themselves (spoof prevention)
	if _, ok := a.gateTask(w, r, actor.Name, id, domain.OpWrite); !ok { // T4 scoping gate
		return
	}
	fresh, err := a.Tasks.Heartbeat(ctx, actor, id)
	if err != nil {
		writeAppError(w, err, "task", id) // ClaimConflictError → 409 holder+expiry; ErrNotClaimed → 409 not_claimed
		return
	}
	writeJSON(w, http.StatusOK, toSummary(fresh))
}

// handleHandoffTask → POST /api/v1/tasks/{id}/handoff. The atomic lease-conditional
// handoff: the sender must hold the active claim lease; on success the use case, in
// ONE transaction, optionally replaces notes, sets/clears the durable assignee,
// appends exactly one comment (kind defaults to "handoff"; only "handoff"|"question"
// — anything else → 400), clears the lease and moves status to todo, bumping the
// version once. 200 {task, comment}; foreign active lease → 409 holder+expiry; no
// active lease → 409 "not_claimed"; invalid kind/receiver/over-long body → 400.
func (a *App) handleHandoffTask(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var req handoffReq
	if !decodeJSON(w, r, &req) {
		return
	}
	actor, err := req.Actor.toDomain()
	if err != nil {
		writeAppError(w, err, "task", id) // bad actor type / empty name → 400
		return
	}
	actor = a.authoritativeActor(ctx, actor)                            // T4: credential principals act as themselves (spoof prevention)
	if _, ok := a.gateTask(w, r, actor.Name, id, domain.OpWrite); !ok { // T4 scoping gate
		return
	}
	in := application.HandOffInput{
		Kind:          domain.CommentKind(req.Kind),
		Body:          req.Body,
		Notes:         req.Notes,
		ClearAssignee: req.ClearAssignee, // precedence over ToAssignee (mirrors update_task)
	}
	if !req.ClearAssignee && req.ToAssignee != nil {
		target, terr := req.ToAssignee.toDomain()
		if terr != nil {
			writeAppError(w, terr, "task", id) // invalid receiver → 400
			return
		}
		in.Assignee = &target
	}
	res, err := a.Tasks.HandOff(ctx, actor, id, in)
	if err != nil {
		writeAppError(w, err, "task", id) // ClaimConflictError → 409 holder+expiry; ErrNotClaimed → 409 not_claimed; bad kind/over-long body → 400
		return
	}
	writeJSON(w, http.StatusOK, handoffResp{Task: toSummary(res.Task), Comment: toComment(res.Comment)})
}
