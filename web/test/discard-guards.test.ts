// Discard guards (split from app.test.ts): native-confirm delegation, new-task dirty
// tracking + inline discard confirmation, task-edit draft dirty checks, and Escape /
// close/switch guards on dirty edits.

import test from "node:test";
import assert from "node:assert/strict";
import { ravnApp } from "../src/app.ts";

function withConfirm(app: any, answer: boolean | ((msg: string) => boolean)) {
  const origWindow = (globalThis as any).window;
  let lastMessage = "";
  (globalThis as any).window = {
    confirm(msg: string) {
      lastMessage = msg;
      return typeof answer === "function" ? answer(msg) : answer;
    },
  };
  return {
    get lastMessage() {
      return lastMessage;
    },
    restore() {
      if (origWindow === undefined) delete (globalThis as any).window;
      else (globalThis as any).window = origWindow;
    },
  };
}

test("DiscardGuards: confirmDiscard delegates to window.confirm; unblocked where absent", () => {
  const app = ravnApp() as any;
  const origWindow = (globalThis as any).window;
  try {
    // No window at all (node) → a non-UI caller is never blocked.
    if (origWindow === undefined) delete (globalThis as any).window;
    assert.equal(app.confirmDiscard("m?"), true, "no window → accept the discard");

    const stub = withConfirm(app, false);
    try {
      assert.equal(app.confirmDiscard("discard me?"), false);
      assert.equal(stub.lastMessage, "discard me?", "message passed through verbatim");
    } finally {
      stub.restore();
    }
  } finally {
    if (origWindow === undefined) delete (globalThis as any).window;
    else (globalThis as any).window = origWindow;
  }
});
test("DiscardGuards: newTaskDirty flags any real content, never a fresh/blank form", () => {
  const app = ravnApp() as any;
  assert.equal(app.newTaskDirty(), false, "freshly opened dialog is clean");

  // Each field independently counts as a draft.
  app.newTask.title = "Fix login";
  assert.equal(app.newTaskDirty(), true);
  app.newTask = { ...app.newTask, title: "" };

  app.newTask.description = "details";
  assert.equal(app.newTaskDirty(), true);
  app.newTask = { ...app.newTask, description: "" };

  app.newTask.priority = 3;
  assert.equal(app.newTaskDirty(), true);
  app.newTask = { ...app.newTask, priority: 0 };

  app.newTask.due = "2026-10-17";
  assert.equal(app.newTaskDirty(), true);
  app.newTask = { ...app.newTask, due: "" };

  app.newTask.assigneeName = "alice";
  assert.equal(app.newTaskDirty(), true);
  app.newTask = { ...app.newTask, assigneeName: "" };

  app.newTask.assigneeType = "agent";
  assert.equal(app.newTaskDirty(), true);
  app.newTask = { ...app.newTask, assigneeType: "human" };

  app.newTask.acs = "one\n two";
  assert.equal(app.newTaskDirty(), true);
  app.newTask = { ...app.newTask, acs: "" };

  assert.equal(app.newTaskDirty(), false, "back to a clean form");
});
test("DiscardGuards: requestCloseNewTask uses inline confirmation instead of native dialog", () => {
  const app = ravnApp() as any;
  app.showNewTask = true;
  app.newTask.title = "WIP draft";

  // AC1: Native dialog is never invoked when cancelling the modal.
  const strict = withConfirm(app, () => {
    assert.fail("native window.confirm must never be called for new task discard");
    return false;
  });

  try {
    // Calling requestCloseNewTask on a dirty form triggers inline confirmation.
    app.requestCloseNewTask();
    assert.equal(app.showNewTask, true, "modal remains open");
    assert.equal(app.confirmNewTaskDiscard, true, "inline confirmation activated");
    assert.equal(app.newTask.title, "WIP draft", "form data preserved");

    // AC5, AC6, AC7: Cancelling the confirmation restores state and allows creating task.
    app.cancelNewTaskConfirm();
    assert.equal(app.confirmNewTaskDiscard, false, "confirmation dismissed");
    assert.equal(app.showNewTask, true, "modal remains open");
    assert.equal(app.newTaskDirty(), true, "form data still intact");

    // Re-trigger confirmation.
    app.requestCloseNewTask();
    assert.equal(app.confirmNewTaskDiscard, true);

    // AC8: Discarding dismisses modal and clears all data.
    app.closeNewTask();
    assert.equal(app.showNewTask, false, "modal dismissed");
    assert.equal(app.confirmNewTaskDiscard, false, "confirmation flag reset");
    assert.equal(app.newTaskDirty(), false, "form data fully cleared");
  } finally {
    strict.restore();
  }

  // A clean form closes immediately WITHOUT confirmation or native dialog.
  const fresh = ravnApp() as any;
  fresh.showNewTask = true;
  const strictClean = withConfirm(fresh, () => {
    assert.fail("clean close must not call window.confirm");
    return false;
  });
  try {
    fresh.requestCloseNewTask();
    assert.equal(fresh.showNewTask, false, "clean form closes immediately");
    assert.equal(fresh.confirmNewTaskDiscard, false);
  } finally {
    strictClean.restore();
  }
});

