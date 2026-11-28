package mcp

import (
	"strings"

	mcpgo "github.com/mark3labs/mcp-go/mcp"
	mcpsrv "github.com/mark3labs/mcp-go/server"
	"github.com/mrhollen/ravn/internal/domain"
	"github.com/mrhollen/ravn/internal/infrastructure/apiclient"
)

func registerListTasks(s *mcpsrv.MCPServer, c Client) {
	registerTool(s, c, toolDef{
		name: "list_tasks",
		options: []mcpgo.ToolOption{
			mcpgo.WithDescription("The \"what should I work on?\" call: task summary rows in canonical order (priority DESC → due ASC with undated last → created ASC) inside the pagination envelope {\"tasks\":[...],\"total\":N,\"limit\":N,\"offset\":N}. Every argument is an OPTIONAL filter — combine them to narrow (e.g. project_id + unblocked, or search). Rows are summaries only: pick one and call get_task for its full resume context."),
			mcpgo.WithString("project_id",
				mcpgo.Description("Restrict to one project (ULID from list_projects).")),
			mcpgo.WithString("status", mcpgo.Enum("todo", "doing", "done"),
				mcpgo.Description("Exact status match.")),
			mcpgo.WithString("assignee_name",
				mcpgo.Description("Durable assignee NAME to filter by (not the ephemeral claim holder).")),
			mcpgo.WithString("assignee_type", mcpgo.Enum("human", "agent"),
				mcpgo.Description("Filter by durable assignee type: \"human\" or \"agent\".")),
			mcpgo.WithBoolean("archived",
				mcpgo.Description("true = list archived tasks; default false lists open (non-archived) tasks only.")),
			mcpgo.WithBoolean("unblocked",
				mcpgo.Description("true = keep only tasks with no open blocker — the ready-to-work set.")),
			mcpgo.WithString("parent_id",
				mcpgo.Description("Children of one task: only tasks filed under this parent (ULID) match.")),
			mcpgo.WithBoolean("claimed",
				mcpgo.Description("Tri-state on the EPHEMERAL claim lease: true = a lease row is present (live or stale), false = unclaimed, omitted = any.")),
			mcpgo.WithString("claimed_by",
				mcpgo.Description("Exact match on the EPHEMERAL claim-holder name (not the durable assignee).")),
			mcpgo.WithBoolean("expired_claim",
				mcpgo.Description("Tri-state lease lapse: true = stale lease (expiry in the past — anyone may claim), false = unclaimed or still active, omitted = any.")),
			mcpgo.WithString("search",
				mcpgo.Description("Case-insensitive substring over title+description+notes.")),
			mcpgo.WithInteger("priority", mcpgo.Min(0), mcpgo.Max(5),
				mcpgo.Description("Exact priority match (0–5).")),
			mcpgo.WithString("due_before",
				mcpgo.Description("RFC3339; due_at strictly before this (undated tasks never match).")),
			mcpgo.WithString("due_after",
				mcpgo.Description("RFC3339; due_at at or after this (inclusive).")),
			mcpgo.WithString("created_after",
				mcpgo.Description("RFC3339; only tasks created at/after this time (inclusive).")),
			mcpgo.WithString("created_before",
				mcpgo.Description("RFC3339; only tasks created strictly before this time.")),
			mcpgo.WithString("completed_since",
				mcpgo.Description("RFC3339; only tasks completed at/after this time.")),
			mcpgo.WithString("completed_before",
				mcpgo.Description("RFC3339; only tasks completed strictly before this time (complements completed_since).")),
			mcpgo.WithInteger("limit", mcpgo.Min(1), mcpgo.Max(100),
				mcpgo.Description("Page size: positive integer; server default 20 when omitted, max 100 (values above are clamped, not rejected).")),
			mcpgo.WithInteger("offset", mcpgo.Min(0),
				mcpgo.Description("Pagination offset: non-negative integer (default 0).")),
		},
		invoke: func(h *toolHandler) (*mcpgo.CallToolResult, error) {
			args := h.req.GetArguments()
			var f apiclient.TaskFilter
			if pid, res := h.optionalULID("project_id"); res != nil {
				return res, nil
			} else {
				f.ProjectID = pid
			}
			f.Status = strings.TrimSpace(h.req.GetString("status", ""))
			f.AssigneeName = strings.TrimSpace(h.req.GetString("assignee_name", ""))
			f.AssigneeType = strings.TrimSpace(h.req.GetString("assignee_type", ""))
			f.Archived = h.req.GetBool("archived", false)
			f.Unblocked = h.req.GetBool("unblocked", false)
			if pid, res := h.optionalULID("parent_id"); res != nil {
				return res, nil
			} else {
				f.ParentID = pid
			}
			f.ClaimedBy = strings.TrimSpace(h.req.GetString("claimed_by", ""))
			// Tri-state booleans need PRESENCE detection (false is a real
			// constraint, unlike the GetBool default), so they read args directly.
			if v, ok := args["claimed"]; ok {
				b, isBool := v.(bool)
				if !isBool {
					return invalidInput("list_tasks", "claimed"), nil
				}
				f.Claimed = &b
			}
			if v, ok := args["expired_claim"]; ok {
				b, isBool := v.(bool)
				if !isBool {
					return invalidInput("list_tasks", "expired_claim"), nil
				}
				f.ExpiredClaim = &b
			}
			f.Search = strings.TrimSpace(h.req.GetString("search", ""))
			if v, ok := args["priority"]; ok {
				p := toInt(v)
				f.Priority = &p
			}
			f.DueBefore = strings.TrimSpace(h.req.GetString("due_before", ""))
			f.DueAfter = strings.TrimSpace(h.req.GetString("due_after", ""))
			f.CreatedAfter = strings.TrimSpace(h.req.GetString("created_after", ""))
			f.CreatedBefore = strings.TrimSpace(h.req.GetString("created_before", ""))
			f.CompletedAfter = strings.TrimSpace(h.req.GetString("completed_since", ""))
			f.CompletedBefore = strings.TrimSpace(h.req.GetString("completed_before", ""))
			f.Limit = h.req.GetInt("limit", 0)
			f.Offset = h.req.GetInt("offset", 0)
			list, err := h.c.ListTasks(h.ctx, f)
			if err != nil {
				return fail(h.c, err), nil
			}
			return textResult(list)
		},
	})
}

