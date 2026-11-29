// Root wiring (split from app.test.ts): boot sequence + failure classification,
// init idempotence, app-shell index.html contracts, the per-id dialog controller
// sessions on the root, and unified nav state. Genuinely root-level concerns —
// these exercise ravnApp() composition itself, not a flat core.

import test from "node:test";
import assert from "node:assert/strict";
import fs from "node:fs";
import path from "node:path";
import { fileURLToPath } from "node:url";
import { ravnApp } from "../src/app.ts";
import { sseTelemetry } from "../src/modules/sse.ts";
import { safeStorage } from "../src/util.ts";
import { ApiError, api } from "../src/api.ts";
import { FakeEl, keydownEv, makeDoc, withGlobals, withWindow } from "./test-helpers.ts";

const __filename = fileURLToPath(import.meta.url);
const __dirname = path.dirname(__filename);

function emptyBoard(projectId: string): any {
  return { project_id: projectId, tasks: { todo: [], doing: [], done: [] } };
}

function bootIdempotencyHarness() {
  const origWindow = (globalThis as any).window;
  const origEventSource = (globalThis as any).EventSource;
  const origSetInterval = (globalThis as any).setInterval;

  const listenerCounts: Record<string, number> = {};
  const intervalCalls: unknown[] = [];
  let esConstructed = 0;

  (globalThis as any).setInterval = (...args: Parameters<typeof setInterval>) => {
    intervalCalls.push(args);
    return origSetInterval(...args);
  };

  (globalThis as any).window = {
    matchMedia: () => ({ matches: false, addEventListener: () => {} }),
    location: { pathname: "/" }, // every real browser has one; boot reads it for deep links
    addEventListener: (t: string) => {
      listenerCounts[t] = (listenerCounts[t] ?? 0) + 1;
    },
    setTimeout: (...args: unknown[]) => setTimeout(...(args as Parameters<typeof setTimeout>)),
    clearTimeout: (...args: unknown[]) => clearTimeout(...(args as Parameters<typeof clearTimeout>)),
  };

  class FakeEventSource {
    url: string;
    onopen: any = null;
    onerror: any = null;
    onmessage: any = null;
    closed = false;
    constructor(url: string) {
      this.url = url;
      esConstructed++;
    }
    addEventListener() {}
    close() {
      this.closed = true;
    }
  }
  (globalThis as any).EventSource = FakeEventSource;

  return {
    listenerCounts,
    intervalCalls,
    getEsConstructed: () => esConstructed,
    /** The module-level SSE counters are shared across tests — reset so each
     *  test asserts its own steady state. */
    resetSseCounters() {
      sseTelemetry.opened = 0;
      sseTelemetry.closed = 0;
    },
    restore() {
      (globalThis as any).setInterval = origSetInterval;
      if (origWindow === undefined) delete (globalThis as any).window;
      else (globalThis as any).window = origWindow;
      if (origEventSource === undefined) delete (globalThis as any).EventSource;
      else (globalThis as any).EventSource = origEventSource;
    },
  };
}

