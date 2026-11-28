package mcp

import (
	"strings"

	mcpgo "github.com/mark3labs/mcp-go/mcp"
	mcpsrv "github.com/mark3labs/mcp-go/server"
	"github.com/mrhollen/ravn/internal/infrastructure/apiclient"
)

func registerAddComment(s *mcpsrv.MCPServer, c Client, pol actorPolicy) {
	registerTool(s, c, toolDef{
		name: "add_comment",
		options: []mcpgo.ToolOption{
			mcpgo.WithDescription(
				"Append a typed markdown comment to the task thread (a child-row mutation: NO task version bump). kind: progress | question | decision | handoff | note — use \"question\" to signal that you need HUMAN INPUT, and \"handoff\" when stepping away from the task. body is required markdown (non-empty after trimming). Returns the created comment row (201). Appends are NOT idempotent: after a timeout error, check the comment tail via get_task before re-posting or you may duplicate." + actorHint),
			mcpgo.WithString("id", mcpgo.Required(),
				mcpgo.Description("Task ULID to comment on.")),
			mcpgo.WithString("kind", mcpgo.Required(), mcpgo.Enum("progress", "question", "decision", "handoff", "note"),
				mcpgo.Description("Comment kind. \"question\" = needs human input; \"handoff\" = stepping away with context for the next agent.")),
			mcpgo.WithString("body", mcpgo.Required(),
				mcpgo.Description("Markdown body (required, non-empty).")),
			actorProp(),
		},
		policy: &pol,
		invoke: func(h *toolHandler) (*mcpgo.CallToolResult, error) {
			id, res := h.toolID("id")
			if res != nil {
				return res, nil
			}
			body := strings.TrimSpace(h.req.GetString("body", ""))
			if body == "" {
				return mcpgo.NewToolResultError(`{"error":"invalid_input","message":"add_comment: \"body\" must not be empty (markdown)"}`), nil
			}
			actor, actorErr := h.resolveActor()
			if actorErr != nil {
				return actorErr, nil
			}
			comment, err := h.c.AddComment(h.ctx, id, apiclient.CommentRequest{
				Actor: actor,
				Kind:  strings.TrimSpace(h.req.GetString("kind", "")),
				Body:  body,
			})
			if err != nil {
				return fail(h.c, err), nil
			}
			return textResult(comment)
		},
	})
}

func registerUpdateNotes(s *mcpsrv.MCPServer, c Client, pol actorPolicy) {
	registerTool(s, c, toolDef{
		name: "update_notes",
		options: []mcpgo.ToolOption{
			mcpgo.WithDescription(
				"Replace the task's DURABLE resume-context blob in WHOLE — the \"write down what you found / what's next\" call, so a fresh session can pick up where you stopped. This is REPLACE-ON-WRITE: send the complete new notes, not an append. There is deliberately NO version field (single-writer scratchpad): identical content is a no-op; a genuinely concurrent write can surface as 409 version_conflict — handle it like any 409 (re-read with get_task, then rewrite). Returns the fresh summary row; read notes back via get_task." + actorHint),
			mcpgo.WithString("id", mcpgo.Required(),
				mcpgo.Description("Task ULID whose notes to replace.")),
			mcpgo.WithString("notes", mcpgo.Required(),
				mcpgo.Description("Complete new markdown notes blob (replace-on-write): findings, state, and the concrete next step.")),
			actorProp(),
		},
		policy: &pol,
		invoke: func(h *toolHandler) (*mcpgo.CallToolResult, error) {
			id, res := h.toolID("id")
			if res != nil {
				return res, nil
			}
			args := h.req.GetArguments()
			// Presence, not non-emptiness: an intentional empty blob clears the
			// scratchpad (the server imposes no empty check on notes).
			nstr, ok := args["notes"].(string)
			if !ok {
				return mcpgo.NewToolResultError(`{"error":"invalid_input","message":"update_notes: \"notes\" is required (markdown)"}`), nil
			}
			actor, actorErr := h.resolveActor()
			if actorErr != nil {
				return actorErr, nil
			}
			row, err := h.c.UpdateNotes(h.ctx, id, actor, nstr)
			if err != nil {
				return fail(h.c, err), nil
			}
			return textResult(row)
		},
	})
}

