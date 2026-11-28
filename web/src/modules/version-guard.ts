// SHARED 409 version-conflict rebase + retry-once engine — the single home of
// the `updateTask` conflict discipline that used to be inlined at thirteen
// sites across modules/ (task-edit, drag, archive, batch, detail, new-task).
// Every version-guarded PATCH now funnels through handleVersionConflict():
// a failed write is classified here, and when it is a 409 version_conflict the
// helper re-reads the fresh row (fetchFresh), lets the caller re-land it on
// open drawer state (onFresh), skips a second PATCH when the server-side value
// already matches the intent (alreadyApplied), otherwise rebuilds the request
// on the fresh version and retries EXACTLY ONCE.
//
// The helper is pure with respect to app concerns: it never toasts, never
// rolls back optimistic state and never touches deps — each call site maps the
// returned outcome onto its own side effects (rollback, refresh fan-out,
// toast wording) verbatim. It also never rejects for RUNTIME failures: every
// runtime error is folded into a VersionGuardResult; only a caller that asks
// for a retry without providing fetchFresh/rebuild/save gets a thrown Error
// (programmer misconfiguration, which must be loud).
// See docs/FRONTEND_ARCHITECTURE.md §2 for the module map.

import { ApiError } from "../api";
import type { TaskDetail, TaskSummary, UpdateTaskReq } from "../types";

/** Call-site configuration for one conflict handling. All fields optional
 *  EXCEPT (fetchFresh, rebuild, save) when `retryOnce` is not false — those
 *  three are the re-read / re-apply / retry write themselves. */
export interface VersionGuardOpts {
  /** Set `false` for a CLASSIFY-ONLY call: no re-read and no retry PATCH,
   *  just report whether the incoming error is a version conflict (used by
   *  flows whose write carries no version, e.g. PUT /notes). Default true. */
  retryOnce?: boolean;
  /** Re-read the task after a conflict (e.g. `() => api.getTask(id, { commentLimit: 1 })`).
   *  Required when retrying. */
  fetchFresh?: () => Promise<TaskDetail>;
  /** Invoked right after the re-read lands, BEFORE the already-applied check
   *  and any retry write — call sites use it to re-land the fresh row on open
   *  drawer state even when nothing is retried (the refresh still happens). */
  onFresh?: (fresh: TaskDetail) => void;
  /** True when the server-side change already matches this call's intent —
   *  no second PATCH is issued and the call counts as a success ("saved"). */
  alreadyApplied?: (fresh: TaskDetail) => boolean;
  /** Rebuilds the update request on top of the fresh version. Required when
   *  retrying. */
  rebuild?: (fresh: TaskDetail) => UpdateTaskReq;
  /** Executes the retry PATCH with the rebuilt request. Required when
   *  retrying. */
  save?: (req: UpdateTaskReq) => Promise<TaskSummary>;
}

/** Where a failed handling stopped — call sites use it to decide whether any
 *  rebase side effect (a refresh, a rollback of optimistic state) still owes.
 *  "input" means the incoming error was not a version conflict at all: nothing
 *  beyond classification happened. */
export type VersionGuardFailurePhase = "input" | "fetch" | "rebuild" | "retry";

/** The four ways a handled conflict can end. Successes carry their evidence;
 *  failures carry the exact error that stopped them plus the phase it did so
 *  in, so call sites keep their original per-branch side effects verbatim. */
export type VersionGuardResult =
  /** `alreadyApplied` matched — the server already holds the intended change;
   *  no second PATCH was issued. */
  | { outcome: "saved"; fresh: TaskDetail }
  /** The re-read + retry PATCH landed. `saved` is the retry's response. */
  | { outcome: "retried-once"; fresh: TaskDetail; saved: TaskSummary }
  /** A version conflict that will not settle: the retry PATCH 409'd AGAIN
   *  (or a classify-only call saw one). `fresh` is present when the re-read
   *  had landed. */
  | { outcome: "still-conflicting"; error: unknown; fresh?: TaskDetail }
  /** A non-version error, or the rebase/retry itself broke (re-read failed,
   *  rebuild threw, retry write failed with a non-conflict). `phase` says
   *  where — "input" = the incoming error was not a version conflict. */
  | { outcome: "failed"; error: unknown; phase: VersionGuardFailurePhase };

/** Handle the rejection of one version-guarded PATCH. See the module header
 *  for the contract; returns (never rejects for runtime errors) one of the
 *  four outcomes so the call site keeps its own side effects. */
export async function handleVersionConflict(
  opts: VersionGuardOpts,
  initialError: unknown,
): Promise<VersionGuardResult> {
  if (!ApiError.isVersionConflict(initialError)) {
    return { outcome: "failed", error: initialError, phase: "input" };
  }
  if (opts.retryOnce === false) {
    return { outcome: "still-conflicting", error: initialError };
  }

  const fetchFresh = opts.fetchFresh;
  const rebuild = opts.rebuild;
  const save = opts.save;
  if (!fetchFresh || !rebuild || !save) {
    throw new Error(
      "handleVersionConflict: a retry (retryOnce !== false) requires fetchFresh, rebuild and save",
    );
  }

  let fresh: TaskDetail;
  try {
    fresh = await fetchFresh();
  } catch (e) {
    return { outcome: "failed", error: e, phase: "fetch" };
  }
  if (opts.onFresh) {
    try {
      opts.onFresh(fresh);
    } catch (e) {
      return { outcome: "failed", error: e, phase: "fetch" };
    }
  }
  if (opts.alreadyApplied) {
    let applied = false;
    try {
      applied = opts.alreadyApplied(fresh);
    } catch (e) {
      return { outcome: "failed", error: e, phase: "fetch" };
    }
    if (applied) return { outcome: "saved", fresh };
  }

  let req: UpdateTaskReq;
  try {
    req = rebuild(fresh);
  } catch (e) {
    return { outcome: "failed", error: e, phase: "rebuild" };
  }
  try {
    const saved = await save(req);
    return { outcome: "retried-once", fresh, saved };
  } catch (e2) {
    if (ApiError.isVersionConflict(e2)) {
      return { outcome: "still-conflicting", error: e2, fresh };
    }
    return { outcome: "failed", error: e2, phase: "retry" };
  }
}
