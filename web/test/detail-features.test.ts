// Detail-surface features (split from app.test.ts): artifact copy-ref/link cues,
// inline quick-edit popovers with 409 rebase + Cmd/Ctrl+Enter, the relation combobox,
// notes markdown preview / activity diffs / subtask quick-create / global shortcuts,
// and artifacts clipboard paste + drag-and-drop upload. Root-level feature glue.

import test from "node:test";
import assert from "node:assert/strict";
import fs from "node:fs";
import path from "node:path";
import { fileURLToPath } from "node:url";
import { ravnApp } from "../src/app.ts";
import { safeStorage } from "../src/util.ts";
import { ApiError, api } from "../src/api.ts";
import { formatEventDetail } from "../src/realtime.ts";

const __filename = fileURLToPath(import.meta.url);
const __dirname = path.dirname(__filename);

test("Artifacts: copyArtifactRef and external link cues (01M3MMX4P8K9VCFC4MZKHQ2404)", async () => {
  const html = fs.readFileSync(path.resolve(__dirname, "../index.html"), "utf-8");
  // AC1: Copy button for non-web and stored file artifacts
  assert.ok(html.includes('data-testid="copy-artifact-btn"'), "copy artifact button testid present in HTML");
  assert.ok(html.includes('@click="copyArtifactRef(a.ref, a.id)"'), "copyArtifactRef wired to artifact copy buttons");
  // AC2: External link icon for web hrefs
  assert.ok(html.includes('target="_blank"'), "target _blank present on artifact links");
  assert.ok(html.includes('viewBox="0 0 20 20" fill="currentColor" aria-hidden="true"'), "SVG icon present next to external links");
  // AC3: Visual confirmation checkmark / tooltip
  assert.ok(html.includes("copiedArtifactId === a.id"), "visual confirmation checkmark bound to copiedArtifactId");
  assert.ok(html.includes("Copied!"), "Copied! text rendered on active copied state");

  // Behavior: copyArtifactRef sets copiedArtifactId and toasts
  const app = ravnApp();
  let written = "";
  const origClipboard = (globalThis.navigator as any)?.clipboard;
  Object.defineProperty(globalThis.navigator, "clipboard", {
    value: {
      writeText: async (t: string) => { written = t; },
    },
    configurable: true,
  });
  try {
    let toastMsg = "";
    app.toast = (msg: string) => { toastMsg = msg; };
    await app.copyArtifactRef("/home/user/project/build.log", "art-123");
    assert.equal(written, "/home/user/project/build.log");
    assert.equal(app.copiedArtifactId, "art-123");
    assert.ok(toastMsg.includes("Copied artifact path"));
  } finally {
    if (app.copiedArtifactTimer) clearTimeout(app.copiedArtifactTimer);
    if (origClipboard !== undefined) {
      Object.defineProperty(globalThis.navigator, "clipboard", { value: origClipboard, configurable: true });
    }
  }
});
test("Inline quick-edit: priority and due popovers, 409 rebase and Cmd/Ctrl+Enter (01M5XTB45H0SXWRAXS3490M00W)", async () => {
  const html = fs.readFileSync(path.resolve(__dirname, "../index.html"), "utf-8");
  // AC1: Priority & Due date popovers in header
  assert.ok(html.includes('data-testid="priority-popover-trigger"'), "priority popover trigger present");
  assert.ok(html.includes('data-testid="due-popover-trigger"'), "due date popover trigger present");
  assert.ok(html.includes('data-testid="due-date-input"'), "due date input present");
  assert.ok(html.includes('data-testid="clear-due-date-btn"'), "clear due date button present");
  assert.ok(html.includes('data-testid="save-due-date-btn"'), "save due date button present");
  assert.ok(html.includes(':data-testid="\'priority-option-\' + p"'), "priority option testids present");

  // AC2: Cmd/Ctrl+Enter submission on comment, notes, edit form, new task form
  assert.ok(html.includes('@keydown.cmd.enter.prevent="if (!postingComment && commentForm.body.trim()) postComment()"'), "cmd+enter on comment");
  assert.ok(html.includes('@keydown.ctrl.enter.prevent="if (!postingComment && commentForm.body.trim()) postComment()"'), "ctrl+enter on comment");
  assert.ok(html.includes('@keydown.cmd.enter.prevent="if (!savingNotes && notesDirty) saveNotes()"'), "cmd+enter on notes");
  assert.ok(html.includes('@keydown.ctrl.enter.prevent="if (!savingNotes && notesDirty) saveNotes()"'), "ctrl+enter on notes");
  assert.ok(html.includes('@keydown.cmd.enter.prevent="if (!savingEdit && editDraft.title.trim()) saveTaskEdit()"'), "cmd+enter on task edit form");
  assert.ok(html.includes('@keydown.cmd.enter.prevent="if (!creatingTask && newTask.title.trim()) createTask()"'), "cmd+enter on new task form");

  // AC3: 409 automatic rebase and retry on updatePriority
  const app = ravnApp();
  app.detail = {
    id: "task-p-1",
    title: "Test Task",
    priority: 3,
    version: 1,
    status: "todo",
    due_at: null,
    assignee: undefined,
  } as any;
  app.refreshDetail = async () => {};
  app.loadBoard = async () => {};

  let updateCalls = 0;
  const origUpdate = api.updateTask;
  const origGet = api.getTask;
  try {
    api.updateTask = async (_id: string, req: any) => {
      updateCalls++;
      if (updateCalls === 1) {
        throw new ApiError(409, { error: "version_conflict", message: "version conflict", current_version: 2 } as any);
      }
      return { id: "task-p-1", priority: req.priority ?? 3, due_at: req.due_at ?? null, version: 3, updated_at: "2026-11-01T20:00:00Z" } as any;
    };
    api.getTask = async (_id: string) => {
      return { id: "task-p-1", title: "Test Task", priority: 3, version: 2, status: "todo" } as any;
    };

    await app.updatePriority(1);
    assert.equal(updateCalls, 2, "updatePriority retried after 409 conflict");
    assert.equal(app.detail?.priority, 1);
    assert.equal(app.detail?.version, 3);

    // Test updateDueDate with clear_due (and also verifies 409 retry)
    updateCalls = 0;
    await app.updateDueDate(null);
    assert.equal(updateCalls, 2, "updateDueDate also retried after 409 conflict");
    assert.equal(app.detail?.due_at, null);
  } finally {
    api.updateTask = origUpdate;
    api.getTask = origGet;
  }
});
test("Relation combobox: search, exclusion of current & already-related, and blocked-by sorting (01M5XTB2HA8SJ1G5QB4FQGQZ29)", () => {
  const html = fs.readFileSync(path.resolve(__dirname, "../index.html"), "utf-8");
  // AC1: Searchable combobox input + listbox in HTML
  assert.ok(html.includes('data-testid="relation-target-input"'), "relation target input testid present");
  assert.ok(html.includes('role="combobox"'), "combobox role present");
  assert.ok(html.includes('role="listbox"'), "listbox role present");
  assert.ok(html.includes('data-testid="relation-suggestions-list"'), "suggestions list testid present");
  assert.ok(html.includes('data-testid="relation-submit-btn"'), "submit button testid present");

  const app = ravnApp();
  const currentTask: any = {
    id: "01J3ZK8WQ9X7M2P4R6S8T0U001",
    title: "Current Task",
    relations: [
      { task_id: "01J3ZK8WQ9X7M2P4R6S8T0U001", other_task_id: "01J3ZK8WQ9X7M2P4R6S8T0U002", kind: "child" }, // 002 is parent
      { task_id: "01J3ZK8WQ9X7M2P4R6S8T0U001", other_task_id: "01J3ZK8WQ9X7M2P4R6S8T0U003", kind: "blocked-by" }, // 003 is blocker
    ],
  };
  app.detail = currentTask;
  app.board = {
    project: { id: "p1", name: "P1" } as any,
    counts: { todo: 2, doing: 1, done: 1 },
    tasks: {
      todo: [
        { id: "01J3ZK8WQ9X7M2P4R6S8T0U001", title: "Current Task", priority: 2, status: "todo" } as any,
        { id: "01J3ZK8WQ9X7M2P4R6S8T0U002", title: "Parent Task", priority: 1, status: "todo" } as any,
        { id: "01J3ZK8WQ9X7M2P4R6S8T0U004", title: "Alpha Feature", priority: 3, status: "todo" } as any,
      ],
      doing: [
        { id: "01J3ZK8WQ9X7M2P4R6S8T0U003", title: "Blocker Task", priority: 1, status: "doing" } as any,
      ],
      done: [
        { id: "01J3ZK8WQ9X7M2P4R6S8T0U005", title: "Done Beta", priority: 0, status: "done" } as any,
      ],
    },
  };

  // AC3: Current task (001) excluded; 002 already related as parent so excluded when kind is parent
  app.relationForm.kind = "parent";
  app.relationForm.search = "";
  let list = app.filteredRelationTasks();
  assert.ok(!list.some((t) => t.id === "01J3ZK8WQ9X7M2P4R6S8T0U001"), "current task excluded");
  assert.ok(!list.some((t) => t.id === "01J3ZK8WQ9X7M2P4R6S8T0U002"), "already-related parent excluded when kind=parent");
  assert.ok(list.some((t) => t.id === "01J3ZK8WQ9X7M2P4R6S8T0U004"), "unrelated task 004 included");

  // Filter by search query
  app.relationForm.search = "Alpha";
  list = app.filteredRelationTasks();
  assert.equal(list.length, 1);
  assert.equal(list[0].id, "01J3ZK8WQ9X7M2P4R6S8T0U004");

  // AC2: When kind is blocked-by, open tasks are sorted before done tasks
  app.relationForm.kind = "blocked-by";
  app.relationForm.search = "";
  list = app.filteredRelationTasks();
  // 003 is already related as blocked-by, so excluded
  assert.ok(!list.some((t) => t.id === "01J3ZK8WQ9X7M2P4R6S8T0U003"), "already blocker excluded");
  // 004 (todo) should appear before 005 (done), even though 005 has higher priority (P0 vs P3)
  const idx004 = list.findIndex((t) => t.id === "01J3ZK8WQ9X7M2P4R6S8T0U004");
  const idx005 = list.findIndex((t) => t.id === "01J3ZK8WQ9X7M2P4R6S8T0U005");
  assert.ok(idx004 < idx005, "open task (todo) sorted before done task when kind=blocked-by");

  // Selection & keyboard navigation
  app.selectRelationTarget(list[0]);
  assert.equal(app.relationForm.targetId, list[0].id);
  assert.equal(app.relationForm.open, false);
});
test("Notes Markdown preview, Activity feed diffs, subtask quick-create, and global shortcuts (01M5XSNPVT0ETYQH9R8Q5HNQSE)", async () => {
  const html = fs.readFileSync(path.resolve(__dirname, "../index.html"), "utf-8");
  // AC1: Notes write/preview buttons, preview container, and draft save
  assert.ok(html.includes('data-testid="notes-write-btn"'), "notes write btn present");
  assert.ok(html.includes('data-testid="notes-preview-btn"'), "notes preview btn present");
  assert.ok(html.includes('data-testid="notes-preview"'), "notes preview container present");
  assert.ok(html.includes('data-testid="notes-textarea"'), "notes textarea present");

  // AC2: Activity feed diff element present
  assert.ok(html.includes('data-testid="event-detail-diff"'), "event-detail-diff present in html");

  // AC3: Subtask quick-create button and banner
  assert.ok(html.includes('data-testid="add-subtask-btn"'), "add-subtask-btn present in html");
  assert.ok(html.includes('data-testid="new-task-subtask-banner"'), "subtask banner in new task dialog present");

  // AC4: Global shortcuts listener, search input testid, shortcut help modal
  assert.ok(html.includes('@keydown.window="handleGlobalKeydown($event)"'), "global keydown listener present");
  assert.ok(html.includes('data-testid="shortcut-help-modal"'), "shortcut help modal present");
  assert.ok(html.includes('data-testid="board-search-input"'), "board-search-input present");

  // --- AC1 Unit Tests: Notes Markdown toggle & localStorage draft persistence ---
  const app = ravnApp();
  const taskA = { id: "01TASK001", title: "Task A", notes: "Initial server notes", comments: [] };
  app.detailOpen = true;
  app.detailId = "01TASK001";
  app.applyDetail(taskA as any);
  assert.equal(app.notesDraft, "Initial server notes");
  assert.equal(app.notesShowPreview, false);

  // Toggle preview mode
  app.notesShowPreview = true;
  assert.equal(app.notesShowPreview, true);
  app.notesShowPreview = false;

  // Edit notes and save draft to safeStorage
  app.notesDraft = "# Heading\n- [ ] Unfinished checklist";
  app.notesDirty = true;
  app.saveNotesDraft();
  assert.equal(safeStorage.getItem("ravn.draft.task.01TASK001.notes"), "# Heading\n- [ ] Unfinished checklist");

  // Re-opening taskA restores the unsaved local draft
  const appFresh = ravnApp();
  appFresh.detailOpen = true;
  appFresh.detailId = "01TASK001";
  appFresh.applyDetail(taskA as any);
  assert.equal(appFresh.notesDraft, "# Heading\n- [ ] Unfinished checklist", "localStorage draft restored");
  assert.equal(appFresh.notesDirty, true);

  // Clean up storage
  safeStorage.removeItem("ravn.draft.task.01TASK001.notes");

  // --- AC2 Unit Tests: formatEventDetail diff parsing ---
  // Status transition
  assert.equal(
    formatEventDetail({ kind: "status-changed", before: JSON.stringify({ status: "todo" }), after: JSON.stringify({ status: "doing" }) }),
    "todo → doing"
  );
  // Priority update
  assert.equal(
    formatEventDetail({ kind: "updated", before: JSON.stringify({ priority: 2 }), after: JSON.stringify({ priority: 4 }) }),
    "P2 → P4"
  );
  // Title and due update
  assert.equal(
    formatEventDetail({ kind: "updated", before: JSON.stringify({ title: "Old", due_at: "2026-01-01" }), after: JSON.stringify({ title: "New", due_at: null }) }),
    "title updated, due date cleared"
  );
  // Assignee change
  assert.equal(
    formatEventDetail({ kind: "assigned", after: JSON.stringify({ assignee: { name: "alice" } }) }),
    "assignee: alice"
  );
  // AC toggle
  assert.equal(
    formatEventDetail({ kind: "ac-toggled", before: JSON.stringify({ seq: 1, done: false }), after: JSON.stringify({ seq: 1, done: true }) }),
    "AC #1 completed"
  );
  // AC added
  assert.equal(
    formatEventDetail({ kind: "ac-added", after: JSON.stringify({ seq: 3, text: "Add test" }) }),
    "AC #3 added"
  );
  // Relation changed
  assert.equal(
    formatEventDetail({ kind: "relation-changed", after: JSON.stringify({ action: "add", kind: "child", other_id: "01M5XTCCKRABBA2Y3N38V8RY63" }) }),
    "add child 01M5XTCC…"
  );
  // Claimed / Released
  assert.equal(
    formatEventDetail({ kind: "claimed", after: JSON.stringify({ holder: { name: "bot-1" } }) }),
    "claimed by bot-1"
  );
  assert.equal(
    formatEventDetail({ kind: "released" }),
    "claim released"
  );

  // --- AC3 Unit Tests: openNewSubtask & relationship creation ---
  let addRelationCalled = false;
  let relArgs: any = null;
  const mockApi = {
    createTask: async () => ({ task: { id: "01NEWCHILD", version: 1 } }),
    addRelation: async (taskId: string, otherId: string, kind: string, actor: any) => {
      addRelationCalled = true;
      relArgs = { taskId, otherId, kind, actor };
    },
    loadProjects: async () => {},
    loadBoard: async () => {},
  };
  (app as any).selectedProjectId = "p1";
  (app as any).detail = { id: "01PARENT", title: "Parent Task", version: 1 };
  app.openNewSubtask(app.detail as any);
  assert.equal(app.showNewTask, true);
  assert.equal(app.newTaskParentId, "01PARENT");

  // Override api methods on global api object
  const origCreate = api.createTask;
  const origAddRel = api.addRelation;
  api.createTask = mockApi.createTask as any;
  api.addRelation = mockApi.addRelation as any;
  try {
    app.newTask.title = "Child Task";
    await app.createTask();
    assert.ok(addRelationCalled, "addRelation was called on subtask create");
    assert.equal(relArgs.taskId, "01NEWCHILD");
    assert.equal(relArgs.otherId, "01PARENT");
    assert.equal(relArgs.kind, "child");
    assert.equal(app.newTaskParentId, null, "newTaskParentId cleared after close");
  } finally {
    api.createTask = origCreate;
    api.addRelation = origAddRel;
  }

  // --- AC4 Unit Tests: handleGlobalKeydown ---
  app.showNewTask = false;
  app.showShortcutHelp = false;

  // '?' toggles shortcut help
  let defaultPrevented = false;
  app.handleGlobalKeydown({
    key: "?",
    preventDefault: () => { defaultPrevented = true; },
  } as any);
  assert.equal(app.showShortcutHelp, true, "? opened shortcut help");
  assert.ok(defaultPrevented);

  // Escape dismisses shortcut help
  app.dismissTop();
  assert.equal(app.showShortcutHelp, false, "dismissTop closed shortcut help");

  // 'n' opens new task
  app.handleGlobalKeydown({
    key: "n",
    preventDefault: () => {},
  } as any);
  assert.equal(app.showNewTask, true, "n opened new task modal");
  app.closeNewTask();

  // Ignored when focused in an input/textarea element
  const fakeInput = { tagName: "INPUT", isContentEditable: false } as any;
  app.handleGlobalKeydown({
    key: "n",
    target: fakeInput,
    preventDefault: () => {},
  } as any);
  assert.equal(app.showNewTask, false, "n ignored when target is INPUT");

  // Ignored when ctrlKey/metaKey pressed
  app.handleGlobalKeydown({
    key: "n",
    ctrlKey: true,
    preventDefault: () => {},
  } as any);
  assert.equal(app.showNewTask, false, "n ignored when ctrlKey is true");
});
test("Artifacts clipboard paste and drag-and-drop upload (01M5XTB1F8GFTEYPC2RDW6RFRQ)", async () => {
  const html = fs.readFileSync(path.resolve(__dirname, "../index.html"), "utf-8");
  // AC1 & AC2: Paste and drop handlers wired on detail drawer and artifacts section
  assert.ok(html.includes('@paste="handlePaste($event)"'), "drawer paste handler wired");
  assert.ok(html.includes('data-testid="detail-artifacts-section"'), "artifacts section testid present");
  assert.ok(html.includes('@drop.prevent="handleArtifactDrop($event)"'), "artifacts drop handler wired");
  assert.ok(html.includes('@dragover.prevent="artifactDragOver = true"'), "artifacts dragover handler wired");

  const app = ravnApp();
  app.detailOpen = true;
  app.detailId = "01TASK_ART";
  app.detail = { id: "01TASK_ART", title: "Task with Artifacts", artifacts: [], notes: "", comments: [] } as any;

  let uploadCalled = false;
  let uploadArgs: any = null;
  const origUpload = api.uploadArtifact;
  api.uploadArtifact = async (taskId: string, file: any, kind: any, summary: any, actor: any) => {
    uploadCalled = true;
    uploadArgs = { taskId, file, kind, summary, actor };
    return {
      id: "01ART_NEW",
      task_id: taskId,
      kind,
      ref: `/artifacts/01ART_NEW`,
      summary,
      actor,
      created_at: new Date().toISOString(),
    } as any;
  };

  try {
    // 1. uploadFileArtifact with screenshot
    const fakeImageFile = new File(["fake image content"], "snapshot.png", { type: "image/png" });
    const resImg = await app.uploadFileArtifact(fakeImageFile);
    assert.ok(uploadCalled);
    assert.equal(uploadArgs.taskId, "01TASK_ART");
    assert.equal(uploadArgs.kind, "screenshot");
    assert.equal(app.detail?.artifacts.length, 1);
    assert.equal(app.detail?.artifacts[0].id, "01ART_NEW");

    // 2. uploadFileArtifact with log file
    uploadCalled = false;
    const fakeLogFile = new File(["log line 1\nlog line 2"], "debug.log", { type: "text/plain" });
    const resLog = await app.uploadFileArtifact(fakeLogFile);
    assert.ok(uploadCalled);
    assert.equal(uploadArgs.kind, "log");
    assert.equal(app.detail?.artifacts.length, 2);

    // 3. handleArtifactDrop
    uploadCalled = false;
    app.artifactDragOver = true;
    await app.handleArtifactDrop({
      dataTransfer: {
        files: [new File(["dropped content"], "drop.png", { type: "image/png" })],
      },
    } as any);
    assert.equal(app.artifactDragOver, false, "dragover state cleared on drop");
    assert.ok(uploadCalled);
    assert.equal(uploadArgs.file.name, "drop.png");

    // 4. handlePaste with image into textarea
    uploadCalled = false;
    let defaultPrevented = false;
    const fakeTextarea = {
      tagName: "TEXTAREA",
      value: "Initial comment",
      selectionStart: 15,
      selectionEnd: 15,
      dispatchEvent: () => true,
    } as any;

    await app.handlePaste({
      target: fakeTextarea,
      preventDefault: () => { defaultPrevented = true; },
      clipboardData: {
        items: [
          {
            kind: "file",
            type: "image/png",
            getAsFile: () => new File(["paste bytes"], "clipboard.png", { type: "image/png" }),
          },
        ],
      },
    } as any);

    assert.ok(defaultPrevented, "default prevented for image paste");
    assert.ok(uploadCalled, "uploaded image on paste");
    assert.ok(fakeTextarea.value.includes("![screenshot](/artifacts/01ART_NEW)"), "markdown reference inserted into textarea");
  } finally {
    api.uploadArtifact = origUpload;
  }
});
test("Artifacts: deleteArtifact removes artifact after confirmation and toggleArtifactPreview expands preview", async () => {
  const app = ravnApp() as any;
  app.detail = {
    id: "task-art",
    artifacts: [
      { id: "art-1", kind: "log", ref: "/artifacts/build.log", summary: "Build logs" },
      { id: "art-2", kind: "screenshot", ref: "/artifacts/screen.png" },
    ],
  };

  const origFetch = globalThis.fetch;
  const origDeleteArtifact = api.deleteArtifact;
  let deletedId = "";

  try {
    api.deleteArtifact = (async (_taskId: string, artifactId: string) => {
      deletedId = artifactId;
    }) as any;

    // 1. deleteArtifact canceled by user
    app.confirmDiscard = () => false;
    await app.deleteArtifact("art-1");
    assert.equal(deletedId, "");
    assert.equal(app.detail.artifacts.length, 2);

    // 2. toggle preview fetches text
    (globalThis as any).fetch = async (url: string) => {
      assert.equal(url, "/artifacts/build.log");
      return new Response("Build started\nBuild finished OK", { status: 200 });
    };
    await app.toggleArtifactPreview(app.detail.artifacts[0]);
    assert.equal(app.artifactTextExpanded["art-1"], true);
    assert.equal(app.artifactTextContent["art-1"], "Build started\nBuild finished OK");

    // 3. toggle again collapses preview without re-fetching
    (globalThis as any).fetch = () => {
      throw new Error("should not fetch again");
    };
    await app.toggleArtifactPreview(app.detail.artifacts[0]);
    assert.equal(app.artifactTextExpanded["art-1"], false);
    assert.equal(app.artifactTextContent["art-1"], "Build started\nBuild finished OK");

    // 4. deleteArtifact confirmed by user
    app.confirmDiscard = () => true;
    await app.deleteArtifact("art-1");
    assert.equal(deletedId, "art-1");
    assert.equal(app.detail.artifacts.length, 1);
    assert.equal(app.detail.artifacts[0].id, "art-2");
    assert.equal(app.artifactTextExpanded["art-1"], undefined);
    assert.equal(app.artifactTextContent["art-1"], undefined);
  } finally {
    globalThis.fetch = origFetch;
    api.deleteArtifact = origDeleteArtifact;
  }
});
