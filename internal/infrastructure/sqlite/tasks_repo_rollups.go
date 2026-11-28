package sqlite

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"github.com/mrhollen/ravn/internal/application"
	"github.com/mrhollen/ravn/internal/domain"
)

// OpenTaskCounts computes per-(project, status) open task counts in ONE grouped
// query (ARCHITECTURE §5: GET /projects rows carry per-status counts — keep it
// a single scan of the task table, no N+1 fan-out per project). Only
// non-archived tasks are counted; pairs with zero open tasks simply don't
// appear — callers fill in zero counts for the missing canonical statuses.
func (r *taskRepo) OpenTaskCounts(ctx context.Context) ([]application.TaskCountRow, error) {
	rows, err := r.q.QueryContext(ctx, `
		SELECT project_id, status, COUNT(*)
		FROM task
		WHERE archived = 0
		GROUP BY project_id, status`)
	if err != nil {
		return nil, fmt.Errorf("count open tasks by status: %w", err)
	}
	defer rows.Close()

	out := make([]application.TaskCountRow, 0)
	for rows.Next() {
		var (
			row application.TaskCountRow
			pid string
			st  string
		)
		if err := rows.Scan(&pid, &st, &row.Count); err != nil {
			return nil, fmt.Errorf("scan open task counts: %w", err)
		}
		row.ProjectID = domain.ID(pid)
		row.Status = domain.Status(st)
		out = append(out, row)
	}
	return out, rows.Err()
}

// ProjectTaskRollups computes per-project non-archived task counts and
// active/expired claim + stalled counts plus latest task updated_at in ONE
// grouped scan over task (archived = 0) — zero N+1.
func (r *taskRepo) ProjectTaskRollups(ctx context.Context, now, stalledCutoff time.Time) (map[domain.ID]application.ProjectTaskRollup, error) {
	nowTS := formatTS(now)
	cutoffTS := formatTS(stalledCutoff)
	rows, err := r.q.QueryContext(ctx, `
		SELECT project_id,
		       SUM(CASE WHEN status = 'todo' THEN 1 ELSE 0 END),
		       SUM(CASE WHEN status = 'doing' THEN 1 ELSE 0 END),
		       SUM(CASE WHEN status = 'done' THEN 1 ELSE 0 END),
		       SUM(CASE WHEN status = 'doing' AND claim_expires_at IS NOT NULL AND claim_expires_at > ? THEN 1 ELSE 0 END),
		       SUM(CASE WHEN status = 'doing' AND claim_expires_at IS NOT NULL AND claim_expires_at <= ? THEN 1 ELSE 0 END),
		       SUM(CASE WHEN status = 'doing' AND ((claim_expires_at IS NOT NULL AND claim_expires_at <= ?) OR updated_at < ?) THEN 1 ELSE 0 END),
		       MAX(updated_at)
		FROM task
		WHERE archived = 0
		GROUP BY project_id`,
		nowTS, nowTS, nowTS, cutoffTS)
	if err != nil {
		return nil, fmt.Errorf("project task rollups: %w", err)
	}
	defer rows.Close()

	out := make(map[domain.ID]application.ProjectTaskRollup)
	for rows.Next() {
		var (
			pid      string
			rollup   application.ProjectTaskRollup
			latestTS sql.NullString
		)
		if err := rows.Scan(
			&pid,
			&rollup.Todo,
			&rollup.Doing,
			&rollup.Done,
			&rollup.ActiveClaims,
			&rollup.ExpiredClaims,
			&rollup.Stalled,
			&latestTS,
		); err != nil {
			return nil, fmt.Errorf("scan project task rollup: %w", err)
		}
		if latestTS.Valid && latestTS.String != "" {
			ts, err := parseTS(latestTS.String)
			if err != nil {
				return nil, fmt.Errorf("project %s latest task updated_at %q: %w", pid, latestTS.String, err)
			}
			rollup.LatestTaskUpdatedAt = &ts
		}
		out[domain.ID(pid)] = rollup
	}
	return out, rows.Err()
}
