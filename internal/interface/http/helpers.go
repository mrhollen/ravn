package httpapi

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/mrhollen/ravn/internal/application"
	"github.com/mrhollen/ravn/internal/domain"
)

// maxJSONBodyBytes caps every JSON request body at 1MB. Bodies are wrapped in
// http.MaxBytesReader so an oversized stream fails with *http.MaxBytesError
// (mapped to 413 Payload Too Large) instead of being silently truncated into a
// "malformed JSON" 400, and so net/http closes the connection (requestTooLarge)
// rather than draining the rest of an oversized payload in the background.
const maxJSONBodyBytes = 1 << 20

// decodeJSON decodes the request body into v. Non-empty bodies must have
// Content-Type: application/json (or media type application/json with parameters),
// returning 415 ({"error":"unsupported_media_type"}) if mismatched.
// Malformed JSON or a missing body is a 400 ({"error":"invalid_input"})
// and the handler returns false.
func decodeJSON(w http.ResponseWriter, r *http.Request, v any) bool {
	if r.Body != nil && r.Body != http.NoBody {
		r.Body = http.MaxBytesReader(w, r.Body, maxJSONBodyBytes)
	}

	hasBody := false
	if r.Body != nil && r.Body != http.NoBody {
		if r.ContentLength > 0 {
			hasBody = true
		} else {
			var buf [1]byte
			n, _ := r.Body.Read(buf[:])
			if n > 0 {
				hasBody = true
				r.Body = struct {
					io.Reader
					io.Closer
				}{
					Reader: io.MultiReader(bytes.NewReader(buf[:n]), r.Body),
					Closer: r.Body,
				}
			}
		}
	}

	if !hasBody {
		writeJSONError(w, http.StatusBadRequest, map[string]any{
			"error":   ErrCodeInvalidInput,
			"message": "malformed JSON body: unexpected EOF",
		})
		return false
	}

	ct := r.Header.Get("Content-Type")
	mediaType, _, err := mime.ParseMediaType(ct)
	if err != nil || mediaType != "application/json" {
		writeJSONError(w, http.StatusUnsupportedMediaType, map[string]any{
			"error":   ErrCodeUnsupportedMediaType,
			"message": "Content-Type must be application/json",
		})
		return false
	}

	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			writeJSONError(w, http.StatusRequestEntityTooLarge, map[string]any{
				"error":   ErrCodePayloadTooLarge,
				"message": fmt.Sprintf("request body exceeds the %d byte limit", maxJSONBodyBytes),
			})
			return false
		}
		writeJSONError(w, http.StatusBadRequest, map[string]any{
			"error":   ErrCodeInvalidInput,
			"message": "malformed JSON body: " + err.Error(),
		})
		return false
	}
	return true
}

// decodeOptionalJSON decodes the request body into v if present. If the request
// body is empty (nil, http.NoBody, or 0 bytes / whitespace only), it returns
// (false, true) without modifying v. If a non-empty body is present, it enforces
// that Content-Type is application/json (or media type application/json with parameters),
// returning 415 ({"error":"unsupported_media_type"}) if mismatched.
// Misspelled or unknown fields, or malformed JSON return 400 ({"error":"invalid_input"})
// and the function returns (false, false). On success, it returns (true, true).
func decodeOptionalJSON(w http.ResponseWriter, r *http.Request, v any) (hasBody bool, ok bool) {
	if r.Body == nil || r.Body == http.NoBody || r.ContentLength == 0 {
		return false, true
	}

	r.Body = http.MaxBytesReader(w, r.Body, maxJSONBodyBytes)
	rawBody, err := io.ReadAll(r.Body)
	if err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			writeJSONError(w, http.StatusRequestEntityTooLarge, map[string]any{
				"error":   ErrCodePayloadTooLarge,
				"message": fmt.Sprintf("request body exceeds the %d byte limit", maxJSONBodyBytes),
			})
			return false, false
		}
		writeJSONError(w, http.StatusBadRequest, map[string]any{
			"error":   ErrCodeInvalidInput,
			"message": "unreadable request body: " + err.Error(),
		})
		return false, false
	}

	if len(strings.TrimSpace(string(rawBody))) == 0 {
		return false, true
	}

	ct := r.Header.Get("Content-Type")
	mediaType, _, err := mime.ParseMediaType(ct)
	if err != nil || mediaType != "application/json" {
		writeJSONError(w, http.StatusUnsupportedMediaType, map[string]any{
			"error":   ErrCodeUnsupportedMediaType,
			"message": "Content-Type must be application/json",
		})
		return false, false
	}

	dec := json.NewDecoder(bytes.NewReader(rawBody))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		writeJSONError(w, http.StatusBadRequest, map[string]any{
			"error":   ErrCodeInvalidInput,
			"message": "malformed JSON body: " + err.Error(),
		})
		return false, false
	}

	return true, true
}

