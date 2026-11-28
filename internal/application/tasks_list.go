package application

import (
	"context"

	"github.com/mrhollen/ravn/internal/domain"
)

// List delegates to the repository (canonical order + pagination) after
// clamping Limit/Offset to the REST contract: default 20, max 100. total is
// the number of matching tasks before Limit/Offset are applied.
func (s *Tasks) List(ctx context.Context, f TaskFilter) ([]domain.Task, int64, error) {
	if f.Limit <= 0 {
		f.Limit = DefaultListLimit
	} else if f.Limit > MaxListLimit {
		f.Limit = MaxListLimit
	}
	if f.Offset < 0 {
		f.Offset = 0
	}
	if f.ExpiredClaim != nil { // thread the server now so adapters stay clock-free
		n := s.clock.Now()
		f.ClaimExpiryNow = &n
	}
	var out []domain.Task
	var total int64
	var r Repos
	err := s.uow.Run(ctx, &r, func() error {
		rows, t, err := r.Tasks.List(ctx, f)
		out, total = rows, t
		return err
	})
	if err != nil {
		return nil, 0, err
	}
	return out, total, nil
}

// OpenBlockers returns the open blockers for each given task ID in taskIDs:
// targets of outgoing 'blocked-by' edges that are not done and not archived.
func (s *Tasks) OpenBlockers(ctx context.Context, taskIDs []domain.ID) (map[domain.ID][]domain.Task, error) {
	if len(taskIDs) == 0 {
		return map[domain.ID][]domain.Task{}, nil
	}
	var out map[domain.ID][]domain.Task
	var r Repos
	err := s.uow.Run(ctx, &r, func() error {
		blks, berr := r.Tasks.OpenBlockersByTasks(ctx, taskIDs)
		if berr != nil {
			return berr
		}
		out = blks
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}
