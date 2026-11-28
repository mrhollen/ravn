package mcp

import (
	"context"
	"strings"

	mcpgo "github.com/mark3labs/mcp-go/mcp"
	mcpsrv "github.com/mark3labs/mcp-go/server"
	"github.com/mrhollen/ravn/internal/infrastructure/apiclient"
)

// --- the 14 tools -----------------------------------------------------------------------

func registerListProjects(s *mcpsrv.MCPServer, c Client) {
	tool := mcpgo.NewTool("list_projects",
		mcpgo.WithDescription("List all projects, newest first, each with id, name, description and per-status open task counts (todo/doing/done; zero when empty). Returns compact JSON: {\"projects\":[...],\"total\":N}. Use this to find a project_id before listing or creating tasks."),
	)
	s.AddTool(tool, func(ctx context.Context, req mcpgo.CallToolRequest) (*mcpgo.CallToolResult, error) {
		list, err := c.ListProjects(ctx)
		if err != nil {
			return fail(c, err), nil
		}
		return textResult(list)
	})
}

func registerCreateProject(s *mcpsrv.MCPServer, c Client, pol actorPolicy) {
	tool := mcpgo.NewTool("create_project",
		mcpgo.WithDescription(
			"Create a new project. Returns the fresh project row as compact JSON (id, name, description, timestamps). Name is required; an empty name or other bad input surfaces as an invalid-input error verbatim."+actorHint),
		mcpgo.WithString("name", mcpgo.Required(),
			mcpgo.Description("Project name (required, non-empty).")),
		mcpgo.WithString("description",
			mcpgo.Description("Optional markdown description of the project's scope.")),
		actorProp(),
	)
	s.AddTool(tool, func(ctx context.Context, req mcpgo.CallToolRequest) (*mcpgo.CallToolResult, error) {
		name := strings.TrimSpace(req.GetString("name", ""))
		if name == "" {
			return invalidInput("create_project", "name"), nil
		}
		actor, actorErr := pol.resolve("create_project", ctx, req.GetArguments())
		if actorErr != nil {
			return actorErr, nil
		}
		row, err := c.CreateProject(ctx, apiclient.CreateProjectRequest{
			Actor:       actor,
			Name:        name,
			Description: strings.TrimSpace(req.GetString("description", "")),
		})
		if err != nil {
			return fail(c, err), nil
		}
		return textResult(row)
	})
}

// registerGetProject → GET /projects/{id}: the single project row (id, name,
// description, archived, timestamps). Read-only like list_projects/get_task —
// no actor argument, there is no body or event to attribute. Unknown id → the
// 404 body verbatim.
func registerGetProject(s *mcpsrv.MCPServer, c Client) {
	tool := mcpgo.NewTool("get_project",
		mcpgo.WithDescription(
			"Fetch one project by its ULID. Returns the single project row as compact JSON (id, name, description, archived flag, timestamps; per-status open task counts come from list_projects). Unknown id → isError with the 404 body verbatim."),
		mcpgo.WithString("id", mcpgo.Required(),
			mcpgo.Description("Project ULID to fetch (from list_projects).")),
	)
	s.AddTool(tool, func(ctx context.Context, req mcpgo.CallToolRequest) (*mcpgo.CallToolResult, error) {
		id, res := toolID(req, "get_project", "id")
		if res != nil {
			return res, nil
		}
		row, err := c.GetProject(ctx, id)
		if err != nil {
			return fail(c, err), nil
		}
		return textResult(row)
	})
}

// registerUpdateProject → PUT /projects/{id}: partial rename and/or description
// replace with the REST pointer semantics — omitted fields are unchanged, at
// least one must be set (the use case 400s an empty update). name must be
// non-empty after trimming (mirrored locally to save a round-trip); description
// may be an empty string to clear it. Returns the updated project row.
func registerUpdateProject(s *mcpsrv.MCPServer, c Client, pol actorPolicy) {
	tool := mcpgo.NewTool("update_project",
		mcpgo.WithDescription(
			"Partially update an existing project: set any of name (rename) or description (full markdown replace; an empty string clears it). Omitted fields are unchanged. At least one field is required — a call with neither fails as invalid_input, exactly like the API's 400 for an empty update. Returns the updated project row as compact JSON."+actorHint),
		mcpgo.WithString("id", mcpgo.Required(),
			mcpgo.Description("Project ULID to update.")),
		mcpgo.WithString("name",
			mcpgo.Description("New project name (rename; must be non-empty after trimming, else an invalid-input error). Omit to keep the current name.")),
		mcpgo.WithString("description",
			mcpgo.Description("New markdown description (full replace; an empty string clears it). Omit to keep the current description.")),
		actorProp(),
	)
	s.AddTool(tool, func(ctx context.Context, req mcpgo.CallToolRequest) (*mcpgo.CallToolResult, error) {
		id, res := toolID(req, "update_project", "id")
		if res != nil {
			return res, nil
		}
		args := req.GetArguments()
		actor, actorErr := pol.resolve("update_project", ctx, args)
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
			s := strings.TrimSpace(req.GetString("description", ""))
			body.Description = &s
		}
		if body.Name == nil && body.Description == nil {
			return mcpgo.NewToolResultError(`{"error":"invalid_input","message":"update_project: set at least one of \"name\" or \"description\" — there is nothing to update"}`), nil
		}
		row, err := c.UpdateProject(ctx, id, body)
		if err != nil {
			return fail(c, err), nil
		}
		return textResult(row)
	})
}

func registerProjectReport(s *mcpsrv.MCPServer, c Client) {
	tool := mcpgo.NewTool("project_report",
		mcpgo.WithDescription(
			"The single-call project health digest — use this instead of combining list_tasks + get_task per task. Returns compact JSON: counts by status (todo/doing/done) and priority (0-5), active claim leases with remaining seconds, expired claims (zombies), stalled doing-tasks (no activity for MORE than the window; heartbeats never count as activity), bottleneck blockers in BOTH directions (bottlenecks = who blocks what; open_blocked_by = who is blocked by whom), recently completed tasks inside the since window, and per-assignee workload (unassigned under \"\"). Both windows default when omitted: stalled_minutes=60, since=now-24h. Unknown project → isError not-found verbatim."),
		mcpgo.WithString("project_id", mcpgo.Required(),
			mcpgo.Description("Project ULID the report covers (from list_projects; must exist).")),
		mcpgo.WithNumber("stalled_minutes", mcpgo.Min(0),
			mcpgo.Description("Idle window in minutes: a doing task with NO activity for MORE than this many minutes is stalled (default 60 when omitted or zero).")),
		mcpgo.WithString("since",
			mcpgo.Description("RFC3339 timestamp: recently_completed shows tasks finished at or after it (default now-24h when omitted, e.g. 2026-10-01T00:00:00Z).")),
	)
	s.AddTool(tool, func(ctx context.Context, req mcpgo.CallToolRequest) (*mcpgo.CallToolResult, error) {
		projectID, res := toolID(req, "project_report", "project_id")
		if res != nil {
			return res, nil
		}
		since := strings.TrimSpace(req.GetString("since", "")) // empty = server default now-24h
		stalledMinutes := req.GetInt("stalled_minutes", 0)     // <= 0 = server default 60
		if stalledMinutes < 0 {
			return mcpgo.NewToolResultError(`{"error":"invalid_input","message":"project_report: \"stalled_minutes\" must be a non-negative integer"}`), nil
		}
		report, err := c.ProjectReport(ctx, projectID, stalledMinutes, since)
		if err != nil {
			return fail(c, err), nil
		}
		return textResult(report)
	})
}