// parseBoundaryID validates a non-empty ID-shaped boundary value (path
// segment, query param, body field) with the domain format check BEFORE it can
// reach a use case or storage. Malformed values get a 400 invalid_input whose
// message is domain.ParseID's verbatim; call sites keep their own "missing"
// handling for empty values (their messages name the specific parameter).
func parseBoundaryID(w http.ResponseWriter, raw string) (domain.ID, bool) {
	id, err := domain.ParseID(raw)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, map[string]any{
			"error":   ErrCodeInvalidInput,
			"message": err.Error(),
		})
		return "", false
	}
	return id, true
}

// pathID extracts and validates the {id} path parameter. ULIDs are plain
// strings on the wire; a missing id is malformed input (400), as is one that
// fails the domain format check (boundary validation — never forwarded to
// storage), while any other unknown-but-well-formed value reaches the use
// case, which answers 404 when unknown.
func pathID(w http.ResponseWriter, r *http.Request) (domain.ID, bool) {
	id := domain.ID(r.PathValue("id"))
	if id.IsZero() {
		writeJSONError(w, http.StatusBadRequest, map[string]any{
			"error":   ErrCodeInvalidInput,
			"message": "missing path id",
		})
		return "", false
	}
	return parseBoundaryID(w, string(id))
}

// --- list_tasks query parameters --------------------------------------------------
//
// Pagination: OFFSET + LIMIT (the shape TaskFilter already carries; no
// page/page-per-page indirection). Defaults and caps match the use-case
// constants — limit defaults to 20 and is clamped to 100, offset defaults to 0.
// The response envelope echoes the effective limit/offset plus `total` (row
// count before paging), so clients can compute how many pages remain.
//
// Filters (all optional; unknown params are ignored):
//
//	project_id    ULID — restrict to one project
//	status        todo|doing|done (other values → 400)
//	assignee      durable assignee NAME (alias of assignee_name)
//	assignee_name durable assignee name
//	assignee_type human|agent (other values → 400)
//	archived      true lists archived tasks; default false = open only
//	unblocked     true keeps only tasks with no open blocker
//	search        case-insensitive substring over title+description+notes (alias: q)
//	priority      exact match, 0–5 (out of range → 400)
//	due_before    RFC3339 — due_at strictly before this instant (undated never matches)
//	due_after     RFC3339 — due_at at or after this instant (undated never matches)
//	created_after / created_before  RFC3339 window over creation time
//	completed_since (alias of completed_after) / completed_before  RFC3339 window
//	limit         default 20, max 100; offset defaults to 0. limit <= 0 → 400.

func parseBoolFlag(q interface{ Get(key string) string }, name string) bool {
	switch q.Get(name) {
	case "true", "1":
		return true
	default:
		return false
	}
}

// parseTristateBool parses an OPTIONAL boolean filter that must distinguish
// three states: absent (nil — unconstrained), explicit true, explicit false.
// Only "true"/"1" and "false"/"0" are accepted; anything else is malformed →
// domain.ErrInvalid (→ 400), per the list contract ("any malformed value →
// 400"). parseBoolFlag cannot express this because its default conflates
// absent with false.
func parseTristateBool(q urlValues, name string) (*bool, error) {
	v := q.Get(name)
	switch v {
	case "":
		return nil, nil
	case "true", "1":
		t := true
		return &t, nil
	case "false", "0":
		f := false
		return &f, nil
	default:
		return nil, fmt.Errorf("%w: %s must be a boolean (\"true\" or \"false\"), got %q", domain.ErrInvalid, name, v)
	}
}

