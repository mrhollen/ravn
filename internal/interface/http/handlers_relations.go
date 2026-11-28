package httpapi

import (
	"net/http"

	"github.com/mrhollen/ravn/internal/application"
	"github.com/mrhollen/ravn/internal/domain"
)

// --- relations -----------------------------------------------------------------------

// handleAddRelation → POST /api/v1/tasks/{id}/relations. Body: actor, other_id,
// kind (any tool-boundary value: child|parent|blocked-by|duplicate-of|related).
// A new edge → 201 with the stored row; re-adding an EXISTING identical edge is
// the idempotent upsert no-op → 200 with that same stored row and NO event
// (retry-safe for agents — §5). 409 parent-conflict when a task that already
// has a different parent gets a second one; 400 self-relation, invalid kind,
// or cross-project pair; 404 unknown task (either end). The response row always
// carries the STORED kind — 'parent' never appears on the wire.
func (a *App) handleAddRelation(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var req relateReq
	if !decodeJSON(w, r, &req) {
		return
	}
	actor, err := req.Actor.toDomain()
	if err != nil {
		writeAppError(w, err, "task", id)
		return
	}
	if req.OtherID == "" {
		writeJSONError(w, http.StatusBadRequest, map[string]any{
			"error":   ErrCodeInvalidInput,
			"message": "other_id is required: the task this edge points at",
		})
		return
	}
	otherID, ok := parseBoundaryID(w, req.OtherID) // boundary format check before the use case
	if !ok {
		return
	}
	kind := domain.RelationKind(req.Kind)

	// T4: adding an edge is an OpWrite in the path task's project (relations are
	// same-project only, so one gate covers both ends — the cross-project pair
	// rule stays enforced by the use case). Spoof-proofed acting actor.
	if _, ok := a.gateTask(w, r, actor.Name, id, domain.OpWrite); !ok {
		return
	}
	actor = a.authoritativeActor(ctx, actor)

	rel, created, err := a.Relations.Relate(ctx, actor, id, otherID, kind, application.RelateAdd)
	if err != nil {
		writeAppError(w, err, "task", id) // self/kind/cross-project → 400; unknown → 404; second parent → 409
		return
	}
	code := http.StatusCreated
	if !created {
		code = http.StatusOK // idempotent re-add of the same edge
	}
	writeJSON(w, code, toRelation(rel))
}

// handleRemoveRelation → DELETE /api/v1/tasks/{id}/relations/{other_id}/{kind}.
// Keyed by the composite — relation ids are never on the wire. 204 on remove
// (the edge's Before JSON rides on the appended relation-changed event); 404
// when the edge is missing; 400 self-relation/invalid kind/unknown task. The
// body is optional JSON but MUST carry a valid actor: a removal appends an
// event that records WHO removed it, so no-body/empty-actor → 400 invalid
// input rather than a fabricated identity in the audit log.
func (a *App) handleRemoveRelation(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	if r.PathValue("other_id") == "" {
		writeJSONError(w, http.StatusBadRequest, map[string]any{
			"error":   ErrCodeInvalidInput,
			"message": "missing path other_id",
		})
		return
	}
	otherID, ok := parseBoundaryID(w, r.PathValue("other_id")) // boundary format check before the use case
	if !ok {
		return
	}
	kind := domain.RelationKind(r.PathValue("kind"))

	var req removeRelationReq
	if _, ok := decodeOptionalJSON(w, r, &req); !ok {
		return
	}
	actorIn, hasActor := extractActor(r, req.Actor)
	if !hasActor {
		writeJSONError(w, http.StatusBadRequest, map[string]any{
			"error":   ErrCodeInvalidInput,
			"message": `actor is required for relation removal: send a JSON body with {"actor":{"name":"..."}}, X-Actor-Name header, or ?actor_name query parameter`,
		})
		return
	}
	actor, err := actorIn.toDomain()
	if err != nil {
		writeAppError(w, err, "task", id)
		return
	}

	// T4: removing an edge is an OpWrite (same gate as adding — one project).
	if _, ok := a.gateTask(w, r, actor.Name, id, domain.OpWrite); !ok {
		return
	}
	actor = a.authoritativeActor(ctx, actor)

	if _, _, err := a.Relations.Relate(ctx, actor, id, otherID, kind, application.RelateRemove); err != nil {
		writeAppError(w, err, "task", id) // missing edge → 404; self/kind/unknown task → 400
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
