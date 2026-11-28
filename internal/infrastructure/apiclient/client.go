package apiclient

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// Actor-forwarding convention (one channel per op family):
//   - Body-carrying ops (all mutations): the actor rides in the JSON body,
//     which is what docs/API.md "Actor convention" documents and what the
//     server's extractActor reads first (body > X-Actor-Name > query).
//   - DELETE-style ops (RemoveAC / UnrelateTasks): the actor rides ONLY in
//     the X-Actor-Name / X-Actor-Type headers. The token-mode auth gate
//     builds the operator principal's act-as identity from those headers
//     (operatorPrincipalFromRequest → declaredActor), so sending the actor in
//     the body alone would silently attribute the removal to "operator"
//     instead of the declared actor. The server honors the header channel in
//     every mode (off/token/multiuser): extractActor falls back to it when
//     the body is absent, and credential principals override it with their own
//     identity either way.
//   - UploadArtifact: the actor rides as multipart form fields
//     (actor_name / actor_type) — the only channel the upload handler parses
//     (handleUploadArtifact reads r.FormValue). Headers are not honored there.

// apiPrefix is the base path of every versioned ravn route (API.md).
const apiPrefix = "/api/v1"

// maxResponseBytes caps how much of a response body we will ever buffer.
// ravn payloads are small (a full resume payload is tens of KB at most);
// this guards against pathological responses, not against limits in general.
const maxResponseBytes = 1 << 20

// readBodyLimited reads an upstream response body up to a hard cap of
// maxResponseBytes. It reads ONE byte past the cap so an over-limit body is
// detected instead of silently truncated: without that sentinel byte,
// io.LimitReader would stop at exactly maxResponseBytes and the truncated JSON
// would later fail json.Unmarshal with an opaque "unexpected end of JSON
// input", hiding the real cause. The caller still closes resp.Body; the
// unconsumed remainder simply marks the connection non-reusable.
func readBodyLimited(op string, r io.Reader) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(r, maxResponseBytes+1))
	if err != nil {
		return nil, fmt.Errorf("%s: reading response: %w", op, err)
	}
	if len(data) == maxResponseBytes+1 {
		return nil, fmt.Errorf("%s: response body exceeded %d bytes limit; truncation avoided", op, maxResponseBytes)
	}
	return data, nil
}

// Client is a typed REST client for one ravn-server instance. It is safe
// for concurrent use (http.Client is; the fields are immutable after New).
type Client struct {
	base  string // base URL without trailing slash, e.g. http://ravn-server:8080
	token string // optional; sent as Authorization: Bearer <token> when non-empty
	http  *http.Client
}

// Option customizes a Client.
type Option func(*Client)

// WithHTTPClient overrides the underlying http.Client (tests, custom TLS).
func WithHTTPClient(h *http.Client) Option {
	return func(c *Client) { c.http = h }
}

// WithTimeout overrides the per-request timeout (default DefaultTimeout).
func WithTimeout(d time.Duration) Option {
	return func(c *Client) { c.http.Timeout = d }
}

// New builds a Client for baseURL. token may be empty: ravn is
// single-tenant/LAN-local and unauthenticated by default, but when a token IS
// configured it is forwarded on every request (API.md "Auth").
func New(baseURL, token string, opts ...Option) *Client {
	c := &Client{
		base:  strings.TrimRight(baseURL, "/"),
		token: token,
		http:  &http.Client{Timeout: DefaultTimeout},
	}
	for _, o := range opts {
		o(c)
	}
	return c
}

// BaseURL returns the configured base URL (used in unreachable messages).
func (c *Client) BaseURL() string { return c.base }

// --- Declarative dispatch -----------------------------------------------------
// Every versioned JSON endpoint flows through ONE funnel: call (typed: callT)
// prepends /api/v1, builds the request, executes it via send, and decodes the
// 2xx body into out. A new endpoint is a single call to callT/call — no
// request-building, status-handling or error-wrapping boilerplate.