func registerGetTask(s *mcpsrv.MCPServer, c Client) {
	registerTool(s, c, toolDef{
		name: "get_task",
		options: []mcpgo.ToolOption{
			mcpgo.WithDescription("Get one task's full resume payload in a single call: every field (including the current version — use it for update_task), notes, acceptance criteria, tail of recent comments, blockers and relations, artifacts, and recent events. Optional tails: comment_limit (default 10, max 50) and event_limit (default 20, max 100); larger values are clamped server-side. Unknown id → isError not-found naming the id; re-check ids with list_projects/list_tasks."),
			mcpgo.WithString("id", mcpgo.Required(),
				mcpgo.Description("Task ULID, e.g. 01J3ZK8WQ9X7M2P4R6S8T0U2V4.")),
			mcpgo.WithInteger("comment_limit", mcpgo.Min(0), mcpgo.Max(50),
				mcpgo.Description("How many recent comments to include (default 10, max 50; omitted = default).")),
			mcpgo.WithInteger("event_limit", mcpgo.Min(0), mcpgo.Max(100),
				mcpgo.Description("How many recent events to include (default 20, max 100; omitted = default).")),
		},
		invoke: func(h *toolHandler) (*mcpgo.CallToolResult, error) {
			id, res := h.toolID("id")
			if res != nil {
				return res, nil
			}
			detail, err := h.c.GetTask(h.ctx, id, h.req.GetInt("comment_limit", 0), h.req.GetInt("event_limit", 0))
			if err != nil {
				return fail(h.c, err), nil
			}
			return textResult(detail)
		},
	})
}

// registerGetTaskBrief → GET /tasks/{id}, reduced to a compact TaskBrief. It
// reuses the EXISTING apiclient GetTask (no new REST endpoint is added): we fetch
// a generous recent tail (50 = the server maximum) so the two most-recent handoff
// comments are within reach, then strip the payload down to the resume blob + that
// thread. Read-only like get_task; the optional actor is accepted for interface
// parity with the other tools, but GET /tasks/{id} does not attribute it.
// registerGetTaskBrief deliberately takes NO actor policy: a brief is a pure
// read — no actor rides the wire on GETs and nothing is attributed — so strict
// mode imposes no extra requirement here. (The schema still advertises the
// shared `actor` property for uniformity with other tools; it is ignored, as
// before T6.)
func registerGetTaskBrief(s *mcpsrv.MCPServer, c Client) {
	registerTool(s, c, toolDef{
		name: "get_task_brief",
		options: []mcpgo.ToolOption{
			mcpgo.WithDescription(
				"A COMPACT, token-optimized handoff/resume brief for one task — the lightweight alternative to get_task when you only need to pick up where a previous agent stopped. Returns exactly: title; description (trimmed); the durable notes blob VERBATIM (this is the resume context); and the LAST 2 comments whose kind is \"handoff\" (fewer if fewer exist). Everything else — events, artifacts, acceptance criteria, blockers, relations, and the full comment list — is omitted to stay small. Unknown id → isError not-found naming the id; re-check ids with list_projects/list_tasks." + actorHint),
			mcpgo.WithString("id", mcpgo.Required(),
				mcpgo.Description("Task ULID whose compact brief to fetch.")),
			actorProp(),
		},
		invoke: func(h *toolHandler) (*mcpgo.CallToolResult, error) {
			id := strings.TrimSpace(h.req.GetString("id", ""))
			if id == "" {
				return invalidInput("get_task_brief", "id"), nil
			}
			// Fetch a generous recent tail (50 = server max) so the two most-recent
			// handoff comments are within reach; events are unused and left default.
			detail, err := h.c.GetTask(h.ctx, id, 50, 0)
			if err != nil {
				return fail(h.c, err), nil
			}
			return textResult(buildBrief(detail))
		},
	})
}

