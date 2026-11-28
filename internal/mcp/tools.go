// Package mcp adapts ravn's REST API to MCP tools (docs/ARCHITECTURE.md
// §6). It is imported only by cmd/ravn-mcp (and its tests) — never by
// cmd/ravn-server, which must stay free of the MCP SDK.
//
// Every tool handler follows ONE pattern:
//
//	decode flat args → resolve actor fallback → call the REST client →
//	  success: compact JSON text of the resource(s)
//	  failure: isError result whose text is the upstream error body VERBATIM —
//	  its "message" field IS the recovery instruction for the agent.
package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strconv"
	"strings"

	mcpgo "github.com/mark3labs/mcp-go/mcp"
	mcpsrv "github.com/mark3labs/mcp-go/server"
	"github.com/mrhollen/ravn/internal/domain"
	"github.com/mrhollen/ravn/internal/infrastructure/apiclient"
)

// Client is the REST surface the ravn MCP tools need. *apiclient.Client
// implements it; unit tests substitute fakes.
type Client interface {
	BaseURL() string
	ListProjects(ctx context.Context) (*apiclient.ProjectList, error)
	GetProject(ctx context.Context, id string) (*apiclient.Project, error)
	ProjectReport(ctx context.Context, id string, stalledMinutes int, since string) (*apiclient.ProjectReport, error)
	CreateProject(ctx context.Context, req apiclient.CreateProjectRequest) (*apiclient.Project, error)
	UpdateProject(ctx context.Context, id string, req apiclient.UpdateProjectRequest) (*apiclient.Project, error)
	ListTasks(ctx context.Context, f apiclient.TaskFilter) (*apiclient.TaskList, error)
	GetTask(ctx context.Context, id string, commentLimit, eventLimit int) (*apiclient.TaskDetail, error)
	CreateTask(ctx context.Context, req apiclient.CreateTaskRequest) (*apiclient.CreateTaskResponse, error)
	UpdateTask(ctx context.Context, id string, req apiclient.UpdateTaskRequest) (*apiclient.TaskSummary, error)
	ClaimTask(ctx context.Context, id string, actor apiclient.Actor, ttlSec int) (*apiclient.TaskSummary, error)
	ReleaseTask(ctx context.Context, id string, actor apiclient.Actor, note string) (*apiclient.TaskSummary, error)
	HeartbeatTask(ctx context.Context, id string, actor apiclient.Actor) (*apiclient.TaskSummary, error)
	HandoffTask(ctx context.Context, id string, req apiclient.HandoffRequest) (*apiclient.HandoffResult, error)
	AddComment(ctx context.Context, id string, req apiclient.CommentRequest) (*apiclient.Comment, error)
	UpdateNotes(ctx context.Context, id string, actor apiclient.Actor, notes string) (*apiclient.TaskSummary, error)
	CompleteAC(ctx context.Context, id string, seq int, req apiclient.ACToggleRequest) (*apiclient.AcceptanceCriterion, error)
	AddAC(ctx context.Context, id string, req apiclient.ACAddRequest) (*apiclient.AcceptanceCriterion, error)
	RemoveAC(ctx context.Context, id string, seq int, actor apiclient.Actor) error
	EditACText(ctx context.Context, id string, seq int, req apiclient.ACEditTextRequest) (*apiclient.AcceptanceCriterion, error)
	AttachArtifact(ctx context.Context, id string, req apiclient.ArtifactRequest) (*apiclient.Artifact, error)
	UploadArtifact(ctx context.Context, id string, filename string, r io.Reader, kind, summary string, actor apiclient.Actor) (*apiclient.Artifact, error)
	RelateTasks(ctx context.Context, id string, req apiclient.RelationRequest) (*apiclient.Relation, error)
	UnrelateTasks(ctx context.Context, id string, actor apiclient.Actor, otherID, kind string) error
}

// ServerOptions are the options every ravn MCPServer runs with:
//   - WithRecovery: a panic in a handler becomes a JSON-RPC error, not a
//     container crash.
//   - WithInputSchemaValidation: arguments that violate a tool's input schema
//     (small local models do send malformed args) come back as an isError tool
//     result with the validation details — so the model can self-correct.
func ServerOptions() []mcpsrv.ServerOption {
	return []mcpsrv.ServerOption{
		mcpsrv.WithRecovery(),
		mcpsrv.WithInputSchemaValidation(),
	}
}