test("R8: ravnApp initializes cleanly when window.localStorage is blocked by SecurityError", () => {
  const win: any = {
    matchMedia: () => ({ matches: false, addEventListener: () => {} }),
  };
  Object.defineProperty(win, "localStorage", {
    get() {
      const err = new Error("DOMException: The operation is insecure.");
      err.name = "SecurityError";
      throw err;
    },
    configurable: true,
  });

  withWindow(win, () => {
    // Initializing ravnApp() must not throw!
    let appInstance: any;
    assert.doesNotThrow(() => {
      appInstance = ravnApp();
    });
    assert.ok(appInstance);
    assert.equal(typeof appInstance.actorName, "string");
    assert.equal(typeof appInstance.selectedProjectId, "string");

    // Calling saveActor / saveSort / setTheme must not throw
    assert.doesNotThrow(() => {
      appInstance.actorName = "Unit Test Actor";
      appInstance.saveActor();
      appInstance.setTheme("dark");
      appInstance.saveSort();
    });
  });
});
test("R10: web/index.html uses <article> containers with scoped keyboard listeners", () => {
  const htmlPath = path.resolve(__dirname, "../index.html");
  const html = fs.readFileSync(htmlPath, "utf-8");

  // Verify the task card uses <article>. The a11y rationale comment added in
  // 93c141e may sit between <template> and <article>, so allow any gap there.
  assert.match(
    html,
    /<template x-for="task in col\.tasks" :key="task\.id">[\s\S]*?<article[\s\S]*?<\/article>\s*<\/template>/,
    "Kanban cards must be wrapped in <article> ... </article> containers",
  );

  // Locate the card's full opening tag via its stable class prefix so every
  // per-card assertion below is scoped to the kanban card element itself.
  const cardMatch = html.match(/<article[\s\S]*?class="relative w-full rounded-lg border p-3[^"]*"[^>]*>/);
  assert.ok(cardMatch, "Should find the card article element");

  // Verify role="button" is NOT present on the article card
  assert.ok(
    !cardMatch[0].includes('role="button"'),
    "Card article must not have role='button'",
  );

  // Verify keyboard navigation is scoped to self (.self)
  assert.match(
    html,
    /@keydown\.enter\.self="openTask\(task\.id\)"/,
    "@keydown.enter.self must be scoped with .self",
  );
  assert.match(
    html,
    /@keydown\.space\.self\.prevent="openTask\(task\.id\)"/,
    "@keydown.space.self.prevent must be scoped with .self",
  );

  // Verify the card is focusable (tabindex="0")
  assert.match(cardMatch[0], /tabindex="0"/, "Card article must be focusable via tabindex=0");

  // Accessible name (93c141e): labelledby points at the card title's id. A
  // hard-coded aria-label on this focusable container would override the whole
  // subtree for AT and hide the metadata badges, so it must not come back.
  assert.match(
    cardMatch[0],
    /:aria-labelledby="'card-title-' \+ task\.id"/,
    "Card article must be named via :aria-labelledby pointing at its title",
  );
  assert.ok(
    !/aria-label[=\s]/.test(cardMatch[0]),
    "Card article must not carry a hard-coded aria-label (would hide metadata from screen readers)",
  );

  // The labelledby target exists: the card's title <h3> carries that id.
  assert.match(
    html,
    /<h3 :id="'card-title-' \+ task\.id"/,
    "Card title must expose the id the card's aria-labelledby points at",
  );
});
test("BootError: index.html wires the dedicated boot-error screen (role=alert + Retry)", () => {
  const html = fs.readFileSync(path.resolve(__dirname, "../index.html"), "utf-8");
  // Assertive live region with the Retry button that re-runs loadProjects +
  // continuation — distinct from the generic board-load error block.
  assert.match(html, /data-testid="boot-error"[\s\S]{0,400}?role="alert"/, "boot-error screen carries role=alert");
  assert.match(html, /data-testid="boot-retry-btn"[^>]*@click="retryBoot\(\)"/, "Retry wired to retryBoot()");
  assert.match(html, /:disabled="bootRetrying"/, "Retry disabled while its re-fetch is in flight");
  // The generic board error block must not compete with the boot-error screen. It also
  // hides while a membership-deny (projectForbidden) banner owns that region instead.
  assert.match(html, /x-show="loadError && !board && !bootError( && !projectForbidden)?"/);
});
test("First-run landing: index.html wires the sign-in landing + branded empty state", () => {
  const html = fs.readFileSync(path.resolve(__dirname, "../index.html"), "utf-8");
  // Sign-in landing: visible ONLY when the boot failure was a 401, and it hides the
  // board shell (header + main) behind it.
  assert.match(html, /x-show="bootError && bootAuthRequired"[^>]*data-testid="landing-auth"/);
  assert.match(html, /<header x-show="!\(bootError && bootAuthRequired\)" x-cloak/);
  assert.match(html, /x-show="!fullPageOpen && !\(bootError && bootAuthRequired\)"/);
  // Its two buttons open the EXISTING auth modal on the matching tab.
  assert.match(html, /data-testid="landing-auth-signin-btn"[^>]*@click="openAuthModal\('login'\)"/);
  assert.match(html, /data-testid="landing-auth-token-btn"[^>]*@click="openAuthModal\('token'\)"/);
  // The generic Retry screen is superseded (not stacked) when the failure was a 401.
  assert.match(html, /x-show="bootError && !bootAuthRequired"[^>]*data-testid="boot-error"/);
  // Branded zero-projects first-run state: same gate as before + the CTA that opens
  // the EXISTING new-project bar.
  assert.match(html, /x-show="projects\.length === 0 && !loadError"[^>]*data-testid="landing-empty"/);
  assert.match(html, /data-testid="landing-empty-create-btn"[^>]*@click="openNewProject\(\)"/);
});
test("Boot: failed loadProjects keeps stored selection and offers retry, not New Project", async () => {
  safeStorage.setItem("ravn.project", "proj-stored");
  const origListProjects = api.listProjects;
  const origGetBoard = api.getBoard;
  let boardFetches = 0;
  try {
    (api as any).listProjects = async () => { throw new TypeError("fetch failed"); };
    (api as any).getBoard = async (pid: string) => { boardFetches++; return emptyBoard(pid); };

    const app = ravnApp() as any;
    assert.equal(app.selectedProjectId, "proj-stored", "stored selection loaded at construction");
    app.polling = false; // unit env: never start the 15s interval timer
    await app.init();

    // AC1 — a failed fetch must not clear state or overwrite storage.
    assert.ok(typeof app.loadError === "string" && app.loadError.length > 0, "fetch error surfaces in loadError");
    assert.equal(app.selectedProjectId, "proj-stored", "AC1: stored selection survives the failed boot");
    assert.equal(app.projects.length, 0);
    assert.equal(safeStorage.getItem("ravn.project"), "proj-stored", "AC1: localStorage is never overwritten on failure");
    // AC2 — a dedicated retry screen, NOT the New Project bar.
    assert.equal(app.bootError, true, "boot-error state for the dedicated retry screen");
    assert.equal(app.bootAuthRequired, false, "a non-401 boot failure keeps the generic Retry screen (no landing)");
    assert.equal(app.showNewProject, false, "AC2: New Project bar must not open on a failed fetch");
    assert.equal(boardFetches, 0, "no board load before projects recovered");

    // A second failing retry keeps everything intact (and there is no auto-retry loop).
    await app.retryBoot();
    assert.equal(app.bootError, true, "failed retry keeps the error screen up");
    assert.equal(app.selectedProjectId, "proj-stored", "AC3: selection survives a repeated failure");
    assert.equal(safeStorage.getItem("ravn.project"), "proj-stored");

    // Once the fetch recovers, Retry runs the SAME continuation as a normal boot.
    (api as any).listProjects = async () => ({
      projects: [{ id: "proj-stored", name: "Stored", task_counts: { todo: 0, doing: 0, done: 0 } }],
    });
    await app.retryBoot();
    assert.equal(app.bootError, false, "boot-error state clears on recovery");
    assert.equal(app.selectedProjectId, "proj-stored", "AC3: selection preserved across the glitch");
    assert.ok(app.board, "board loaded through the success continuation");
    assert.equal(boardFetches, 1);
    assert.equal(safeStorage.getItem("ravn.project"), "proj-stored");
  } finally {
    (api as any).listProjects = origListProjects;
    (api as any).getBoard = origGetBoard;
    safeStorage.removeItem("ravn.project");
  }
});
test("Boot: genuinely empty server on a successful load still opens New Project", async () => {
  const origListProjects = api.listProjects;
  try {
    (api as any).listProjects = async () => ({ projects: [] });

    // First visit (nothing stored) + zero projects.
    safeStorage.removeItem("ravn.project");
    const first = ravnApp() as any;
    first.polling = false;
    await first.init();
    assert.equal(first.bootError, false);
    assert.equal(first.selectedProjectId, "");
    assert.equal(first.showNewProject, true, "empty success keeps opening the New Project bar (behavior a)");

    // Stored id that no longer exists + empty list: falls back to "" and invites.
    safeStorage.setItem("ravn.project", "proj-gone");
    const stale = ravnApp() as any;
    stale.polling = false;
    await stale.init();
    assert.equal(stale.selectedProjectId, "");
    assert.equal(stale.showNewProject, true);
    assert.equal(safeStorage.getItem("ravn.project"), "proj-gone", "empty success writes nothing (unchanged)");
  } finally {
    (api as any).listProjects = origListProjects;
    safeStorage.removeItem("ravn.project");
  }
});
test("Boot: a 401 boot failure flags the sign-in landing, and recovery clears it", async () => {
  safeStorage.setItem("ravn.project", "proj-stored");
  const origListProjects = api.listProjects;
  const origGetBoard = api.getBoard;
  let boardFetches = 0;
  try {
    (api as any).listProjects = async () => { throw new ApiError(401, { error: "unauthorized" }); };
    (api as any).getBoard = async (pid: string) => { boardFetches++; return emptyBoard(pid); };

    const app = ravnApp() as any;
    assert.equal(app.bootAuthRequired, false, "the flag starts false on a fresh root");
    app.polling = false; // unit env: never start the 15s interval timer
    await app.init();

    // State A — the boot failure was a 401: BOTH flags are set so the template
    // renders the branded sign-in landing in place of the generic Retry screen.
    assert.equal(app.bootError, true, "boot-error state is set on the failed fetch");
    assert.equal(app.bootAuthRequired, true, "a 401 classifies the boot as auth-required (landing)");
    assert.equal(app.showNewProject, false, "the New Project bar must not open on a failed fetch");
    assert.equal(boardFetches, 0, "no board load before projects recovered");
    // The existing 401 flow still auto-opens the auth modal behind the landing.
    assert.equal(app.showAuthModal, true, "the boot-401 auto-open of the auth modal is preserved");

    // Recovery: retryBoot() with a successful load clears BOTH flags (the
    // success path in modules/projects.ts resets bootAuthRequired; bootstrap
    // clears bootError) and runs the normal continuation.
    (api as any).listProjects = async () => ({
      projects: [{ id: "proj-stored", name: "Stored", task_counts: { todo: 0, doing: 0, done: 0 } }],
    });
    await app.retryBoot();
    assert.equal(app.bootError, false, "boot-error state clears on recovery");
    assert.equal(app.bootAuthRequired, false, "a successful load clears the auth-required flag");
    assert.ok(app.board, "board loaded through the success continuation");
    assert.equal(boardFetches, 1);
    assert.equal(app.selectedProjectId, "proj-stored", "stored selection preserved across the recovery");
  } finally {
    (api as any).listProjects = origListProjects;
    (api as any).getBoard = origGetBoard;
    safeStorage.removeItem("ravn.project");
  }
});
test("Boot: stale stored id on a successful load falls back to the first project and persists it", async () => {
  safeStorage.setItem("ravn.project", "proj-deleted");
  const origListProjects = api.listProjects;
  const origGetBoard = api.getBoard;
  try {
    (api as any).listProjects = async () => ({
      projects: [
        { id: "p-alpha", name: "Alpha", task_counts: { todo: 1, doing: 0, done: 0 } },
        { id: "p-beta", name: "Beta", task_counts: { todo: 0, doing: 0, done: 2 } },
      ],
    });
    (api as any).getBoard = async (pid: string) => emptyBoard(pid);

    const app = ravnApp() as any;
    assert.equal(app.selectedProjectId, "proj-deleted");
    app.polling = false;
    await app.init();

    assert.equal(app.bootError, false);
    assert.equal(app.selectedProjectId, "p-alpha", "stale selection falls back to the first project (behavior b)");
    assert.equal(safeStorage.getItem("ravn.project"), "p-alpha", "the fallback is persisted (as before)");
    assert.equal(app.showNewProject, false);
    assert.ok(app.board, "board of the fallback project loaded");
  } finally {
    (api as any).listProjects = origListProjects;
    (api as any).getBoard = origGetBoard;
    safeStorage.removeItem("ravn.project");
  }
});
test("Boot: first visit (no stored id) on a successful load selects and persists the first project", async () => {
  safeStorage.removeItem("ravn.project");
  const origListProjects = api.listProjects;
  const origGetBoard = api.getBoard;
  try {
    (api as any).listProjects = async () => ({
      projects: [
        { id: "p-alpha", name: "Alpha", task_counts: { todo: 0, doing: 1, done: 0 } },
        { id: "p-beta", name: "Beta", task_counts: { todo: 2, doing: 0, done: 0 } },
      ],
    });
    (api as any).getBoard = async (pid: string) => emptyBoard(pid);

    const app = ravnApp() as any;
    assert.equal(app.selectedProjectId, "");
    app.polling = false;
    await app.init();

    assert.equal(app.bootError, false);
    assert.equal(app.selectedProjectId, "p-alpha", "first visit selects the first project (behavior c)");
    assert.equal(safeStorage.getItem("ravn.project"), "p-alpha", "plain first-visit persistence kept (01M3V6Z nuance out of scope)");
    assert.ok(app.board);
  } finally {
    (api as any).listProjects = origListProjects;
    (api as any).getBoard = origGetBoard;
    safeStorage.removeItem("ravn.project");
  }
});
test("InitIdempotence: concurrent double init() shares ONE boot — fetch, ticker, listeners and EventSource each run exactly once", async () => {
  safeStorage.removeItem("ravn.project");
  const origListProjects = api.listProjects;
  const origGetBoard = api.getBoard;
  let listCalls = 0;
  let boardCalls = 0;
  const h = bootIdempotencyHarness();
  h.resetSseCounters();
  try {
    (api as any).listProjects = async () => {
      listCalls++;
      return { projects: [{ id: "p-alpha", name: "Alpha", task_counts: { todo: 1, doing: 0, done: 0 } }] };
    };
    (api as any).getBoard = async (pid: string) => {
      boardCalls++;
      return emptyBoard(pid);
    };

    const app = ravnApp() as any;
    app.polling = false; // unit env: never start the 15s poll interval

    // The exact Alpine failure mode: two inits overlap at boot.
    const [p1, p2] = await Promise.all([app.init(), app.init()]);
    assert.equal(p1, p2, "both calls return the SAME memoized boot promise");

    assert.equal(app.appBooted, true, "boot completed and marked booted");
    // ONE shared boot fetches the projects list TWICE by design (the open list
    // plus ?archived=true for the Archived section); the memo means a doubled
    // init() still causes exactly this single pair of calls.
    assert.equal(listCalls, 2, "list-projects fetched exactly twice (open + archived) across both calls");
    assert.equal(boardCalls, 1, "board loaded exactly once");
    assert.equal(h.getEsConstructed(), 1, "EventSource constructed exactly once");
    assert.equal(sseTelemetry.opened, 1, "SSE telemetry: one stream opened");
    assert.equal(sseTelemetry.closed, 0, "SSE telemetry: no premature close of a first stream");
    assert.equal(sseTelemetry.openCount(), 1, "SSE telemetry: exactly one open stream at steady state");
    assert.equal(app.sseStatus, "connecting", "the single stream is live (FakeEventSource never fires onopen)");
    assert.equal(h.listenerCounts["beforeunload"], 1, "one beforeunload listener registered");
    assert.equal(h.listenerCounts["popstate"], 1, "one popstate listener registered");
    assert.equal(h.intervalCalls.length, 1, "one ticker interval created");
    assert.equal(h.intervalCalls[0][1], 1000, "the ticker is the 1s nowTick interval");
    assert.ok(app._tickerId, "the single ticker is recorded on the instance");

    // A third call (any future directive double-run) still no-ops.
    const p3 = await app.init();
    assert.equal(p3, p1, "a later init() keeps returning the first boot's promise");
    assert.equal(listCalls, 2); // still just the ONE shared boot's open + archived pair
    assert.equal(boardCalls, 1);
    assert.equal(h.getEsConstructed(), 1);
    assert.equal(h.intervalCalls.length, 1);
  } finally {
    (api as any).listProjects = origListProjects;
    (api as any).getBoard = origGetBoard;
    h.restore();
    safeStorage.removeItem("ravn.project");
  }
});
test("InitIdempotence: sequential double init() also shares ONE boot", async () => {
  safeStorage.removeItem("ravn.project");
  const origListProjects = api.listProjects;
  const origGetBoard = api.getBoard;
  let listCalls = 0;
  const h = bootIdempotencyHarness();
  h.resetSseCounters();
  try {
    (api as any).listProjects = async () => {
      listCalls++;
      return { projects: [{ id: "p-alpha", name: "Alpha", task_counts: { todo: 0, doing: 1, done: 0 } }] };
    };
    (api as any).getBoard = async (pid: string) => emptyBoard(pid);

    const app = ravnApp() as any;
    app.polling = false;

    const p1 = await app.init();
    assert.equal(app.appBooted, true, "first init completes the boot");
    const p2 = await app.init();
    assert.equal(p2, p1, "the second call returns the SAME (completed) boot promise");

    // ONE shared boot fetches the projects list TWICE by design (the open list
    // plus ?archived=true for the project menu's Archived section); a second
    // init() adds no further fetch because it reuses the memoized boot.
    assert.equal(listCalls, 2, "list-projects fetched exactly twice across both calls (open + archived)");
    assert.equal(h.getEsConstructed(), 1, "EventSource constructed exactly once");
    assert.equal(sseTelemetry.openCount(), 1, "exactly one open stream at steady state");
    assert.equal(h.intervalCalls.length, 1, "ticker created exactly once");
    assert.equal(h.listenerCounts["beforeunload"], 1);
    assert.equal(h.listenerCounts["popstate"], 1);
  } finally {
    (api as any).listProjects = origListProjects;
    (api as any).getBoard = origGetBoard;
    h.restore();
    safeStorage.removeItem("ravn.project");
  }
});
test("InitIdempotence: a failed boot keeps the memo — repeated init() no-ops and Retry stays the sole recovery path", async () => {
  safeStorage.setItem("ravn.project", "proj-stored");
  const origListProjects = api.listProjects;
  const origGetBoard = api.getBoard;
  let listCalls = 0;
  const h = bootIdempotencyHarness();
  h.resetSseCounters();
  try {
    (api as any).listProjects = async () => {
      listCalls++;
      throw new TypeError("fetch failed");
    };
    (api as any).getBoard = async (pid: string) => emptyBoard(pid);

    const app = ravnApp() as any;
    app.polling = false;
    const p1 = await app.init();
    assert.equal(app.bootError, true, "failed boot shows the dedicated retry screen");

    // A second init() must NOT re-run boot (no extra fetch): recovery is
    // exclusively retryBoot()'s job — the memo survives a failed boot.
    const p2 = await app.init();
    assert.equal(p2, p1, "a repeat init() returns the first (failed) boot's promise");
    // Each boot performs TWO projects-list fetches by design: the open list plus
    // the archived list (?archived=true, feeding the project menu's Archived
    // section). The memo means the repeated init() adds NONE of those.
    assert.equal(listCalls, 2, "no duplicate projects fetch from the repeated init()");

    // And Retry recovers with the same continuation as a normal boot.
    (api as any).listProjects = async () => ({
      projects: [{ id: "proj-stored", name: "Stored", task_counts: { todo: 0, doing: 0, done: 0 } }],
    });
    await app.retryBoot();
    assert.equal(app.bootError, false, "Retry clears the boot-error screen");
    assert.ok(app.board, "board loaded through Retry's continuation");
    assert.equal(h.getEsConstructed(), 1, "SSE connected exactly once (via Retry, not a second init)");
    assert.equal(sseTelemetry.openCount(), 1);
  } finally {
    (api as any).listProjects = origListProjects;
    (api as any).getBoard = origGetBoard;
    h.restore();
    safeStorage.removeItem("ravn.project");
  }
});
test("Root dialog controllers: openDialog opens a session via the per-id controller and returns its handle", () => {
  const root = new FakeEl(); // visible, zero focusables — nothing to move focus to
  const doc = makeDoc({ "cb-uia-test": root });
  const trigger = new FakeEl(); trigger.doc = doc; doc.activeElement = trigger;

  withGlobals({ document: doc, HTMLElement: FakeEl }, () => {
    const app = ravnApp() as any;
    const f = app.openDialog("cb-uia-test");
    assert.ok(f && typeof f.close === "function", "a DialogFocus handle is returned for a mounted surface");
    assert.equal(typeof doc.listeners.keydown, "function", "the trap bound the document keydown handler");

    assert.equal(app.closeDialog(null), undefined, "null handles stay a no-op (unchanged)");
    app.closeDialog(f);
    assert.equal(trigger.focusCount, 1, "close restored the trigger exactly once");
    app.closeDialog(f); // stale double-close — modules null their vars; stay defensive
    assert.equal(trigger.focusCount, 1, "a second close never double-restores");
  });
});
test("Root dialog controllers: re-opening an OPEN surface returns the same session (one trap only)", () => {
  const root = new FakeEl();
  const doc = makeDoc({ "cb-uia-again": root });
  const trigger = new FakeEl(); trigger.doc = doc; doc.activeElement = trigger;

  withGlobals({ document: doc, HTMLElement: FakeEl }, () => {
    const app = ravnApp() as any;
    const f1 = app.openDialog("cb-uia-again");
    const f2 = app.openDialog("cb-uia-again");
    assert.equal(f1, f2, "same session object — the per-root dedupe holds through the controller");

    app.closeDialog(f1);
    assert.deepEqual(doc.removedListeners, ["keydown"], "one close unbound the single handler (no stacked trap)");
  });
});
test("Root dialog controllers: autoFocus=false defers initial focus (drawer policy unchanged)", () => {
  const doc = makeDoc();
  const root = new FakeEl(); // visible by default
  const b = new FakeEl(); b.parent = root; b.doc = doc;
  root.focusables = [b];
  doc.getElementById = () => root;

  withGlobals({ document: doc, HTMLElement: FakeEl }, () => {
    const app = ravnApp() as any;
    const f = app.openDialog("cb-uia-drawer", undefined, false);
    assert.ok(f, "a handle is returned for a mounted surface");
    assert.equal(b.focusCount, 0, "autoFocus=false never focuses eagerly");
    f.focusInitial(); // the drawer does this itself once content has loaded
    assert.equal(b.focusCount, 1, "the explicit focusInitial still moves focus in");
    app.closeDialog(f);
  });
});
test("Root dialog controllers: distinct ids get independent sessions — closing the top layer leaves the one below live", () => {
  const lower = new FakeEl();
  const l1 = new FakeEl(); l1.parent = lower;
  const l2 = new FakeEl(); l2.parent = lower;
  lower.focusables = [l1, l2];
  const upper = new FakeEl();
  const u1 = new FakeEl(); u1.parent = upper;
  const u2 = new FakeEl(); u2.parent = upper;
  upper.focusables = [u1, u2];

  const doc = makeDoc({ "cb-uia-lower": lower, "cb-uia-upper": upper });
  for (const el of [l1, l2, u1, u2]) el.doc = doc; // focus() moves the fake activeElement
  const trigger = new FakeEl(); trigger.doc = doc; doc.activeElement = trigger;

  withGlobals({ document: doc, HTMLElement: FakeEl }, () => {
    const app = ravnApp() as any;
    const fl = app.openDialog("cb-uia-lower"); // e.g. the detail drawer
    const fu = app.openDialog("cb-uia-upper"); // …with its unsaved-notes confirm on top
    assert.notEqual(fl, fu, "per-id controllers start distinct sessions");

    // The NEWEST trap (upper) owns Tab while both are open…
    doc.activeElement = u1;
    doc.listeners.keydown(keydownEv("Tab", u1));
    assert.equal(doc.activeElement, u2, "the topmost session handles Tab while both are open");

    // …and closing ONLY the top layer (unsaved-notes over drawer) leaves the
    // lower session live — a single shared controller would have clobbered it.
    app.closeDialog(fu);
    assert.deepEqual(doc.removedListeners, [], "the document handler stays bound while a trap remains");
    doc.activeElement = l1;
    doc.listeners.keydown(keydownEv("Tab", l1));
    assert.equal(doc.activeElement, l2, "the lower session's trap still handles Tab after the top closed");

    app.closeDialog(fl);
    assert.deepEqual(doc.removedListeners, ["keydown"], "the last close unbinds the handler");
  });
});
test("Root dialog controllers: missing element and SSR keep the old guard behavior (null handle, nothing bound)", () => {
  const doc = makeDoc(); // no elements registered
  withGlobals({ document: doc, HTMLElement: FakeEl }, () => {
    const app = ravnApp() as any;
    assert.equal(app.openDialog("cb-ghost"), null, "no element → null handle (guard unchanged)");
    assert.equal(doc.listeners.keydown, undefined, "nothing was bound to the document");
  });

  const bare = ravnApp() as any; // plain Node: typeof document === "undefined"
  assert.equal(bare.openDialog("cb-anything"), null, "SSR guard unchanged");
});
test("NavUnify: unified Projects | Board | Dashboard state, activeNavView, routes, keyboard & popstate", async () => {
  const origGetReport = api.getProjectReport;
  const origGetBoard = api.getBoard;
  const origGetTask = api.getTask;
  const origGetOverview = api.getProjectsOverview;
  const historyStack: string[] = ["/?project=proj-a"];
  let idx = 0;

  const syncLoc = (win: any, url: string) => {
    const q = url.indexOf("?");
    win.location.pathname = q === -1 ? url : (url.slice(0, q) || "/");
    win.location.search = q === -1 ? "" : url.slice(q);
  };

  const win: any = {
    innerWidth: 1280,
    matchMedia: () => ({ matches: false, addEventListener: () => {} }),
    location: { pathname: "/", search: "?project=proj-a", hash: "" },
    history: {
      pushState(_s: unknown, _t: string, url: string) {
        historyStack.splice(idx + 1);
        historyStack.push(url);
        idx = historyStack.length - 1;
        syncLoc(win, url);
      },
      replaceState(_s: unknown, _t: string, url: string) {
        historyStack[idx] = url;
        syncLoc(win, url);
      },
      back() {
        if (idx > 0) {
          idx--;
          syncLoc(win, historyStack[idx]);
        }
      },
      forward() {
        if (idx < historyStack.length - 1) {
          idx++;
          syncLoc(win, historyStack[idx]);
        }
      },
    },
  };

  const doc = { title: "Rävn", getElementById: () => null };

  try {
    (api as any).getProjectReport = async (pid: string) => ({
      project_id: pid,
      counts: { by_status: { todo: 0, doing: 0, done: 0 }, by_priority: {} },
      active_claims: [],
      expired_claims: [],
      stalled_tasks: [],
      bottlenecks: [],
      open_blocked_by: [],
      recently_completed: [],
      workload: {},
    });
    (api as any).getBoard = async (pid: string) => ({
      project_id: pid,
      tasks: { todo: [], doing: [], done: [] },
    });
    (api as any).getProjectsOverview = async () => ({
      projects: [
        {
          id: "proj-a",
          name: "Alpha",
          description: "Alpha project",
          archived: false,
          created_at: "2026-11-01T00:00:00Z",
          updated_at: "2026-11-10T00:00:00Z",
          task_counts: { todo: 1, doing: 0, done: 1 },
          health: {
            active_claims: 0,
            expired_claims: 0,
            stalled: 0,
            needs_attention: 0,
            last_activity_at: "2026-11-10T00:00:00Z",
          },
        },
        {
          id: "proj-b",
          name: "Beta",
          description: "Beta project",
          archived: false,
          created_at: "2026-11-01T00:00:00Z",
          updated_at: "2026-11-12T00:00:00Z",
          task_counts: { todo: 2, doing: 1, done: 0 },
          health: {
            active_claims: 1,
            expired_claims: 0,
            stalled: 0,
            needs_attention: 1,
            last_activity_at: "2026-11-12T00:00:00Z",
          },
        },
      ],
      total: 2,
    });
    (api as any).getTask = async (id: string) => ({
      id,
      project_id: "proj-a",
      title: "Detail Task",
      status: "todo",
      priority: 1,
      comments: [],
      acceptance_criteria: [],
      artifacts: [],
      relations: [],
      events: [],
    });

    await withGlobals({ window: win, document: doc }, async () => {
      const app = ravnApp() as any;
      app.projects = [
        { id: "proj-a", name: "Alpha" },
        { id: "proj-b", name: "Beta" },
      ];
      app.selectedProjectId = "proj-a";
      app.appBooted = true;
      app.board = { project_id: "proj-a", tasks: { todo: [], doing: [], done: [] } };

      assert.equal(app.projectsOverviewOpen, false);
      assert.equal(app.activeNavView(), "board");

      // 1. Open Projects Overview
      app.showMobileMenu = true;
      app.openProjectsOverview();
      assert.equal(app.projectsOverviewOpen, true);
      assert.equal(app.dashboardOpen, false);
      assert.equal(app.fullPageOpen, false);
      assert.equal(app.showMobileMenu, false);
      assert.equal(app.activeNavView(), "projects");
      assert.equal(win.location.pathname, "/projects");
      assert.equal(doc.title, "Projects – Rävn");

      // syncUrlState is a no-op on /projects
      app.syncUrlState(true);
      assert.equal(win.location.pathname, "/projects");

      // Switching project via dropdown while on /projects keeps /projects URL
      app.selectedProjectId = "proj-b";
      app.selectProject();
      assert.equal(win.location.pathname, "/projects");
      assert.equal(app.projectsOverviewOpen, true);

      // 2. "d" shortcut from Projects Overview opens Dashboard for selectedProjectId
      let prevented = false;
      app.handleGlobalKeydown({
        key: "d",
        ctrlKey: false,
        metaKey: false,
        altKey: false,
        target: null,
        preventDefault() { prevented = true; },
      } as any);
      assert.equal(prevented, true);
      assert.equal(app.projectsOverviewOpen, false);
      assert.equal(app.dashboardOpen, true);
      assert.equal(app.activeNavView(), "dashboard");
      assert.equal(win.location.pathname, "/projects/proj-b/dashboard");

      // 3. openBoardView(projectId) switches project, closes dashboard, restores board URL & title
      app.openBoardView("proj-a");
      assert.equal(app.projectsOverviewOpen, false);
      assert.equal(app.dashboardOpen, false);
      assert.equal(app.fullPageOpen, false);
      assert.equal(app.selectedProjectId, "proj-a");
      assert.equal(app.activeNavView(), "board");
      assert.equal(win.location.pathname, "/");
      assert.equal(win.location.search, "?project=proj-a");
      assert.equal(doc.title, "Alpha – Rävn");

      // 4. Esc on /projects returns to Board when selectedProjectId is set
      app.openProjectsOverview();
      assert.equal(app.projectsOverviewOpen, true);
      app.dismissTop();
      assert.equal(app.projectsOverviewOpen, false);
      assert.equal(win.location.pathname, "/");
      assert.equal(doc.title, "Alpha – Rävn");

      // Esc on /projects with NO selectedProjectId stays on /projects
      app.openProjectsOverview();
      app.selectedProjectId = "";
      app.dismissTop();
      assert.equal(app.projectsOverviewOpen, true);
      app.selectedProjectId = "proj-a";

      // 5. openProjectsOverview({ replace: true }) uses replaceState (for /projects/ normalization)
      syncLoc(win, "/projects/");
      const stackLenBefore = historyStack.length;
      app.openProjectsOverview({ replace: true });
      assert.equal(historyStack.length, stackLenBefore);
      assert.equal(win.location.pathname, "/projects");

      // 6. popstate across /, /projects, /projects/:id/dashboard, /tasks/:id
      win.location.pathname = "/";
      win.location.search = "?project=proj-a";
      app.onPopState();
      assert.equal(app.projectsOverviewOpen, false);
      assert.equal(app.dashboardOpen, false);
      assert.equal(doc.title, "Alpha – Rävn");

      win.location.pathname = "/projects";
      win.location.search = "";
      app.onPopState();
      assert.equal(app.projectsOverviewOpen, true);
      assert.equal(doc.title, "Projects – Rävn");

      win.location.pathname = "/projects/proj-b/dashboard";
      app.onPopState();
      assert.equal(app.projectsOverviewOpen, false);
      assert.equal(app.dashboardOpen, true);
      assert.equal(app.selectedProjectId, "proj-b");

      win.location.pathname = "/projects";
      app.onPopState();
      assert.equal(app.dashboardOpen, false);
      assert.equal(app.projectsOverviewOpen, true);

      win.location.pathname = "/tasks/t-1";
      app.onPopState();
      await new Promise((r) => setTimeout(r, 15));
      assert.equal(app.projectsOverviewOpen, false);
      assert.equal(app.fullPageOpen, true);

      // 7. Dirty-notes guard blocks navigation from open task detail
      app.notesDirty = true;
      app.openProjectsOverview();
      assert.ok(app.unsavedNotesAction !== null, "unsaved notes prompt shown");
      assert.equal(app.projectsOverviewOpen, false);
      app.unsavedNotesAction = null;
      app.notesDirty = false;
      app.openProjectsOverview();
      assert.equal(app.projectsOverviewOpen, true);
      assert.equal(app.detailOpen, false);
      assert.equal(app.fullPageOpen, false);

      // 8. continueBoot with deepLinkedProjectsOverview = true
      syncLoc(win, "/projects/");
      const app2 = ravnApp() as any;
      app2.projects = [{ id: "proj-a", name: "Alpha" }];
      app2.selectedProjectId = "proj-a";
      await app2.continueBoot(null, null, true);
      assert.equal(app2.projectsOverviewOpen, true);
      assert.equal(win.location.pathname, "/projects");
      assert.equal(doc.title, "Projects – Rävn");

      // 9. openProjectDashboard(projectId) switches project, closes overview, opens dashboard & pushes URL
      app.openProjectsOverview();
      await new Promise((r) => setTimeout(r, 15));
      assert.equal(app.overviewProjects.length, 2);
      assert.equal(app.filteredOverviewProjects().length, 2);
      assert.equal(app.overviewCompletionStats(app.overviewProjects[0]).pct, 50);
      app.openProjectDashboard("proj-b");
      assert.equal(app.projectsOverviewOpen, false);
      assert.equal(app.dashboardOpen, true);
      assert.equal(app.selectedProjectId, "proj-b");
      assert.equal(win.location.pathname, "/projects/proj-b/dashboard");
      assert.equal(doc.title, "Dashboard – Beta – Rävn");
    });
  } finally {
    api.getProjectReport = origGetReport;
    api.getBoard = origGetBoard;
    api.getTask = origGetTask;
    api.getProjectsOverview = origGetOverview;
  }
});
test("NavUnify: index.html has unified primary-nav, mobile nav group, board-toolbar visibility, and zero legacy nav buttons", () => {
  const html = fs.readFileSync(path.resolve(__dirname, "../index.html"), "utf-8");

  assert.match(html, /data-testid="brand-logo-btn"/);
  assert.match(html, /data-testid="primary-nav"/);
  assert.match(html, /data-testid="nav-projects-btn"/);
  assert.match(html, /data-testid="nav-board-btn"/);
  assert.match(html, /data-testid="nav-dashboard-btn"/);
  assert.match(html, /data-testid="board-toolbar"/);
  assert.match(html, /data-testid="mobile-nav-projects-btn"/);
  assert.match(html, /data-testid="mobile-nav-board-btn"/);
  assert.match(html, /data-testid="mobile-nav-dashboard-btn"/);
  assert.match(html, /data-testid="projects-overview-view"/);
  assert.match(html, /id="projects-overview-heading"/);

  for (const legacyId of [
    "dashboard-nav-btn",
    "docked-board-nav-btn",
    "docked-dashboard-nav-btn",
    "mobile-dashboard-nav-btn",
  ]) {
    assert.ok(!html.includes(`data-testid="${legacyId}"`), `legacy control ${legacyId} must be removed`);
  }
});
