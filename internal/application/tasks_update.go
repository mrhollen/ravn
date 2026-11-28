package application

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/mrhollen/ravn/internal/domain"
)

// TaskUpdateInput carries a partial task update (ARCHITECTURE §5 PATCH
// /tasks/{id}). Pointer semantics: nil = leave unchanged. ClearDue and
// ClearAssignee express the third state plain pointers cannot (explicitly
// clear due_at / assignee); when either is set, the matching value field is
// ignored. An update with no fields set is domain.ErrInvalid — there is
// nothing to write and no event to emit.
type TaskUpdateInput struct {
	Title       *string          // trimmed; must be non-empty
	Description *string          // full markdown replace; "" allowed
	Status      *domain.Status   // must be a canonical status
	Priority    *domain.Priority // must lie in 0–5

	DueAt         *time.Time // explicit deadline value (takes effect unless ClearDue)
	ClearDue      bool       // clear the deadline
	Assignee      *domain.Actor
	ClearAssignee bool // remove the durable owner

	Archived *bool // archive (true) or unarchive (false)

	// OverrideBlockers bypasses the open-blocker gate when transitioning to StatusDone.
	OverrideBlockers bool

	// ExpectedVersion is the stored version the caller last read. >0 enables
	// the optimistic-concurrency guard: INSIDE the write transaction, if the
	// row's current version differs, a *domain.ConflictError carrying the fresh
	// row is returned immediately — nothing is written and no event is emitted
	// (the fresh row IS the recovery instruction: re-read and retry with it).
	// 0 (the zero value) = UNGUARDED legacy behavior: the update rebases onto
	// whatever row the transaction reads. The HTTP PATCH adapter always sets
	// this; internal callers that manage concurrency themselves (claim CAS,
	// status-transition tests) deliberately leave it 0 so nothing regresses.
	ExpectedVersion int
}

