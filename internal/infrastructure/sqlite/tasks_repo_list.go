package sqlite

import (
	"context"
	"fmt"
	"strings"

	"github.com/mrhollen/ravn/internal/application"
	"github.com/mrhollen/ravn/internal/domain"
)

// List returns the tasks matching f in canonical order (priority DESC, due_at
// ASC nulls-last, created_at ASC) plus the total number of matching tasks
// before Limit/Offset are applied. The nulls-last expression — (due_at IS
// NULL) sorts 0 before 1, i.e. non-null due dates first — is the EXACT form
// mandated by ARCHITECTURE §4 because SQLite has no NULLS LAST keyword.
func (r *taskRepo) List(ctx context.Context, f application.TaskFilter) ([]domain.Task, int64, error) {
	where, args := taskListWhere(f)

	var total int64
	if err := r.q.QueryRowContext(ctx, `SELECT COUNT(*) FROM task WHERE `+where, args...).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("count tasks: %w", err)
	}

	query := `SELECT ` + taskSelect + ` FROM task WHERE ` + where +
		` ORDER BY priority DESC, (due_at IS NULL), due_at ASC, created_at ASC`
	if f.Limit > 0 { // <= 0 = unbounded when called directly; the use case always clamps
		query += ` LIMIT ?`
		args = append(args, f.Limit)
		if f.Offset > 0 {
			query += ` OFFSET ?`
			args = append(args, f.Offset)
		}
	} else if f.Offset > 0 {
		query += ` LIMIT -1 OFFSET ?`
		args = append(args, f.Offset)
	}

	rows, err := r.q.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, 0, fmt.Errorf("list tasks: %w", err)
	}
	defer rows.Close()

	out := make([]domain.Task, 0)
	for rows.Next() {
		t, err := scanTask(rows)
		if err != nil {
			return nil, 0, fmt.Errorf("scan task row: %w", err)
		}
		out = append(out, t)
	}
	return out, total, rows.Err()
}

// OpenTitles returns every open (non-archived, non-done) task of projectID as
// a titles-only (id, title) pair, in canonical order — UNBOUNDED. The WHERE is
// the exact system-wide "open" predicate (ARCHITECTURE §4: not done and not
// archived), and the ORDER BY is List's canonical expression verbatim so both
// adapters can never disagree on scan order. This is the cheap pre-selection
// behind FindDuplicateCandidates: it scores every open row in memory, then
// hydrates only its top-N survivors via Get — no full rows are materialized for
// a big project. The lookup rides idx_task_order's (project_id, …) prefix plus
// the partial archived = 0 index; the status filter is residual (Tier 2 can
// add FTS-backed matching, ARCHITECTURE §3).
func (r *taskRepo) OpenTitles(ctx context.Context, projectID domain.ID) ([]application.TaskTitle, error) {
	rows, err := r.q.QueryContext(ctx,
		`SELECT id, title FROM task WHERE project_id = ? AND archived = 0 AND status <> 'done' `+
			`ORDER BY priority DESC, (due_at IS NULL), due_at ASC, created_at ASC`, string(projectID))
	if err != nil {
		return nil, fmt.Errorf("open titles: %w", err)
	}
	defer rows.Close()

	out := make([]application.TaskTitle, 0)
	for rows.Next() {
		var tt application.TaskTitle
		if err := rows.Scan(&tt.ID, &tt.Title); err != nil {
			return nil, fmt.Errorf("scan open-title row: %w", err)
		}
		out = append(out, tt)
	}
	return out, rows.Err()
}

// --- query building + scanning ----------------------------------------------------

// escapeLikePattern escapes the LIKE metacharacters so a user-supplied search
// term matches literally (verbatim). Backslash is escaped FIRST because it is
// the escape character; strings.NewReplacer does a single left-to-right pass
// over the input and never re-scans its own replacements, so one backslash in
// yields two out ("a\b" → "a\\b", "100%" → "100\%", "s_1" → "s\_1") — safe to
// pair with a LIKE ... ESCAPE '\' clause.
func escapeLikePattern(s string) string {
	return strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(s)
}

