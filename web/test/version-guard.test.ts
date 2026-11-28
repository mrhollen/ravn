// Unit tests for the shared 409 version-conflict rebase + retry-once engine
// (web/src/modules/version-guard.ts). The helper is pure — every collaborator
// is injected as a VersionGuardOpts callback, so these tests exercise the full
// outcome matrix (saved / retried-once / still-conflicting / failed@input|
// fetch|rebuild|retry) without touching api, deps or any DOM global.

import test from "node:test";
import assert from "node:assert/strict";

import { ApiError } from "../src/api.ts";
import { handleVersionConflict } from "../src/modules/version-guard.ts";
import type { TaskDetail, TaskSummary, UpdateTaskReq } from "../src/types.ts";

// ------------------------------------------------------------- test fixtures
/** Minimal valid TaskSummary (the PATCH response shape the API returns). */
function makeSummary(overrides: Partial<TaskSummary> = {}): TaskSummary {
  return {
    id: "T1",
    title: "t",
    status: "todo",
    priority: 0,
    version: 1,
    created_at: "2026-01-01T00:00:00Z",
    updated_at: "2026-01-01T00:00:00Z",
    ...overrides,
  };
}

/** Minimal valid TaskDetail (the GET /tasks/{id} resume payload). Overrides
 *  win over every default, including the summary fields. */
function makeDetail(overrides: Partial<TaskDetail> = {}): TaskDetail {
  return {
    ...makeSummary(),
    project_id: "P1",
    description: "",
    notes: "",
    archived: false,
    blocked: false,
    blockers: [],
    acceptance_criteria: [],
    comments: [],
    artifacts: [],
    relations: [],
    events: [],
    ...overrides,
  };
}

/** The exact error shape that trips the rebase discipline. */
function versionConflict(currentVersion = 2): ApiError {
  return new ApiError(409, {
    error: "version_conflict",
    current_version: currentVersion,
    current: makeSummary({ version: currentVersion }),
  });
}

/** Default opt set for the full rebase+retry path; individual tests override. */
function defaultOpts() {
  const calls: string[] = [];
  let fresh: TaskDetail = makeDetail({ version: 2 });
  const opts = {
    fetchFresh: async () => {
      calls.push("fetch");
      return fresh;
    },
    onFresh: (f: TaskDetail) => {
      calls.push("onFresh");
    },
    alreadyApplied: (_f: TaskDetail) => {
      calls.push("alreadyApplied");
      return false;
    },
    rebuild: (f: TaskDetail): UpdateTaskReq => {
      calls.push("rebuild");
      return { actor: { name: "tester", type: "agent" }, version: f.version, title: "t2" };
    },
    save: async (req: UpdateTaskReq) => {
      calls.push("save");
      return makeSummary({ version: req.version + 1 });
    },
  };
  return { opts, calls, setFresh: (f: TaskDetail) => void (fresh = f) };
}

// ------------------------------------------------------------------- outcomes
test("non-version-conflict input → failed@input, NOTHING else is touched", async () => {
  const { opts, calls } = defaultOpts();
  const boom = new ApiError(500, { error: "internal", message: "nope" });
  const r = await handleVersionConflict(opts, boom);
  assert.deepEqual(r, { outcome: "failed", error: boom, phase: "input" });
  assert.deepEqual(calls, [], "re-read never happens for a non-conflict");
});

test("a claim-conflict 409 is NOT a version conflict → failed@input", async () => {
  const { opts, calls } = defaultOpts();
  const cc = new ApiError(409, {
    error: "claim_conflict",
    holder: { name: "someone", type: "human" },
  });
  const r = await handleVersionConflict(opts, cc);
  assert.equal(r.outcome, "failed");
  if (r.outcome === "failed") assert.equal(r.phase, "input");
  assert.deepEqual(calls, []);
});

test("conflict → re-read + retry ONCE → retried-once with fresh row + response", async () => {
  const { opts, calls } = defaultOpts();
  let rebuilt: UpdateTaskReq | null = null;
  let savedArg: UpdateTaskReq | null = null;
  const wrapped = {
    ...opts,
    rebuild: ((f: TaskDetail) => {
      rebuilt = opts.rebuild(f);
      return rebuilt;
    }) as typeof opts.rebuild,
    save: async (req: UpdateTaskReq) => {
      savedArg = req;
      return opts.save(req);
    },
  };
  const r = await handleVersionConflict(wrapped, versionConflict(2));

  assert.equal(r.outcome, "retried-once");
  if (r.outcome === "retried-once") {
    assert.equal(r.fresh.version, 2, "fresh row is the re-read one");
    assert.equal(r.saved.version, 3, "saved is the retry's response");
  }
  // Exact call order: fetch → onFresh → alreadyApplied → rebuild → save.
  assert.deepEqual(calls, ["fetch", "onFresh", "alreadyApplied", "rebuild", "save"]);
  assert.equal(rebuilt?.version, 2, "rebase uses the FRESH version");
  assert.equal(savedArg?.version, 2, "the retry PATCH carries it");
});