// Update applies a partial field change to an existing task and appends the
// right event(s) in the same unit of work: `status-changed` when the status
// moves (before→after), `updated` for any other changed field (changed fields
// only, before→after), and `assigned` when the durable assignee is set or
// changes. Optimistic concurrency: when in.ExpectedVersion > 0 the caller's
// base version is checked against the stored row INSIDE the transaction before
// anything is written — on a mismatch a *domain.ConflictError carrying the
// fresh row is returned immediately, so a concurrent writer that committed
// after the caller's read can never produce a lost update (the HTTP layer's
// pre-check may still fast-fail, but this in-transaction check is the
// authoritative one). ExpectedVersion == 0 leaves the update unguarded
// (legacy rebase-onto-latest behavior). The write itself is ALSO version-
// guarded via TaskRepository.Update: on a stale version the *domain.ConflictError
// carrying the fresh row propagates untouched and no event is appended (the
// repository CAS remains the backstop for writers whose reads interleave
// inside the same transaction). A no-op update (nothing actually
// differs) returns the current row without bumping the version or emitting an
// event — EXCEPT when guarded: a stale base conflicts even if the payload
// would otherwise be a no-op.
func (s *Tasks) Update(ctx context.Context, actor domain.Actor, id domain.ID, in TaskUpdateInput) (domain.Task, error) {
	// The acting actor is validated and normalized BEFORE anything else: an
	// invalid principal must not reach the event log or any stored row.
	actor, err := normalizeActor(actor)
	if err != nil {
		return domain.Task{}, err
	}
	// Bound checks on the INCOMING values only (write paths): a stored legacy
	// row over the caps stays readable and mutable — an update that leaves its
	// fields untouched must not re-litigate them.
	if in.Title != nil {
		t := strings.TrimSpace(*in.Title)
		if t == "" {
			return domain.Task{}, fmt.Errorf("%w: task title must not be empty", domain.ErrInvalid)
		}
		if err := domain.ValidateTaskTitle(t); err != nil {
			return domain.Task{}, err
		}
	}
	if in.Description != nil {
		if err := domain.ValidateTaskDescription(*in.Description); err != nil {
			return domain.Task{}, err
		}
	}
	if in.Status != nil && !(*in.Status).IsCanonical() {
		return domain.Task{}, fmt.Errorf("%w: unknown status %q", domain.ErrInvalid, *in.Status)
	}
	if in.Priority != nil && !in.Priority.Valid() {
		return domain.Task{}, fmt.Errorf("%w: priority %d out of range 0–5", domain.ErrInvalid, *in.Priority)
	}
	var newAssignee *domain.Actor
	if !in.ClearAssignee && in.Assignee != nil {
		a, err := normalizeActor(*in.Assignee)
		if err != nil {
			return domain.Task{}, err
		}
		newAssignee = &a
	}
	hasField := in.Title != nil || in.Description != nil || in.Status != nil ||
		in.Priority != nil || in.DueAt != nil || in.ClearDue || newAssignee != nil ||
		in.ClearAssignee || in.Archived != nil
	if !hasField {
		return domain.Task{}, fmt.Errorf("%w: no task fields to update", domain.ErrInvalid)
	}

	now := s.clock.Now()
	var fresh domain.Task
	var r Repos
	err = s.uow.Run(ctx, &r, func() error {
		cur, err := r.Tasks.Get(ctx, id)
		if err != nil {
			return err
		}
		if in.ExpectedVersion > 0 && cur.Version != in.ExpectedVersion {
			// Stale base version: reject INSIDE the transaction, before anything
			// is computed or written — a concurrent writer that committed after
			// the caller's read can never slip past this. The fresh row carried
			// by the error IS the recovery instruction (rebase and retry with it).
			return &domain.ConflictError{Current: cur}
		}

		next := cur
		fieldBefore := map[string]any{} // `updated` event: before-values of changed fields only
		fieldAfter := map[string]any{}  // ... and their after-values
		statusChanged := in.Status != nil && *in.Status != cur.Status
		assigneeChanged := false

		if in.Title != nil {
			t := strings.TrimSpace(*in.Title)
			if t != cur.Title {
				fieldBefore["title"] = cur.Title
				fieldAfter["title"] = t
				next.Title = t
			}
		}
		if in.Description != nil && *in.Description != cur.Description {
			fieldBefore["description"] = cur.Description
			fieldAfter["description"] = *in.Description
			next.Description = *in.Description
		}
		if in.Priority != nil && *in.Priority != cur.Priority {
			fieldBefore["priority"] = int(cur.Priority)
			fieldAfter["priority"] = int(*in.Priority)
			next.Priority = *in.Priority
		}
		if in.ClearDue {
			if cur.DueAt != nil {
				fieldBefore["due_at"] = dueAtJSON(cur.DueAt)
				fieldAfter["due_at"] = nil // cleared
				next.DueAt = nil
			}
		} else if in.DueAt != nil && !timesEqual(cur.DueAt, in.DueAt) {
			fieldBefore["due_at"] = dueAtJSON(cur.DueAt)
			fieldAfter["due_at"] = dueAtJSON(in.DueAt)
			next.DueAt = copyTime(in.DueAt)
		}
		if in.Archived != nil && *in.Archived != cur.Archived {
			fieldBefore["archived"] = cur.Archived
			fieldAfter["archived"] = *in.Archived
			next.Archived = *in.Archived
		}

		if statusChanged {
			if !domain.CanTransition(cur.Status, *in.Status) {
				// Structured so REST/MCP/UI can name the refused move: From/To are
				// recorded on the error (REST maps it to 400 — the same status the
				// old wrapped-ErrInvalid form produced; see domain.TransitionError).
				return &domain.TransitionError{From: cur.Status, To: *in.Status}
			}

			if *in.Status == domain.StatusDone {
				// Blocker gate: cannot complete a task with open blockers unless overridden
				if !in.OverrideBlockers && r.Tasks != nil {
					blks, berr := r.Tasks.BlockersOf(ctx, id)
					if berr != nil {
						return berr
					}
					if len(blks) > 0 {
						ids := make([]domain.ID, 0, len(blks))
						for _, b := range blks {
							ids = append(ids, b.ID)
						}
						return &domain.TaskBlockedError{TaskID: id, BlockerIDs: ids}
					}
				}

				// Acceptance criteria gate (UNCONDITIONAL — no override): a task
				// cannot be completed while any criterion is unmet. The error is
				// a wrapped domain.ErrInvalid (the standard 400 invalid-input
				// surface) whose message lists the offending seqs and doubles as
				// the recovery instruction: complete the criteria first, or
				// reopen a task that was completed with them left open. A task
				// with ZERO criteria passes vacuously.
				if r.ACs != nil {
					acs, aerr := r.ACs.ListByTask(ctx, id)
					if aerr != nil {
						return aerr
					}
					var unmet []int
					for _, ac := range acs {
						if !ac.Done {
							unmet = append(unmet, ac.Seq)
						}
					}
					if len(unmet) > 0 {
						seqStrs := make([]string, len(unmet))
						for i, seq := range unmet {
							seqStrs[i] = strconv.Itoa(seq)
						}
						return fmt.Errorf(
							"%w: task %s has %d incomplete acceptance criteria (seq %s) — reopen or complete acceptance criteria first",
							domain.ErrInvalid, id, len(unmet), strings.Join(seqStrs, ", "))
					}
				}
			}

			if (cur.Status == domain.StatusDoing && *in.Status != domain.StatusDoing) || *in.Status == domain.StatusDone {
				next.Claim = next.Claim.Released() // clearing the lease is all-or-nothing
			}

			wasDone := cur.Status == domain.StatusDone
			next.Status = *in.Status
			nowDone := next.Status == domain.StatusDone
			if !wasDone && nowDone {
				next.CompletedAt = &now // set when status becomes done
			} else if wasDone && !nowDone {
				next.CompletedAt = nil // moving out of done clears the completion stamp
			}
		}

		if in.ClearAssignee {
			if cur.Assignee != nil {
				assigneeChanged = true
				next.Assignee = nil
			}
		} else if newAssignee != nil && !actorEqual(cur.Assignee, newAssignee) {
			assigneeChanged = true
			next.Assignee = newAssignee
		}

		if !statusChanged && !assigneeChanged && len(fieldAfter) == 0 {
			fresh = cur // nothing actually differs: no write, no version bump, no event
			return nil
		}

		next.Version = cur.Version // expected stored version for the optimistic guard
		next.UpdatedAt = now
		if verr := next.Validate(); verr != nil { // fail closed: an inconsistent row never reaches an adapter
			return verr
		}
		stored, err := r.Tasks.Update(ctx, next)
		if err != nil { // includes *domain.ConflictError — propagate without events
			return err
		}

		var evs []domain.Event
		if statusChanged {
			evs = append(evs, domain.Event{
				ID:        s.idgen.NewID(),
				ProjectID: &stored.ProjectID,
				TaskID:    &stored.ID,
				Actor:     actor,
				Kind:      domain.EventStatusChanged,
				Before:    compactJSON(map[string]string{"status": string(cur.Status)}),
				After:     compactJSON(map[string]string{"status": string(stored.Status)}),
				At:        now,
			})
		}
		if len(fieldAfter) > 0 {
			evs = append(evs, domain.Event{
				ID:        s.idgen.NewID(),
				ProjectID: &stored.ProjectID,
				TaskID:    &stored.ID,
				Actor:     actor,
				Kind:      domain.EventUpdated,
				Before:    compactJSON(fieldBefore),
				After:     compactJSON(fieldAfter),
				At:        now,
			})
		}
		if assigneeChanged {
			evs = append(evs, domain.Event{
				ID:        s.idgen.NewID(),
				ProjectID: &stored.ProjectID,
				TaskID:    &stored.ID,
				Actor:     actor,
				Kind:      domain.EventAssigned,
				Before:    compactJSON(map[string]any{"assignee": actorJSON(cur.Assignee)}),
				After:     compactJSON(map[string]any{"assignee": actorJSON(stored.Assignee)}),
				At:        now,
			})
		}
		for _, e := range evs {
			if err := r.Events.Append(ctx, e); err != nil {
				return err
			}
		}
		fresh = stored
		return nil
	})
	if err != nil {
		return domain.Task{}, err
	}
	return fresh, nil
}