// RegisterTools wires every ravn MCP tool onto s (the full 22-tool surface,
// docs/API.md route table) in AUTO identity mode — the rollout default and the
// pre-T6 behavior: whenever a mutating call arrives without a usable `actor`
// object (or with a malformed one), the container-default identity
// (RAVN_AGENT_NAME) is used. Tool schemas, protocol and request shapes are
// exactly what ravn-mcp has always exposed; only strict mode changes outcomes.
func RegisterTools(s *mcpsrv.MCPServer, c Client, defaultActor apiclient.Actor) {
	registerAll(s, c, actorPolicy{def: defaultActor})
}

// RegisterToolsWithIdentity is the identity-aware twin of RegisterTools for
// deployments that run ravn-mcp with RAVN_IDENTITY_OPEN=strict (docs/MCP.md
// §Identity). identityOpen=true registers exactly what RegisterTools does;
// identityOpen=false tightens actor resolution on every mutating tool: a
// well-formed explicit `actor` is still honored; a MALFORMED one returns a
// clear isError (instead of silently falling back); an OMITTED one is accepted
// only when the request carried a non-shared per-agent credential (see
// Credential) — the ravn-server then authenticates that named identity and its
// authority rules apply on top. Everything else errors before any upstream
// round-trip. Read tools are untouched: no actor rides the wire on them.
func RegisterToolsWithIdentity(s *mcpsrv.MCPServer, c Client, defaultActor apiclient.Actor, identityOpen bool) {
	registerAll(s, c, actorPolicy{def: defaultActor, strict: !identityOpen})
}

func registerAll(s *mcpsrv.MCPServer, c Client, pol actorPolicy) {
	registerListProjects(s, c)
	registerCreateProject(s, c, pol)
	registerGetProject(s, c)
	registerUpdateProject(s, c, pol)
	registerListTasks(s, c)
	registerGetTask(s, c)
	registerGetTaskBrief(s, c)
	registerProjectReport(s, c)
	registerCreateTask(s, c, pol)
	registerUpdateTask(s, c, pol)
	registerClaimTask(s, c, pol)
	registerReleaseTask(s, c, pol)
	registerHeartbeatTask(s, c, pol)
	registerHandoffTask(s, c, pol)
	registerAddComment(s, c, pol)
	registerUpdateNotes(s, c, pol)
	registerCompleteAC(s, c, pol)
	registerAddAC(s, c, pol)
	registerRemoveAC(s, c, pol)
	registerEditAC(s, c, pol)
	registerAttachArtifact(s, c, pol)
	registerRelateTasks(s, c, pol)
}

// actorPolicy governs how each mutating tool resolves the acting identity from
// a decoded call (T6). auto (strict=false): missing or malformed `actor`
// falls back to the container default — byte-for-byte the legacy resolveActor
// behavior. strict: see RegisterToolsWithIdentity; its errors are local isError
// results returned BEFORE any upstream round-trip, written for small models to
// self-correct on one retry.
type actorPolicy struct {
	def    apiclient.Actor // container default (RAVN_AGENT_NAME)
	strict bool            // RAVN_IDENTITY_OPEN=strict at the adapter
}

// resolve applies the policy to the decoded arguments of tool. The returned
// *CallToolResult is non-nil ONLY in strict mode and means "stop with this
// error"; auto mode always returns nil there.
func (p actorPolicy) resolve(tool string, ctx context.Context, args map[string]any) (apiclient.Actor, *mcpgo.CallToolResult) {
	if !p.strict {
		return resolveActor(args, p.def), nil // legacy fallback — behavior unchanged
	}
	var name, typ string
	if obj, ok := args["actor"].(map[string]any); ok {
		name, _ = obj["name"].(string)
		typ, _ = obj["type"].(string)
	}
	if strings.TrimSpace(name) != "" {
		return apiclient.Actor{Name: name, Type: typ}, nil // honored; server authority rules apply on top
	}
	if _, present := args["actor"]; present {
		// PRESENT but unusable is malformed — even when a per-agent credential
		// rides the request: sending an explicit actor that says nothing is a
		// wiring mistake strict mode must surface, not paper over.
		return apiclient.Actor{}, mcpgo.NewToolResultError(fmt.Sprintf(
			`{"error":"invalid_input","message":"%s: strict identity mode (RAVN_IDENTITY_OPEN=strict): \"actor\" is malformed — pass an object {name, type} with a non-empty name, or omit it to authenticate as this connection's per-agent identity"}`, tool))
	}
	if cred, ok := CredentialFromContext(ctx); ok && !cred.Shared {
		// A per-agent API token authenticates THIS request to a named identity:
		// the ravn-server resolves it and applies its authority rules; the
		// container default only fills the name slot for attribution.
		return p.def, nil
	}
	return apiclient.Actor{}, mcpgo.NewToolResultError(fmt.Sprintf(
		`{"error":"invalid_input","message":"%s: strict identity mode (RAVN_IDENTITY_OPEN=strict): no actor supplied and this request carries no per-agent API token — pass actor {name, type}, or authenticate the MCP connection with a per-agent Bearer token (docs/MCP.md §Identity)"}`, tool))
}

