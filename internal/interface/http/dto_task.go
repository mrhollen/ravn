package httpapi

import (
	"github.com/mrhollen/ravn/internal/application"
	"github.com/mrhollen/ravn/internal/domain"
)

// --- task rows -----------------------------------------------------------------

// taskSummaryDTO is the compact task row every list endpoint, the board
// snapshot, and create/update responses return (context-economy: summary rows
// keep an agent's working set small; GET /tasks/{id} carries the full resume
// payload instead). Timestamps are RFC3339 UTC.
type taskSummaryDTO struct {
	ID             string    `json:"id"`
	Title          string    `json:"title"`
	Status         string    `json:"status"`
	Priority       int       `json:"priority"`
	DueAt          *string   `json:"due_at,omitempty"`
	Assignee       *actorDTO `json:"assignee,omitempty"`
	ClaimedBy      *actorDTO `json:"claimed_by,omitempty"`
	ClaimExpiresAt *string   `json:"claim_expires_at,omitempty"`
	Version        int       `json:"version"`
	CreatedAt      string    `json:"created_at"`
	UpdatedAt      string    `json:"updated_at"`

	// CreatedBy/Owner (multi-user epic T4): durable creation attribution. Omitted
	// on every legacy row (created_by NULL) and on rows created by shared-token /
	// unauthenticated principals, so default-mode responses are byte-identical to
	// pre-T4. Owner is the resolved identity actor for CreatedBy, filled in ONE
	// batched lookup after the list is built (App.fillTaskOwners); a row whose
	// creator identity was later deleted keeps created_by and omits owner.
	CreatedBy string    `json:"created_by,omitempty"`
	Owner     *actorDTO `json:"owner,omitempty"`

	// Per-card progress badges, populated by the board snapshot only; omitted
	// (zero) on list/create/update rows so other consumers keep the compact
	// shape. AcTotal = acceptance-criteria count, AcDone = how many are done,
	// CommentCount = comment-thread length, LastCommentKind/LastCommentActor =
	// the kind and poster of the task's most-recent comment (empty when the
	// thread is empty — the board renders question/handoff badges from it).
	// The board fills them via one grouped query per child table — no N+1.
	AcTotal          int          `json:"ac_total,omitempty"`
	AcDone           int          `json:"ac_done,omitempty"`
	CommentCount     int          `json:"comment_count,omitempty"`
	LastCommentKind  string       `json:"last_comment_kind,omitempty"`
	LastCommentActor *actorDTO    `json:"last_comment_actor,omitempty"`
	SubtaskTotal     int          `json:"subtask_total,omitempty"`
	SubtaskDone      int          `json:"subtask_done,omitempty"`
	Blockers         []blockerDTO `json:"blockers,omitempty"`
}

func toSummary(t domain.Task) taskSummaryDTO {
	s := taskSummaryDTO{
		ID:        t.ID.String(),
		Title:     t.Title,
		Status:    string(t.Status),
		Priority:  int(t.Priority),
		Version:   t.Version,
		CreatedAt: rfc3339(t.CreatedAt),
		UpdatedAt: rfc3339(t.UpdatedAt),
	}
	if t.DueAt != nil {
		v := rfc3339(*t.DueAt)
		s.DueAt = &v
	}
	s.Assignee = toActor(t.Assignee)
	if c := t.Claim; c.Present() { // all-or-nothing: present ⇒ every piece is set
		holder := c.By()
		v := rfc3339(c.Expiry())
		s.ClaimedBy = toActor(holder)
		s.ClaimExpiresAt = &v
	}
	if t.CreatedBy != nil { // legacy/unattributed rows omit the field entirely (regression safety)
		s.CreatedBy = string(*t.CreatedBy)
	}
	return s
}