func registerCreateTask(s *mcpsrv.MCPServer, c Client, pol actorPolicy) {
	registerTool(s, c, toolDef{
		name: "create_task",
		options: []mcpgo.ToolOption{
			mcpgo.WithDescription(
				"Create a task in a project, optionally with priority (0–5), RFC3339 due date, durable assignee, an optional parent_id that files it as a subtask in the SAME transaction, an optional blocked_by array that creates the task ALREADY blocked by each named task (same transaction), and initial acceptance criteria (an array of strings that become seq 1..n in one transaction with the task). Returns {\"task\": fresh summary row at version 1, \"possible_duplicates\": [...]}. possible_duplicates is ADVISORY only — never an error; if it lists a near-duplicate, do NOT create another task; work on or relate to the existing one instead. Unknown project_id, parent_id or blocked_by ids → invalid-input error verbatim (nothing is created)." + actorHint),
			mcpgo.WithString("title", mcpgo.Required(),
				mcpgo.Description("Task title (required, non-empty).")),
			mcpgo.WithString("description",
				mcpgo.Description("Optional markdown description.")),
			mcpgo.WithString("project_id", mcpgo.Required(),
				mcpgo.Description("Project ULID the task belongs to (from list_projects; must exist).")),
			mcpgo.WithInteger("priority", mcpgo.Min(0), mcpgo.Max(5),
				mcpgo.Description("Priority 0–5 (default 0 when omitted).")),
			mcpgo.WithString("due_at",
				mcpgo.Description("RFC3339 due date, e.g. 2026-10-01T00:00:00Z.")),
			assigneeProp(),
			mcpgo.WithArray("acceptance_criteria", mcpgo.WithStringItems(),
				mcpgo.Description("Initial acceptance criteria as an array of strings; they become seq 1..n.")),
			mcpgo.WithString("parent_id",
				mcpgo.Description("Optional: file this task as a child of an existing task in the same call (ULID; must exist and live in the same project).")),
			mcpgo.WithArray("blocked_by", mcpgo.WithStringItems(),
				mcpgo.Description("Optional: array of task ULIDs — the new task is created ALREADY blocked by each one, in the same transaction as the task insert (repeats dedupe; every id must exist and live in the same project, else invalid-input error and nothing is written).")),
			actorProp(),
		},
		policy: &pol,
		invoke: func(h *toolHandler) (*mcpgo.CallToolResult, error) {
			title := strings.TrimSpace(h.req.GetString("title", ""))
			if title == "" {
				return invalidInput("create_task", "title"), nil
			}
			projectID, res := h.toolID("project_id")
			if res != nil {
				return res, nil
			}
			args := h.req.GetArguments()
			actor, actorErr := h.resolveActor()
			if actorErr != nil {
				return actorErr, nil
			}
			body := apiclient.CreateTaskRequest{
				Actor:       actor,
				Title:       title,
				Description: strings.TrimSpace(h.req.GetString("description", "")),
				ProjectID:   projectID,
			}
			if v, ok := args["priority"]; ok {
				p := toInt(v)
				body.Priority = p
			}
			if d := strings.TrimSpace(h.req.GetString("due_at", "")); d != "" {
				body.DueAt = &d
			}
			body.Assignee = optionalActor(args, "assignee")
			if v, ok := args["acceptance_criteria"]; ok {
				if items, ok := v.([]any); ok {
					for _, it := range items {
						if s, ok := it.(string); ok && strings.TrimSpace(s) != "" {
							body.AcceptanceCriteria = append(body.AcceptanceCriteria, s)
						}
					}
				}
			}
			if pid, res := h.optionalULID("parent_id"); res != nil {
				return res, nil
			} else {
				body.ParentID = pid // empty = no parent edge
			}
			if v, ok := args["blocked_by"]; ok {
				if items, ok := v.([]any); ok {
					// Each entry is format-checked locally so malformed ids never
					// reach storage — same rejection text the server would produce.
					for _, it := range items {
						if s, ok := it.(string); ok {
							id, err := domain.ParseID(strings.TrimSpace(s))
							if err != nil {
								return invalidInputDetail("create_task", err), nil
							}
							body.BlockedBy = append(body.BlockedBy, string(id))
						}
					}
				}
			}
			resp, err := h.c.CreateTask(h.ctx, body)
			if err != nil {
				return fail(h.c, err), nil
			}
			return textResult(resp)
		},
	})
}

