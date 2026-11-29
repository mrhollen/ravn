// Board display state (split from app.test.ts): due-window filtering, hoist-parents,
// stalled/needs-attention filters + URL sync of those flags, Done pagination cap,
// card-density and my-projects init, full-text search wiring, and board/root seams.

import test from "node:test";
import assert from "node:assert/strict";
import fs from "node:fs";
import path from "node:path";
import { fileURLToPath } from "node:url";
import { DEFAULT_DONE_LIMIT, ravnApp } from "../src/app.ts";
import { buildBoardQueryString, parseBoardQueryParams } from "../src/routes.ts";
import { FULLTEXT_SEARCH_LIMIT, LS_CARD_DENSITY, SEARCH_DEBOUNCE_MS } from "../src/modules/board.ts";
import { LS_MY_PROJECTS } from "../src/filters.ts";
import { dateInputToIso, dueCalendarDate, safeStorage } from "../src/util.ts";
import { api } from "../src/api.ts";
import { localYmd } from "./test-helpers.ts";

const __filename = fileURLToPath(import.meta.url);
const __dirname = path.dirname(__filename);

function dueTask(id: string, daysFromToday: number, status: "todo" | "doing" | "done" = "todo"): any {
  return { id, title: `due ${id}`, status, priority: 3, version: 1, created_at: "2026-01-01T00:00:00Z", updated_at: "2026-01-01T00:00:00Z", due_at: `${localYmd(daysFromToday)}T00:00:00Z` };
}