// taskDetailDTO is the one-call resume payload (GET /tasks/{id}, ARCHITECTURE
// §5): the summary row's fields (flattened via embedding) plus notes, claim-
// lease detail, and every child collection an agent needs to pick work back up.
// All list fields are always present ([] when empty — never null).
type taskDetailDTO struct {
	taskSummaryDTO

	ProjectID   string `json:"project_id"`
	Description string `json:"description"`
	Notes       string `json:"notes"`
	Archived    bool   `json:"archived"`

	Blocked  bool         `json:"blocked"`
	Blockers []blockerDTO `json:"blockers"`

	ClaimedAt       *string `json:"claimed_at,omitempty"`
	ClaimTTLSeconds int     `json:"claim_ttl_seconds,omitempty"` // 0 = not claimed
	CompletedAt     *string `json:"completed_at,omitempty"`

	AcceptanceCriteria []acDTO       `json:"acceptance_criteria"`
	Comments           []commentDTO  `json:"comments"`
	Artifacts          []artifactDTO `json:"artifacts"`
	Relations          []relationDTO `json:"relations"`
	Events             []eventDTO    `json:"events"`
}

type blockerDTO struct {
	ID     string `json:"id"`
	Title  string `json:"title"`
	Status string `json:"status"`
}

type acDTO struct {
	Seq         int       `json:"seq"`
	Text        string    `json:"text"`
	Done        bool      `json:"done"`
	Note        string    `json:"note,omitempty"`
	CompletedBy *actorDTO `json:"completed_by,omitempty"`
	CompletedAt *string   `json:"completed_at,omitempty"`
}

func toAC(c domain.AcceptanceCriterion) acDTO {
	dto := acDTO{Seq: c.Seq, Text: c.Text, Done: c.Done, Note: c.Note, CompletedBy: toActor(c.CompletedBy)}
	if c.CompletedAt != nil {
		v := rfc3339(*c.CompletedAt)
		dto.CompletedAt = &v
	}
	return dto
}

type commentDTO struct {
	ID        string   `json:"id"`
	Kind      string   `json:"kind"`
	Body      string   `json:"body"`
	Actor     actorDTO `json:"actor"`
	CreatedAt string   `json:"created_at"`
}

func toComment(c domain.Comment) commentDTO {
	return commentDTO{
		ID:        c.ID.String(),
		Kind:      string(c.Kind),
		Body:      c.Body,
		Actor:     actorDTO{Type: string(c.Actor.Type), Name: c.Actor.Name},
		CreatedAt: rfc3339(c.CreatedAt),
	}
}

type artifactDTO struct {
	ID        string   `json:"id"`
	Kind      string   `json:"kind"`
	Ref       string   `json:"ref"`
	Summary   string   `json:"summary,omitempty"`
	Actor     actorDTO `json:"actor"`
	CreatedAt string   `json:"created_at"`
}

func toArtifact(a domain.Artifact) artifactDTO {
	return artifactDTO{
		ID:        a.ID.String(),
		Kind:      string(a.Kind),
		Ref:       a.Ref,
		Summary:   a.Summary,
		Actor:     actorDTO{Type: string(a.Actor.Type), Name: a.Actor.Name},
		CreatedAt: rfc3339(a.CreatedAt),
	}
}

// relationDTO is a raw edge touching the task in either direction. The edge's
// own id is intentionally omitted: relations are addressed on the wire by the
// composite (task, other_task, kind), so agents never need to remember
// relation ids (ARCHITECTURE §5 DELETE route).
type relationDTO struct {
	TaskID      string `json:"task_id"`
	OtherTaskID string `json:"other_task_id"`
	Kind        string `json:"kind"`
	CreatedAt   string `json:"created_at"`
}

// toRelation renders one stored edge. The kind is ALWAYS the stored (canonical)
// kind — the 'parent' tool-boundary alias never appears in a persisted row, so
// it never appears here either.
func toRelation(r domain.Relation) relationDTO {
	return relationDTO{
		TaskID:      r.TaskID.String(),
		OtherTaskID: r.OtherTaskID.String(),
		Kind:        string(r.Kind),
		CreatedAt:   rfc3339(r.CreatedAt),
	}
}

// eventDTO is one activity-log entry; Before/After are the compact JSON
// payloads verbatim from the event store.
type eventDTO struct {
	ID     string   `json:"id"`
	Kind   string   `json:"kind"`
	Actor  actorDTO `json:"actor"`
	Before string   `json:"before,omitempty"`
	After  string   `json:"after,omitempty"`
	At     string   `json:"at"`
}

