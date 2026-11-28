package mcp

import (
	"strings"

	mcpgo "github.com/mark3labs/mcp-go/mcp"
	mcpsrv "github.com/mark3labs/mcp-go/server"
	"github.com/mrhollen/ravn/internal/infrastructure/apiclient"
)

func registerClaimTask(s *mcpsrv.MCPServer, c Client, pol actorPolicy) {
	registerTool(s, c, toolDef{
		name: "claim_task",
		options: []mcpgo.ToolOption{
			mcpgo.WithDescription(
				"Atomically take a TTL lease on a task and move it to doing. Shipped behavior: a task in status `done` or archived CANNOT be claimed — the result is isError with the 400 body verbatim (\"cannot claim completed task …\") and nothing is mutated; reopen it via update_task(status=\"todo\") or unarchive it first, then claim. Retry-safe: if YOU already hold the active lease, re-claiming just refreshes it. If ANOTHER actor holds the active lease the result is isError with the conflict body verbatim — it names the holder and claim_expires_at. Do not wait/sleep/poll for expiry: only acquiring the lease is claim-gated; comments, notes, status and AC mutations are open to non-holders — proceed with those only if you have explicit permission (from the holder or a human) to work that task, otherwise stop and report. ttl_sec is optional (default 900, max 3600, clamped server-side; negative → error)." + actorHint),
			mcpgo.WithString("id", mcpgo.Required(),
				mcpgo.Description("Task ULID to claim.")),
			actorProp(),
			mcpgo.WithInteger("ttl_sec", mcpgo.Min(0), mcpgo.Max(3600),
				mcpgo.Description("Lease length in seconds (default 900 when omitted or zero; max 3600, values above are clamped server-side).")),
		},
		policy: &pol,
		invoke: func(h *toolHandler) (*mcpgo.CallToolResult, error) {
			id, res := h.toolID("id")
			if res != nil {
				return res, nil
			}
			actor, actorErr := h.resolveActor()
			if actorErr != nil {
				return actorErr, nil
			}
			row, err := h.c.ClaimTask(h.ctx, id, actor, h.req.GetInt("ttl_sec", 0))
			if err != nil {
				return fail(h.c, err), nil
			}
			return textResult(row)
		},
	})
}

func registerReleaseTask(s *mcpsrv.MCPServer, c Client, pol actorPolicy) {
	registerTool(s, c, toolDef{
		name: "release_task",
		options: []mcpgo.ToolOption{
			mcpgo.WithDescription(
				"Give up YOUR claim lease on a task; its status returns to todo and the fresh summary row is returned. Optional note explains why (it rides on the released event — it is NOT posted as a comment). Holder-only: if another actor holds the active lease you get isError with the 409 claim-conflict body verbatim naming the real holder and expiry; releasing a task with no lease at all is an idempotent no-op (retry-safe)." + actorHint),
			mcpgo.WithString("id", mcpgo.Required(),
				mcpgo.Description("Task ULID whose lease you hold.")),
			mcpgo.WithString("note",
				mcpgo.Description("Optional one-liner on why you are releasing (e.g. \"stalled on the DB migration\").")),
			actorProp(),
		},
		policy: &pol,
		invoke: func(h *toolHandler) (*mcpgo.CallToolResult, error) {
			id, res := h.toolID("id")
			if res != nil {
				return res, nil
			}
			actor, actorErr := h.resolveActor()
			if actorErr != nil {
				return actorErr, nil
			}
			row, err := h.c.ReleaseTask(h.ctx, id, actor, strings.TrimSpace(h.req.GetString("note", "")))
			if err != nil {
				return fail(h.c, err), nil
			}
			return textResult(row)
		},
	})
}

func registerHeartbeatTask(s *mcpsrv.MCPServer, c Client, pol actorPolicy) {
	registerTool(s, c, toolDef{
		name: "heartbeat_task",
		options: []mcpgo.ToolOption{
			mcpgo.WithDescription(
				"Keep-alive for YOUR active claim lease during long silent work — call it regularly while working so the lease does not expire mid-task. Deliberately bumps NO version and touches NO updated_at (a heartbeat never invalidates a working agent's read base). The returned fresh summary row doubles as a health/state check: it shows status, claimed_by, and the new claim_expires_at. If you are not the holder, or your lease expired → isError with the 409 claim-conflict body verbatim naming the real holder and expiry; if the task has NO lease at all → isError with a 409 \"not_claimed\" body — call claim_task first." + actorHint),
			mcpgo.WithString("id", mcpgo.Required(),
				mcpgo.Description("Task ULID whose lease you hold.")),
			actorProp(),
		},
		policy: &pol,
		invoke: func(h *toolHandler) (*mcpgo.CallToolResult, error) {
			id, res := h.toolID("id")
			if res != nil {
				return res, nil
			}
			actor, actorErr := h.resolveActor()
			if actorErr != nil {
				return actorErr, nil
			}
			row, err := h.c.HeartbeatTask(h.ctx, id, actor)
			if err != nil {
				return fail(h.c, err), nil
			}
			return textResult(row)
		},
	})
}

func registerHandoffTask(s *mcpsrv.MCPServer, c Client, pol actorPolicy) {
	registerTool(s, c, toolDef{
		name: "handoff_task",
		options: []mcpgo.ToolOption{
			mcpgo.WithDescription(
				"Atomically hand off a task you hold to its next actor in ONE call, replacing the fragile update_notes + add_comment + assign + release sequence. You must hold the ACTIVE claim lease: an active lease held by someone else → isError with the 409 claim-conflict body verbatim naming the real holder and expiry; no active lease at all → isError with a 409 \"not_claimed\" body (claim_task first). On success it, in one transaction: optionally replaces notes, sets/clears the durable assignee, appends exactly ONE comment (kind defaults to \"handoff\"; only \"handoff\"|\"question\" — anything else → 400), clears the lease and moves status back to todo, bumping the version once. Returns compact JSON {\"task\":<fresh row>,\"comment\":<created comment>}. " + actorHint),
			mcpgo.WithString("id", mcpgo.Required(),
				mcpgo.Description("Task ULID you currently hold a claim lease on.")),
			mcpgo.WithString("kind",
				mcpgo.Description("Comment kind to post: \"handoff\" (default) or \"question\". Any other value → 400 invalid_input.")),
			mcpgo.WithString("body",
				mcpgo.Description("Optional handoff comment markdown. Omit/empty → a concise synthesized default (e.g. \"Handed off to <receiver> by <actor>\").")),
			mcpgo.WithString("notes",
				mcpgo.Description("Optional new notes blob (REPLACE-ON-WRITE). Omit/empty leaves the stored notes untouched — it is never a clear.")),
			actorShapedProp("to_assignee", "The receiver: sets the durable assignee to this actor. Omit to leave the current assignee unchanged."),
			mcpgo.WithBoolean("clear_assignee",
				mcpgo.Description("true = remove the durable assignee (task returns unassigned). Takes precedence over to_assignee if both are given.")),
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
			body := apiclient.HandoffRequest{
				Actor:         actor,
				Kind:          strings.TrimSpace(h.req.GetString("kind", "")),
				Body:          h.req.GetString("body", ""),
				Notes:         h.req.GetString("notes", ""),
				ClearAssignee: h.req.GetBool("clear_assignee", false),
			}
			if !body.ClearAssignee {
				body.ToAssignee = optionalActor(args, "to_assignee") // nil when absent/empty — leaves assignee unchanged
			}
			row, err := h.c.HandoffTask(h.ctx, id, body)
			if err != nil {
				return fail(h.c, err), nil
			}
			return textResult(row)
		},
	})
}