// send executes one fully-built request and returns (status, raw body): the
// transport-failure message, the read-limit guard and the non-2xx → *APIError
// mapping all live here, shared by every request path (JSON endpoints and the
// multipart upload). 2xx responses return the raw body with no error; out of
// scope of send is JSON decoding (call does that, since out may be nil).
func (c *Client) send(op, url string, req *http.Request) (int, []byte, error) {
	resp, err := c.http.Do(req)
	if err != nil {
		// Transport failure (server down, DNS, timeout). NOT an APIError — the
		// MCP layer maps it to the documented "unreachable" message.
		return 0, nil, fmt.Errorf("%s: %w", op, err)
	}
	defer resp.Body.Close()

	data, err := readBodyLimited(op, resp.Body)
	if err != nil {
		return resp.StatusCode, nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return resp.StatusCode, data, &APIError{Op: op, StatusCode: resp.StatusCode, URL: url, Body: data}
	}
	return resp.StatusCode, data, nil
}

// call executes one versioned JSON REST call and decodes the 2xx body into
// out (out may be nil: the response body is then discarded, e.g. 204s). It is
// the single funnel behind every endpoint method; everything else is
// declarative. headers act as additional request headers (actor-carrying
// DELETE ops pass actorHeaders). query values are omitted entirely when the
// map is empty.
func (c *Client) call(ctx context.Context, op, method, path string, query url.Values, headers map[string]string, body any, out any) error {
	return c.callPath(ctx, op, method, apiPrefix+path, query, headers, body, out)
}