func toDetail(d application.TaskDetail) taskDetailDTO {
	out := taskDetailDTO{
		taskSummaryDTO: toSummary(d.Task),
		ProjectID:      d.Task.ProjectID.String(),
		Description:    d.Task.Description,
		Notes:          d.Task.Notes,
		Archived:       d.Task.Archived,
		Blocked:        d.Blocked,
	}
	if c := d.Task.Claim; c.Present() { // all-or-nothing: the flat detail keys appear together
		v := rfc3339(c.At())
		out.ClaimedAt = &v
		out.ClaimTTLSeconds = c.TTLSeconds()
	}
	if d.Task.CompletedAt != nil {
		v := rfc3339(*d.Task.CompletedAt)
		out.CompletedAt = &v
	}

	out.Blockers = make([]blockerDTO, 0, len(d.Blockers))
	for _, b := range d.Blockers {
		out.Blockers = append(out.Blockers, blockerDTO{
			ID: b.ID.String(), Title: b.Title, Status: string(b.Status),
		})
	}

	out.AcceptanceCriteria = make([]acDTO, 0, len(d.AcceptanceCriteria))
	for _, c := range d.AcceptanceCriteria {
		out.AcceptanceCriteria = append(out.AcceptanceCriteria, toAC(c))
	}

	out.Comments = make([]commentDTO, 0, len(d.Comments))
	for _, c := range d.Comments {
		out.Comments = append(out.Comments, toComment(c))
	}

	out.Artifacts = make([]artifactDTO, 0, len(d.Artifacts))
	for _, a := range d.Artifacts {
		out.Artifacts = append(out.Artifacts, toArtifact(a))
	}

	out.Relations = make([]relationDTO, 0, len(d.Relations))
	for _, r := range d.Relations {
		out.Relations = append(out.Relations, toRelation(r))
	}

	out.Events = make([]eventDTO, 0, len(d.Events))
	for _, e := range d.Events {
		out.Events = append(out.Events, eventDTO{
			ID:     e.ID.String(),
			Kind:   string(e.Kind),
			Actor:  actorDTO{Type: string(e.Actor.Type), Name: e.Actor.Name},
			Before: e.Before,
			After:  e.After,
			At:     rfc3339(e.At),
		})
	}

	return out
}

// --- responses -------------------------------------------------------------------

// createTaskResponse is the 201 body of POST /tasks: the fresh task (summary
// row) plus advisory duplicate candidates from the same project, EXCLUDING the
// new task's own id. Advisory only — never an error condition; empty when
// nothing in the project resembles the title.
type createTaskResponse struct {
	Task               taskSummaryDTO   `json:"task"`
	PossibleDuplicates []taskSummaryDTO `json:"possible_duplicates"`
}

// boardColumns groups the project's open tasks by status for the board
// snapshot (GET /projects/{id}/board). Each column holds summary rows in
// canonical order and is always present ([] when empty — never null).
type boardColumns struct {
	Todo  []taskSummaryDTO `json:"todo"`
	Doing []taskSummaryDTO `json:"doing"`
	Done  []taskSummaryDTO `json:"done"`
}

// boardResponse is the whole-project board in one round-trip: grouped summary
// rows plus per-status counts (the counts are the column lengths).
type boardResponse struct {
	ProjectID string         `json:"project_id"`
	Counts    statusCountDTO `json:"counts"`
	Tasks     boardColumns   `json:"tasks"`
}

// createTaskReq is POST /tasks. Zero/omitted optional fields take documented
// defaults: priority 0, no deadline, unassigned. DueAt is RFC3339. ParentID
// optionally files the task as a child in the same transaction; missing/empty
// = no parent. BlockedBy optionally files it behind each named blocker in the
// same transaction (one blocked-by edge per unique id); omitted/empty = none.
type createTaskReq struct {
	Actor              actorInput  `json:"actor"`
	Title              string      `json:"title"` // required; empty → 400
	Description        string      `json:"description"`
	ProjectID          string      `json:"project_id"` // required; must exist (else 400)
	Priority           int         `json:"priority"`   // 0–5; out of range → 400
	DueAt              *string     `json:"due_at"`
	Assignee           *actorInput `json:"assignee"`
	AcceptanceCriteria []string    `json:"acceptance_criteria"`
	ParentID           string      `json:"parent_id"`            // optional; must exist, same project (else 400)
	BlockedBy          []string    `json:"blocked_by,omitempty"` // optional task IDs; each must exist, same project, unarchived (else 400); repeats dedupe; empty entries → 400
}

