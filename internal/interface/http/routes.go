package httpapi

import "net/http"

const apiPrefix = "/api/v1"

// RegisterRoutes mounts the REST surface on mux. Patterns use Go 1.22's
// method+wildcard syntax, so the stdlib mux answers unknown methods with a
// proper 405 (Allow header) for free. This is the single place to read the
// whole API:
//
//	GET   /api/v1/projects              list projects + per-status open task counts
//	GET   /api/v1/projects/overview     cross-project progress overview + health rollups (?archived=, ?mine=created, ?stalled_minutes=)
//	POST  /api/v1/projects              create project → 201
//	GET   /api/v1/projects/{id}         get project (404 when unknown)
//	PUT   /api/v1/projects/{id}         update name/description
//	GET   /api/v1/projects/{id}/opencode/options  list reachable OpenCode agents and models for project
//	GET   /api/v1/projects/{id}/board   whole-project board snapshot (UI extra)
//	GET   /api/v1/projects/{id}/report  single-call project health digest: status/priority counts, live+expired claims, stalled doing-tasks, bottleneck blockers both directions, recently completed, per-assignee workload; ?stalled_minutes= & ?since= tune the windows (defaults 60 / now−24h)
//	GET   /api/v1/projects/{id}/report/history  UTC-aligned time-series of opened, completed, and cumulative_completed tasks; ?days= (default 30, max 90) & ?bucket=day|week (default day)
//	GET   /api/v1/projects/{id}/events  realtime SSE stream for the project; replays events missed since Last-Event-ID (header or ?last_event_id) on reconnect
//	GET   /api/v1/events                same stream scoped by ?project_id= (+ the same replay cursor)
//	GET    /api/v1/projects/{id}/members  stored members + derived owner {owner, members[]}; RAVN_SCOPING=membership only (403 reason=membership_scoping_disabled when off); any visible member may read
//	POST   /api/v1/projects/{id}/members  add or re-grant a member {username, role} → 201 created:true / 200 created:false; admin-or-owner gated; unknown username 404 (no auto-provision)
//	PATCH  /api/v1/projects/{id}/members/{username}  set an existing member's role {role} → 200; 404 not a member
//	DELETE /api/v1/projects/{id}/members/{username}  remove the stored membership row → 204; hierarchy + last-admin guards apply to all three verbs
//	GET   /api/v1/tasks                 list task summaries: filters + offset/limit pagination + total
//	POST  /api/v1/tasks                 create task (+ACs) → 201 with possible_duplicates advisory
//	GET   /api/v1/tasks/{id}            one-call resume payload (task+ACs+comments+artifacts+relations+events+blocked)
//	PATCH /api/v1/tasks/{id}            version-guarded partial update → 200 fresh task; 409 with current_version + current task
//	POST  /api/v1/tasks/{id}/claim      claim lease (CAS) → 200 fresh task doing; 409 claim_conflict (holder+expiry); 409 task_blocked (open blockers, override_blockers=true to bypass)
//	POST  /api/v1/tasks/{id}/release    release lease (holder-only) → 200 fresh task todo; 409 not the holder
//	POST  /api/v1/tasks/{id}/heartbeat  extend lease (keep-alive, no version bump) → 200 fresh task; 409 conflict
//	POST  /api/v1/tasks/{id}/handoff    atomic lease-conditional handoff (notes/assignee + one comment + release) → 200 {task,comment}; 409 claim_conflict / not_claimed; 400 bad kind
//	POST  /api/v1/tasks/{id}/comments   append typed comment → 201 comment
//	GET   /api/v1/tasks/{id}/comments   paged thread newest first + total (UI extra)
//	PUT   /api/v1/tasks/{id}/notes      replace notes blob (no base-version check) → 200 fresh task
//	POST  /api/v1/tasks/{id}/acceptance-criteria           append a new AC at next seq → 201 row; 400 empty text
//	PATCH /api/v1/tasks/{id}/acceptance-criteria/{seq}   toggle one AC, or reword it via "text" → 200 updated row; 404 unknown seq
//	DELETE /api/v1/tasks/{id}/acceptance-criteria/{seq}  remove one AC (actor required) → 204; 404 unknown task/seq
//	PUT   /api/v1/tasks/{id}/acceptance-criteria/reorder reorder criteria seqs → 200 updated rows; 400 invalid seqs (the ONLY canonical method; POST is rejected with 405 + Allow: PUT)
//	POST  /api/v1/tasks/{id}/artifacts  attach evidence → 201 artifact (evidence upload rides this route; no unprefixed alias)
//	DELETE /api/v1/tasks/{id}/artifacts/{artifact_id}  remove an artifact → 204 (actor required; no unprefixed alias)
//	GET   /artifacts/{id}                serve a stored artifact's bytes (media-serving route — the canonical media URL stored in artifact rows; no /api/v1 prefix by design)
//	GET   /api/v1/artifacts/{id}         same serve handler under the API surface (membership-gated when active)
//	POST  /api/v1/tasks/{id}/opencode/start  dispatch OpenCode autonomous session → 200 session_id + session_url; 409 conflict (archived/done) or claim_conflict (active foreign lease, checked BEFORE any OpenCode contact); 502 on upstream failure (created session deleted + claim released)
//	POST  /api/v1/tasks/{id}/relations  add edge (upsert) → 201 new / 200 re-add; 409 parent_conflict
//	DELETE /api/v1/tasks/{id}/relations/{other_id}/{kind}   remove edge → 204; 404 missing edge
func RegisterRoutes(mux *http.ServeMux, app *App) {
	mux.HandleFunc("GET "+apiPrefix+"/projects", app.handleListProjects)
	mux.HandleFunc("GET "+apiPrefix+"/projects/overview", app.handleProjectsOverview)
	mux.HandleFunc("POST "+apiPrefix+"/projects", app.handleCreateProject)
	mux.HandleFunc("GET "+apiPrefix+"/projects/{id}", app.handleGetProject)
	mux.HandleFunc("PUT "+apiPrefix+"/projects/{id}", app.handleUpdateProject)
	mux.HandleFunc("GET "+apiPrefix+"/projects/{id}/opencode/options", app.handleOpenCodeOptions)
	mux.HandleFunc("GET "+apiPrefix+"/projects/{id}/board", app.handleBoard)
	mux.HandleFunc("GET "+apiPrefix+"/projects/{id}/report", app.handleProjectReport)
	mux.HandleFunc("GET "+apiPrefix+"/projects/{id}/report/history", app.handleProjectReportHistory)
	mux.HandleFunc("GET "+apiPrefix+"/projects/{id}/events", app.handleProjectEvents)
	mux.HandleFunc("GET "+apiPrefix+"/events", app.handleEvents)

	// Membership management (multi-user epic T9). Gated to membership-scoped deployments:
	// every verb refuses with reason=membership_scoping_disabled when RAVN_SCOPING is off.
	mux.HandleFunc("GET "+apiPrefix+"/projects/{id}/members", app.handleListMembers)
	mux.HandleFunc("POST "+apiPrefix+"/projects/{id}/members", app.handleAddMember)
	mux.HandleFunc("PATCH "+apiPrefix+"/projects/{id}/members/{username}", app.handleUpdateMemberRole)
	mux.HandleFunc("DELETE "+apiPrefix+"/projects/{id}/members/{username}", app.handleRemoveMember)

	// Authentication (multi-user epic T3). /auth/login is public in multiuser mode; the rest
	// are gated by AuthGate and, for provisioning, require a shared-operator principal.
	mux.HandleFunc("POST "+apiPrefix+"/auth/login", app.handleAuthLogin)
	mux.HandleFunc("GET "+apiPrefix+"/auth/session", app.handleAuthSession)
	mux.HandleFunc("DELETE "+apiPrefix+"/auth/session", app.handleAuthSessionRevoke)
	mux.HandleFunc("POST "+apiPrefix+"/auth/accounts", app.handleAuthAccountCreate)
	mux.HandleFunc("POST "+apiPrefix+"/auth/tokens", app.handleAuthTokenMint)
	mux.HandleFunc("GET "+apiPrefix+"/auth/tokens", app.handleAuthTokenList)
	mux.HandleFunc("DELETE "+apiPrefix+"/auth/tokens/{id}", app.handleAuthTokenRevoke)

	mux.HandleFunc("GET "+apiPrefix+"/tasks", app.handleListTasks)
	mux.HandleFunc("POST "+apiPrefix+"/tasks", app.handleCreateTask)
	mux.HandleFunc("GET "+apiPrefix+"/tasks/{id}", app.handleGetTask)
	mux.HandleFunc("PATCH "+apiPrefix+"/tasks/{id}", app.handleUpdateTask)

	mux.HandleFunc("POST "+apiPrefix+"/tasks/{id}/claim", app.handleClaimTask)
	mux.HandleFunc("POST "+apiPrefix+"/tasks/{id}/release", app.handleReleaseTask)
	mux.HandleFunc("POST "+apiPrefix+"/tasks/{id}/heartbeat", app.handleHeartbeat)
	mux.HandleFunc("POST "+apiPrefix+"/tasks/{id}/handoff", app.handleHandoffTask)
	mux.HandleFunc("POST "+apiPrefix+"/tasks/{id}/comments", app.handleAddComment)
	mux.HandleFunc("GET "+apiPrefix+"/tasks/{id}/comments", app.handleListComments)
	mux.HandleFunc("PUT "+apiPrefix+"/tasks/{id}/notes", app.handleUpdateNotes)
	mux.HandleFunc("POST "+apiPrefix+"/tasks/{id}/acceptance-criteria", app.handleAddAC)
	mux.HandleFunc("PATCH "+apiPrefix+"/tasks/{id}/acceptance-criteria/{seq}", app.handleToggleAC)
	mux.HandleFunc("DELETE "+apiPrefix+"/tasks/{id}/acceptance-criteria/{seq}", app.handleRemoveAC)
	mux.HandleFunc("PUT "+apiPrefix+"/tasks/{id}/acceptance-criteria/reorder", app.handleReorderAC)
	// POST reorder is intentionally NOT registered: clients get a stdlib-mux
	// 405 with Allow: PUT (single canonical method per docs/API.md).
	mux.HandleFunc("POST "+apiPrefix+"/tasks/{id}/artifacts", app.handleAttachArtifact)
	// Unprefixed artifact routes are intentionally NOT registered — the /api/v1
	// surface (+ the media-serving route below) is the whole artifact API.
	mux.HandleFunc("DELETE "+apiPrefix+"/tasks/{id}/artifacts/{artifact_id}", app.handleRemoveArtifact)
	// Media-serving route: stored artifact refs are "/artifacts/{id}" (the SPA
	// renders them directly and e2e fetches them unprefixed), so this stays
	// unprefixed BY DESIGN — it is not an API alias. Same handler as the
	// /api/v1 variant below.
	mux.HandleFunc("GET /artifacts/{id}", app.handleGetArtifact)
	mux.HandleFunc("GET "+apiPrefix+"/artifacts/{id}", app.handleGetArtifact)
	mux.HandleFunc("POST "+apiPrefix+"/tasks/{id}/opencode/start", app.handleOpenCodeStart)
	mux.HandleFunc("POST "+apiPrefix+"/tasks/{id}/relations", app.handleAddRelation)
	mux.HandleFunc("DELETE "+apiPrefix+"/tasks/{id}/relations/{other_id}/{kind}", app.handleRemoveRelation)
}