// UpdateNotes performs a REPLACE-ON-WRITE of the task's durable resume notes
// (ARCHITECTURE §5 PUT /tasks/{id}/notes, MCP update_notes): the whole blob is
// replaced by `notes` — no merge, no merging of old content — and ONE `noted`
// event is appended in the same unit of work. Because it IS a task row
// mutation (version-bump policy), the write goes through the version-guarded
// TaskRepository.Update path: version +1 and updated_at = now, no other field
// touched. A missing task → domain.ErrNotFound; replacing with an identical
// blob is a no-op that returns the current row without bumping or emitting
// (same convention as Update's no-op case).
//
// expectedVersion is the OPTIONAL optimistic guard, mirroring
// TaskUpdateInput.ExpectedVersion: 0 (the historical call shape) keeps pure
// replace-on-write — today's contract for every existing caller, where only a
// genuinely CONCURRENT write can lose the repository CAS and surface as
// *domain.ConflictError. >0 additionally rejects a stale BASE version INSIDE
// the transaction: if the row's current version differs, a
// *domain.ConflictError carrying the fresh row is returned before anything is
// written or emitted (even when the blob would otherwise be an identical
// no-op — the guard protects the caller's read state).
func (s *Tasks) UpdateNotes(ctx context.Context, actor domain.Actor, id domain.ID, notes string, expectedVersion int) (domain.Task, error) {
	a, err := normalizeActor(actor)
	if err != nil {
		return domain.Task{}, err
	}
	// Bound check on the incoming blob only (write path): a stored legacy blob
	// over the cap stays readable and re-savable via an identical no-op write.
	if err := domain.ValidateTaskNotes(notes); err != nil {
		return domain.Task{}, err
	}

	now := s.clock.Now()
	var stored domain.Task
	var r Repos
	err = s.uow.Run(ctx, &r, func() error {
		cur, gerr := r.Tasks.Get(ctx, id)
		if gerr != nil {
			return gerr // ErrNotFound for unknown tasks
		}
		if expectedVersion > 0 && cur.Version != expectedVersion {
			// Stale base version: reject INSIDE the transaction before the
			// no-op check — a caller whose read predates another writer's
			// commit must rebase even if its blob happens to match.
			return &domain.ConflictError{Current: cur}
		}
		if cur.Notes == notes {
			stored = cur // replace-on-write of the same blob: nothing to write or record
			return nil
		}
		next := cur
		next.Notes = notes
		next.Version = cur.Version // expected stored version for the optimistic guard
		next.UpdatedAt = now
		fresh, uerr := r.Tasks.Update(ctx, next) // stores version+1 + updated_at, returns the fresh row
		if uerr != nil {
			return uerr // includes *domain.ConflictError — propagate without events
		}
		ev := domain.Event{
			ID:        s.idgen.NewID(),
			ProjectID: &fresh.ProjectID,
			TaskID:    &fresh.ID,
			Actor:     a,
			Kind:      domain.EventNoted,
			Before:    compactJSON(map[string]string{"notes": cur.Notes}),
			After:     compactJSON(map[string]string{"notes": notes}),
			At:        now,
		}
		stored = fresh
		return r.Events.Append(ctx, ev)
	})
	if err != nil {
		return domain.Task{}, err
	}
	return stored, nil
}
