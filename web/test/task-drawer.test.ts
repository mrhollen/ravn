// Task drawer surface (split from app.test.ts): notes scratchpad leak guards,
// stale/closed applyDetail discard, mobile-vs-modal openTask routing, and
// drawer load-error state. Root-level: drives ravnApp() open/close methods.

import test from "node:test";
import assert from "node:assert/strict";
import { ravnApp } from "../src/app.ts";
import { MOBILE_DETAIL_MAX_WIDTH, isMobileDetailViewport } from "../src/routes.ts";
import { api } from "../src/api.ts";
import { withFetch, withWindow } from "./test-helpers.ts";

function fakeDetail(id: string, notes: string): any {
  return { id, notes, comments: [], assignee: undefined, blocked: false };
}

test("Notes: closeDetail() resets the scratchpad so no draft leaks (AC1)", () => {
  const app = ravnApp();
  app.detailOpen = true;
  app.detailId = "A";
  app.notesDirty = true;
  app.notesDraft = "unsaved draft of A";
  app.notesDraftOwner = "A";

  app.closeDetail();

  assert.equal(app.detailOpen, false);
  assert.equal(app.notesDirty, false);
  assert.equal(app.notesDraft, "");
  assert.equal(app.notesDraftOwner, null);
});
test("Notes: opening another task with a dirty draft prompts and does NOT switch (AC2/AC3)", () => {
  const app = ravnApp();
  // Drawer open on A with an unsaved edit…
  app.detailOpen = true;
  app.detailId = "A";
  app.notesDirty = true;
  app.notesDraft = "draft of A";
  app.notesDraftOwner = "A";

  // …user opens B: must be held behind the confirm prompt, draft intact.
  void app.openTask("B");

  assert.deepEqual(app.unsavedNotesAction, { kind: "open", taskId: "B" });
  assert.equal(app.detailId, "A", "must not switch until confirmed");
  assert.equal(app.notesDraft, "draft of A", "dirty draft must survive the prompt");
});
test("Notes: keep-editing (cancel) preserves the draft and leaves drawer open (AC3)", () => {
  const app = ravnApp();
  app.detailOpen = true;
  app.detailId = "A";
  app.notesDirty = true;
  app.notesDraft = "draft of A";
  app.notesDraftOwner = "A";

  app.requestCloseDetail(); // close requested while dirty → prompt
  assert.deepEqual(app.unsavedNotesAction, { kind: "close" });
  assert.equal(app.detailOpen, true, "drawer must stay open behind the prompt");

  app.cancelUnsavedNotes();
  assert.equal(app.unsavedNotesAction, null);
  assert.equal(app.detailOpen, true);
  assert.equal(app.notesDirty, true);
  assert.equal(app.notesDraft, "draft of A", "keep-editing must preserve the draft");
});
test("Notes: applyDetail never carries one task's draft into another (AC2 core)", () => {
  const app = ravnApp();
  // The leak condition: scratchpad still holds a dirty draft owned by A, and
  // the user has just opened B (open-drawer context — required since
  // 01M3MMY78F1TRP6MKDRT0SKQWB made applyDetail ownership-guarded).
  app.detailOpen = true;
  app.detailId = "B";
  app.notesDirty = true;
  app.notesDraft = "draft of A";
  app.notesDraftOwner = "A";

  // Applying task B's detail must load B's notes, not keep A's draft.
  app.applyDetail(fakeDetail("B", "notes for B"));
  assert.equal(app.notesDraft, "notes for B");
  assert.equal(app.notesDirty, false);
  assert.equal(app.notesDraftOwner, "B");

  // But a refresh of the SAME task must NOT clobber an in-progress edit.
  app.notesDirty = true;
  app.notesDraft = "notes for B + my edit";
  app.applyDetail(fakeDetail("B", "notes for B"));
  assert.equal(app.notesDraft, "notes for B + my edit", "same-task refresh keeps the draft");
});
test("Notes: clean close does not prompt and a fresh open loads server notes (regression)", () => {
  const app = ravnApp();
  // Open A, no edits, close — must be silent (no prompt).
  app.detailOpen = true;
  app.detailId = "A";
  app.notesDirty = false;
  app.notesDraftOwner = "A";
  app.requestCloseDetail();
  assert.equal(app.unsavedNotesAction, null, "clean close must not prompt");
  assert.equal(app.detailOpen, false);

  // Re-open A (open-drawer context restored): applyDetail populates A's server
  // notes into a clean scratchpad.
  app.detailOpen = true;
  app.detailId = "A";
  app.notesDraft = "";
  app.notesDirty = false;
  app.applyDetail(fakeDetail("A", "saved notes of A"));
  assert.equal(app.notesDraft, "saved notes of A");
  assert.equal(app.notesDirty, false);
});
test("Drawer: a stale foreign response must NOT reset a dirty draft of the open task", () => {
  const app = ravnApp();
  app.detailOpen = true;
  app.detailId = "B";
  // User is editing B's notes…
  app.notesDirty = true;
  app.notesDraft = "notes for B + my edit";
  app.notesDraftOwner = "B";

  // …when a slow task-A response (started before the switch) lands, it must be
  // discarded wholesale — including leaving the dirty draft completely intact.
  const detailBefore = app.detail;
  app.applyDetail(fakeDetail("A", "notes for A"));
  assert.equal(app.notesDirty, true, "dirty flag untouched by a discarded foreign payload");
  assert.equal(app.notesDraft, "notes for B + my edit", "draft text untouched");
  assert.equal(app.notesDraftOwner, "B", "draft ownership untouched");
  assert.equal(app.detail, detailBefore, "detail row untouched");
});
test("Drawer: a response for a closed drawer is discarded (AC3 core)", () => {
  const app = ravnApp();
  app.detailOpen = true;
  app.detailId = "A";
  app.applyDetail(fakeDetail("A", "notes for A"));
  assert.equal(app.detail?.id, "A");

  // Drawer closes (clean) — an in-flight response for A landing afterwards…
  app.closeDetail();
  const draftAfterClose = app.notesDraft; // closeDetail already reset the scratchpad
  app.applyDetail(fakeDetail("A", "late notes for A"));
  assert.equal(app.detailOpen, false);
  assert.equal(app.notesDraft, draftAfterClose, "no state writes after close");

  // …and reopening a DIFFERENT task must not be clobbered by that late payload.
  // (openTask sets these synchronously before its fetch; set them directly to
  // avoid openTask's DOM-touching path, which node doesn't have.)
  app.detailOpen = true;
  app.detailId = "B";
  app.detail = null;
  app.applyDetail(fakeDetail("A", "late notes for A"));
  assert.equal(app.detail, null, "late foreign payload did not install itself into B's drawer");
});
test("FullPage: the app boots in drawer mode and openFullPage is a safe no-op without detail", () => {
  const app = ravnApp();
  assert.equal(app.fullPageOpen, false);
  assert.equal(app.fullPagePushed, false);
  // No window (Node) and no loaded task — must not throw.
  assert.doesNotThrow(() => app.openFullPage());
  assert.equal(app.fullPageOpen, false, "nothing to switch without a loaded task");
});
test("Modal: without a window (Node) openTask takes the desktop path, not the full page", async () => {
  // No window mock at all — isMobileDetailViewport() must report false so a
  // card click can never force the /tasks/<id> route in non-browser contexts.
  const app = ravnApp();
  assert.equal(isMobileDetailViewport(), false);
  await app.openTask("01M47MWSTTPS14M6XB1A8HFPV1"); // detail fetch fails (no server) — expected, non-fatal
  assert.equal(app.detailOpen, true);
  assert.equal(app.fullPageOpen, false, "no mobile fallback without a viewport");
});
test("Modal: openTask below 768px enters the full-page route via a pushed /tasks/<id> entry", async () => {
  const app = ravnApp();
  const pushed: string[] = [];
  const win: any = {
    innerWidth: MOBILE_DETAIL_MAX_WIDTH - 1, // 767 — mobile side of the boundary
    location: { pathname: "/", search: "", hash: "" },
    history: {
      pushState(_state: unknown, _title: string, url: string) {
        pushed.push(url);
      },
      replaceState(_state: unknown, _title: string, url: string) {
        pushed.push("replace:" + url);
      },
    },
    setTimeout: (fn: () => void, ms?: number) => globalThis.setTimeout(fn, ms),
  };
  await withWindow(win, async () => {
    await app.openTask("01M47MWSTTPS14M6XB1A8HFPV1");

    assert.equal(app.detailOpen, true);
    assert.equal(app.fullPageOpen, true, "mobile opens the FULL PAGE, not the modal");
    assert.equal(app.fullPagePushed, true, "we pushed the entry — close must history.back()");
    assert.deepEqual(pushed, ["/tasks/01M47MWSTTPS14M6XB1A8HFPV1"], "one pushState to /tasks/<id>");
  });
});
test("Modal: openTask at ≥768px keeps the modal (no URL change)", async () => {
  const app = ravnApp();
  const pushed: string[] = [];
  const win: any = {
    innerWidth: MOBILE_DETAIL_MAX_WIDTH, // 768 — desktop side of the boundary
    location: { pathname: "/", search: "", hash: "" },
    history: {
      pushState(_state: unknown, _title: string, url: string) {
        pushed.push(url);
      },
      replaceState(_state: unknown, _title: string, url: string) {
        pushed.push("replace:" + url);
      },
    },
    setTimeout: (fn: () => void, ms?: number) => globalThis.setTimeout(fn, ms),
  };
  await withWindow(win, async () => {
    await app.openTask("01M47MWSTTPS14M6XB1A8HFPV1");

    assert.equal(app.detailOpen, true);
    assert.equal(app.fullPageOpen, false, "at md the default surface is the centered modal");
    assert.deepEqual(pushed, [], "a plain card click must never touch the URL");
  });
});
test("DrawerError: openTask with an unreachable server sets detailLoadError (non-fatal)", async () => {
  const app = ravnApp();
  // No server in Node: the relative /api/v1 URL fails at fetch() → TypeError.
  await app.openTask("01M3MMYFRMAW7XM6QDTXNQA6ED");
  assert.equal(app.detailOpen, true, "the drawer stays open — the user is not trapped");
  assert.equal(app.detail, null);
  assert.ok(
    typeof app.detailLoadError === "string" && app.detailLoadError.length > 0,
    "a failed fetch must set a human-readable drawer error message",
  );
});
test("DrawerError: a 404 maps to the deleted-task message", async () => {
  const app = ravnApp();
  await withFetch(
    async () =>
      new Response(JSON.stringify({ error: "not found", message: "task not found" }), {
        status: 404,
        headers: { "Content-Type": "application/json" },
      }),
    async () => {
      await app.openTask("01M3MMYFRMAW7XM6QDTXNQA6ED");
      assert.equal(app.detailLoadError, "This task was deleted or no longer exists.");
    },
  );
});
test("DrawerError: a failure for a task that is NOT open does not touch the drawer", async () => {
  const app = ravnApp();
  await withFetch(
    async () =>
      new Response(JSON.stringify({ error: "internal", message: "boom" }), {
        status: 500,
        headers: { "Content-Type": "application/json" },
      }),
    async () => {
      app.detailOpen = true;
      app.detailId = "OPEN-TASK";
      // A stale SSE-style refresh (idToFetch ≠ detailId) fails — the open task's state is untouched.
      const applied = await app.refreshDetail(true, "STALE-TASK");
      assert.equal(applied, false);
      assert.equal(app.detailLoadError, null, "ownership gate: only the OPEN task's failures surface");
    },
  );
});
test("DrawerError: an applied payload clears detailLoadError and re-renders the detail", () => {
  const app = ravnApp();
  app.detailOpen = true;
  app.detailId = "A";
  app.detail = null;
  app.detailLoadError = "boom";
  app.applyDetail(fakeDetail("A", "notes-A"));
  assert.equal(app.detail?.id, "A");
  assert.equal(app.detailLoadError, null, "a landing payload must clear the drawer error state");
});
test("DrawerError: openTask clears a previous task's error state before loading", async () => {
  const app = ravnApp();
  // Simulate the leftover error state from a previous failed open…
  app.detailOpen = true;
  app.detailId = "A";
  app.detailLoadError = "boom";
  // …then switching tasks must start clean: the NEW task's fetch fails (no
  // server) and its OWN message replaces the stale one.
  await app.openTask("01M3MMYFRMAW7XM6QDTXNQA6ED");
  assert.equal(app.detailId, "01M3MMYFRMAW7XM6QDTXNQA6ED");
  assert.ok(
    typeof app.detailLoadError === "string" && !app.detailLoadError.includes("boom"),
    "the stale error from task A must not survive the switch",
  );
});