// updateTaskReq is PATCH /tasks/{id}. Version is the stored version the caller
// last read — required; the write applies only while it still matches (else
// 409 carrying the fresh row). All other fields are optional: omitted =
// unchanged. DueAt present → set (RFC3339); clear_due → remove any deadline;
// assignee present → set; clear_assignee → remove the durable owner.
type updateTaskReq struct {
	Actor   actorInput `json:"actor"`
	Version int        `json:"version"` // required; 0 = missing → 400 (tasks start at v1)

	Title            *string     `json:"title"`
	Description      *string     `json:"description"`
	Status           *string     `json:"status"`
	Priority         *int        `json:"priority"`
	DueAt            *string     `json:"due_at"`
	ClearDue         bool        `json:"clear_due"`
	Assignee         *actorInput `json:"assignee"`
	ClearAssignee    bool        `json:"clear_assignee"`
	Archived         *bool       `json:"archived"`
	OverrideBlockers bool        `json:"override_blockers"`
}

// --- slice 3b request bodies ------------------------------------------------------

// claimReq is POST /tasks/{id}/claim. Actor required; TTLSec optional —
// omitted/0 → server default (900s), negative → 400, values above the cap are
// clamped to 3600 by the use case. OverrideBlockers optionally bypasses the
// open-blocker gate (emergency unblock); omitted = false (backward compatible).
type claimReq struct {
	Actor            actorInput `json:"actor"`
	TTLSec           *int       `json:"ttl_sec"`
	OverrideBlockers bool       `json:"override_blockers"`
}

// releaseReq is POST /tasks/{id}/release. The optional note rides on the
// released event payload (it does NOT become a comment). Force optionally enables
// administrative force-release to break zombie or foreign leases.
type releaseReq struct {
	Actor actorInput `json:"actor"`
	Note  string     `json:"note"`
	Force bool       `json:"force"`
}

// heartbeatReq is POST /tasks/{id}/heartbeat — keep-alive; the actor alone.
type heartbeatReq struct {
	Actor actorInput `json:"actor"`
}

// handoffReq is POST /tasks/{id}/handoff — the atomic lease-conditional handoff.
// Actor is the sender who currently holds the active claim lease. Kind selects the
// comment kind (optional; default "handoff"; only "handoff"|"question" — anything
// else → 400). Body is optional markdown for the comment; empty → a concise
// synthesized default. Notes, when non-empty after trimming, replaces the resume
// blob (omitted/empty leaves it untouched — never a clear). ToAssignee sets the
// durable assignee to the receiver; ClearAssignee takes precedence over ToAssignee
// when true (the task returns unassigned). On success → 200 with {task, comment};
// 409 claim-conflict names the real holder+expiry; 409 "not_claimed" = no active
// lease.
type handoffReq struct {
	Actor         actorInput  `json:"actor"`
	Kind          string      `json:"kind"`
	Body          string      `json:"body"`
	Notes         string      `json:"notes"`
	ToAssignee    *actorInput `json:"to_assignee"`
	ClearAssignee bool        `json:"clear_assignee"`
}

// handoffResp is the 200 body of POST /tasks/{id}/handoff: the fresh task row
// (version bumped exactly once) plus the single comment appended during it.
type handoffResp struct {
	Task    taskSummaryDTO `json:"task"`
	Comment commentDTO     `json:"comment"`
}

// commentReq is POST /tasks/{id}/comments. Kind must be one of
// progress|question|decision|handoff|note (else 400); Body is markdown and
// must not be empty after trimming (else 400).
type commentReq struct {
	Actor actorInput `json:"actor"`
	Kind  string     `json:"kind"`
	Body  string     `json:"body"`
}

