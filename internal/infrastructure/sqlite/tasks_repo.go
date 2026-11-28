package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/mrhollen/ravn/internal/application"
	"github.com/mrhollen/ravn/internal/domain"
)

// taskRepo implements application.TaskRepository over SQLite: the plain CRUD
// half (Create/Get/List/Update, slice 2B) plus the atomic lease CAS trio
// (Claim/Release/Heartbeat, slice 2C — ARCHITECTURE §4–5, ADR 2026-09-26).
type taskRepo struct {
	q querier
}

func newTaskRepo(q querier) *taskRepo { return &taskRepo{q: q} }

var _ application.TaskRepository = (*taskRepo)(nil)

// taskColumns is the single source of truth for SELECT column order — it must
// stay aligned with scanTask's Scan targets (ARCHITECTURE §4 DDL, in table
// order). Nullable columns are scanned into pointer targets.
const taskColumns = `id, project_id, status, title, description, priority, due_at, notes,
	assignee_type, assignee_name, claimed_by_type, claimed_by_name, claimed_at,
	claim_expires_at, claim_ttl_sec, version, archived, created_at, updated_at, completed_at, created_by`

// lastActivityExpr derives domain.Task.LastActivity on read: the MAX of the
// task row's own updated_at and the latest child-row timestamp for this task
// (comment, artifact, acceptance-criterion completion). Each child-table lookup
// is COALESCEd to the empty string so SQLite's multi-argument MAX never sees a
// NULL (it would return NULL if any argument were NULL); task.updated_at is
// NOT NULL, so the result is never NULL. formatTS's fixed-width zero-padded
// UTC form makes lexicographic text max == chronological max. Child-row
// mutations never touch the parent row (no updated_at or version bump — ADR),
// so this read-time derivation is the sole source of LastActivity.
const lastActivityExpr = `MAX(task.updated_at,
	COALESCE((SELECT MAX(c.created_at) FROM comment c WHERE c.task_id = task.id), ''),
	COALESCE((SELECT MAX(a.created_at) FROM artifact a WHERE a.task_id = task.id), ''),
	COALESCE((SELECT MAX(ac.completed_at) FROM acceptance_criterion ac WHERE ac.task_id = task.id), ''))`

// taskSelect is the full-row SELECT list feeding scanTask: taskColumns plus the
// derived last_activity column appended as the trailing target. Used by every
// statement returning complete task rows — Get, List, and Claim's RETURNING.
// Summary/aggregation queries (OpenTitles, BlockersOf, OpenTaskCounts, …) never
// use it; they select their own light column lists and must not gain the extra
// column.
const taskSelect = taskColumns + ", " + lastActivityExpr + ` AS last_activity`

