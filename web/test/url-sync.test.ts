// Board URL sync (split from app.test.ts): syncUrlState replaceState, clearFilters,
// applyQueryParams/initFromUrl restoration + popstate reconciliation, and the index.html
// filter-input wiring. The pure parse/build cores live in routes.test.ts.

import test from "node:test";
import assert from "node:assert/strict";
import fs from "node:fs";
import path from "node:path";
import { fileURLToPath } from "node:url";
import { ravnApp } from "../src/app.ts";
import { parseBoardQueryParams } from "../src/routes.ts";
import { withWindow } from "./test-helpers.ts";

const __filename = fileURLToPath(import.meta.url);
const __dirname = path.dirname(__filename);

test("URL Sync: syncUrlState updates window.history.replaceState without polluting history (AC1)", () => {
  const replacedUrls: string[] = [];
  const win: any = {
    matchMedia: () => ({ matches: false, addEventListener: () => {} }),
    location: { pathname: "/", search: "", hash: "" },
    history: {
      replaceState(_state: unknown, _title: string, url: string) {
        replacedUrls.push(url);
        (globalThis as any).window.location.search = url.includes("?") ? url.slice(url.indexOf("?")) : "";
      },
    },
    setTimeout: (fn: () => void, ms?: number) => globalThis.setTimeout(fn, ms),
    clearTimeout: (id: any) => globalThis.clearTimeout(id),
  };

  withWindow(win, () => {
    const app = ravnApp() as any;
    app.selectedProjectId = "proj_alpha";
    app.filterPriority = "2";
    app.filterUnblocked = true;

    app.syncUrlState(true);
    assert.equal(replacedUrls.length, 1);
    assert.equal(replacedUrls[0], "/?project=proj_alpha&priority=2&unblocked=1");

    // Setting sort and syncing
    app.sortKey = "priority";
    app.sortDir = "asc";
    app.syncUrlState(true);
    assert.equal(replacedUrls.length, 2);
    assert.equal(replacedUrls[1], "/?project=proj_alpha&priority=2&unblocked=1&sort=priority&dir=asc");
  });
});
test("URL Sync: clearFilters clears filter parameters from URL query string (AC3)", () => {
  const replacedUrls: string[] = [];
  const win: any = {
    matchMedia: () => ({ matches: false, addEventListener: () => {} }),
    location: { pathname: "/", search: "?project=proj_alpha&priority=4&unblocked=1&q=test", hash: "" },
    history: {
      replaceState(_state: unknown, _title: string, url: string) {
        replacedUrls.push(url);
        (globalThis as any).window.location.search = url.includes("?") ? url.slice(url.indexOf("?")) : "";
      },
    },
  };

  withWindow(win, () => {
    const app = ravnApp() as any;
    app.selectedProjectId = "proj_alpha";
    app.filterPriority = "4";
    app.filterUnblocked = true;
    app.filterSearch = "test";

    // Calling clearFilters resets filter state and syncs URL immediately
    app.clearFilters();
    assert.equal(app.filterPriority, "");
    assert.equal(app.filterUnblocked, false);
    assert.equal(app.filterSearch, "");
    assert.equal(replacedUrls.length, 1);
    assert.equal(replacedUrls[0], "/?project=proj_alpha", "Filters removed from URL, project preserved");
  });
});
test("URL Sync: applyQueryParams and initFromUrl restore board state and reconcile on popstate (AC2/AC4)", () => {
  const win: any = {
    matchMedia: () => ({ matches: false, addEventListener: () => {} }),
    location: {
      pathname: "/",
      search: "?project=proj_beta&priority=1&owner=alice&due=today&unblocked=1&q=needle&sort=due_at&dir=asc",
      hash: "",
    },
    history: {
      replaceState: () => {},
    },
  };

  withWindow(win, () => {
    const app = ravnApp() as any;
    app.initFromUrl();

    assert.equal(app.selectedProjectId, "proj_beta");
    assert.equal(app.filterPriority, "1");
    assert.equal(app.filterAssignee, "alice");
    assert.equal(app.filterDue, "today");
    assert.equal(app.filterUnblocked, true);
    assert.equal(app.filterSearch, "needle");
    assert.equal(app.sortKey, "due_at");
    assert.equal(app.sortDir, "asc");

    // Popstate to an empty search clears filters back to default
    app.applyQueryParams(parseBoardQueryParams(""), true);
    assert.equal(app.filterPriority, "");
    assert.equal(app.filterAssignee, "");
    assert.equal(app.filterDue, "");
    assert.equal(app.filterUnblocked, false);
    assert.equal(app.filterSearch, "");
  });
});
test("URL Sync: index.html wires syncUrlState on filter inputs", () => {
  const htmlPath = path.resolve(__dirname, "../index.html");
  const html = fs.readFileSync(htmlPath, "utf-8");

  assert.ok(html.includes('@input="syncUrlState()"'), "Must wire input syncUrlState on search field");
  assert.ok(html.includes('@change="syncUrlState(true)"'), "Must wire change syncUrlState on dropdowns/checkboxes");
});
