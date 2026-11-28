package httpapi

import (
	"fmt"
	"net/http"
	"strconv"

	"github.com/mrhollen/ravn/internal/domain"
)

// --- acceptance criteria --------------------------------------------------------------

// parseACSeq extracts the {seq} path parameter of an acceptance-criteria route.
// Non-numeric or non-positive → 400 (a checklist row is addressed by a 1-based
// integer; anything else is malformed input, not a lookup miss).
func parseACSeq(w http.ResponseWriter, r *http.Request) (int, bool) {
	rawSeq := r.PathValue("seq")
	seq, err := strconv.Atoi(rawSeq)
	if err != nil || seq < 1 {
		writeJSONError(w, http.StatusBadRequest, map[string]any{
			"error":   ErrCodeInvalidInput,
			"message": fmt.Sprintf("acceptance-criteria seq must be a positive integer, got %q", rawSeq),
		})
		return 0, false
	}
	return seq, true
}

// handleToggleAC → PATCH /api/v1/tasks/{id}/acceptance-criteria/{seq}. Two
// shapes share the endpoint: the complete_ac toggle (done + optional note) and
// a text reword — when "text" is present it takes precedence and done/note are
// ignored. An ABSENT "done" preserves the criterion's current done state and
// completion fields (note-only update). Child-row rule: no task version bump
// either way. 200 with the updated criterion row; unknown task OR unknown seq
// → 404; empty/absent actor or whitespace-only text → 400.
func (a *App) handleToggleAC(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	seq, ok := parseACSeq(w, r)
	if !ok {
		return
	}
	var req acToggleReq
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
	var c domain.AcceptanceCriterion
	if req.Text != nil { // reword takes precedence over the toggle fields
		c, err = a.Acceptance.EditACText(ctx, actor, id, seq, *req.Text)
	} else {
		c, err = a.Acceptance.ToggleAC(ctx, actor, id, seq, req.Done, req.Note)
	}
	if err != nil {
		writeAppError(w, err, "task", id) // unknown task or seq → 404; empty text → 400
		return
	}
	writeJSON(w, http.StatusOK, toAC(c))
}

// handleAddAC → POST /api/v1/tasks/{id}/acceptance-criteria. Appends a new
// criterion at seq max(seq)+1 (monotonic; callers never choose the seq). Child-
// row rule: no task version bump; one `ac-added` event in the same tx. 201 with
// the fresh row; whitespace-only text or bad actor → 400; unknown task → 404.
func (a *App) handleAddAC(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var req acCreateReq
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
	c, err := a.Acceptance.AddAC(ctx, actor, id, req.Text)
	if err != nil {
		writeAppError(w, err, "task", id) // empty text → 400; unknown task → 404
		return
	}
	writeJSON(w, http.StatusCreated, toAC(c))
}

// handleRemoveAC → DELETE /api/v1/tasks/{id}/acceptance-criteria/{seq}. Removes
// exactly the criterion at the 1-based seq (path value; non-positive/non-numeric
// → 400). The body is optional JSON but MUST carry a valid actor: a removal
// appends an `ac-removed` event that records WHO removed it, so no-body/empty-
// actor → 400 rather than a fabricated identity in the audit log. 204 on
// success (the deleted seq + text ride on the event's Before payload); unknown
// task or seq → 404. Surviving criteria keep their seqs — no renumbering.
func (a *App) handleRemoveAC(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	seq, ok := parseACSeq(w, r)
	if !ok {
		return
	}
	var req acRemoveReq
	if _, ok := decodeOptionalJSON(w, r, &req); !ok {
		return
	}
	actorIn, hasActor := extractActor(r, req.Actor)
	if !hasActor {
		writeJSONError(w, http.StatusBadRequest, map[string]any{
			"error":   ErrCodeInvalidInput,
			"message": `actor is required for AC removal: send a JSON body with {"actor":{"name":"..."}}, X-Actor-Name header, or ?actor_name query parameter`,
		})
		return
	}
	actor, err := actorIn.toDomain()
	if err != nil {
		writeAppError(w, err, "task", id)
		return
	}
	actor = a.authoritativeActor(ctx, actor)                                  // T4: credential principals act as themselves (spoof prevention)
	if _, ok := a.gateTask(w, r, actor.Name, id, domain.OpDestructive); !ok { // T4 scoping gate — AC removal is destructive
		return
	}

	if err := a.Acceptance.RemoveAC(ctx, actor, id, seq); err != nil {
		writeAppError(w, err, "task", id) // unknown task or seq → 404
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// handleReorderAC → PUT /api/v1/tasks/{id}/acceptance-criteria/reorder (canonical method; POST is rejected with 405 + Allow: PUT).
// Reorders existing criteria to match the provided seq order. Returns the updated
// list of criteria with dense 1..n seq values.
func (a *App) handleReorderAC(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var req acReorderReq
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
	if len(req.Seqs) == 0 {
		writeJSONError(w, http.StatusBadRequest, map[string]any{
			"error":   ErrCodeInvalidInput,
			"message": "reorder seqs must not be empty",
		})
		return
	}
	criteria, err := a.Acceptance.ReorderACs(ctx, actor, id, req.Seqs)
	if err != nil {
		writeAppError(w, err, "task", id)
		return
	}
	out := make([]acDTO, len(criteria))
	for i, c := range criteria {
		out[i] = toAC(c)
	}
	writeJSON(w, http.StatusOK, out)
}