// (Phase 2 batch B: "projectSettingsDirty is baseline-relative; guarded close honors it"
// moved to test/project-settings-module.test.ts — the pristine baseline is now internal
// to web/src/modules/project-settings.ts and can no longer be poked on the root.)
test("DiscardGuards: editDraftDirty compares against the startEditing snapshot", () => {
  const app = ravnApp() as any;
  app.detail = { id: "A", title: "Orig", description: "desc", priority: 2, due_at: null, assignee: undefined };

  assert.equal(app.editDraftDirty(), false, "not editing → never dirty");
  app.startEditing();
  assert.equal(app.editingTask, true);
  assert.equal(app.editDraftDirty(), false, "fresh edit form is clean");

  app.editDraft.title = "Changed";
  assert.equal(app.editDraftDirty(), true, "title change counts");
  app.editDraft.title = "Orig";

  app.editDraft.priority = 5;
  assert.equal(app.editDraftDirty(), true, "priority change counts");
  app.cancelEditing();
  assert.equal(app.editDraftDirty(), false, "stale snapshot gated by editingTask after cancel");
});
test("DiscardGuards: Escape on a dirty task edit confirms before exiting edit mode", () => {
  const app = ravnApp() as any;
  app.detailOpen = true;
  app.detailId = "A";
  app.detail = { id: "A", title: "Orig", description: "", priority: 0, due_at: null, assignee: undefined };
  app.startEditing();
  app.editDraft.title = "WIP";

  const deny = withConfirm(app, false);
  try {
    app.dismissTop(); // first Escape — decline the discard
    assert.equal(app.editingTask, true, "decline keeps edit mode");
    assert.equal(app.detailOpen, true, "drawer stays open too");
  } finally {
    deny.restore();
  }
  const allow = withConfirm(app, true);
  try {
    app.dismissTop(); // second Escape — accept the discard
    assert.equal(app.editingTask, false, "accept exits edit mode (cancelEditing)");
    assert.equal(app.detailOpen, true, "...but the drawer itself remains open");
  } finally {
    allow.restore();
  }
});
test("DiscardGuards: requestCloseDetail guards a dirty task edit (after the notes check)", () => {
  const app = ravnApp() as any;
  app.detailOpen = true;
  app.detailId = "A";
  app.notesDirty = false; // notes branch must not fire — this test is about the edit draft
  app.detail = { id: "A", title: "Orig", description: "", priority: 0, due_at: null, assignee: undefined };
  app.startEditing();
  app.editDraft.description = "wip";

  const deny = withConfirm(app, false);
  try {
    app.requestCloseDetail();
    assert.equal(app.detailOpen, true, "decline keeps the drawer open");
    assert.equal(app.editingTask, true, "draft mode intact on decline");
    assert.equal(app.unsavedNotesAction, null, "no notes prompt involved");
  } finally {
    deny.restore();
  }
  const allow = withConfirm(app, true);
  try {
    app.requestCloseDetail();
    assert.equal(app.detailOpen, false, "accept discards the draft and closes");
    assert.equal(app.editingTask, false);
  } finally {
    allow.restore();
  }
});
test("DiscardGuards: openTask with a dirty edit draft prompts; decline stays on the old task", () => {
  const app = ravnApp() as any;
  app.detailOpen = true;
  app.detailId = "A";
  app.notesDirty = false;
  app.detail = { id: "A", title: "Orig", description: "", priority: 0, due_at: null, assignee: undefined };
  app.startEditing();
  app.editDraft.title = "WIP on A";

  const deny = withConfirm(app, false);
  try {
    void app.openTask("B");
    assert.equal(app.detailId, "A", "decline keeps the open task");
    assert.equal(app.editingTask, true, "draft mode survives a declined switch");
  } finally {
    deny.restore();
  }
});
