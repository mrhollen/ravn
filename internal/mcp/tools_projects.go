package mcp

import (
	"strings"

	mcpgo "github.com/mark3labs/mcp-go/mcp"
	mcpsrv "github.com/mark3labs/mcp-go/server"
	"github.com/mrhollen/ravn/internal/infrastructure/apiclient"
)

// --- the 14 tools -----------------------------------------------------------------------

func registerListProjects(s *mcpsrv.MCPServer, c Client) {
	registerTool(s, c, toolDef{
		name: "list_projects",
		options: []mcpgo.ToolOption{
			mcpgo.WithDescription("List all projects, newest first, each with id, name, description and per-status open task counts (todo/doing/done; zero when empty). Returns compact JSON: {\"projects\":[...],\"total\":N}. Use this to find a project_id before listing or creating tasks."),
		},
		invoke: func(h *toolHandler) (*mcpgo.CallToolResult, error) {
			list, err := h.c.ListProjects(h.ctx)
			if err != nil {
				return fail(h.c, err), nil
			}
			return textResult(list)
		},
	})
}

func registerCreateProject(s *mcpsrv.MCPServer, c Client, pol actorPolicy) {
	registerTool(s, c, toolDef{
		name: "create_project",
		options: []mcpgo.ToolOption{
			mcpgo.WithDescription(
				"Create a new project. Returns the fresh project row as compact JSON (id, name, description, timestamps). Name is required; an empty name or other bad input surfaces as an invalid-input error verbatim." + actorHint),
			mcpgo.WithString("name", mcpgo.Required(),
				mcpgo.Description("Project name (required, non-empty).")),
			mcpgo.WithString("description",
				mcpgo.Description("Optional markdown description of the project's scope.")),
			actorProp(),
		},
		policy: &pol,
		invoke: func(h *toolHandler) (*mcpgo.CallToolResult, error) {
			name := strings.TrimSpace(h.req.GetString("name", ""))
			if name == "" {
				return invalidInput("create_project", "name"), nil
			}
			actor, actorErr := h.resolveActor()
			if actorErr != nil {
				return actorErr, nil
			}
			row, err := h.c.CreateProject(h.ctx, apiclient.CreateProjectRequest{
				Actor:       actor,
				Name:        name,
				Description: strings.TrimSpace(h.req.GetString("description", "")),
			})
			if err != nil {
				return fail(h.c, err), nil
			}
			return textResult(row)
		},
	})
}

// registerGetProject → GET /projects/{id}: the single project row (id, name,
// description, archived, timestamps). Read-only like list_projects/get_task —
// no actor argument, there is no body or event to attribute. Unknown id → the
// 404 body verbatim.
func registerGetProject(s *mcpsrv.MCPServer, c Client) {
	registerTool(s, c, toolDef{
		name: "get_project",
		options: []mcpgo.ToolOption{
			mcpgo.WithDescription(
				"Fetch one project by its ULID. Returns the single project row as compact JSON (id, name, description, archived flag, timestamps; per-status open task counts come from list_projects). Unknown id → isError with the 404 body verbatim."),
			mcpgo.WithString("id", mcpgo.Required(),
				mcpgo.Description("Project ULID to fetch (from list_projects).")),
		},
		invoke: func(h *toolHandler) (*mcpgo.CallToolResult, error) {
			id, res := h.toolID("id")
			if res != nil {
				return res, nil
			}
			row, err := h.c.GetProject(h.ctx, id)
			if err != nil {
				return fail(h.c, err), nil
			}
			return textResult(row)
		},
	})
}

