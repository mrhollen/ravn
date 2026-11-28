package mcp

import (
	"strings"

	mcpgo "github.com/mark3labs/mcp-go/mcp"
	mcpsrv "github.com/mark3labs/mcp-go/server"
	"github.com/mrhollen/ravn/internal/infrastructure/apiclient"
)

func registerRelateTasks(s *mcpsrv.MCPServer, c Client, pol actorPolicy) {
	registerTool(s, c, toolDef{
		name: "relate_tasks",
		options: []mcpgo.ToolOption{
			mcpgo.WithDescription(
				"Add or REMOVE a relation edge between two tasks in the SAME project. kind: child | parent | blocked-by | duplicate-of | related; action \"add\" (default) or \"remove\". For add: returns the stored relation row — note that \"parent\" is normalized server-side to the inverse \"child\" edge, so the returned kind is always the STORED kind; re-adding an existing identical edge is an idempotent no-op (200); a second DIFFERENT parent → isError with the 409 parent-conflict body verbatim (a task has at most one parent). For remove: returns {\"removed\":true,...} (the server answers 204 No Content); a missing edge → isError not-found verbatim. Both ends must exist and may not be the same task." + actorHint),
			mcpgo.WithString("id", mcpgo.Required(),
				mcpgo.Description("Task ULID the edge is filed under.")),
			mcpgo.WithString("other_id", mcpgo.Required(),
				mcpgo.Description("The other task's ULID; must exist in the same project and differ from id.")),
			mcpgo.WithString("kind", mcpgo.Required(), mcpgo.Enum("child", "parent", "blocked-by", "duplicate-of", "related"),
				mcpgo.Description("Relation kind. \"parent\" = \"{id} is a parent of {other_id}\" (stored as the inverse child edge).")),
			mcpgo.WithString("action", mcpgo.Enum("add", "remove"),
				mcpgo.Description("\"add\" (default) or \"remove\".")),
			actorProp(),
		},
		policy: &pol,
		invoke: func(h *toolHandler) (*mcpgo.CallToolResult, error) {
			id, res := h.toolID("id")
			if res != nil {
				return res, nil
			}
			otherID, res := h.toolID("other_id")
			if res != nil {
				return res, nil
			}
			kind := strings.TrimSpace(h.req.GetString("kind", ""))
			if kind == "" {
				return invalidInput("relate_tasks", "kind"), nil
			}
			action := strings.ToLower(strings.TrimSpace(h.req.GetString("action", "add")))
			if action == "" {
				action = "add"
			}
			actor, actorErr := h.resolveActor()
			if actorErr != nil {
				return actorErr, nil
			}
			switch action {
			case "add":
				rel, err := h.c.RelateTasks(h.ctx, id, apiclient.RelationRequest{Actor: actor, OtherID: otherID, Kind: kind})
				if err != nil {
					return fail(h.c, err), nil
				}
				return textResult(rel)
			case "remove":
				if err := h.c.UnrelateTasks(h.ctx, id, actor, otherID, kind); err != nil {
					return fail(h.c, err), nil
				}
				return textResult(map[string]any{ // upstream answers 204 No Content; confirm the removed edge
					"removed":       true,
					"task_id":       id,
					"other_task_id": otherID,
					"kind":          kind,
				})
			default:
				return mcpgo.NewToolResultError(`{"error":"invalid_input","message":"relate_tasks: \"action\" must be \"add\" or \"remove\""}`), nil
			}
		},
	})
}
