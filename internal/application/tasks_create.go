package application

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/mrhollen/ravn/internal/domain"
)

// TaskInput carries everything create_task needs (ARCHITECTURE §5 POST /tasks).
// Zero-value fields take their documented defaults. The acting actor is a
// separate parameter, not part of the input.
type TaskInput struct {
	Title       string          // required; trimmed; must be non-empty
	Description string          // markdown; "" allowed
	ProjectID   domain.ID       // required; must name an existing project
	Priority    domain.Priority // 0–5 (validated); 0 = default/lowest
	DueAt       *time.Time      // optional deadline; nil = undated
	Assignee    *domain.Actor   // optional durable owner; nil = unassigned

	// ParentID optionally files the new task as a child of an existing one in
	// the SAME transaction: the stored edge is kind='child', task_id=new task,
	// other_task_id=ParentID — the canonical relation-table row that relate_tasks
	// writes and SubtaskProgress / list parent_id read. Zero value = no edge.
	// Validated inside the unit of work: the parent must exist, live in the
	// same project as the new task, and not be archived (the RelateAdd guard) —
	// otherwise domain.ErrInvalid naming the problem; nothing is written. A
	// self-parent is structurally impossible (freshly minted ID).
	ParentID domain.ID

	// CreatedBy is the DURABLE identity that created this task (multi-user epic
	// T4): attribution only — rendered unattributed when nil (legacy rows), and
	// matched by the ?mine=created list filter. It grants no role; project roles
	// come from the project's owner + stored membership. nil = no attribution.
	CreatedBy *domain.ID

	// BlockedBy optionally files the new task as blocked by each named task in
	// the SAME transaction: per unique id, one stored edge kind='blocked-by',
	// task_id=new task, other_task_id=blocker — byte-identical to what
	// relate_tasks(kind="blocked-by") writes (row AND its relation-changed
	// event). nil/empty = no edges. Each id must exist, live in the same
	// project as the new task, and not be archived (the RelateAdd guard), else
	// domain.ErrInvalid naming it and NOTHING is written — including no partial
	// edges. Repeats collapse to one edge per unique blocker (first-seen order
	// preserved). An empty/whitespace-only id is REJECTED as invalid input
	// rather than skipped: a silent skip could mask an upstream wiring bug. A
	// self-block is structurally impossible (freshly minted ID). ParentID and
	// BlockedBy may both be provided; every edge lands in one transaction.
	BlockedBy []domain.ID

	// ACs holds the initial acceptance-criterion texts in display order. Each
	// entry is trimmed; empty/whitespace entries are dropped, and the survivors
	// become dense 1-based Seq values. Their IDs are minted here — callers must
	// not pre-populate them.
	ACs []string
}