func registerCompleteAC(s *mcpsrv.MCPServer, c Client, pol actorPolicy) {
	registerTool(s, c, toolDef{
		name: "complete_ac",
		options: []mcpgo.ToolOption{
			mcpgo.WithDescription(
				"Check or uncheck ONE acceptance criterion by its 1-based seq (from get_task's acceptance_criteria). done=true records completed_by/completed_at; done=false clears both (uncheck is free). Optional note. Optional text rewords the criterion (taking precedence). A child-row mutation: NO task version bump. Returns the updated AC row. Unknown task OR unknown seq → isError not-found verbatim." + actorHint),
			mcpgo.WithString("id", mcpgo.Required(),
				mcpgo.Description("Task ULID owning the criterion.")),
			mcpgo.WithInteger("seq", mcpgo.Required(), mcpgo.Min(1),
				mcpgo.Description("1-based acceptance-criterion sequence (acceptance_criteria[].seq).")),
			mcpgo.WithBoolean("done", mcpgo.Required(),
				mcpgo.Description("true = check it off; false = uncheck (clears completed_by/completed_at).")),
			mcpgo.WithString("note",
				mcpgo.Description("Optional note, e.g. how the criterion was verified.")),
			mcpgo.WithString("text",
				mcpgo.Description("Optional new text to reword the criterion (takes precedence over done/note).")),
			actorProp(),
		},
		policy: &pol,
		invoke: func(h *toolHandler) (*mcpgo.CallToolResult, error) {
			id, res := h.toolID("id")
			if res != nil {
				return res, nil
			}
			seq := h.req.GetInt("seq", 0)
			if seq < 1 {
				return mcpgo.NewToolResultError(`{"error":"invalid_input","message":"complete_ac: \"seq\" is required and must be >= 1 (see acceptance_criteria in get_task)"}`), nil
			}
			var textPtr *string
			if t := strings.TrimSpace(h.req.GetString("text", "")); t != "" {
				textPtr = &t
			}
			actor, actorErr := h.resolveActor()
			if actorErr != nil {
				return actorErr, nil
			}
			row, err := h.c.CompleteAC(h.ctx, id, seq, apiclient.ACToggleRequest{
				Actor: actor,
				Done:  h.req.GetBool("done", false),
				Note:  strings.TrimSpace(h.req.GetString("note", "")),
				Text:  textPtr,
			})
			if err != nil {
				return fail(h.c, err), nil
			}
			return textResult(row)
		},
	})
}

func registerAddAC(s *mcpsrv.MCPServer, c Client, pol actorPolicy) {
	registerTool(s, c, toolDef{
		name: "add_ac",
		options: []mcpgo.ToolOption{
			mcpgo.WithDescription(
				"Append a new acceptance criterion to an existing task at max(seq)+1 (callers never choose the seq). text is required markdown wording (non-empty after trimming). A child-row mutation: NO task version bump. Returns the created AC row. Unknown task → isError not-found verbatim." + actorHint),
			mcpgo.WithString("id", mcpgo.Required(),
				mcpgo.Description("Task ULID to append the criterion to.")),
			mcpgo.WithString("text", mcpgo.Required(),
				mcpgo.Description("Acceptance criterion wording (required markdown, non-empty).")),
			actorProp(),
		},
		policy: &pol,
		invoke: func(h *toolHandler) (*mcpgo.CallToolResult, error) {
			id, res := h.toolID("id")
			if res != nil {
				return res, nil
			}
			text := strings.TrimSpace(h.req.GetString("text", ""))
			if text == "" {
				return mcpgo.NewToolResultError(`{"error":"invalid_input","message":"add_ac: \"text\" must not be empty"}`), nil
			}
			actor, actorErr := h.resolveActor()
			if actorErr != nil {
				return actorErr, nil
			}
			row, err := h.c.AddAC(h.ctx, id, apiclient.ACAddRequest{
				Actor: actor,
				Text:  text,
			})
			if err != nil {
				return fail(h.c, err), nil
			}
			return textResult(row)
		},
	})
}