// callPath is the verbatim-path twin of call (used for /healthz, which lives
// outside /api/v1 and is never versioned).
func (c *Client) callPath(ctx context.Context, op, method, path string, query url.Values, headers map[string]string, body any, out any) error {
	u := c.base + path
	if len(query) > 0 {
		u += "?" + query.Encode()
	}

	var reader io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			return fmt.Errorf("%s: encoding request: %w", op, err)
		}
		reader = bytes.NewReader(data)
	}

	req, err := http.NewRequestWithContext(ctx, method, u, reader)
	if err != nil {
		return fmt.Errorf("%s: building request: %w", op, err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("Accept", "application/json")
	if tok := c.authTokenFor(ctx); tok != "" {
		req.Header.Set("Authorization", "Bearer "+tok)
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}

	status, data, err := c.send(op, u, req)
	if err != nil {
		return err
	}
	if out == nil || len(data) == 0 { // 204 No Content etc.
		return nil
	}
	if err := json.Unmarshal(data, out); err != nil {
		return fmt.Errorf("%s: decoding %d response: %w", op, status, err)
	}
	return nil
}

// callT is the typed form of call: decodes the 2xx body into a fresh T and
// returns the pointer (nil on error). Endpoints become one-liners. It is a
// free function (not a method) because Go does not allow generic methods.
func callT[T any](c *Client, ctx context.Context, op, method, path string, query url.Values, headers map[string]string, body any) (*T, error) {
	var out T
	if err := c.call(ctx, op, method, path, query, headers, body, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// actorHeaders builds the X-Actor-* headers for DELETE-style ops. THE single
// actor-forwarding channel for those ops (see the package comment): the token
// mode auth gate reads the acting actor from these headers and ignores the
// body, so headers must be the only channel.
func actorHeaders(actor Actor) map[string]string {
	return map[string]string{
		"X-Actor-Name": actor.Name,
		"X-Actor-Type": string(actor.Type),
	}
}

// authTokenFor resolves the bearer token for ONE request: a per-request
// context override (WithAuthToken) wins over the static construction-time
// token, so one shared client can forward many credentials. Both absent → ""
// and the caller sets no Authorization header at all (unchanged default).
func (c *Client) authTokenFor(ctx context.Context) string {
	if tok, ok := AuthTokenFromContext(ctx); ok {
		return tok
	}
	return c.token
}

// --- Projects -----------------------------------------------------------------

// ListProjects → GET /projects. Not paged; rows newest-first, each carrying
// per-status open task counts.
func (c *Client) ListProjects(ctx context.Context) (*ProjectList, error) {
	return callT[ProjectList](c, ctx, "ListProjects", http.MethodGet, "/projects", nil, nil, nil)
}

// CreateProject → POST /projects. 201 with the fresh project row (no counts).
func (c *Client) CreateProject(ctx context.Context, req CreateProjectRequest) (*Project, error) {
	return callT[Project](c, ctx, "CreateProject", http.MethodPost, "/projects", nil, nil, &req)
}

// GetProject → GET /projects/{id}. 200 with the project row.
func (c *Client) GetProject(ctx context.Context, id string) (*Project, error) {
	return callT[Project](c, ctx, "GetProject", http.MethodGet, "/projects/"+url.PathEscape(id), nil, nil, nil)
}

// UpdateProject → PUT /projects/{id}. 200 with the updated project row.
func (c *Client) UpdateProject(ctx context.Context, id string, req UpdateProjectRequest) (*Project, error) {
	return callT[Project](c, ctx, "UpdateProject", http.MethodPut, "/projects/"+url.PathEscape(id), nil, nil, &req)
}

// ProjectReport → GET /projects/{id}/report: the single-call project health
// digest (counts, live+expired claims, stalled doing-tasks, bottleneck
// blockers both directions, recently completed, per-assignee workload).
// stalledMinutes <= 0 omits the param (server default 60); since == "" omits it
// (server default now−24h; pass RFC3339 text when set).
func (c *Client) ProjectReport(ctx context.Context, id string, stalledMinutes int, since string) (*ProjectReport, error) {
	q := url.Values{}
	if stalledMinutes > 0 {
		q.Set("stalled_minutes", fmt.Sprintf("%d", stalledMinutes))
	}
	if since != "" {
		q.Set("since", since)
	}
	return callT[ProjectReport](c, ctx, "ProjectReport", http.MethodGet, "/projects/"+url.PathEscape(id)+"/report", q, nil, nil)
}

// --- Tasks --------------------------------------------------------------------

// ListTasks → GET /tasks. Canonical order (priority DESC → due ASC with undated
// last → created ASC) inside the offset/limit envelope. Zero filter fields add
// no query params; the server applies its own defaults (limit 20).
func (c *Client) ListTasks(ctx context.Context, f TaskFilter) (*TaskList, error) {
	return callT[TaskList](c, ctx, "ListTasks", http.MethodGet, "/tasks", taskFilterQuery(f), nil, nil)
}

// GetTask → GET /tasks/{id}: the one-call resume payload. commentLimit and
// eventLimit are 0 = "omit" (server defaults 10/20; maxima 50/100 clamp).
func (c *Client) GetTask(ctx context.Context, id string, commentLimit, eventLimit int) (*TaskDetail, error) {
	q := url.Values{}
	if commentLimit > 0 {
		q.Set("comment_limit", fmt.Sprintf("%d", commentLimit))
	}
	if eventLimit > 0 {
		q.Set("event_limit", fmt.Sprintf("%d", eventLimit))
	}
	return callT[TaskDetail](c, ctx, "GetTask", http.MethodGet, "/tasks/"+url.PathEscape(id), q, nil, nil)
}

// CreateTask → POST /tasks. 201 with the fresh row plus advisory duplicates.
func (c *Client) CreateTask(ctx context.Context, req CreateTaskRequest) (*CreateTaskResponse, error) {
	return callT[CreateTaskResponse](c, ctx, "CreateTask", http.MethodPost, "/tasks", nil, nil, &req)
}

// UpdateTask → PATCH /tasks/{id}. Version-guarded partial update; a stale
// version returns *APIError with status 409 and the version_conflict body
// (which carries the fresh row for rebasing).
func (c *Client) UpdateTask(ctx context.Context, id string, req UpdateTaskRequest) (*TaskSummary, error) {
	return callT[TaskSummary](c, ctx, "UpdateTask", http.MethodPatch, "/tasks/"+url.PathEscape(id), nil, nil, &req)
}

// ClaimTask → POST /tasks/{id}/claim. Atomic CAS: wins when the lease is free,
// expired (takeover), or held by the same named actor (renewal); a foreign
// active lease loses with *APIError status 409 and the claim-conflict body
// (holder + expires_at verbatim). ttlSec 0 = omit (server default 900s).
func (c *Client) ClaimTask(ctx context.Context, id string, actor Actor, ttlSec int) (*TaskSummary, error) {
	req := ClaimTaskRequest{Actor: actor}
	if ttlSec != 0 {
		v := ttlSec
		req.TTLSec = &v
	}
	return callT[TaskSummary](c, ctx, "ClaimTask", http.MethodPost, "/tasks/"+url.PathEscape(id)+"/claim", nil, nil, &req)
}

// ReleaseTask → POST /tasks/{id}/release. Holder-only against an active lease;
// a task with no lease at all is an idempotent no-op returning the fresh row.
func (c *Client) ReleaseTask(ctx context.Context, id string, actor Actor, note string) (*TaskSummary, error) {
	req := ReleaseTaskRequest{Actor: actor, Note: note}
	return callT[TaskSummary](c, ctx, "ReleaseTask", http.MethodPost, "/tasks/"+url.PathEscape(id)+"/release", nil, nil, &req)
}

// HeartbeatTask → POST /tasks/{id}/heartbeat. Extends the active self-lease by
// the stored TTL; bumps no version, emits no event. The fresh row doubles as
// the liveness answer.
func (c *Client) HeartbeatTask(ctx context.Context, id string, actor Actor) (*TaskSummary, error) {
	req := HeartbeatRequest{Actor: actor}
	return callT[TaskSummary](c, ctx, "HeartbeatTask", http.MethodPost, "/tasks/"+url.PathEscape(id)+"/heartbeat", nil, nil, &req)
}

// HandoffTask → POST /tasks/{id}/handoff. The atomic lease-conditional handoff:
// notes/assignee change + exactly one comment + the claim release land in a single
// transaction (200 {task,comment}). A foreign active lease → 409 naming the real
// holder+expiry; no active lease → 409 "not_claimed"; bad kind/receiver → 400.
func (c *Client) HandoffTask(ctx context.Context, id string, req HandoffRequest) (*HandoffResult, error) {
	return callT[HandoffResult](c, ctx, "HandoffTask", http.MethodPost, "/tasks/"+url.PathEscape(id)+"/handoff", nil, nil, &req)
}

// AddComment → POST /tasks/{id}/comments. 201 with the fresh comment row.
// Appends are NOT idempotent — a retry after a timeout may duplicate.
func (c *Client) AddComment(ctx context.Context, id string, req CommentRequest) (*Comment, error) {
	return callT[Comment](c, ctx, "AddComment", http.MethodPost, "/tasks/"+url.PathEscape(id)+"/comments", nil, nil, &req)
}

// UpdateNotes → PUT /tasks/{id}/notes. Replace-on-write of the whole blob; no
// version field in the request (single-writer scratchpad). Identical content is
// a no-op; a concurrent race may surface as 409 version_conflict.
func (c *Client) UpdateNotes(ctx context.Context, id string, actor Actor, notes string) (*TaskSummary, error) {
	req := NotesRequest{Actor: actor, Notes: notes}
	return callT[TaskSummary](c, ctx, "UpdateNotes", http.MethodPut, "/tasks/"+url.PathEscape(id)+"/notes", nil, nil, &req)
}

// --- Acceptance criteria ---------------------------------------------------------

// CompleteAC → PATCH /tasks/{id}/acceptance-criteria/{seq}. seq is the 1-based
// criterion sequence; unknown task OR unknown seq → 404. No version bump
// (child-row rule). Returns the updated AC row.
func (c *Client) CompleteAC(ctx context.Context, id string, seq int, req ACToggleRequest) (*AcceptanceCriterion, error) {
	path := fmt.Sprintf("/tasks/%s/acceptance-criteria/%d", url.PathEscape(id), seq)
	return callT[AcceptanceCriterion](c, ctx, "CompleteAC", http.MethodPatch, path, nil, nil, &req)
}

// AddAC → POST /tasks/{id}/acceptance-criteria. Appends a new criterion at
// next seq (max(seq)+1). 201 with the fresh AC row. Child-row rule: no task
// version bump.
func (c *Client) AddAC(ctx context.Context, id string, req ACAddRequest) (*AcceptanceCriterion, error) {
	path := fmt.Sprintf("/tasks/%s/acceptance-criteria", url.PathEscape(id))
	return callT[AcceptanceCriterion](c, ctx, "AddAC", http.MethodPost, path, nil, nil, &req)
}

// RemoveAC → DELETE /tasks/{id}/acceptance-criteria/{seq}. seq is the 1-based
// criterion sequence. 204 on success (no body). Unknown task OR unknown seq → 404.
// Child-row rule: no task version bump. Surviving criteria keep their seqs.
// The actor rides ONLY in the X-Actor-* headers (see the package comment).
func (c *Client) RemoveAC(ctx context.Context, id string, seq int, actor Actor) error {
	path := fmt.Sprintf("/tasks/%s/acceptance-criteria/%d", url.PathEscape(id), seq)
	return c.call(ctx, "RemoveAC", http.MethodDelete, path, nil, actorHeaders(actor), nil, nil)
}

// EditACText → PATCH /tasks/{id}/acceptance-criteria/{seq}. seq is the 1-based
// criterion sequence. Rewords the criterion text. 200 with the updated AC row.
// Child-row rule: no task version bump.
func (c *Client) EditACText(ctx context.Context, id string, seq int, req ACEditTextRequest) (*AcceptanceCriterion, error) {
	path := fmt.Sprintf("/tasks/%s/acceptance-criteria/%d", url.PathEscape(id), seq)
	return callT[AcceptanceCriterion](c, ctx, "EditACText", http.MethodPatch, path, nil, nil, &req)
}

// --- Artifacts -------------------------------------------------------------------

// AttachArtifact → POST /tasks/{id}/artifacts. 201 with the fresh artifact row.
// Appends are NOT idempotent.
func (c *Client) AttachArtifact(ctx context.Context, id string, req ArtifactRequest) (*Artifact, error) {
	return callT[Artifact](c, ctx, "AttachArtifact", http.MethodPost, "/tasks/"+url.PathEscape(id)+"/artifacts", nil, nil, &req)
}

// UploadArtifact uploads a file via POST /tasks/{id}/artifacts with multipart/form-data.
// Returns the created Artifact row (201).
//
// The multipart body builder is intentionally NOT the JSON funnel in this file:
// the wire format differs fundamentally (multipart vs JSON), so only the
// request/response plumbing is shared — send handles transport errors, the
// read-limit guard and the non-2xx → *APIError mapping exactly as for the JSON
// endpoints. The actor rides as multipart form fields (actor_name / actor_type),
// which is what the upload handler parses (see the package comment).
func (c *Client) UploadArtifact(ctx context.Context, id string, filename string, r io.Reader, kind, summary string, actor Actor) (*Artifact, error) {
	var body bytes.Buffer
	w := multipart.NewWriter(&body)

	part, err := w.CreateFormFile("file", filename)
	if err != nil {
		return nil, fmt.Errorf("UploadArtifact: create form file: %w", err)
	}
	if _, err := io.Copy(part, r); err != nil {
		return nil, fmt.Errorf("UploadArtifact: copy file body: %w", err)
	}

	if err := w.WriteField("kind", kind); err != nil {
		return nil, fmt.Errorf("UploadArtifact: write kind: %w", err)
	}
	if summary != "" {
		if err := w.WriteField("summary", summary); err != nil {
			return nil, fmt.Errorf("UploadArtifact: write summary: %w", err)
		}
	}
	if actor.Name != "" {
		if err := w.WriteField("actor_name", actor.Name); err != nil {
			return nil, fmt.Errorf("UploadArtifact: write actor_name: %w", err)
		}
		if err := w.WriteField("actor_type", string(actor.Type)); err != nil {
			return nil, fmt.Errorf("UploadArtifact: write actor_type: %w", err)
		}
	}
	if err := w.Close(); err != nil {
		return nil, fmt.Errorf("UploadArtifact: close multipart writer: %w", err)
	}

	u := c.base + apiPrefix + "/tasks/" + url.PathEscape(id) + "/artifacts"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u, &body)
	if err != nil {
		return nil, fmt.Errorf("UploadArtifact: building request: %w", err)
	}
	req.Header.Set("Content-Type", w.FormDataContentType())
	req.Header.Set("Accept", "application/json")
	if tok := c.authTokenFor(ctx); tok != "" {
		req.Header.Set("Authorization", "Bearer "+tok)
	}

	status, data, err := c.send("UploadArtifact", u, req)
	if err != nil {
		return nil, err
	}

	var out Artifact
	if err := json.Unmarshal(data, &out); err != nil {
		return nil, fmt.Errorf("UploadArtifact: decoding %d response: %w", status, err)
	}
	return &out, nil
}

// --- Relations -------------------------------------------------------------------

// RelateTasks → POST /tasks/{id}/relations (add). Upsert: a brand-new edge →
// 201; re-adding an existing identical edge → 200 with the same stored row and
// no event. A second, different parent → 409 parent_conflict.
func (c *Client) RelateTasks(ctx context.Context, id string, req RelationRequest) (*Relation, error) {
	return callT[Relation](c, ctx, "RelateTasks", http.MethodPost, "/tasks/"+url.PathEscape(id)+"/relations", nil, nil, &req)
}

// UnrelateTasks → DELETE /tasks/{id}/relations/{other_id}/{kind}. 204 on
// success (no body); the actor rides ONLY in the X-Actor-* headers (see the
// package comment) so the removal event records who removed it. Missing edge → 404.
func (c *Client) UnrelateTasks(ctx context.Context, id string, actor Actor, otherID, kind string) error {
	path := fmt.Sprintf("/tasks/%s/relations/%s/%s", url.PathEscape(id), url.PathEscape(otherID), url.PathEscape(kind))
	return c.call(ctx, "UnrelateTasks", http.MethodDelete, path, nil, actorHeaders(actor), nil, nil)
}

// --- Health ---------------------------------------------------------------------

// Health → GET /healthz — OUTSIDE the /api/v1 prefix (API.md) and never
// authenticated. A degraded upstream (DB ping failed) answers 503 and surfaces
// as *APIError with the degraded body — call sites that proxy health can
// re-emit it verbatim.
func (c *Client) Health(ctx context.Context) (*Health, error) {
	var out Health
	if err := c.callPath(ctx, "Health", http.MethodGet, "/healthz", nil, nil, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// --- Query helpers --------------------------------------------------------------

// taskFilterQuery renders TaskFilter as GET /tasks query params. Zero values
// are omitted entirely (the server applies its own defaults).
func taskFilterQuery(f TaskFilter) url.Values {
	q := url.Values{}
	set := func(k, v string) {
		if v != "" {
			q.Set(k, v)
		}
	}
	set("project_id", f.ProjectID)
	set("status", f.Status)
	set("assignee_name", f.AssigneeName)
	set("assignee_type", f.AssigneeType)
	if f.Archived {
		q.Set("archived", "true")
	}
	if f.Unblocked {
		q.Set("unblocked", "true")
	}
	set("search", f.Search)
	if f.Priority != nil {
		q.Set("priority", fmt.Sprintf("%d", *f.Priority))
	}
	set("parent_id", f.ParentID) // children of one task
	set("claimed_by", f.ClaimedBy)
	// Tri-state booleans render BOTH values (false is a real constraint, not
	// "absent"); nil stays absent.
	if f.Claimed != nil {
		q.Set("claimed", fmt.Sprintf("%t", *f.Claimed))
	}
	if f.ExpiredClaim != nil {
		q.Set("expired_claim", fmt.Sprintf("%t", *f.ExpiredClaim))
	}
	set("due_before", f.DueBefore)
	set("due_after", f.DueAfter)
	set("created_after", f.CreatedAfter)
	set("created_before", f.CreatedBefore)
	set("completed_after", f.CompletedAfter)
	set("completed_before", f.CompletedBefore)
	if f.Limit > 0 {
		q.Set("limit", fmt.Sprintf("%d", f.Limit))
	}
	if f.Offset > 0 {
		q.Set("offset", fmt.Sprintf("%d", f.Offset))
	}
	return q
}