// parseTaskFilter translates GET /tasks query parameters into a TaskFilter.
// Any malformed value yields domain.ErrInvalid (→ 400 via writeAppError).
func parseTaskFilter(q urlValues) (application.TaskFilter, error) {
	f := application.TaskFilter{}

	if v := q.Get("project_id"); v != "" {
		pid, err := domain.ParseID(v) // boundary format check before the use case
		if err != nil {
			return f, err
		}
		f.ProjectID = pid
	}
	if v := q.Get("status"); v != "" {
		st := domain.Status(v)
		if !st.IsCanonical() {
			return f, fmt.Errorf("%w: unknown status %q (expected todo, doing or done)", domain.ErrInvalid, v)
		}
		f.Status = st
	}

	name := q.Get("assignee_name")
	if name == "" {
		name = q.Get("assignee") // documented alias
	}
	f.AssigneeName = name
	if v := q.Get("assignee_type"); v != "" {
		at := domain.ActorType(v)
		if !at.Valid() {
			return f, fmt.Errorf("%w: assignee_type must be \"human\" or \"agent\", got %q", domain.ErrInvalid, v)
		}
		f.AssigneeType = at
	}

	f.Archived = parseBoolFlag(q, "archived")
	f.UnblockedOnly = parseBoolFlag(q, "unblocked")

	var err error
	if v := q.Get("parent_id"); v != "" { // children of one task (stored 'child' edge)
		pid, perr := domain.ParseID(v) // boundary format check before the use case
		if perr != nil {
			return f, perr
		}
		f.ParentID = pid
	}
	if f.Claimed, err = parseTristateBool(q, "claimed"); err != nil {
		return f, err
	}
	f.ClaimedBy = q.Get("claimed_by") // exact match on the EPHEMERAL holder name
	if f.ExpiredClaim, err = parseTristateBool(q, "expired_claim"); err != nil {
		return f, err
	}

	f.Q = q.Get("search")
	if f.Q == "" {
		f.Q = q.Get("q") // documented alias (ARCHITECTURE §5 spelling)
	}

	if v := q.Get("priority"); v != "" {
		p, err := strconv.Atoi(v)
		if err != nil || p < 0 || p > 5 {
			return f, fmt.Errorf("%w: priority must be an integer between 0 and 5, got %q", domain.ErrInvalid, v)
		}
		pr := domain.Priority(p)
		f.Priority = &pr
	}

	if f.DueBefore, err = parseTimeParam(q.Get("due_before"), "due_before"); err != nil {
		return f, err
	}
	if f.DueAfter, err = parseTimeParam(q.Get("due_after"), "due_after"); err != nil {
		return f, err
	}
	if f.CreatedAfter, err = parseTimeParam(q.Get("created_after"), "created_after"); err != nil {
		return f, err
	}
	if f.CreatedBefore, err = parseTimeParam(q.Get("created_before"), "created_before"); err != nil {
		return f, err
	}

	completedAfter := q.Get("completed_since")
	if completedAfter == "" {
		completedAfter = q.Get("completed_after") // §5 spelling; completed_since is an alias of it
	}
	if f.CompletedAfter, err = parseTimeParam(completedAfter, "completed_since"); err != nil {
		return f, err
	}
	if f.CompletedBefore, err = parseTimeParam(q.Get("completed_before"), "completed_before"); err != nil {
		return f, err
	}

	limit := application.DefaultListLimit
	if v := q.Get("limit"); v != "" {
		limit, err = strconv.Atoi(v)
		if err != nil || limit <= 0 {
			return f, fmt.Errorf("%w: limit must be a positive integer, got %q", domain.ErrInvalid, v)
		}
		if limit > application.MaxListLimit {
			limit = application.MaxListLimit // clamped, not rejected (use-case contract)
		}
		f.Limit = limit
	} else {
		f.Limit = application.DefaultListLimit
	}

	offset := 0
	if v := q.Get("offset"); v != "" {
		offset, err = strconv.Atoi(v)
		if err != nil || offset < 0 {
			return f, fmt.Errorf("%w: offset must be a non-negative integer, got %q", domain.ErrInvalid, v)
		}
	}
	f.Offset = offset

	return f, nil
}

// urlValues is the query-value surface parseTaskFilter needs (url.Values
// satisfies it; keeps the helper trivially testable).
type urlValues interface{ Get(key string) string }

func parseTimeParam(v, name string) (*time.Time, error) {
	if v == "" {
		return nil, nil
	}
	t, err := time.Parse(time.RFC3339Nano, v)
	if err != nil {
		t, err = time.Parse(time.RFC3339, v)
	}
	if err != nil {
		return nil, fmt.Errorf("%w: %s must be RFC3339 (e.g. 2026-09-25T18:00:00Z), got %q", domain.ErrInvalid, name, v)
	}
	t = t.UTC()
	return &t, nil
}