func registerRemoveAC(s *mcpsrv.MCPServer, c Client, pol actorPolicy) {
	registerTool(s, c, toolDef{
		name: "remove_ac",
		options: []mcpgo.ToolOption{
			mcpgo.WithDescription(
				"Remove an acceptance criterion by its 1-based seq. The remaining criteria keep their seqs (no renumbering). A child-row mutation: NO task version bump. Returns {\"removed\":true,\"task_id\":id,\"seq\":seq}. Unknown task OR unknown seq → isError not-found verbatim." + actorHint),
			mcpgo.WithString("id", mcpgo.Required(),
				mcpgo.Description("Task ULID owning the criterion.")),
			mcpgo.WithInteger("seq", mcpgo.Required(), mcpgo.Min(1),
				mcpgo.Description("1-based acceptance-criterion sequence (acceptance_criteria[].seq).")),
			actorProp(),
		},
		policy: &pol,
		invoke: func(h *toolHandler) (*mcpgo.CallToolResult, error) {
			id, res := h.toolID("id")
			if res != nil {
				return res, nil
			}
			seq := h.req.GetInt("seq", 0)
			if seq < 1 {
				return mcpgo.NewToolResultError(`{"error":"invalid_input","message":"remove_ac: \"seq\" is required and must be >= 1 (see acceptance_criteria in get_task)"}`), nil
			}
			actor, actorErr := h.resolveActor()
			if actorErr != nil {
				return actorErr, nil
			}
			if err := h.c.RemoveAC(h.ctx, id, seq, actor); err != nil {
				return fail(h.c, err), nil
			}
			return textResult(map[string]any{
				"removed": true,
				"task_id": id,
				"seq":     seq,
			})
		},
	})
}

func registerEditAC(s *mcpsrv.MCPServer, c Client, pol actorPolicy) {
	registerTool(s, c, toolDef{
		name: "edit_ac",
		options: []mcpgo.ToolOption{
			mcpgo.WithDescription(
				"Reword or edit the text of an existing acceptance criterion by its 1-based seq. text is required markdown wording (non-empty after trimming). A child-row mutation: NO task version bump. Returns the updated AC row. Unknown task OR unknown seq → isError not-found verbatim." + actorHint),
			mcpgo.WithString("id", mcpgo.Required(),
				mcpgo.Description("Task ULID owning the criterion.")),
			mcpgo.WithInteger("seq", mcpgo.Required(), mcpgo.Min(1),
				mcpgo.Description("1-based acceptance-criterion sequence (acceptance_criteria[].seq).")),
			mcpgo.WithString("text", mcpgo.Required(),
				mcpgo.Description("New acceptance criterion wording (required markdown, non-empty).")),
			actorProp(),
		},
		policy: &pol,
		invoke: func(h *toolHandler) (*mcpgo.CallToolResult, error) {
			id, res := h.toolID("id")
			if res != nil {
				return res, nil
			}
			text := strings.TrimSpace(h.req.GetString("text", ""))
			seq := h.req.GetInt("seq", 0)
			if seq < 1 {
				return mcpgo.NewToolResultError(`{"error":"invalid_input","message":"edit_ac: \"seq\" is required and must be >= 1 (see acceptance_criteria in get_task)"}`), nil
			}
			if text == "" {
				return mcpgo.NewToolResultError(`{"error":"invalid_input","message":"edit_ac: \"text\" must not be empty"}`), nil
			}
			actor, actorErr := h.resolveActor()
			if actorErr != nil {
				return actorErr, nil
			}
			row, err := h.c.EditACText(h.ctx, id, seq, apiclient.ACEditTextRequest{
				Actor: actor,
				Text:  text,
			})
			if err != nil {
				return fail(h.c, err), nil
			}
			return textResult(row)
		},
	})
}
