package application

import (
	"context"

	"github.com/mrhollen/ravn/internal/domain"
)

// Get returns the task with id or domain.ErrNotFound. Reads run through the
// unit of work too (MVP uniformity).
func (s *Tasks) Get(ctx context.Context, id domain.ID) (domain.Task, error) {
	var stored domain.Task
	var r Repos
	err := s.uow.Run(ctx, &r, func() error {
		t, err := r.Tasks.Get(ctx, id)
		stored = t
		return err
	})
	if err != nil {
		return domain.Task{}, err
	}
	return stored, nil
}

// TaskDetail is the one-call resume payload (ARCHITECTURE §5 GET /tasks/{id}):
// the full task row plus everything an agent needs to pick the work back up —
// ordered acceptance criteria, a comment tail (newest first), all artifacts
// (oldest first), every relation edge touching the task in either direction
// (raw edges), the computed "blocked" flag with its open blockers (slice 2D2b:
// derived at read time from outgoing blocked-by edges, never stored), and an
// event tail (newest first).
type TaskDetail struct {
	Task               domain.Task
	AcceptanceCriteria []domain.AcceptanceCriterion
	Comments           []domain.Comment
	Artifacts          []domain.Artifact
	Relations          []domain.Relation

	// Blocked is true when the task has at least one open blocker — an
	// outgoing blocked-by edge whose target is not done and not archived.
	// Blockers is that set as light summaries (id/title/status), in
	// edge-creation order; empty whenever Blocked is false.
	Blocked  bool
	Blockers []domain.Task

	Events []domain.Event
}

// GetDetail assembles the resume payload in a single read-only unit of work.
// commentLimit/eventLimit clamp to their documented ranges (0 = default: 10
// comments / 20 events; max 50 / 100). Missing task → domain.ErrNotFound.
// Blocked/Blockers are computed at read time from the task's outgoing
// blocked-by edges (slice 2D2b) — the flag is never stored, so it flips the
// moment a blocker completes or is archived.
func (s *Tasks) GetDetail(ctx context.Context, id domain.ID, commentLimit, eventLimit int) (TaskDetail, error) {
	if commentLimit <= 0 {
		commentLimit = defaultCommentLimit
	} else if commentLimit > maxCommentLimit {
		commentLimit = maxCommentLimit
	}
	if eventLimit <= 0 {
		eventLimit = defaultEventLimit
	} else if eventLimit > maxEventLimit {
		eventLimit = maxEventLimit
	}

	var d TaskDetail
	var r Repos
	err := s.uow.Run(ctx, &r, func() error {
		t, err := r.Tasks.Get(ctx, id)
		if err != nil {
			return err
		}
		d.Task = t
		acs, err := r.ACs.ListByTask(ctx, id)
		if err != nil {
			return err
		}
		d.AcceptanceCriteria = acs
		cs, err := r.Comments.ListByTask(ctx, id, commentLimit, 0)
		if err != nil {
			return err
		}
		d.Comments = cs
		arts, err := r.Artifacts.ListByTask(ctx, id)
		if err != nil {
			return err
		}
		d.Artifacts = arts
		rels, err := r.Relations.ListByTask(ctx, id)
		if err != nil {
			return err
		}
		d.Relations = rels
		blks, err := r.Tasks.BlockersOf(ctx, id)
		if err != nil {
			return err
		}
		d.Blockers = blks
		d.Blocked = len(blks) > 0 // computed at read time; never stored (ARCHITECTURE §4)
		evs, err := r.Events.ListByTask(ctx, id, eventLimit, 0)
		if err != nil {
			return err
		}
		d.Events = evs
		return nil
	})
	if err != nil {
		return TaskDetail{}, err
	}
	return d, nil
}