// parsePageParams translates the offset/limit query params of paged child-row
// reads (GET /tasks/{id}/comments). Same policy as list_tasks: limit defaults
// to 20 and is clamped to 100 (values above the cap are NOT an error); offset
// defaults to 0. The returned values are the EFFECTIVE ones — echo them in the
// response envelope like list_tasks does. Malformed input → domain.ErrInvalid
// (→ 400).
func parsePageParams(q urlValues) (limit, offset int, err error) {
	limit = application.DefaultListLimit
	if v := q.Get("limit"); v != "" {
		limit, err = strconv.Atoi(v)
		if err != nil || limit <= 0 {
			return 0, 0, fmt.Errorf("%w: limit must be a positive integer, got %q", domain.ErrInvalid, v)
		}
		if limit > application.MaxListLimit {
			limit = application.MaxListLimit // clamped, not rejected (use-case contract)
		}
	}
	offset = 0
	if v := q.Get("offset"); v != "" {
		offset, err = strconv.Atoi(v)
		if err != nil || offset < 0 {
			return 0, 0, fmt.Errorf("%w: offset must be a non-negative integer, got %q", domain.ErrInvalid, v)
		}
	}
	return limit, offset, nil
}

// parseTailLimit parses the optional "tail" limits on detail reads
// (comment_limit / event_limit). Absent or non-positive selects the use-case
// default; values above the cap are clamped by the use case. Negative or
// non-numeric input is a 400.
func parseTailLimit(v, name string) (int, error) {
	if v == "" {
		return 0, nil // zero = "use the documented default" (handled by the use case)
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < 0 {
		return 0, fmt.Errorf("%w: %s must be a non-negative integer, got %q", domain.ErrInvalid, name, v)
	}
	return n, nil
}

// parseClampedPositiveInt parses an optional positive integer query parameter.
// An empty string selects def. Non-numeric or <= 0 values fail with
// domain.ErrInvalid (→ 400 invalid_input). Values above max are clamped to max
// rather than rejected (same convention as parsePageParams).
func parseClampedPositiveInt(v, name string, def, max int) (int, error) {
	if v == "" {
		return def, nil
	}
	n, err := strconv.Atoi(v)
	if err != nil || n <= 0 {
		return 0, fmt.Errorf("%w: %s must be a positive integer, got %q", domain.ErrInvalid, name, v)
	}
	if n > max {
		n = max
	}
	return n, nil
}

// parseReportBucket parses the optional ?bucket query parameter for report
// history. Empty selects ReportBucketDay ("day"); only "day" or "week" are
// accepted (else domain.ErrInvalid → 400 invalid_input).
func parseReportBucket(v string) (application.ReportBucket, error) {
	if v == "" {
		return application.ReportBucketDay, nil
	}
	switch application.ReportBucket(v) {
	case application.ReportBucketDay, application.ReportBucketWeek:
		return application.ReportBucket(v), nil
	default:
		return "", fmt.Errorf("%w: bucket must be \"day\" or \"week\", got %q", domain.ErrInvalid, v)
	}
}

// extractActor extracts actor metadata for requests where actor can be supplied
// via body, request headers (X-Actor-Name, X-Actor-Type), or query parameters
// (actor_name, actor_type, or actor). Returns actorInput and true if an actor was found.
func extractActor(r *http.Request, bodyActor actorInput) (actorInput, bool) {
	if strings.TrimSpace(bodyActor.Name) != "" {
		return bodyActor, true
	}
	if name := strings.TrimSpace(r.Header.Get("X-Actor-Name")); name != "" {
		t := strings.TrimSpace(r.Header.Get("X-Actor-Type"))
		return actorInput{Name: name, Type: t}, true
	}
	if name := strings.TrimSpace(r.URL.Query().Get("actor_name")); name != "" {
		t := strings.TrimSpace(r.URL.Query().Get("actor_type"))
		return actorInput{Name: name, Type: t}, true
	}
	if name := strings.TrimSpace(r.URL.Query().Get("actor")); name != "" {
		t := strings.TrimSpace(r.URL.Query().Get("actor_type"))
		return actorInput{Name: name, Type: t}, true
	}
	return actorInput{}, false
}