// --- shared helpers -------------------------------------------------------------------

// textResult marshals v as compact JSON (no indentation — context economy for
// small models) and wraps it in a success result.
func textResult(v any) (*mcpgo.CallToolResult, error) {
	data, err := json.Marshal(v)
	if err != nil {
		return mcpgo.NewToolResultError("internal: cannot encode ravn response: " + err.Error()), nil
	}
	return mcpgo.NewToolResultText(string(data)), nil
}

// fail maps a REST error to an isError result. Upstream API errors surface the
// upstream body VERBATIM (its "message" field is written as the recovery hint);
// transport failures get the documented unreachable message instead.
func fail(c Client, err error) *mcpgo.CallToolResult {
	if e, ok := apiclient.AsAPIError(err); ok {
		return mcpgo.NewToolResultError(string(e.Body))
	}
	return mcpgo.NewToolResultError(fmt.Sprintf(
		"ravn-server unreachable at %s — is it running? (%v)", c.BaseURL(), err))
}

// invalidInput builds the same local isError body shape a server-side 400
// would use, for required arguments we can reject before any round-trip.
func invalidInput(tool, arg string) *mcpgo.CallToolResult {
	return mcpgo.NewToolResultError(fmt.Sprintf(
		`{"error":"invalid_input","message":"%s: missing or empty required argument %q"}`, tool, arg))
}

// invalidInputDetail wraps a domain-level invalid-input error (a malformed
// ULID is the main case) into the same local isError shape, prefixed with the
// tool name. The detail message is domain.ParseID's verbatim — the exact text
// ravn-server puts in its 400 body for that value, so local and upstream
// rejections read identically to clients.
func invalidInputDetail(tool string, err error) *mcpgo.CallToolResult {
	return mcpgo.NewToolResultError(fmt.Sprintf(
		`{"error":"invalid_input","message":"%s: %s"}`, tool, err.Error()))
}

// toolID decodes and format-validates a REQUIRED id-valued tool argument (task
// or project ULID) BEFORE any upstream round-trip: absent/empty → the standard
// missing-argument error; present but malformed → the invalid_input message
// ravn-server would produce for that value. Both are local isError results, so
// a malformed id never reaches storage through this adapter. The (id, nil)
// return means "proceed with this raw string" — callers keep passing strings
// to the REST client unchanged.
func toolID(req mcpgo.CallToolRequest, tool, arg string) (string, *mcpgo.CallToolResult) {
	raw := strings.TrimSpace(req.GetString(arg, ""))
	if raw == "" {
		return "", invalidInput(tool, arg)
	}
	id, err := domain.ParseID(raw)
	if err != nil {
		return "", invalidInputDetail(tool, err)
	}
	return string(id), nil
}

// optionalULID is the optional-filter twin of toolID (list_tasks' project_id /
// parent_id, create_task's parent_id): "" passes through as "absent"; a
// present value that fails the ULID check is rejected locally with the same
// message ravn-server would produce.
func optionalULID(req mcpgo.CallToolRequest, tool, arg string) (string, *mcpgo.CallToolResult) {
	raw := strings.TrimSpace(req.GetString(arg, ""))
	if raw == "" {
		return "", nil
	}
	id, err := domain.ParseID(raw)
	if err != nil {
		return "", invalidInputDetail(tool, err)
	}
	return string(id), nil
}

