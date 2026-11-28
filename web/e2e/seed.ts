// ============================================================================
// web/e2e/seed.ts — shared typed REST seeding helpers for the e2e suite.
//
// Every spec talks to the same small JSON API: fixtures.ts provides one
// ravn-server per worker with an ephemeral DB (or a test-scoped
// isolatedServer). Seed layers used to be re-implemented per spec as raw
// fetch() blocks or local postJson/patchJson/apiJson copies — dozens of
// divergent variants that all did the same thing: build JSON headers, send
// a body, check res.ok, parse the row back.
//
// This module is the shared layer:
//   apiJson            raw primitive (headers + ok-check + parse) for odd endpoints
//   seedProject / seedTask(s)  typed scaffolding with shape assertions
//   getTask / patchTask / setTaskStatus  version-guarded task mutation
//   claimTask / postComment / relateTask / completeAcceptanceCriterion
//   setNotes / attachArtifact      child-row operations
//
// Contract notes:
//  - Unique project names (randomUUID()) stay the spec's job, per AGENTS.md.
//  - The worker-scoped `serverUrl` fixture (or isolatedServer.url) is always
//    passed explicitly as the first argument — never a module global here.
//  - Helpers THROW on !ok with the status + response snippet so seed failures
//    fail fast and readable, instead of surfacing later as cryptic UI asserts.
//    A spec that ASSERTS a specific non-2xx status (e.g. auth 401/403 flows)
//    must keep its own raw fetch — the helpers are scaffolding, not assertion
//    substitutes. login-scoping / members-management / sse-scoping rely on
//    that and intentionally stay inline.
// ============================================================================

/** Actor identity passed as the `actor` field of API seed calls. */
export type Actor = { name: string; type?: 'human' | 'agent' };

/** Default actor for seed calls that do not pass one (spec boilerplate convention). */
export const SEED_ACTOR: Actor = { name: 'e2e-seed', type: 'agent' };

// Loosely-typed row shapes — these are scaffolding contracts, not schemas.
// Keep them permissive; specs read the fields they seed.
export interface ProjectRow {
  id: string;
  name?: string;
  description?: string;
  [k: string]: any;
}
export interface TaskRow {
  id: string;
  version?: number;
  title?: string;
  status?: string;
  [k: string]: any;
}

/** Accepted anywhere a row id is expected (pass the row or its id). */
export type RowId = string | { id: string };

const idOf = (row: RowId): string => (typeof row === 'string' ? row : row.id);

interface BaseOptions {
  /** Bearer token for token-required mode (RAVN_TOKEN via isolatedServerEnv). */
  token?: string;
}

/**
 * Core JSON primitive shared by every helper below and usable directly for
 * endpoints without a dedicated wrapper:
 *  - POST/PATCH/PUT default to application/json when a body is given (stringified)
 *  - throws with the status + response snippet on non-2xx
 *  - returns parsed JSON, or undefined for an empty body (e.g. 204 No Content)
 */
export async function apiJson<T = any>(
  url: string,
  opts: BaseOptions & { method?: 'GET' | 'POST' | 'PATCH' | 'PUT' | 'DELETE'; body?: unknown } = {},
): Promise<T> {
  const method = opts.method ?? (opts.body === undefined ? 'GET' : 'POST');
  const headers: Record<string, string> = {};
  if (opts.body !== undefined) headers['Content-Type'] = 'application/json';
  if (opts.token) headers.Authorization = `Bearer ${opts.token}`;

  const res = await fetch(url, {
    method,
    headers,
    body: opts.body === undefined ? undefined : JSON.stringify(opts.body),
  });
  if (!res.ok) {
    let snippet = '';
    try {
      snippet = (await res.text()).slice(0, 400);
    } catch {
      // response had no readable body
    }
    throw new Error(`${method} ${new URL(url).pathname} -> ${res.status}${snippet ? `: ${snippet}` : ''}`);
  }
  const text = await res.text();
  return (text ? JSON.parse(text) : undefined) as T;
}

/** POST /tasks returns `{ task, possible_duplicates }` while PATCH/claim
 *  return a bare row — normalize to the bare TaskRow either way. */
function unwrapTaskRow(json: any): TaskRow {
  const row = json && typeof json === 'object' ? (json.task ?? json) : json;
  if (!row?.id) {
    throw new Error(`seed helper: expected a task row with an id, got ${JSON.stringify(json).slice(0, 200)}`);
  }
  return row as TaskRow;
}

/** POST /projects — create a project; asserts the returned row carries an id. */
export async function seedProject(
  serverUrl: string,
  name: string,
  opts: BaseOptions & { description?: string; actor?: Actor } = {},
): Promise<ProjectRow> {
  const proj = await apiJson<ProjectRow>(`${serverUrl}/api/v1/projects`, {
    method: 'POST',
    body: { name, description: opts.description, actor: opts.actor ?? SEED_ACTOR },
    token: opts.token,
  });
  if (!proj?.id) throw new Error(`seedProject: no id in response for "${name}"`);
  return proj;
}

/** POST /tasks — create a task; asserts the `{ task }` row carries an id. */
export async function seedTask(
  serverUrl: string,
  project: RowId,
  fields: { title: string; [k: string]: any } & BaseOptions,
): Promise<TaskRow> {
  const { token, ...rest } = fields;
  const data = await apiJson<{ task?: TaskRow }>(`${serverUrl}/api/v1/tasks`, {
    method: 'POST',
    body: { project_id: idOf(project), ...rest, actor: rest.actor ?? SEED_ACTOR },
    token,
  });
  if (!data?.task?.id) throw new Error(`seedTask: no task.id in response for "${fields.title}"`);
  return data.task;
}