// registerUpdateProject → PUT /projects/{id}: partial rename and/or description
// replace with the REST pointer semantics — omitted fields are unchanged, at
// least one must be set (the use case 400s an empty update). name must be
// non-empty after trimming (mirrored locally to save a round-trip); description
// may be an empty string to clear it. Returns the updated project row.
func registerUpdateProject(s *mcpsrv.MCPServer, c Client, pol actorPolicy) {
	registerTool(s, c, toolDef{
		name: "update_project",
		options: []mcpgo.ToolOption{
			mcpgo.WithDescription(
				"Partially update an existing project: set any of name (rename) or description (full markdown replace; an empty string clears it). Omitted fields are unchanged. At least one field is required — a call with neither fails as invalid_input, exactly like the API's 400 for an empty update. Returns the updated project row as compact JSON." + actorHint),
			mcpgo.WithString("id", mcpgo.Required(),
				mcpgo.Description("Project ULID to update.")),
			mcpgo.WithString("name",
				mcpgo.Description("New project name (rename; must be non-empty after trimming, else an invalid-input error). Omit to keep the current name.")),
			mcpgo.WithString("description",
				mcpgo.Description("New markdown description (full replace; an empty string clears it). Omit to keep the current description.")),
			actorProp(),
		},
		policy: &pol,
		invoke: func(h *toolHandler) (*mcpgo.CallToolResult, error) {
			id, res := h.toolID("id")
			if res != nil {
				return res, nil
			}
			args := h.req.GetArguments()
			actor, actorErr := h.resolveActor()
			if actorErr != nil {
				return actorErr, nil
			}
			body := apiclient.UpdateProjectRequest{Actor: actor}
			if v, ok := args["name"]; ok {
				s, _ := v.(string)
				s = strings.TrimSpace(s)
				if s == "" {
					return invalidInput("update_project", "name"), nil
				}
				body.Name = &s
			}
			if _, ok := args["description"]; ok {
				s := strings.TrimSpace(h.req.GetString("description", ""))
				body.Description = &s
			}
			if body.Name == nil && body.Description == nil {
				return mcpgo.NewToolResultError(`{"error":"invalid_input","message":"update_project: set at least one of \"name\" or \"description\" — there is nothing to update"}`), nil
			}
			row, err := h.c.UpdateProject(h.ctx, id, body)
			if err != nil {
				return fail(h.c, err), nil
			}
			return textResult(row)
		},
	})
}

func registerProjectReport(s *mcpsrv.MCPServer, c Client) {
	registerTool(s, c, toolDef{
		name: "project_report",
		options: []mcpgo.ToolOption{
			mcpgo.WithDescription(
				"The single-call project health digest — use this instead of combining list_tasks + get_task per task. Returns compact JSON: counts by status (todo/doing/done) and priority (0-5), active claim leases with remaining seconds, expired claims (zombies), stalled doing-tasks (no activity for MORE than the window; heartbeats never count as activity), bottleneck blockers in BOTH directions (bottlenecks = who blocks what; open_blocked_by = who is blocked by whom), recently completed tasks inside the since window, and per-assignee workload (unassigned under \"\"). Both windows default when omitted: stalled_minutes=60, since=now-24h. Unknown project → isError not-found verbatim."),
			mcpgo.WithString("project_id", mcpgo.Required(),
				mcpgo.Description("Project ULID the report covers (from list_projects; must exist).")),
			mcpgo.WithNumber("stalled_minutes", mcpgo.Min(0),
				mcpgo.Description("Idle window in minutes: a doing task with NO activity for MORE than this many minutes is stalled (default 60 when omitted or zero).")),
			mcpgo.WithString("since",
				mcpgo.Description("RFC3339 timestamp: recently_completed shows tasks finished at or after it (default now-24h when omitted, e.g. 2026-10-01T00:00:00Z).")),
		},
		invoke: func(h *toolHandler) (*mcpgo.CallToolResult, error) {
			projectID, res := h.toolID("project_id")
			if res != nil {
				return res, nil
			}
			since := strings.TrimSpace(h.req.GetString("since", "")) // empty = server default now-24h
			stalledMinutes := h.req.GetInt("stalled_minutes", 0)     // <= 0 = server default 60
			if stalledMinutes < 0 {
				return mcpgo.NewToolResultError(`{"error":"invalid_input","message":"project_report: \"stalled_minutes\" must be a non-negative integer"}`), nil
			}
			report, err := h.c.ProjectReport(h.ctx, projectID, stalledMinutes, since)
			if err != nil {
				return fail(h.c, err), nil
			}
			return textResult(report)
		},
	})
}