// taskListWhere renders TaskFilter's conditions as a WHERE clause fragment and
// its positional args. Archived is always applied: false (zero value) = open
// tasks only, the REST default; true = archived tasks only.
func taskListWhere(f application.TaskFilter) (string, []any) {
	conds := make([]string, 0, 8)
	args := make([]any, 0, 10)

	if f.ProjectID != "" {
		conds = append(conds, "project_id = ?")
		args = append(args, string(f.ProjectID))
	}
	if f.Status != "" {
		conds = append(conds, "status = ?")
		args = append(args, string(f.Status))
	}
	if f.AssigneeType != "" {
		conds = append(conds, "assignee_type = ?")
		args = append(args, string(f.AssigneeType))
	}
	if f.AssigneeName != "" {
		conds = append(conds, "assignee_name = ?")
		args = append(args, f.AssigneeName)
	}

	switch f.Archived {
	case true:
		conds = append(conds, "archived = 1")
	default: // false = open tasks only (REST default)
		conds = append(conds, "archived = 0")
	}

	if f.Priority != nil {
		conds = append(conds, "priority = ?")
		args = append(args, int(*f.Priority))
	}
	if f.DueBefore != nil {
		// Undated tasks never match: in SQL, NULL < x is NULL (not true).
		conds = append(conds, "due_at < ?")
		args = append(args, formatTS(*f.DueBefore))
	}
	if f.DueAfter != nil {
		conds = append(conds, "due_at >= ?")
		args = append(args, formatTS(*f.DueAfter))
	}

	if f.Q != "" {
		// Case-insensitive LIKE over title+description+notes. LIKE is already
		// ASCII-case-insensitive; lower() makes it explicit and consistent.
		// escapeLikePattern turns % / _ / \ into literal matches, so a search
		// term is matched VERBATIM; ESCAPE '\' tells SQLite which character
		// performs that escaping.
		pattern := "%" + escapeLikePattern(strings.ToLower(f.Q)) + "%"
		conds = append(conds,
			"(lower(title) LIKE ? ESCAPE '\\' OR lower(description) LIKE ? ESCAPE '\\' OR lower(notes) LIKE ? ESCAPE '\\')")
		args = append(args, pattern, pattern, pattern)
	}

	if f.CreatedAfter != nil {
		conds = append(conds, "created_at >= ?")
		args = append(args, formatTS(*f.CreatedAfter))
	}
	if f.CreatedBefore != nil {
		conds = append(conds, "created_at < ?")
		args = append(args, formatTS(*f.CreatedBefore))
	}
	if f.CompletedAfter != nil {
		conds = append(conds, "completed_at >= ?")
		args = append(args, formatTS(*f.CompletedAfter))
	}
	if f.CompletedBefore != nil {
		conds = append(conds, "completed_at < ?")
		args = append(args, formatTS(*f.CompletedBefore))
	}

	if f.UnblockedOnly { // slice 2D2b: X is listed only when no unresolved blocker exists —
		// an outgoing blocked-by edge whose target is not done and not archived.
		// COUNT(*) and the row query share taskListWhere, so both apply it.
		conds = append(conds,
			`NOT EXISTS (SELECT 1 FROM relation r JOIN task b ON b.id = r.other_task_id `+
				`WHERE r.task_id = task.id AND r.kind = 'blocked-by' AND b.status <> 'done' AND b.archived = 0)`)
	}

	if f.ParentID != "" { // epic decomposition: children of one task — the stored
		// canonical row is kind='child', task_id=CHILD, other_task_id=PARENT.
		conds = append(conds,
			`EXISTS (SELECT 1 FROM relation r `+
				`WHERE r.task_id = task.id AND r.kind = 'child' AND r.other_task_id = ?)`)
		args = append(args, string(f.ParentID))
	}

	if f.Claimed != nil { // tri-state on the EPHEMERAL lease: present (live or stale) vs absent
		if *f.Claimed {
			conds = append(conds, "claimed_by_name IS NOT NULL")
		} else {
			conds = append(conds, "claimed_by_name IS NULL")
		}
	}
	if f.ClaimedBy != "" { // name-only exact match on the lease holder (durable assignee has its own filters)
		conds = append(conds, "claimed_by_name = ?")
		args = append(args, f.ClaimedBy)
	}
	if f.ExpiredClaim != nil && f.ClaimExpiryNow == nil {
		// Programming invariant: Tasks.List always threads the clock now when
		// ExpiredClaim is set. Fail loudly (empty WHERE → SQL error) rather
		// than silently matching everything.
		return "", nil
	}
	if f.ExpiredClaim != nil { // tri-state lapse at the use-case-threaded now;
		// leases are all-or-nothing, so a present lease always has claim_expires_at.
		if *f.ExpiredClaim {
			conds = append(conds, "claim_expires_at IS NOT NULL AND claim_expires_at < ?")
		} else { // unclaimed OR still active at now (at the instant of expiry the lease is over)
			conds = append(conds, "(claim_expires_at IS NULL OR claim_expires_at >= ?)")
		}
		args = append(args, formatTS(*f.ClaimExpiryNow))
	}

	// --- multi-user epic T4 (additive: every branch below fires ONLY on a set field —
	// the zero-value filter appends nothing, keeping default-mode queries unchanged) ---
	if f.Creator != nil { // ?mine=created: exact created_by match; a zero ID matches nothing (legacy rows are NULL)
		conds = append(conds, "created_by = ?")
		args = append(args, string(*f.Creator))
	}
	if f.Visibility != nil { // membership-scoped visibility through the owning project (owner OR member)
		conds = append(conds, taskProjectVisibleExpr)
		args = append(args, string(f.Visibility.IdentityID), string(f.Visibility.IdentityID))
	}
	if f.ActivityActor != "" { // ?mine=activity: at least one comment/artifact/event by this exact actor name
		conds = append(conds, taskActivityExpr)
		args = append(args, f.ActivityActor, f.ActivityActor, f.ActivityActor)
	}

	return strings.Join(conds, " AND "), args
}