// Create validates the input (including the acting actor — see
// normalizeActor), mints the task ID, stamps timestamps, and stores the task
// row (status=todo, version=1), its initial acceptance criteria, and ONE
// `created` event — all inside a single unit of work. Empty title, an invalid
// actor, a missing/unknown project, or a value over its bound (title >
// domain.MaxTaskTitleLen runes, description > domain.MaxTaskDescriptionLen
// bytes, AC text > domain.MaxACTextLen runes) → domain.ErrInvalid; nothing is
// written on failure.
// Duplicate-title candidates are surfaced as a non-blocking
// `possible_duplicates` advisory on create (see FindDuplicateCandidates).
// blocked-by / related edges stay with the separate relations use case
// (POST|DELETE /tasks/{id}/relations, `relate_tasks`); the exceptions are
// ParentID and BlockedBy, which file the new task as a child and/or behind
// each named blocker in this same transaction so epic decomposition needs a
// single call (each stored row is identical to what relate_tasks would write
// — same kind, direction, event, and the ≤1-parent index backstop).
func (s *Tasks) Create(ctx context.Context, actor domain.Actor, in TaskInput) (domain.Task, error) {
	// The acting actor is validated and normalized BEFORE anything else: an
	// invalid principal (unknown type, empty/oversized/control-char name) must
	// not reach the event log or any stored row.
	actor, err := normalizeActor(actor)
	if err != nil {
		return domain.Task{}, err
	}
	title := strings.TrimSpace(in.Title)
	if title == "" {
		return domain.Task{}, fmt.Errorf("%w: task title must not be empty", domain.ErrInvalid)
	}
	// Bound checks on the incoming values only (write paths): stored legacy
	// rows over the caps stay readable and mutable.
	if err := domain.ValidateTaskTitle(title); err != nil {
		return domain.Task{}, err
	}
	if err := domain.ValidateTaskDescription(in.Description); err != nil {
		return domain.Task{}, err
	}
	for _, text := range in.ACs { // bulk ACs on create get the same bound as AddAC
		if err := domain.ValidateACText(strings.TrimSpace(text)); err != nil {
			return domain.Task{}, err
		}
	}
	if in.ProjectID.IsZero() {
		return domain.Task{}, fmt.Errorf("%w: project id is required", domain.ErrInvalid)
	}
	if !in.Priority.Valid() {
		return domain.Task{}, fmt.Errorf("%w: priority %d out of range 0–5", domain.ErrInvalid, in.Priority)
	}

	var assignee *domain.Actor
	if in.Assignee != nil {
		a, err := normalizeActor(*in.Assignee)
		if err != nil {
			return domain.Task{}, err
		}
		assignee = &a
	}

	now := s.clock.Now()
	task := domain.Task{
		ID:          s.idgen.NewID(),
		ProjectID:   in.ProjectID,
		Title:       title,
		Description: in.Description,
		Status:      domain.StatusTodo, // tasks are always born in todo
		Priority:    in.Priority,
		DueAt:       copyTime(in.DueAt),
		Assignee:    assignee,
		CreatedBy:   in.CreatedBy, // nil = unattributed (legacy shape); adapters store NULL
		Version:     1,            // fresh task rows start at version 1 (ADR)
		Archived:    false,
		CreatedAt:   now,
		UpdatedAt:   now,
	}
	after := map[string]any{
		"title":       task.Title,
		"description": task.Description,
		"status":      string(task.Status),
		"priority":    int(task.Priority),
	}
	if task.DueAt != nil { // present-only: omit due_at when the task has no deadline
		after["due_at"] = dueAtJSON(task.DueAt)
	}
	if task.Assignee != nil { // present-only: omit assignee when unassigned
		after["assignee"] = actorJSON(task.Assignee)
	}
	ev := domain.Event{
		ID:        s.idgen.NewID(),
		ProjectID: &task.ProjectID, // always set when derivable
		TaskID:    &task.ID,
		Actor:     actor,
		Kind:      domain.EventCreated,
		After:     compactJSON(after),
		At:        now,
	}

	var r Repos
	err = s.uow.Run(ctx, &r, func() error {
		if _, gerr := r.Projects.Get(ctx, in.ProjectID); errors.Is(gerr, domain.ErrNotFound) {
			return fmt.Errorf("%w: project %s does not exist", domain.ErrInvalid, in.ProjectID)
		} else if gerr != nil {
			return gerr
		}
		if !in.ParentID.IsZero() {
			// Parent validation runs BEFORE any row is written so an invalid
			// parent_id costs nothing. A fresh task's ID was just minted, so it
			// carries no edges: the ≤1-parent and cycle checks that relate_tasks
			// applies to EXISTING tasks are structurally vacuous here, and the
			// stored row is byte-identical to what addEdge would write.
			parent, perr := r.Tasks.Get(ctx, in.ParentID)
			if errors.Is(perr, domain.ErrNotFound) {
				return fmt.Errorf("%w: parent task %s does not exist", domain.ErrInvalid, in.ParentID)
			} else if perr != nil {
				return perr
			}
			if parent.ProjectID != in.ProjectID {
				return fmt.Errorf("%w: parent task %s belongs to project %s, not %s",
					domain.ErrInvalid, in.ParentID, parent.ProjectID, in.ProjectID)
			}
			if parent.Archived { // the RelateAdd archived guard, applied at create
				return fmt.Errorf("%w: cannot create a task under archived parent %s", domain.ErrInvalid, in.ParentID)
			}
		}
		// Blocked-by validation mirrors the parent edge above (same guards,
		// same pre-write position): every id must exist, share the project, and
		// not be archived — else domain.ErrInvalid naming it, nothing written.
		// Empty ids are rejected (not skipped: a silent skip could mask an
		// upstream wiring bug). Repeats dedupe to one edge each, first-seen
		// order preserved. A self-block is structurally impossible here.
		var uniqueBlockers []domain.ID
		if len(in.BlockedBy) > 0 {
			seen := make(map[domain.ID]bool, len(in.BlockedBy))
			for _, bid := range in.BlockedBy {
				if bid.IsZero() {
					return fmt.Errorf("%w: blocked_by must not contain an empty task id", domain.ErrInvalid)
				}
				if seen[bid] {
					continue
				}
				seen[bid] = true
				blocker, berr := r.Tasks.Get(ctx, bid)
				if errors.Is(berr, domain.ErrNotFound) {
					return fmt.Errorf("%w: blocker task %s does not exist", domain.ErrInvalid, bid)
				} else if berr != nil {
					return berr
				}
				if blocker.ProjectID != in.ProjectID {
					return fmt.Errorf("%w: blocker task %s belongs to project %s, not %s",
						domain.ErrInvalid, bid, blocker.ProjectID, in.ProjectID)
				}
				if blocker.Archived { // the RelateAdd archived guard, applied at create
					return fmt.Errorf("%w: cannot create a task blocked by archived task %s", domain.ErrInvalid, bid)
				}
				uniqueBlockers = append(uniqueBlockers, bid)
			}
		}
		if err := r.Tasks.Create(ctx, task); err != nil {
			return err
		}
		criteria, merr := s.mintCriteria(task.ID, in.ACs)
		if merr != nil {
			return merr
		}
		if len(criteria) > 0 {
			if err := r.ACs.Create(ctx, criteria); err != nil {
				return err
			}
		}
		if err := r.Events.Append(ctx, ev); err != nil {
			return err
		}
		if !in.ParentID.IsZero() {
			rel := domain.Relation{
				ID:          s.idgen.NewID(),
				TaskID:      task.ID, // the new task is the CHILD
				OtherTaskID: in.ParentID,
				Kind:        domain.RelationChild,
				CreatedAt:   now,
			}
			if err := r.Relations.Add(ctx, rel); err != nil {
				return err // the ≤1-parent unique index backstops concurrent writers
			}
			relEv := domain.Event{
				ID:        s.idgen.NewID(),
				ProjectID: &task.ProjectID,
				TaskID:    &task.ID, // the task whose outgoing edge set changed
				Actor:     actor,
				Kind:      domain.EventRelationChanged,
				After: compactJSON(map[string]any{
					"action":   string(RelateAdd),
					"kind":     string(domain.RelationChild),
					"other_id": in.ParentID,
				}),
				At: now,
			}
			if err := r.Events.Append(ctx, relEv); err != nil {
				return err
			}
		}
		for _, bid := range uniqueBlockers { // one row + event per unique blocker
			rel := domain.Relation{
				ID:          s.idgen.NewID(),
				TaskID:      task.ID, // the new task is the BLOCKED one
				OtherTaskID: bid,
				Kind:        domain.RelationBlockedBy,
				CreatedAt:   now,
			}
			if err := r.Relations.Add(ctx, rel); err != nil {
				return err
			}
			relEv := domain.Event{
				ID:        s.idgen.NewID(),
				ProjectID: &task.ProjectID,
				TaskID:    &task.ID, // the task whose outgoing edge set changed
				Actor:     actor,
				Kind:      domain.EventRelationChanged,
				After: compactJSON(map[string]any{
					"action":   string(RelateAdd),
					"kind":     string(domain.RelationBlockedBy),
					"other_id": bid,
				}),
				At: now,
			}
			if err := r.Events.Append(ctx, relEv); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return domain.Task{}, err
	}
	return task, nil // adapters store values as-given; task carries the stored row's fields
}

// mintCriteria turns the raw AC texts into stored criteria: trimmed, dense
// 1-based seq, fresh IDs. Whitespace-only entries are dropped; over-long texts
// are rejected with a wrapped domain.ErrInvalid (the same bound AddAC enforces
// — Tasks.Create pre-checks the batch, this is the funnel guarantee).
func (s *Tasks) mintCriteria(taskID domain.ID, texts []string) ([]domain.AcceptanceCriterion, error) {
	out := make([]domain.AcceptanceCriterion, 0, len(texts))
	for _, text := range texts {
		text = strings.TrimSpace(text)
		if text == "" {
			continue
		}
		if err := domain.ValidateACText(text); err != nil { // funnel guarantee (Create pre-checks too)
			return nil, err
		}
		out = append(out, domain.AcceptanceCriterion{
			ID:     s.idgen.NewID(),
			TaskID: taskID,
			Seq:    len(out) + 1,
			Text:   text,
		})
	}
	return out, nil
}