test("Due: 'Due today' filter matches exactly today and excludes older overdue tasks (AC3)", () => {
  const app = ravnApp();
  const todayTask = dueTask("TODAY", 0);
  const oldOverdue = dueTask("OLD", -9); // the leak: used to appear in "today"
  const tomorrow = dueTask("TOMORROW", 1);
  const doneToday = dueTask("DONE_TODAY", 0, "done");
  app.board = { project_id: "P", tasks: { todo: [todayTask, oldOverdue, tomorrow], doing: [], done: [doneToday] }, counts: { todo: 3, doing: 0, done: 1 } } as any;

  app.filterDue = "today";
  const todayIds = app.columns().find((c) => c.status === "todo")!.tasks.map((t) => t.id).sort();
  assert.deepEqual(todayIds, ["TODAY"], `older overdue tasks must not leak into "Due today", got ${todayIds}`);

  app.filterDue = "overdue";
  const overdueIds = app.columns().find((c) => c.status === "todo")!.tasks.map((t) => t.id).sort();
  assert.deepEqual(overdueIds, ["OLD"], `only genuinely past-due tasks match "Overdue", got ${overdueIds}`);

  app.filterDue = "week";
  const weekIds = app.columns().find((c) => c.status === "todo")!.tasks.map((t) => t.id).sort();
  assert.deepEqual(weekIds, ["TODAY", "TOMORROW"], `"This week" is a forward window: ${weekIds}`);

  app.filterDue = "";
  const allIds = app.columns().find((c) => c.status === "todo")!.tasks.map((t) => t.id).sort();
  assert.deepEqual(allIds, ["OLD", "TODAY", "TOMORROW"]);
});
test("Due: editing round-trip preserves the calendar day shown on the card (duplicate task nuance)", () => {
  const app = ravnApp();
  // Canonical stored value (this app's own write format).
  app.detail = { id: "X", title: "t", description: "", priority: 3, due_at: `${localYmd(0)}T00:00:00Z`, assignee: undefined } as any;
  app.startEditing();
  assert.equal(app.editDraft.due, localYmd(0), "picker shows the same day the card badge shows");
  assert.equal(dateInputToIso(app.editDraft.due), (app.detail as any).due_at, "re-saving unchanged shifts nothing (bit-identical)");

  // Offset-bearing value written by an external tool: picker and re-save stay on the UTC calendar day.
  app.detail = { id: "Y", title: "t", description: "", priority: 3, due_at: `${localYmd(2)}T08:00:00+08:00`, assignee: undefined } as any;
  app.startEditing();
  assert.equal(app.editDraft.due, localYmd(2), "offset value → same UTC calendar day in the picker");
  const resaved = dateInputToIso(app.editDraft.due)!;
  assert.equal(dueCalendarDate(resaved), localYmd(2), "re-save keeps the calendar day even for offset values");

  // No due date → empty picker.
  app.detail = { id: "Z", title: "t", priority: 3, assignee: undefined } as any;
  app.startEditing();
  assert.equal(app.editDraft.due, "");
});
test("HoistParents: defaults ON when unset, malformed value falls back to ON, toggle persists", () => {
  safeStorage.clear();
  const app = ravnApp();
  assert.equal(app.hoistParents, true, "new user gets hoisting ON by default");

  // Flip OFF → persisted as a raw JSON boolean.
  app.toggleHoistParents();
  assert.equal(app.hoistParents, false);
  assert.equal(safeStorage.getItem("ravn.hoist_parents"), "false");
  assert.equal(ravnApp().hoistParents, false, "OFF persists across restarts");

  // Flip back ON → persisted and restored.
  app.toggleHoistParents();
  assert.equal(app.hoistParents, true);
  assert.equal(ravnApp().hoistParents, true, "ON persists across restarts");

  // Malformed stored values never throw and fall back to the ON default.
  safeStorage.setItem("ravn.hoist_parents", "{not json");
  assert.equal(ravnApp().hoistParents, true);
  safeStorage.clear();
});
test("HoistParents: hoists within server order and under an active sort; OFF = plain behavior", () => {
  safeStorage.clear();
  const app = ravnApp(); // hoist ON by default
  const t = (id: string, priority: number, subtaskTotal?: number) =>
    ({ id, title: id, status: "todo", priority, version: 1, created_at: "2026-01-01T00:00:00Z", updated_at: "2026-01-01T00:00:00Z", subtask_total: subtaskTotal } as any);

  // Server order: parentA (P3), soloC (P2), parentB (P1).
  app.board = { project_id: "P", tasks: { todo: [t("parentA", 3, 2), t("soloC", 2), t("parentB", 1, 1)], doing: [], done: [] }, counts: {} } as any;
  const titles = () => app.columns().find((c) => c.status === "todo")!.tasks.map((x) => x.title);

  // ON + no sort key → groups hoisted, original relative order kept within each.
  assert.equal(app.sortKey, "");
  assert.deepEqual(titles(), ["parentA", "parentB", "soloC"]);

  // ON + priority asc → each group sorted by the active key: [B(1), A(3)] then rest.
  app.sortKey = "priority";
  app.setSort(); // applies the criterion's default direction (asc for priority)
  assert.deepEqual(titles(), ["parentB", "parentA", "soloC"]);

  // OFF + same sort → plain whole-array sort; parents are not special-cased.
  app.toggleHoistParents();
  assert.deepEqual(titles(), ["parentB", "soloC", "parentA"]);

  // OFF + no sort key → exact server order (today's behavior).
  app.clearSort();
  assert.deepEqual(titles(), ["parentA", "soloC", "parentB"]);

  safeStorage.clear();
});
test("BoardWiring: applyDetail learns blocked state for the CURRENT project only (root → board module seam)", () => {
  const app = ravnApp() as any;
  // Network-side collaborators are irrelevant here — stub them out.
  app.connectSse = () => {};
  app.loadBoard = async () => {};

  app.detailOpen = true;
  app.detailId = "b9";
  app.selectedProjectId = "B";
  // A real board load has already scoped the cache to B by the time a detail
  // lands — establish that pre-condition directly.
  app.resetBlockedCache("B");

  const detailB: any = { id: "b9", project_id: "B", notes: "", comments: [], assignee: undefined, blocked: true };
  app.applyDetail(detailB);
  assert.equal(app.isBlocked("b9"), true, "current-project task's blocked state is learned via the root seam");

  // The drawer outlives a dropdown switch to C (selectProject does not close
  // it) — A's refresh landing post-switch must not contaminate C's cache.
  app.detailId = "a9";
  app.selectedProjectId = "C";
  app.selectProject();
  const detailA: any = { id: "a9", project_id: "A", notes: "", comments: [], assignee: undefined, blocked: true };
  app.applyDetail(detailA);

  assert.equal(app.isBlocked("a9"), false, "foreign payload is never learned");
  assert.equal(app.isBlocked("b9"), false, "B's entries can't surface in C (fail-closed scope)");
});
test("Stalled filter: pill count, columns() predicate, and filter wiring (01M5XSNR8VWZTP66GT7ABNSJC1)", () => {
  const app = ravnApp() as any;
  const now = 1_700_000_000_000;
  app.nowTick = now;
  const actor = { name: "runner", type: "agent" };
  const freshIso = new Date(now - 2 * 60_000).toISOString();
  const staleIso = new Date(now - 90 * 60_000).toISOString();
  app.board = {
    project_id: "p",
    counts: { todo: 1, doing: 3, done: 0 },
    tasks: {
      todo: [{ id: "t1", title: "todo bystander", status: "todo", priority: 2, version: 1, created_at: freshIso, updated_at: staleIso }],
      doing: [
        // expired lease → stalled (updated recently, but the lease lapsed)
        { id: "d1", title: "stalled-lease", status: "doing", priority: 2, version: 1, created_at: freshIso, updated_at: freshIso, claimed_by: actor, claim_expires_at: new Date(now - 60_000).toISOString() },
        // unclaimed + idle > 60 min → stalled
        { id: "d2", title: "stalled-idle", status: "doing", priority: 2, version: 1, created_at: freshIso, updated_at: staleIso },
        // active lease + fresh update → healthy
        { id: "d3", title: "healthy", status: "doing", priority: 2, version: 1, created_at: freshIso, updated_at: freshIso, claimed_by: actor, claim_expires_at: new Date(now + 600_000).toISOString() },
      ],
      done: [],
    },
  } as any;

  // Pill count + accessible label.
  assert.equal(app.stalledExpiredCount(), 2);
  assert.equal(app.stalledAlertLabel(), "2 abandoned/stalled tasks");

  // columns() with the filter ON keeps exactly the stalled set (composes like other filters).
  app.filterStalled = true;
  const cols = app.columns();
  const doingCol = cols.find((c: any) => c.status === "doing");
  assert.deepEqual(doingCol.tasks.map((t: any) => t.id).sort(), ["d1", "d2"], "only stalled doing tasks stay visible");
  assert.equal(cols.find((c: any) => c.status === "todo")!.tasks.length, 0, "todo tasks can never match the stalled set");

  // First-class filter semantics: counts as active; clearFilters resets it.
  assert.equal(app.hasActiveFilters(), true);
  app.clearFilters();
  assert.equal(app.filterStalled, false);
  assert.equal(app.hasActiveFilters(), false);
  assert.equal(app.columns().find((c: any) => c.status === "doing")!.tasks.length, 3, "clearing restores the full board");

  // toggleStalledFilter() inverts the state (the alert pill's click handler).
  app.toggleStalledFilter();
  assert.equal(app.filterStalled, true);
  app.toggleStalledFilter();
  assert.equal(app.filterStalled, false);
});
test("Stalled filter URL sync: stalled=1 parses, builds, and round-trips (01M5XSNR8VWZTP66GT7ABNSJC1)", () => {
  // Parsing.
  const parsed = parseBoardQueryParams("?project=p&unblocked=1&stalled=1");
  assert.equal(parsed.stalled, true);
  assert.equal(parsed.unblocked, true);
  assert.equal(parseBoardQueryParams("?project=p&stalled=0").stalled, undefined, "only '1'/'true' activate the filter");

  // Building + round-trip.
  const built = buildBoardQueryString({ project: "p", stalled: true });
  assert.equal(built, "?project=p&stalled=1");
  assert.equal(parseBoardQueryParams(built).stalled, true);

  // The app instance includes the flag only while active.
  const app = ravnApp() as any;
  app.selectedProjectId = "p";
  app.filterStalled = false;
  assert.ok(!app.buildBoardQueryString().includes("stalled="));
  app.filterStalled = true;
  assert.ok(app.buildBoardQueryString().includes("stalled=1"));

  // applyQueryParams restores (and popstate clears) the toggle.
  const fresh = ravnApp() as any;
  fresh.applyQueryParams({ stalled: true }, false);
  assert.equal(fresh.filterStalled, true);
  fresh.applyQueryParams({}, true); // popstate with no stalled param → reset to off
  assert.equal(fresh.filterStalled, false);
});
test("Needs-attention filter: badge helper, columns() predicate, and filter wiring (01M5XTAYKJGP878ZEZB7TJW4ZB)", () => {
  const app = ravnApp() as any;
  const now = 1_700_000_000_000;
  app.nowTick = now; // pinned clock for the stalled-predicate composition check below
  const iso = new Date(now).toISOString();
  const mk = (id: string, status: "todo" | "doing" | "done", last_comment_kind?: string) => ({
    id,
    title: id,
    status,
    priority: 2,
    version: 1,
    created_at: iso,
    updated_at: iso,
    last_comment_kind, // undefined = no comments (omitted on the wire)
  });

  app.board = {
    project_id: "p",
    counts: { todo: 3, doing: 2, done: 1 },
    tasks: {
      todo: [mk("q1", "todo", "question"), mk("r1", "todo", "progress"), mk("n1", "todo")],
      doing: [mk("h1", "doing", "handoff"), mk("r2", "doing")],
      done: [mk("d1", "done", "question")],
    },
  } as any;

  // Badge helper: per-kind result, and null for routine/no-comment/DONE tasks.
  assert.equal(app.attentionBadgeKind(mk("x", "todo", "question")), "question");
  assert.equal(app.attentionBadgeKind(mk("x", "doing", "handoff")), "handoff");
  assert.equal(app.attentionBadgeKind(mk("x", "todo", "progress")), null);
  assert.equal(app.attentionBadgeKind(mk("x", "todo")), null);
  assert.equal(app.attentionBadgeKind(mk("x", "done", "question")), null, "done tasks never badge");

  // Filter ON → columns() keeps EXACTLY the open question+handoff set.
  app.filterNeedsAttention = true;
  let cols = app.columns();
  assert.deepEqual(cols.find((c: any) => c.status === "todo")!.tasks.map((t: any) => t.id), ["q1"]);
  assert.deepEqual(cols.find((c: any) => c.status === "doing")!.tasks.map((t: any) => t.id), ["h1"]);
  assert.equal(cols.find((c: any) => c.status === "done")!.tasks.length, 0, "done tasks are never shown by this filter");

  // AND-composition with the STALLED predicate: make both doing rows idle-stale
  // (>60 min untouched vs nowTick), so a task survives only if it matches BOTH.
  for (const t of app.board.tasks.doing as any[]) {
    t.updated_at = new Date(now - 90 * 60_000).toISOString();
  }
  app.filterStalled = true;
  cols = app.columns();
  assert.deepEqual(cols.find((c: any) => c.status === "doing")!.tasks.map((t: any) => t.id), ["h1"], "stalled AND attention");
  assert.equal(cols.find((c: any) => c.status === "todo")!.tasks.length, 0, "q1 is attention but todo — stalled keeps only doing");

  // First-class filter semantics: counts as active; clearFilters resets it (and stalled).
  assert.equal(app.hasActiveFilters(), true);
  app.clearFilters();
  assert.equal(app.filterNeedsAttention, false);
  assert.equal(app.filterStalled, false);
  assert.equal(app.hasActiveFilters(), false);
  assert.equal(app.columns().find((c: any) => c.status === "doing")!.tasks.length, 2, "clearing restores the full board");
});
test("Needs-attention URL sync: attention=1 parses, builds, and round-trips (01M5XTAYKJGP878ZEZB7TJW4ZB)", () => {
  // Parsing.
  const parsed = parseBoardQueryParams("?project=p&stalled=1&attention=1");
  assert.equal(parsed.attention, true);
  assert.equal(parsed.stalled, true);
  assert.equal(parseBoardQueryParams("?project=p&attention=0").attention, undefined, "only '1'/'true' activate the filter");

  // Building + round-trip.
  const built = buildBoardQueryString({ project: "p", attention: true });
  assert.equal(built, "?project=p&attention=1");
  assert.equal(parseBoardQueryParams(built).attention, true);

  // The app instance includes the flag only while active (and never collides with stalled=).
  const app = ravnApp() as any;
  app.selectedProjectId = "p";
  app.filterNeedsAttention = false;
  assert.ok(!app.buildBoardQueryString().includes("attention="));
  app.filterNeedsAttention = true;
  assert.ok(app.buildBoardQueryString().includes("attention=1"));

  // applyQueryParams restores (and popstate clears) the toggle.
  const fresh = ravnApp() as any;
  fresh.applyQueryParams({ attention: true }, false);
  assert.equal(fresh.filterNeedsAttention, true);
  fresh.applyQueryParams({}, true); // popstate with no attention param → reset to off
  assert.equal(fresh.filterNeedsAttention, false);
});
test("CardDensity: app state initialization, toggle and persistence", () => {
  safeStorage.clear();
  const app = ravnApp() as any;
  assert.equal(app.cardDensity, "comfortable");

  app.toggleCardDensity();
  assert.equal(app.cardDensity, "compact");
  assert.equal(safeStorage.getItem(LS_CARD_DENSITY), "compact");

  app.toggleCardDensity();
  assert.equal(app.cardDensity, "comfortable");
  assert.equal(safeStorage.getItem(LS_CARD_DENSITY), "comfortable");

  app.setCardDensity("compact");
  assert.equal(app.cardDensity, "compact");
  assert.equal(safeStorage.getItem(LS_CARD_DENSITY), "compact");
});
test("MyProjects: ravnApp initializes myProjectsOnly from the persisted flag", () => {
  safeStorage.clear();
  assert.equal((ravnApp() as any).myProjectsOnly, false, "no stored value → off at init");
  safeStorage.setItem(LS_MY_PROJECTS, "1");
  assert.equal((ravnApp() as any).myProjectsOnly, true, "'1' → on at init");
});
test("DonePagination: columns() caps Done tasks to doneLimit and orders by recency", () => {
  const app = ravnApp() as any;
  assert.equal(DEFAULT_DONE_LIMIT, 20);
  assert.equal(app.doneLimit, 20);

  // Generate 25 done tasks with staggered completion/update times
  const doneTasks = Array.from({ length: 25 }, (_, i) => ({
    id: `task-${String(i).padStart(2, "0")}`,
    title: `Done Task ${i}`,
    status: "done",
    priority: 3,
    version: 1,
    created_at: `2026-10-01T10:00:${String(i).padStart(2, "0")}Z`,
    updated_at: `2026-10-02T12:00:${String(i).padStart(2, "0")}Z`,
    completed_at: `2026-10-02T12:00:${String(i).padStart(2, "0")}Z`,
  }));

  app.board = {
    project_id: "test-proj",
    tasks: {
      todo: [],
      doing: [],
      done: doneTasks,
    },
  };

  const cols = app.columns();
  const doneCol = cols.find((c: any) => c.status === "done");
  assert.ok(doneCol);
  assert.equal(doneCol.totalCount, 25);
  assert.equal(doneCol.tasks.length, 20, "Should cap rendered Done tasks to default limit of 20");
  // Server order sort: task-24 has latest timestamp -> should be first
  assert.equal(doneCol.tasks[0].id, "task-24");
  assert.equal(doneCol.tasks[19].id, "task-05");

  // Show more (step = 20) -> limit becomes 40 -> renders all 25
  app.showMoreDone();
  assert.equal(app.doneLimit, 40);
  const colsExpanded = app.columns();
  const doneColExpanded = colsExpanded.find((c: any) => c.status === "done");
  assert.equal(doneColExpanded.tasks.length, 25);

  // Collapse -> resets to 20
  app.collapseDone();
  assert.equal(app.doneLimit, 20);
  const colsCollapsed = app.columns();
  const doneColCollapsed = colsCollapsed.find((c: any) => c.status === "done");
  assert.equal(doneColCollapsed.tasks.length, 20);

  // Show all -> Infinity -> renders all 25
  app.showAllDone();
  assert.equal(app.doneLimit, Infinity);
  const colsAll = app.columns();
  const doneColAll = colsAll.find((c: any) => c.status === "done");
  assert.equal(doneColAll.tasks.length, 25);
});
test("DonePagination & Density: index.html wires markup for pagination and density toggle", () => {
  const htmlPath = path.resolve(__dirname, "../index.html");
  const html = fs.readFileSync(htmlPath, "utf-8");

  // Verify pagination testids exist in index.html
  assert.ok(html.includes('data-testid="done-pagination"'), "Must wire done-pagination container");
  assert.ok(html.includes('data-testid="done-show-more"'), "Must wire done-show-more button");
  assert.ok(html.includes('data-testid="done-show-all"'), "Must wire done-show-all button");
  assert.ok(html.includes('data-testid="done-collapse"'), "Must wire done-collapse button");

  // Verify card density controls in toolbar
  assert.ok(html.includes('data-testid="card-density-toggle"'), "Must wire card-density-toggle in toolbar");
  assert.ok(html.includes(':data-card-density="cardDensity"'), "Must set data-card-density on card article");
});
test("BoardWiring: project switch cancels the pending search, retires its in-flight result, and re-arms for the new selection", async () => {
  const origGetBoard = api.getBoard;
  const origListTasks = api.listTasks;
  try {
    const listCalls: any[] = [];
    (api as any).listTasks = async (params: any) => {
      listCalls.push({ ...params });
      await new Promise((r) => setTimeout(r, 60)); // the left project's query stays slow…
      return params.project_id === "A"
        ? { tasks: [{ id: "a-hit" }], total: 1, limit: 100, offset: 0 }
        : { tasks: [{ id: "b-hit" }], total: 1, limit: 100, offset: 0 };
    };
    (api as any).getBoard = async (pid: string) => ({
      project_id: pid, counts: {}, tasks: { todo: [], doing: [], done: [] },
    });

    const app = ravnApp() as any;
    app.connectSse = () => {};
    app.projects = [{ id: "A", name: "Alpha" }, { id: "B", name: "Beta" }];
    app.selectedProjectId = "A";
    app.board = { project_id: "A", counts: {}, tasks: {} };
    app.filterSearch = "term";

    const inFlight = app.runFullTextSearch(); // A's query initiates immediately…
    app.pickProject("B");                    // …and the switch lands before it settles

    assert.equal(listCalls.some((p) => p.project_id === "A"), true, "A's already-running query completes its request");
    await inFlight;
    await new Promise((r) => setTimeout(r, SEARCH_DEBOUNCE_MS + 200)); // let the re-armed B query settle

    assert.equal(listCalls.filter((p) => p.project_id === "B").length, 1, "exactly ONE re-armed query for the new selection");
    assert.equal(app.isDescriptionNotesMatch({ id: "a-hit", title: "x" }), false, "A's match ids never surface in B");
    assert.equal(app.isDescriptionNotesMatch({ id: "b-hit", title: "x" }), true, "B's settled query populates the union");
  } finally {
    (api as any).getBoard = origGetBoard;
    (api as any).listTasks = origListTasks;
  }
});
test("FullTextSearch: index.html renders the match-source chip and hides done pagination while searching", () => {
  const html = fs.readFileSync(path.resolve(__dirname, "../index.html"), "utf-8");

  // The chip exists with a stable testid and is driven by the app predicate.
  assert.match(html, /data-testid="match-source-chip"/);
  assert.match(html, /x-show="isDescriptionNotesMatch\(task\)"/);
  assert.ok(html.includes("matched in description/notes"), "chip label text");

  // The done-pagination footer's x-show (immediately preceding its testid attr)
  // must suppress itself while a search is active.
  const idx = html.indexOf('data-testid="done-pagination"');
  assert.ok(idx !== -1, "done-pagination footer exists");
  const footerHead = html.slice(Math.max(0, idx - 400), idx);
  assert.ok(footerHead.includes("filterSearch.trim() === ''"), "footer hidden while searching");

  // Desktop AND mobile filter inputs share the ONE filterSearch binding —
  // both stay in sync for free.
  assert.equal((html.match(/x-model="filterSearch"/g) ?? []).length, 2, "exactly two inputs bound to filterSearch");

  // listTasksParams (the board's own fetch) must NOT leak the search term —
  // the board stays unfiltered; only the debounced api.listTasks call searches.
  assert.equal(FULLTEXT_SEARCH_LIMIT >= 100, true, "full-text page requests a full server page");
});