// actorShapedProp builds the shared {name, type} object property used by the
// optional `actor` and `assignee` arguments.
func actorShapedProp(propName, nameDesc string) mcpgo.ToolOption {
	return mcpgo.WithObject(propName, mcpgo.Properties(map[string]any{
		"name": map[string]any{
			"type":        "string",
			"description": nameDesc,
		},
		"type": map[string]any{
			"type":        "string",
			"enum":        []string{"human", "agent"},
			"description": "\"human\" or \"agent\"; the server defaults to \"human\" when omitted. Agents should send \"agent\" explicitly.",
		},
	}))
}

// actorProp is the shared optional `actor` object property of every mutating
// tool: {name (string, required when present), type ("human"|"agent")}.
func actorProp() mcpgo.ToolOption {
	return actorShapedProp("actor", "Who is acting. Claims and attribution key on this NAME — pass a distinct name per agent so claims are correct.")
}

// assigneeProp is the optional durable-ownership object of create_task and
// update_task (distinct from the ephemeral claim lease).
func assigneeProp() mcpgo.ToolOption {
	return actorShapedProp("assignee", "DURABLE ownership of the task (not the ephemeral claim lease). Omit to leave unassigned.")
}

// actorHint is appended to every mutating tool's description: the actor
// convention and its fallback rule, written for small models.
const actorHint = " Actor: pass an optional object {name, type} — agents SHOULD pass a distinct name (type \"agent\") so claims and attribution are correct, because claims key on the actor NAME; when omitted (or empty), the container default agent name from RAVN_AGENT_NAME is used."

// resolveActor applies the actor convention to decoded arguments: use the
// caller's `actor` object when it carries a non-empty name (type passes
// through as-is — the server validates and defaults it); otherwise fall back
// to the container default. A present-but-malformed actor (wrong shape, empty
// name) also falls back rather than 400-ing: small models recover more cheaply
// from a working call than from another error round-trip.
func resolveActor(args map[string]any, def apiclient.Actor) apiclient.Actor {
	raw, ok := args["actor"]
	if !ok {
		return def
	}
	obj, ok := raw.(map[string]any)
	if !ok {
		return def
	}
	name, _ := obj["name"].(string)
	if strings.TrimSpace(name) == "" {
		return def
	}
	typ, _ := obj["type"].(string)
	return apiclient.Actor{Name: name, Type: typ}
}

// optionalActor decodes an OPTIONAL actor-shaped object argument (e.g.
// create_task's `assignee`): nil when absent or nameless. Unlike resolveActor
// there is NO fallback — an omitted field means "leave it unset", and the
// container default must never silently become a task's owner.
func optionalActor(args map[string]any, key string) *apiclient.Actor {
	raw, ok := args[key]
	if !ok {
		return nil
	}
	obj, ok := raw.(map[string]any)
	if !ok {
		return nil
	}
	name, _ := obj["name"].(string)
	if strings.TrimSpace(name) == "" {
		return nil
	}
	typ, _ := obj["type"].(string)
	a := apiclient.Actor{Name: name, Type: typ}
	return &a
}

// toInt converts a decoded JSON argument value (float64/int from number args,
// or numeric string) to an int. Schema validation already guarantees the
// property is present and numeric; this is decode step only.
func toInt(v any) int {
	switch n := v.(type) {
	case float64:
		return int(n)
	case int:
		return n
	case string:
		i, _ := strconv.Atoi(n)
		return i
	default:
		return 0
	}
}

// toBool coerces a decoded JSON argument value to a boolean.
// It accepts boolean types and string representations ("true", "false", "1", "0", etc.).
// If the value cannot be coerced into a boolean, it returns (false, false).
func toBool(v any) (bool, bool) {
	switch val := v.(type) {
	case bool:
		return val, true
	case string:
		s := strings.TrimSpace(val)
		if b, err := strconv.ParseBool(s); err == nil {
			return b, true
		}
		if strings.EqualFold(s, "true") {
			return true, true
		}
		if strings.EqualFold(s, "false") {
			return false, true
		}
		return false, false
	default:
		return false, false
	}
}