// notesReq is PUT /tasks/{id}/notes — whole-blob replace. Version is an
// OPTIONAL optimistic guard: omitted/0 keeps the historical contract (single-
// writer resume scratchpad; only a genuinely interlocking concurrent write can
// lose the use case's internal CAS and surface as 409), while a provided value
// makes a stale base version conflict with 409 carrying the fresh row — even
// when the blob is identical (see handleUpdateNotes). Existing clients that
// send no field are unaffected (absent decodes to 0 = unguarded).
type notesReq struct {
	Actor   actorInput `json:"actor"`
	Notes   string     `json:"notes"`
	Version int        `json:"version"` // optional; 0/absent = unguarded (legacy)
}

// acToggleReq is PATCH /tasks/{id}/acceptance-criteria/{seq}. Two shapes share
// the endpoint: Done (*bool) sets/clears the checkbox, with Note optionally
// recording why — the original complete_ac form; an ABSENT "done" (nil)
// PRESERVES the criterion's current done status and its completion fields, so
// a note-only PATCH ({actor, note}) updates just the note without flipping or
// re-stamping anything. Or Text (*string) rewords the criterion, in which case
// it takes precedence over both Done and Note.
// "done" is a *bool so its ABSENCE (nil = preserve) is distinguishable from an
// explicit true/false toggle; "text" is a *string so its ABSENCE (pure toggle)
// is distinguishable from an explicit empty string (400 — a criterion needs words).
type acToggleReq struct {
	Actor actorInput `json:"actor"`
	Done  *bool      `json:"done"`
	Note  string     `json:"note"`
	Text  *string    `json:"text,omitempty"`
}

// acCreateReq is POST /tasks/{id}/acceptance-criteria. Text is the criterion's
// markdown wording and must be non-empty after trimming (else 400). The seq is
// minted server-side as max(seq)+1 — callers never choose it.
type acCreateReq struct {
	Actor actorInput `json:"actor"`
	Text  string     `json:"text"`
}

// acRemoveReq is the body of DELETE /tasks/{id}/acceptance-criteria/{seq}. The
// seq rides on the path; the body carries only the actor, which is REQUIRED —
// a removal appends an event that must record who removed it (400 when absent
// or invalid).
type acRemoveReq struct {
	Actor actorInput `json:"actor"`
}

// acReorderReq is PUT/POST /tasks/{id}/acceptance-criteria/reorder.
type acReorderReq struct {
	Actor actorInput `json:"actor"`
	Seqs  []int      `json:"seqs"`
}

// artifactRemoveReq is DELETE /tasks/{id}/artifacts/{artifact_id}.
type artifactRemoveReq struct {
	Actor actorInput `json:"actor"`
}

// artifactReq is POST /tasks/{id}/artifacts. Kind must be one of
// log|screenshot|command-output|trace|url|other (else 400); Ref is the URL or
// filesystem path and must not be empty after trimming (else 400); Summary is
// an optional one-liner.
type artifactReq struct {
	Actor   actorInput `json:"actor"`
	Kind    string     `json:"kind"`
	Ref     string     `json:"ref"`
	Summary string     `json:"summary"`
}

// relateReq is POST /tasks/{id}/relations. Kind is any tool-boundary value —
// child|parent|blocked-by|duplicate-of|related (else 400); the 'parent' alias
// is normalized server-side to the inverse child edge. OtherID must name a
// task of the SAME project (cross-project → 400) and may not equal {id}
// (self-relation → 400).
type relateReq struct {
	Actor   actorInput `json:"actor"`
	OtherID string     `json:"other_id"`
	Kind    string     `json:"kind"`
}

// removeRelationReq is the body of DELETE /tasks/{id}/relations/{other_id}/
// {kind}. The edge itself is keyed by the path; the body carries only the
// actor, which is REQUIRED — a relation removal appends an event that must
// record who removed it (400 when absent or invalid).
type removeRelationReq struct {
	Actor actorInput `json:"actor"`
}
