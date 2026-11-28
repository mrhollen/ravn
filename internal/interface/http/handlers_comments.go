package httpapi

import (
	"net/http"

	"github.com/mrhollen/ravn/internal/domain"
)

// --- comments ----------------------------------------------------------------------

// handleAddComment → POST /api/v1/tasks/{id}/comments. Typed kind + markdown
// body; the comment and exactly one `commented` event are appended in a single
// unit of work. Child-row rule: no task version bump, so a working agent with
// a stale read is not 409'd by someone else's chatter. 201 fresh comment; bad
// kind or empty body → 400; unknown task → 404.
func (a *App) handleAddComment(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var req commentReq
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
	c, err := a.Comments.Add(ctx, actor, id, domain.CommentKind(req.Kind), req.Body)
	if err != nil {
		writeAppError(w, err, "task", id) // bad kind / empty body → 400; unknown task → 404
		return
	}
	writeJSON(w, http.StatusCreated, toComment(c))
}

// handleListComments → GET /api/v1/tasks/{id}/comments?limit&offset (UI extra).
// Paged comment thread newest first plus `total` (before paging) and the
// effective limit/offset — the standard offset/limit envelope. limit defaults
// to 20, clamped to 100; offset defaults to 0. Unknown task → 404.
func (a *App) handleListComments(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	limit, offset, err := parsePageParams(r.URL.Query())
	if err != nil {
		writeAppError(w, err, "task", id)
		return
	}
	if _, ok := a.gateTask(w, r, declaredName(r), id, domain.OpRead); !ok { // T4 scoping gate
		return
	}
	rows, total, err := a.Comments.List(ctx, id, limit, offset)
	if err != nil {
		writeAppError(w, err, "task", id)
		return
	}
	out := make([]commentDTO, 0, len(rows))
	for _, c := range rows {
		out = append(out, toComment(c))
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"comments": out,
		"total":    total,
		"limit":    limit,
		"offset":   offset,
	})
}