// TaskBrief is the compact, token-optimized resume/handoff payload returned by
// get_task_brief: just enough to pick up where a previous agent stopped, without
// the full get_task weight. Everything not listed here — events, artifacts,
// acceptance criteria, blockers, relations, and the full comment list — is
// deliberately omitted to keep the model context small.
type TaskBrief struct {
	Title       string           `json:"title"`
	Description string           `json:"description,omitempty"`
	Notes       string           `json:"notes"`
	Handoffs    []HandoffComment `json:"handoff_comments,omitempty"`
}

// HandoffComment is one handoff comment in a brief: its markdown body plus who
// posted it and when (attribution only — no id, to stay lean).
type HandoffComment struct {
	Body      string `json:"body"`
	By        string `json:"by,omitempty"`
	CreatedAt string `json:"created_at,omitempty"`
}

// buildBrief reduces a full resume payload to the compact brief: the trimmed
// description, the durable notes blob verbatim (this IS the resume context), and
// the two most-recent handoff comments.
func buildBrief(d *apiclient.TaskDetail) TaskBrief {
	return TaskBrief{
		Title:       d.Title,
		Description: strings.TrimSpace(d.Description),
		Notes:       d.Notes,
		Handoffs:    recentHandoffs(d.Comments, 2),
	}
}

// recentHandoffs returns up to n of the most-recent handoff comments. Comments
// arrive newest-first from get_task, so the first n "handoff" entries encountered
// are exactly the two most recent ones; older handoffs and every non-handoff kind
// are dropped. When fewer than n exist, all that do are returned.
func recentHandoffs(comments []apiclient.Comment, n int) []HandoffComment {
	out := make([]HandoffComment, 0, n)
	for _, cm := range comments {
		if cm.Kind != "handoff" {
			continue
		}
		out = append(out, HandoffComment{Body: cm.Body, By: cm.Actor.Name, CreatedAt: cm.CreatedAt})
		if len(out) >= n {
			break
		}
	}
	return out
}

// --- shared tool-registration plumbing --------------------------------------------------

// toolDef captures everything needed to register one ravn tool: the wire-visible
// name, the exact options passed to mcpgo.NewTool (description + input schema),
// the actor policy the tool runs under (nil for read tools), and the per-tool
// invoke closure. Adding or adjusting a tool means editing only the options and
// the invoke body — the NewTool + AddTool wiring is never duplicated.
type toolDef struct {
	name    string
	options []mcpgo.ToolOption
	policy  *actorPolicy
	invoke  func(h *toolHandler) (*mcpgo.CallToolResult, error)
}

// toolHandler is the per-call plumbing handed to every invoke closure: the raw
// request, the client and the bound tool name, plus the decode helpers
// (toolID / optionalULID / resolveActor) with the tool name already wired in.
type toolHandler struct {
	ctx    context.Context
	req    mcpgo.CallToolRequest
	c      Client
	tool   string
	policy *actorPolicy
}

// resolveActor applies the tool's actor policy to the decoded arguments. Read
// tools (policy == nil) always return a zero actor and nil error — no actor
// rides the wire on a GET.
func (h *toolHandler) resolveActor() (apiclient.Actor, *mcpgo.CallToolResult) {
	if h.policy == nil {
		return apiclient.Actor{}, nil
	}
	return h.policy.resolve(h.tool, h.ctx, h.req.GetArguments())
}

// toolID is the tool-name-bound twin of the package-level toolID helper.
func (h *toolHandler) toolID(arg string) (string, *mcpgo.CallToolResult) {
	return toolID(h.req, h.tool, arg)
}

// optionalULID is the tool-name-bound twin of the package-level optionalULID helper.
func (h *toolHandler) optionalULID(arg string) (string, *mcpgo.CallToolResult) {
	return optionalULID(h.req, h.tool, arg)
}

// registerTool builds the tool and attaches the invoke handler exactly once —
// the only place a tool is registered. Each register* function supplies its
// name, options and per-tool invoke closure; the decode→validate→resolve→call→
// return plumbing below is shared.
func registerTool(s *mcpsrv.MCPServer, c Client, def toolDef) {
	tool := mcpgo.NewTool(def.name, def.options...)
	s.AddTool(tool, func(ctx context.Context, req mcpgo.CallToolRequest) (*mcpgo.CallToolResult, error) {
		return def.invoke(&toolHandler{ctx: ctx, req: req, c: c, tool: def.name, policy: def.policy})
	})
}