func registerUpdateTask(s *mcpsrv.MCPServer, c Client, pol actorPolicy) {
	registerTool(s, c, toolDef{
		name: "update_task",
		options: []mcpgo.ToolOption{
			mcpgo.WithDescription(
				"Version-guarded partial update of one task: any of title, description, status (todo|doing|done, validated against allowed transitions), priority (0–5), due_at (RFC3339), clear_due (boolean), assignee, clear_assignee (boolean), archived — omitted fields are unchanged. version is REQUIRED and must be the stored version you last read (fresh tasks are version 1; every mutating result echoes the new version). A STALE version returns isError with the 409 body VERBATIM — it carries current_version plus a fresh \"current\" row, so retry your update with that version WITHOUT re-reading. Returns the fresh summary row (version bumped)." + actorHint),
			mcpgo.WithString("id", mcpgo.Required(),
				mcpgo.Description("Task ULID to update.")),
			mcpgo.WithInteger("version", mcpgo.Required(), mcpgo.Min(1),
				mcpgo.Description("The stored version you last read (optimistic-concurrency guard; 1 on a fresh task). Stale → 409 body verbatim with the fresh row to rebase on.")),
			mcpgo.WithString("title",
				mcpgo.Description("New title.")),
			mcpgo.WithString("description",
				mcpgo.Description("New markdown description.")),
			mcpgo.WithString("status", mcpgo.Enum("todo", "doing", "done"),
				mcpgo.Description("New status (validated against the transition map; an illegal move → invalid-input error).")),
			mcpgo.WithInteger("priority", mcpgo.Min(0), mcpgo.Max(5),
				mcpgo.Description("New priority 0–5.")),
			mcpgo.WithString("due_at",
				mcpgo.Description("RFC3339 due date to set. An empty string is a no-op that keeps the current deadline — use clear_due to remove it.")),
			mcpgo.WithBoolean("clear_due",
				mcpgo.Description("true = clear the task's deadline (due_at becomes null). Takes precedence over due_at if both are given in the same call.")),
			assigneeProp(),
			mcpgo.WithBoolean("clear_assignee",
				mcpgo.Description("true = remove durable assignee (task becomes unassigned). Takes precedence over assignee if both are given in the same call.")),
			mcpgo.WithAny("archived",
				mcpgo.Description("Archive (true) or unarchive (false) the task.")),
			mcpgo.WithBoolean("override_blockers",
				mcpgo.Description("true = bypass unresolved blocker check when transitioning to done.")),
			actorProp(),
		},
		policy: &pol,
		invoke: func(h *toolHandler) (*mcpgo.CallToolResult, error) {
			id, res := h.toolID("id")
			if res != nil {
				return res, nil
			}
			version := h.req.GetInt("version", 0)
			if version <= 0 {
				return mcpgo.NewToolResultError(`{"error":"invalid_input","message":"update_task: \"version\" is required — read the current version with get_task first"}`), nil
			}
			args := h.req.GetArguments()
			actor, actorErr := h.resolveActor()
			if actorErr != nil {
				return actorErr, nil
			}
			body := apiclient.UpdateTaskRequest{
				Actor:   actor,
				Version: version,
			}
			if v := strings.TrimSpace(h.req.GetString("title", "")); v != "" {
				s := v
				body.Title = &s
			}
			if _, ok := args["description"]; ok {
				s := strings.TrimSpace(h.req.GetString("description", ""))
				body.Description = &s
			}
			if v := strings.TrimSpace(h.req.GetString("status", "")); v != "" {
				s := v
				body.Status = &s
			}
			if v, ok := args["priority"]; ok {
				p := toInt(v)
				body.Priority = &p
			}
			if v := strings.TrimSpace(h.req.GetString("due_at", "")); v != "" {
				s := v
				body.DueAt = &s
			}
			body.ClearDue = h.req.GetBool("clear_due", false)
			body.Assignee = optionalActor(args, "assignee")
			body.ClearAssignee = h.req.GetBool("clear_assignee", false)
			if v, ok := args["archived"]; ok {
				b, ok := toBool(v)
				if !ok {
					return mcpgo.NewToolResultError(`{"error":"invalid_input","message":"update_task: \"archived\" must be a boolean"}`), nil
				}
				body.Archived = &b
			}
			body.OverrideBlockers = h.req.GetBool("override_blockers", false)
			row, err := h.c.UpdateTask(h.ctx, id, body)
			if err != nil {
				return fail(h.c, err), nil
			}
			return textResult(row)
		},
	})
}