/** Create several tasks; returns rows in input order. */
export async function seedTasks(
  serverUrl: string,
  project: RowId,
  fields: Array<{ title: string; [k: string]: any } & BaseOptions>,
): Promise<TaskRow[]> {
  const out: TaskRow[] = [];
  for (const f of fields) out.push(await seedTask(serverUrl, project, f));
  return out;
}

/** GET /tasks/:id — full task detail row. */
export async function getTask(serverUrl: string, task: RowId, opts: BaseOptions = {}): Promise<any> {
  return apiJson(`${serverUrl}/api/v1/tasks/${idOf(task)}`, { method: 'GET', token: opts.token });
}

/** PATCH /tasks/:id — version-guarded partial update (body must carry `version` + `actor`). */
export async function patchTask(
  serverUrl: string,
  task: RowId,
  body: Record<string, any>,
  opts: BaseOptions = {},
): Promise<TaskRow> {
  return unwrapTaskRow(await apiJson(`${serverUrl}/api/v1/tasks/${idOf(task)}`, { method: 'PATCH', body, token: opts.token }));
}

/**
 * Move a task through the legal status chain (todo -> doing -> done; direct
 * todo -> done is NOT a valid transition). Re-reads the row first so the
 * optimistic-concurrency version is always fresh. No-op if already at target.
 */
export async function setTaskStatus(
  serverUrl: string,
  task: RowId,
  target: 'doing' | 'done',
  opts: { actor?: Actor } & BaseOptions = {},
): Promise<TaskRow> {
  const actor = opts.actor ?? SEED_ACTOR;
  let current: any = await getTask(serverUrl, task, { token: opts.token });
  if (current.status === target) return current as TaskRow;
  if (target === 'done' && current.status !== 'doing') {
    current = await patchTask(serverUrl, idOf(task), { actor, version: current.version, status: 'doing' }, { token: opts.token });
  }
  return patchTask(serverUrl, idOf(task), { actor, version: current.version, status: target }, { token: opts.token });
}

/** POST /tasks/:id/claim — take a claim lease; returns the task summary row. */
export async function claimTask(
  serverUrl: string,
  task: RowId,
  opts: { actor?: Actor; ttl_sec?: number } & BaseOptions = {},
): Promise<TaskRow> {
  const body: Record<string, any> = { actor: opts.actor ?? SEED_ACTOR };
  if (opts.ttl_sec !== undefined) body.ttl_sec = opts.ttl_sec;
  return unwrapTaskRow(await apiJson(`${serverUrl}/api/v1/tasks/${idOf(task)}/claim`, { method: 'POST', body, token: opts.token }));
}

/** POST /tasks/:id/comments — append a typed comment. */
export async function postComment(
  serverUrl: string,
  task: RowId,
  kind: 'progress' | 'question' | 'decision' | 'handoff' | 'note',
  body: string,
  opts: { actor?: Actor } & BaseOptions = {},
): Promise<any> {
  return apiJson(`${serverUrl}/api/v1/tasks/${idOf(task)}/comments`, {
    method: 'POST',
    body: { actor: opts.actor ?? SEED_ACTOR, kind, body },
    token: opts.token,
  });
}

/** POST /tasks/:id/relations — add a relation edge between two tasks. */
export async function relateTask(
  serverUrl: string,
  task: RowId,
  other: RowId,
  kind: 'child' | 'parent' | 'blocked-by' | 'duplicate-of' | 'related',
  opts: { actor?: Actor } & BaseOptions = {},
): Promise<any> {
  return apiJson(`${serverUrl}/api/v1/tasks/${idOf(task)}/relations`, {
    method: 'POST',
    body: { actor: opts.actor ?? SEED_ACTOR, other_id: idOf(other), kind },
    token: opts.token,
  });
}

/** PATCH /tasks/:id/acceptance-criteria/:seq — check off one criterion. */
export async function completeAcceptanceCriterion(
  serverUrl: string,
  task: RowId,
  seq: number,
  opts: { actor?: Actor; note?: string } & BaseOptions = {},
): Promise<any> {
  return apiJson(`${serverUrl}/api/v1/tasks/${idOf(task)}/acceptance-criteria/${seq}`, {
    method: 'PATCH',
    body: { actor: opts.actor ?? SEED_ACTOR, done: true, ...(opts.note ? { note: opts.note } : {}) },
    token: opts.token,
  });
}

/** PUT /tasks/:id/notes — replace the notes blob. */
export async function setNotes(
  serverUrl: string,
  task: RowId,
  notes: string,
  opts: { actor?: Actor } & BaseOptions = {},
): Promise<any> {
  return apiJson(`${serverUrl}/api/v1/tasks/${idOf(task)}/notes`, {
    method: 'PUT',
    body: { actor: opts.actor ?? SEED_ACTOR, notes },
    token: opts.token,
  });
}

/** POST /tasks/:id/artifacts — attach a typed artifact to a task. */
export async function attachArtifact(
  serverUrl: string,
  task: RowId,
  fields: { kind: string; ref?: string; summary?: string; [k: string]: any } & BaseOptions,
  opts: { actor?: Actor } = {},
): Promise<any> {
  const { token, ...rest } = fields;
  return apiJson(`${serverUrl}/api/v1/tasks/${idOf(task)}/artifacts`, {
    method: 'POST',
    body: { actor: opts.actor ?? SEED_ACTOR, ...rest },
    token: token ?? opts.token,
  });
}