test("conflict retried exactly ONCE — a second conflict never retries again", async () => {
  const { opts } = defaultOpts();
  let saveCount = 0;
  const wrapped = {
    ...opts,
    save: async (req: UpdateTaskReq) => {
      saveCount++;
      if (saveCount === 1) throw versionConflict(3);
      return opts.save(req); // unreachable — must never be called twice
    },
  };
  const r = await handleVersionConflict(wrapped, versionConflict(2));
  assert.equal(r.outcome, "still-conflicting");
  if (r.outcome === "still-conflicting") {
    assert.ok(ApiError.isVersionConflict(r.error), "the retry's 409 is the carried error");
    assert.equal(r.fresh?.version, 2, "fresh row present once the re-read landed");
  }
  assert.equal(saveCount, 1, "exactly one retry write — never a second");
});

test("conflict → retry fails with a NON-conflict → failed@retry carrying that error", async () => {
  const { opts } = defaultOpts();
  const boom = new ApiError(503, { error: "internal", message: "upstream down" });
  const wrapped = { ...opts, save: async () => { throw boom; } };
  const r = await handleVersionConflict(wrapped, versionConflict(2));
  assert.equal(r.outcome, "failed");
  if (r.outcome === "failed") {
    assert.equal(r.phase, "retry");
    assert.equal(r.error, boom);
  }
});

test("re-read failure → failed@fetch, no retry write and no onFresh", async () => {
  const { opts, calls } = defaultOpts();
  const netDown = new Error("fetch failed");
  const wrapped = { ...opts, fetchFresh: async () => { throw netDown; } };
  const r = await handleVersionConflict(wrapped, versionConflict(2));
  assert.deepEqual(r, { outcome: "failed", error: netDown, phase: "fetch" });
  assert.deepEqual(calls, []);
});

test("onFresh throwing → failed@fetch (rebase setup broke), no retry write", async () => {
  const { opts } = defaultOpts();
  const hookBoom = new Error("drawer state broke");
  const wrapped = { ...opts, onFresh: () => { throw hookBoom; } };
  const r = await handleVersionConflict(wrapped, versionConflict(2));
  assert.equal(r.outcome, "failed");
  if (r.outcome === "failed") {
    assert.equal(r.phase, "fetch");
    assert.equal(r.error, hookBoom);
  }
});

test("rebuild throwing → failed@rebuild, no retry write", async () => {
  const { opts } = defaultOpts();
  const rebuildBoom = new Error("bad payload");
  const wrapped = { ...opts, rebuild: () => { throw rebuildBoom; } };
  const r = await handleVersionConflict(wrapped, versionConflict(2));
  assert.equal(r.outcome, "failed");
  if (r.outcome === "failed") {
    assert.equal(r.phase, "rebuild");
    assert.equal(r.error, rebuildBoom);
  }
});

test("alreadyApplied match → saved, NO second PATCH, onFresh still fired", async () => {
  const { opts, calls, setFresh } = defaultOpts();
  setFresh(makeDetail({ version: 2, archived: true })); // the server row already holds the intent
  let saveCount = 0;
  const wrapped = {
    ...opts,
    alreadyApplied: (f: TaskDetail) => { calls.push("alreadyApplied"); return f.archived === true; },
    save: async () => { saveCount++; return opts.save({}); },
  };
  const r = await handleVersionConflict(wrapped, versionConflict(2));
  assert.equal(r.outcome, "saved");
  if (r.outcome === "saved") assert.equal(r.fresh.version, 2);
  assert.equal(saveCount, 0, "idempotent: the re-read already shows the intent applied");
  assert.deepEqual(calls, ["fetch", "onFresh", "alreadyApplied"], "no rebuild/save after a match");
});

// ---------------------------------------------------------------- classify-only
test("retryOnce:false + conflict → still-conflicting WITHOUT any re-read", async () => {
  const { opts, calls } = defaultOpts();
  const e = versionConflict(9);
  const r = await handleVersionConflict({ retryOnce: false, ...opts }, e);
  assert.deepEqual(r, { outcome: "still-conflicting", error: e });
  assert.deepEqual(calls, [], "classify-only never re-reads");
});

test("retryOnce:false + non-conflict → failed@input", async () => {
  const boom = new ApiError(400, { error: "invalid_input" });
  const r = await handleVersionConflict({ retryOnce: false }, boom);
  assert.deepEqual(r, { outcome: "failed", error: boom, phase: "input" });
});

// ---------------------------------------------------------------- misconfiguration
test("retry path missing a required callback throws (programmer error, must be loud)", async () => {
  const { opts } = defaultOpts();
  const cases: Array<{ label: string; broken: object }> = [
    { label: "fetchFresh", broken: { ...opts, fetchFresh: undefined } },
    { label: "rebuild", broken: { ...opts, rebuild: undefined } },
    { label: "save", broken: { ...opts, save: undefined } },
  ];
  for (const c of cases) {
    await assert.rejects(
      handleVersionConflict(c.broken, versionConflict(2)),
      new RegExp(c.label),
      `missing ${c.label} must reject`,
    );
  }
});
