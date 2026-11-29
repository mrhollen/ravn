// Dashboard navigation (split from app.test.ts): open/closeDashboard push/pop of
// /projects/<id>/dashboard with deep-link replaceState, project-in-URL P4 switch/restore,
// board<->dashboard<->/tasks/<id> popstate + keyboard shortcuts, and dashboard upgrade
// drill-downs. Root-level history/glue concerns.

import test from "node:test";
import assert from "node:assert/strict";
import { ravnApp } from "../src/app.ts";
import { api } from "../src/api.ts";
import { FakeEl, makeDoc, withWindow } from "./test-helpers.ts";

test("DashboardNav: openDashboard / closeDashboard push and pop /projects/<id>/dashboard, and deep-links replaceState", async () => {
  const origGetReport = api.getProjectReport;
  const origGetBoard = api.getBoard;
  const historyStack: string[] = ["/"];
  let idx = 0;
  let backCalls = 0;
  const replaced: string[] = [];

  const syncLoc = (win: any, url: string) => {
    const q = url.indexOf("?");
    win.location.pathname = q === -1 ? url : (url.slice(0, q) || "/");
    win.location.search = q === -1 ? "" : url.slice(q);
  };

  const win: any = {
    innerWidth: 1280,
    matchMedia: () => ({ matches: false, addEventListener: () => {} }),
    location: { pathname: "/", search: "", hash: "" },
    history: {
      pushState(_s: unknown, _t: string, url: string) {
        historyStack.splice(idx + 1);
        historyStack.push(url);
        idx = historyStack.length - 1;
        syncLoc(win, url);
      },
      replaceState(_s: unknown, _t: string, url: string) {
        replaced.push(url);
        historyStack[idx] = url;
        syncLoc(win, url);
      },
      back() {
        backCalls++;
        if (idx > 0) {
          idx--;
          syncLoc(win, historyStack[idx]);
        }
      },
    },
  };

  try {
    (api as any).getProjectReport = async (pid: string) => ({
      project_id: pid,
      counts: { by_status: { todo: 1, doing: 0, done: 0 }, by_priority: {} },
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
      columns: { todo: [], doing: [], done: [] },
    });

    await withWindow(win, async () => {
      const app = ravnApp() as any;
      app.projects = [
        { id: "proj-a", name: "Alpha" },
        { id: "proj-b", name: "Beta" },
      ];
      app.selectedProjectId = "proj-a";
      app.appBooted = true;

      // 1. User-driven open pushes /projects/proj-a/dashboard
      app.openDashboard();
      assert.equal(app.dashboardOpen, true);
      assert.equal(app.dashboardPushed, true);
      assert.equal(win.location.pathname, "/projects/proj-a/dashboard");

      // syncUrlState is a no-op while dashboardOpen
      app.syncUrlState(true);
      assert.equal(win.location.pathname, "/projects/proj-a/dashboard");

      // 2. Switching project while on dashboard uses replaceState to update project segment
      app.selectedProjectId = "proj-b";
      app.selectProject();
      assert.equal(win.location.pathname, "/projects/proj-b/dashboard");

      // 3. Closing a pushed dashboard calls history.back()
      app.closeDashboard();
      assert.equal(app.dashboardOpen, false);
      assert.equal(backCalls, 1);
      assert.equal(win.location.pathname, "/");

      // 4. Deep-linked boot adopts project even if another was stored, without pushing history
      historyStack.length = 0;
      historyStack.push("/projects/proj-b/dashboard");
      idx = 0;
      syncLoc(win, "/projects/proj-b/dashboard");
      const app2 = ravnApp() as any;
      app2.projects = [
        { id: "proj-a", name: "Alpha" },
        { id: "proj-b", name: "Beta" },
      ];
      app2.selectedProjectId = "proj-a"; // previously stored selection
      app2.appBooted = true;
      await app2.continueBoot(null, "proj-b");
      assert.equal(app2.selectedProjectId, "proj-b");
      assert.equal(app2.dashboardOpen, true);
      assert.equal(app2.dashboardPushed, false);
      assert.equal(win.location.pathname, "/projects/proj-b/dashboard");

      // Closing a deep-linked dashboard uses replaceState (never history.back())
      const backBefore = backCalls;
      app2.closeDashboard();
      assert.equal(backCalls, backBefore);
      assert.equal(app2.dashboardOpen, false);
      assert.equal(win.location.pathname, "/");
      assert.ok(replaced.some((u) => u.startsWith("/?project=proj-b")));
    });
  } finally {
    api.getProjectReport = origGetReport;
    api.getBoard = origGetBoard;
  }
});
test("ProjectInUrl (P4): user switch pushes /?project=<id>; Back/Forward restore project + filters; adoption never pushes", async () => {
  const origGetBoard = api.getBoard;
  // Start where boot left us: the stored project A on the board route, no filters.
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

  try {
    (api as any).getBoard = async (pid: string) => ({
      project_id: pid,
      columns: { todo: [], doing: [], done: [] },
    });

    await withWindow(win, async () => {
      const app = ravnApp() as any;
      app.projects = [
        { id: "proj-a", name: "Alpha" },
        { id: "proj-b", name: "Beta" },
      ];
      app.selectedProjectId = "proj-a";
      app.appBooted = true;

      // Priority filter on A — in the browser this fires $watch → syncUrlState;
      // under node:test the root no-ops $watch, so invoke the same immediate
      // sync explicitly. Filter writes REPLACE in place (no history pollution).
      app.filterPriority = "4";
      app.syncUrlState(true);
      assert.equal(historyStack.length, 1, "filter sync replaces in place and never pushes");
      assert.equal(win.location.search, "?project=proj-a&priority=4");

      // P4: a user-initiated project switch PUSHES one history entry carrying
      // the new project + the active filter set.
      app.pickProject("proj-b");
      assert.equal(app.selectedProjectId, "proj-b");
      assert.equal(historyStack.length, 2, "project switch must add exactly one history entry");
      assert.equal(win.location.search, "?project=proj-b&priority=4");

      // Back → the browser pops to A's entry; the app reconciles (onPopState's
      // board branch) and restores project AND the full filter set from the URL.
      win.history.back();
      assert.equal(win.location.search, "?project=proj-a&priority=4");
      app.onPopState();
      assert.equal(app.selectedProjectId, "proj-a", "back restores project A");
      assert.equal(app.filterPriority, "4", "back restores A's filter set");

      // On A the user clears the priority → replaces in place (A entry unfiltered).
      app.filterPriority = "";
      app.syncUrlState(true);
      assert.equal(win.location.search, "?project=proj-a");

      // Forward → B's pushed entry restores both project and filters again.
      win.history.forward();
      assert.equal(win.location.search, "?project=proj-b&priority=4");
      app.onPopState();
      assert.equal(app.selectedProjectId, "proj-b", "forward restores project B");
      assert.equal(app.filterPriority, "4", "forward restores B's filter set");

      // Deep-link adoption at boot never pushes: a fresh root adopting the
      // stored selection A + a dashboard deep link for B keeps one entry.
      historyStack.length = 0;
      historyStack.push("/projects/proj-b/dashboard");
      idx = 0;
      syncLoc(win, "/projects/proj-b/dashboard");
      const app2 = ravnApp() as any;
      app2.projects = [
        { id: "proj-a", name: "Alpha" },
        { id: "proj-b", name: "Beta" },
      ];
      app2.selectedProjectId = "proj-a"; // previously stored selection
      app2.appBooted = true;
      await app2.continueBoot(null, "proj-b");
      assert.equal(app2.selectedProjectId, "proj-b");
      assert.equal(historyStack.length, 1, "boot deep-link adoption must not push");
      assert.equal(win.location.pathname, "/projects/proj-b/dashboard");
    });
  } finally {
    api.getBoard = origGetBoard;
  }
});
test("DashboardNav: board <-> dashboard <-> /tasks/<id> popstate and keyboard shortcuts (d / Escape)", async () => {
  const origGetReport = api.getProjectReport;
  const origGetBoard = api.getBoard;
  const origGetTask = api.getTask;
  const origGetOverview = api.getProjectsOverview;

  const win: any = {
    innerWidth: 1280,
    matchMedia: () => ({ matches: false, addEventListener: () => {} }),
    location: { pathname: "/", search: "", hash: "" },
    history: {
      pushState(_s: unknown, _t: string, url: string) {
        win.location.pathname = url;
        win.location.search = "";
      },
      replaceState(_s: unknown, _t: string, url: string) {
        const q = url.indexOf("?");
        win.location.pathname = q === -1 ? url : (url.slice(0, q) || "/");
        win.location.search = q === -1 ? "" : url.slice(q);
      },
      back() {},
    },
  };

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
      columns: { todo: [], doing: [], done: [] },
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

    await withWindow(win, async () => {
      const app = ravnApp() as any;
      app.projects = [{ id: "proj-a", name: "Alpha" }];
      app.selectedProjectId = "proj-a";
      app.appBooted = true;

      // Keyboard "d" opens dashboard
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
      assert.equal(app.dashboardOpen, true);
      assert.equal(win.location.pathname, "/projects/proj-a/dashboard");

      // Opening full-page task from dashboard closes dashboard & pushes /tasks/<id>
      app.detail = { id: "task-1", title: "Detail Task" };
      app.detailOpen = true;
      app.detailId = "task-1";
      app.openFullPage("task-1");
      assert.equal(app.dashboardOpen, false);
      assert.equal(app.fullPageOpen, true);
      assert.equal(win.location.pathname, "/tasks/task-1");

      // Popstate back to /projects/proj-a/dashboard closes fullPage & opens dashboard
      win.location.pathname = "/projects/proj-a/dashboard";
      app.onPopState();
      assert.equal(app.fullPageOpen, false);
      assert.equal(app.detailOpen, false);
      assert.equal(app.dashboardOpen, true);

      // Popstate forward to /tasks/task-1 closes dashboard & opens fullPage
      win.location.pathname = "/tasks/task-1";
      app.onPopState();
      await new Promise((r) => setTimeout(r, 10));
      assert.equal(app.dashboardOpen, false);
      assert.equal(app.fullPageOpen, true);

      // Calling openDashboard() directly from fullPage closes detail without back() and pushes dashboard
      app.openDashboard();
      assert.equal(app.fullPageOpen, false);
      assert.equal(app.detailOpen, false);
      assert.equal(app.dashboardOpen, true);
      assert.equal(win.location.pathname, "/projects/proj-a/dashboard");

      // Escape closes dashboard when no overlay is open
      app.dismissTop();
      assert.equal(app.dashboardOpen, false);
    });
  } finally {
    api.getProjectReport = origGetReport;
    api.getBoard = origGetBoard;
    api.getTask = origGetTask;
  }
});
test("DashboardUpgrade: drillDownToBoard, clearFilterStatus/Blocked, setDashboardHistoryDays, and dashboardKpiSummary", async () => {
  const origGetReport = api.getProjectReport;
  const origGetHistory = api.getProjectReportHistory;
  const win: any = {
    innerWidth: 1280,
    matchMedia: () => ({ matches: false, addEventListener: () => {} }),
    location: { pathname: "/", search: "?project=proj-a", hash: "" },
    history: {
      pushState(_s: unknown, _t: string, url: string) {
        const q = url.indexOf("?");
        win.location.pathname = q === -1 ? url : (url.slice(0, q) || "/");
        win.location.search = q === -1 ? "" : url.slice(q);
      },
      replaceState(_s: unknown, _t: string, url: string) {
        const q = url.indexOf("?");
        win.location.pathname = q === -1 ? url : (url.slice(0, q) || "/");
        win.location.search = q === -1 ? "" : url.slice(q);
      },
      back() {
        throw new Error("drillDownToBoard must not call history.back()");
      },
    },
  };

  try {
    (api as any).getProjectReport = async (pid: string) => ({
      project_id: pid,
      counts: { by_status: { todo: 1, doing: 2, done: 1 }, by_priority: { "0": 1, "1": 2, "2": 1 } },
      active_claims: [{ id: "t1", title: "Claimed", claim_expires_at: "2026-11-16T12:15:00Z", remaining_sec: 300 }],
      expired_claims: [],
      stalled_tasks: [{ id: "t2", title: "Stalled", last_activity_at: "2026-11-16T10:00:00Z", idle_minutes: 90 }],
      bottlenecks: [],
      open_blocked_by: [{ blocker: { id: "b1", title: "Blocker" }, blocked: [{ id: "t3", title: "Blocked" }] }],
      recently_completed: [],
      workload: {},
    });
    (api as any).getProjectReportHistory = async (pid: string, opts?: { days?: number; bucket?: string }) => ({
      project_id: pid,
      days: opts?.days ?? 30,
      bucket: opts?.bucket ?? "day",
      series: [],
    });

    await withWindow(win, async () => {
      const app = ravnApp() as any;
      app.projects = [{ id: "proj-a", name: "Alpha" }];
      app.selectedProjectId = "proj-a";
      app.appBooted = true;
      app.openDashboard();
      await new Promise((r) => setTimeout(r, 0));

      assert.deepEqual(app.HISTORY_DAY_OPTIONS, [7, 14, 30, 90]);
      assert.deepEqual(app.dashboardKpiSummary(), {
        completionPct: 25,
        doneCount: 1,
        totalCount: 4,
        activeClaimsCount: 1,
        blockedCount: 1,
        stalledCount: 1,
      });

      await app.setDashboardHistoryDays(7);
      assert.equal(app.dashboardHistoryDays, 7);
      assert.equal(app.dashboardHistory?.days, 7);

      // Drill down to status=doing clears prior filters, closes dashboard, and replaces URL cleanly
      app.filterPriority = "4";
      app.filterUnblocked = true;
      app.showArchived = true;
      app.drillDownToBoard({ status: "doing" });
      assert.equal(app.dashboardOpen, false);
      assert.equal(app.showArchived, false);
      assert.equal(app.filterPriority, "");
      assert.equal(app.filterUnblocked, false);
      assert.equal(app.filterStatus, "doing");
      assert.equal(win.location.pathname, "/");
      assert.equal(win.location.search, "?project=proj-a&status=doing");

      app.clearFilterStatus();
      assert.equal(app.filterStatus, "");
      assert.equal(win.location.search, "?project=proj-a");

      // Drill down to blocked=true + priority/assignee/stalled variants
      app.openDashboard();
      app.drillDownToBoard({ blocked: true });
      assert.equal(app.filterBlocked, true);
      assert.equal(win.location.search, "?project=proj-a&blocked=1");
      app.clearFilterBlocked();
      assert.equal(app.filterBlocked, false);
      assert.equal(win.location.search, "?project=proj-a");

      app.openDashboard();
      app.drillDownToBoard({ priority: 0 });
      assert.equal(app.filterPriority, "0");
      assert.equal(win.location.search, "?project=proj-a&priority=0");

      app.openDashboard();
      app.drillDownToBoard({ assignee: "ada" });
      assert.equal(app.filterAssignee, "ada");
      assert.equal(win.location.search, "?project=proj-a&owner=ada");

      app.openDashboard();
      app.drillDownToBoard({ stalled: true });
      assert.equal(app.filterStalled, true);
      assert.equal(win.location.search, "?project=proj-a&stalled=1");
    });
  } finally {
    api.getProjectReport = origGetReport;
    api.getProjectReportHistory = origGetHistory;
  }
});

// ---------------------------------------------------------------------------
// Phase 3 dialog adoption (ticket 01M7P22NW890FZND6BTX0B4EN4): the root's
// openDialog/closeDialog route every focus session through ui/dialog.ts'
// DialogController — ONE per dialog id, so stacked surfaces keep independent
// lifecycles. DOM is faked with the shared FakeEl/makeDoc harness (also used by
// test/focus.test.ts). EVERY test below closes its sessions: the focus core
// keeps module-level trap state that must not leak into later tests.
// ---------------------------------------------------------------------------