// Create stores a new task row exactly as given (IDs and timestamps are
// minted/stamped by the use case; fresh rows carry Version = 1 per the ADR).
// The write is idempotent by unique ID: re-inserting an existing ID leaves
// the stored row untouched and returns nil, so agent retries cannot corrupt
// state. Constraint failures (unknown project/status, out-of-range priority)
// surface as wrapped domain.ErrInvalid — the input was invalid, not the store.
func (r *taskRepo) Create(ctx context.Context, t domain.Task) error {
	la := claimLeaseArgs(t.Claim) // the five lease columns, rendered all-or-nothing
	res, err := r.q.ExecContext(ctx,
		`INSERT INTO task (`+taskColumns+`) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?) `+
			`ON CONFLICT(id) DO NOTHING`,
		string(t.ID), string(t.ProjectID), string(t.Status), t.Title, t.Description, int(t.Priority),
		tsOrNil(t.DueAt), t.Notes,
		actorTypeOrNil(t.Assignee), actorNameOrNil(t.Assignee),
		la[0], la[1], la[2], la[3], la[4],
		t.Version, boolToInt(t.Archived),
		formatTS(t.CreatedAt), formatTS(t.UpdatedAt), tsOrNil(t.CompletedAt), idOrNil(t.CreatedBy))
	if err != nil {
		if isConstraintViolation(err) {
			return fmt.Errorf("%w: task %s violates a schema constraint", domain.ErrInvalid, t.ID)
		}
		return fmt.Errorf("insert task %s: %w", t.ID, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("rows affected after insert task %s: %w", t.ID, err)
	}
	if n == 0 {
		return nil // idempotent: the unique ID already exists; stored row untouched
	}
	return nil
}

// Get returns the task with id or domain.ErrNotFound.
func (r *taskRepo) Get(ctx context.Context, id domain.ID) (domain.Task, error) {
	row := r.q.QueryRowContext(ctx, `SELECT `+taskSelect+` FROM task WHERE id = ?`, string(id))
	t, err := scanTask(row)
	if errors.Is(err, sql.ErrNoRows) {
		return domain.Task{}, domain.ErrNotFound
	}
	return t, err
}

// BlockersOf returns the open blockers of taskID — the targets of its outgoing
// blocked-by edges whose target is NOT done and NOT archived, in edge-creation
// order (created_at ASC, id ASC tie-break). Only DIRECT blockers count; there
// is no transitive closure in MVP. The predicate is the exact twin of
// taskListWhere's UnblockedOnly guard, so GetDetail's Blocked flag flips at
// exactly the moments List(UnblockedOnly) includes/excludes the task. Rows are
// light summaries: id/title/status only — the rest of domain.Task stays zero.
func (r *taskRepo) BlockersOf(ctx context.Context, taskID domain.ID) ([]domain.Task, error) {
	rows, err := r.q.QueryContext(ctx,
		`SELECT b.id, b.title, b.status FROM relation r `+
			`JOIN task b ON b.id = r.other_task_id `+
			`WHERE r.task_id = ? AND r.kind = 'blocked-by' AND b.status <> 'done' AND b.archived = 0 `+
			`ORDER BY r.created_at ASC, b.id ASC`, string(taskID))
	if err != nil {
		return nil, fmt.Errorf("list blockers for task %s: %w", taskID, err)
	}
	defer rows.Close()

	out := make([]domain.Task, 0)
	for rows.Next() {
		var (
			t      domain.Task
			status string
		)
		if err := rows.Scan(&t.ID, &t.Title, &status); err != nil {
			return nil, fmt.Errorf("scan blocker row for task %s: %w", taskID, err)
		}
		t.Status = domain.Status(status)
		out = append(out, t)
	}
	return out, rows.Err()
}

// OpenBlockersByTasks returns open blockers for the given taskIDs in edge creation order.
func (r *taskRepo) OpenBlockersByTasks(ctx context.Context, taskIDs []domain.ID) (map[domain.ID][]domain.Task, error) {
	out := make(map[domain.ID][]domain.Task, len(taskIDs))
	if len(taskIDs) == 0 {
		return out, nil
	}
	placeholders := make([]string, len(taskIDs))
	args := make([]any, len(taskIDs))
	for i, id := range taskIDs {
		placeholders[i] = "?"
		args[i] = string(id)
	}
	rows, err := r.q.QueryContext(ctx,
		`SELECT r.task_id, b.id, b.title, b.status FROM relation r `+
			`JOIN task b ON b.id = r.other_task_id `+
			`WHERE r.task_id IN (`+strings.Join(placeholders, ", ")+`) AND r.kind = 'blocked-by' AND b.status <> 'done' AND b.archived = 0 `+
			`ORDER BY r.created_at ASC, b.id ASC`, args...)
	if err != nil {
		return nil, fmt.Errorf("list open blockers for %d tasks: %w", len(taskIDs), err)
	}
	defer rows.Close()

	for rows.Next() {
		var (
			taskID string
			t      domain.Task
			status string
		)
		if err := rows.Scan(&taskID, &t.ID, &t.Title, &status); err != nil {
			return nil, fmt.Errorf("scan blocker row: %w", err)
		}
		t.Status = domain.Status(status)
		tid := domain.ID(taskID)
		out[tid] = append(out[tid], t)
	}
	return out, rows.Err()
}

// Update performs the optimistic version-guarded write (ADR): it applies only
// when the stored row's Version equals t.Version, stores t's fields with
// Version = t.Version + 1, and returns the fresh row. Zero affected rows means
// either an unknown ID (domain.ErrNotFound) or a stale writer
// (*domain.ConflictError carrying the freshly read current row).
func (r *taskRepo) Update(ctx context.Context, t domain.Task) (domain.Task, error) {
	la := claimLeaseArgs(t.Claim) // the five lease columns, rendered all-or-nothing
	res, err := r.q.ExecContext(ctx,
		`UPDATE task SET project_id = ?, status = ?, title = ?, description = ?, priority = ?, due_at = ?,
		 notes = ?, assignee_type = ?, assignee_name = ?, claimed_by_type = ?, claimed_by_name = ?,
		 claimed_at = ?, claim_expires_at = ?, claim_ttl_sec = ?, version = ?, archived = ?,
		 updated_at = ?, completed_at = ?
		 WHERE id = ? AND version = ?`,
		string(t.ProjectID), string(t.Status), t.Title, t.Description, int(t.Priority), tsOrNil(t.DueAt),
		t.Notes,
		actorTypeOrNil(t.Assignee), actorNameOrNil(t.Assignee),
		la[0], la[1], la[2], la[3], la[4],
		t.Version+1, boolToInt(t.Archived), formatTS(t.UpdatedAt), tsOrNil(t.CompletedAt),
		string(t.ID), t.Version)
	if err != nil {
		return domain.Task{}, fmt.Errorf("update task %s: %w", t.ID, err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return domain.Task{}, fmt.Errorf("rows affected after update task %s: %w", t.ID, err)
	}
	if n == 0 {
		current, gerr := r.Get(ctx, t.ID)
		if gerr != nil {
			return domain.Task{}, gerr // ErrNotFound when the row is gone entirely
		}
		return domain.Task{}, domain.NewConflictError(current)
	}
	fresh, err := r.Get(ctx, t.ID) // read back the stored result of the guarded write
	if err != nil {
		return domain.Task{}, fmt.Errorf("re-read task %s after update: %w", t.ID, err)
	}
	return fresh, nil
}

// scanTask maps one row (in taskSelect order — taskColumns plus the trailing
// derived last_activity column) to a domain.Task. NULL in the nullable columns
// round-trips to the domain's zero/nil representation. LastActivity has no
// stored column: every full-row SELECT (taskSelect, see lastActivityExpr)
// derives it at read time as MAX(updated_at, latest child-row timestamp across
// comment / artifact / acceptance_criterion), so a child-row mutation shows up
// on the next read without ever bumping the parent's updated_at or version.
func scanTask(s scanner) (domain.Task, error) {
	var (
		t              domain.Task
		projectID      string
		status         string
		priority       int
		dueAt          *string
		notes          string
		assigneeType   *string
		assigneeName   *string
		claimedByType  *string
		claimedByName  *string
		claimedAt      *string
		claimExpiresAt *string
		claimTTL       *int
		version        int
		archived       int
		createdAt      string
		updatedAt      string
		completedAt    *string
		createdBy      *string // NULL for every legacy row → unattributed (epic T4), never an error
		lastActivity   *string // derived (taskSelect), never NULL in practice — see lastActivityExpr
	)
	err := s.Scan(
		&t.ID, &projectID, &status, &t.Title, &t.Description, &priority, &dueAt, &notes,
		&assigneeType, &assigneeName, &claimedByType, &claimedByName, &claimedAt,
		&claimExpiresAt, &claimTTL, &version, &archived, &createdAt, &updatedAt, &completedAt, &createdBy,
		&lastActivity)
	if err != nil {
		return domain.Task{}, err
	}

	t.ProjectID = domain.ID(projectID)
	t.Status = domain.Status(status)
	t.Priority = domain.Priority(priority)
	t.Notes = notes
	t.Version = version
	t.Archived = archived != 0

	if dueAt != nil {
		ts, err := parseTS(*dueAt)
		if err != nil {
			return domain.Task{}, fmt.Errorf("task %s due_at %q: %w", t.ID, *dueAt, err)
		}
		t.DueAt = &ts
	}
	t.Assignee = actorOrNil(assigneeType, assigneeName)

	// Lease columns → one all-or-nothing Claim. A well-formed row has either
	// all five pieces or none; a corrupt partial row (any piece NULL, or a
	// non-positive TTL) degrades to "unclaimed" via ClaimFromStored instead of
	// smuggling a half-lease into the domain — reads stay lenient, the domain
	// stays consistent.
	if claimedByType != nil && claimedByName != nil {
		holder := domain.Actor{Type: domain.ActorType(*claimedByType), Name: *claimedByName}
		var at, exp *time.Time
		if claimedAt != nil {
			ts, err := parseTS(*claimedAt)
			if err != nil {
				return domain.Task{}, fmt.Errorf("task %s claimed_at %q: %w", t.ID, *claimedAt, err)
			}
			at = &ts
		}
		if claimExpiresAt != nil {
			ts, err := parseTS(*claimExpiresAt)
			if err != nil {
				return domain.Task{}, fmt.Errorf("task %s claim_expires_at %q: %w", t.ID, *claimExpiresAt, err)
			}
			exp = &ts
		}
		t.Claim = domain.ClaimFromStored(&holder, at, exp, claimTTL)
	}

	created, err := parseTS(createdAt)
	if err != nil {
		return domain.Task{}, fmt.Errorf("task %s created_at %q: %w", t.ID, createdAt, err)
	}
	updated, err := parseTS(updatedAt)
	if err != nil {
		return domain.Task{}, fmt.Errorf("task %s updated_at %q: %w", t.ID, updatedAt, err)
	}
	t.CreatedAt = created
	t.UpdatedAt = updated
	if completedAt != nil {
		ts, err := parseTS(*completedAt)
		if err != nil {
			return domain.Task{}, fmt.Errorf("task %s completed_at %q: %w", t.ID, *completedAt, err)
		}
		t.CompletedAt = &ts
	}
	if createdBy != nil && *createdBy != "" { // NULL = legacy unattributed; a stray '' likewise stays unattributed
		cb := domain.ID(*createdBy)
		t.CreatedBy = &cb
	}
	// LastActivity is derived on read by taskSelect (see lastActivityExpr): the
	// SQL never yields NULL, but the pointer + fallback keeps a corrupt row from
	// zeroing the field — it degrades to the previous "just UpdatedAt" semantics.
	lastAct := updated
	if lastActivity != nil {
		ts, err := parseTS(*lastActivity)
		if err != nil {
			return domain.Task{}, fmt.Errorf("task %s last_activity %q: %w", t.ID, *lastActivity, err)
		}
		lastAct = ts
	}
	t.LastActivity = lastAct
	return t, nil
}
