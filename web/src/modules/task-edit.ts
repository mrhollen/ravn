// Task edit module — Phase 2 batch B slice "task-edit" of the frontend
// modularization epic. Owns, moved from app.ts:
//   1. startEditing — seed the draft from the loaded task (calendar-day due
//      via the shared helper) and take the pristine snapshot, layering a
//      stored description draft over the draft only (AC 2);
//   2. cancelEditing + the discard guard pair (editDraftDirty /
//      discardEditDraftIfConfirmed — confirmed discards also drop the local
//      description draft so it can't resurrect on the next session, AC 3);
//   3. the description draft persistence pair (saveDescriptionDraft debounced
//      @input handler + clearDescriptionDraft) over safeStorage;
//   4. saveTaskEdit — payload assembly with due/assignee set-or-clear
//      semantics and the version-conflict retry that re-reads the fresh task
//      (applyDetail hook), preserves the draft and retries once;
//   5. quick-metadata popovers: togglePriorityPopover/toggleDuePopover (the
//      four-popover mutex) + updatePriority/saveDueDate/clearDueDate/
//      updateDueDate with per-write optimistic patching of the open task's
//      row fields and a one-shot 409 re-read retry;
//   6. assignee handlers: saveAssignee/clearAssignee/updateAssignee with the
//      same patch+retry shape (the owner popover's OPEN toggle lives in the
//      operational-bar region that lands with modules/detail.ts — it seeds
//      these input fields through the flat root state).
// Every body moved verbatim from app.ts except `this.` → closure/deps renames
// (see docs/FRONTEND_ARCHITECTURE.md §2).
//
// State-ownership note (Alpine constraint): every template-bound name
// (editingTask, savingEdit, descShowPreview, editDraft) and the snapshot
// editDraftOriginal — never rendered, but poked by web/test/drafts.test.ts, so
// it stays in the flat namespace too — live on the root, touched here only via
// the typed accessors on TaskEditDeps. This module keeps NO closure-internal
// state; there is no dialog focus session to own.

import { api, errMsg } from "../api";
import { descriptionDraftKey } from "../drafts";
import { handleVersionConflict } from "./version-guard";
import { dateInputToIso, dueCalendarDate, safeStorage } from "../util";
import type { ActorInput, TaskDetail, TaskSummary, UpdateTaskReq } from "../types";

// ----------------------------------------------------------------------- types
/** The six task-edit form fields (the template x-models the editable ones). */
export interface TaskEditDraftState {
  title: string;
  description: string;
  priority: number;
  due: string;
  assigneeName: string;
  assigneeType: "human" | "agent";
}

// ----------------------------------------------------------------------- deps
export interface TaskEditDeps {
  // state-in — core edit session
  detail: () => TaskDetail | null;
  editDraft: () => TaskEditDraftState;
  editDraftOriginal: () => TaskEditDraftState;
  editingTask: () => boolean;
  savingEdit: () => boolean;
  // state-out — core edit session
  setEditingTask: (v: boolean) => void;
  setSavingEdit: (v: boolean) => void;
  setDescShowPreview: (v: boolean) => void;
  setEditDraft: (d: TaskEditDraftState) => void;
  setEditDraftOriginal: (d: TaskEditDraftState) => void;
  // state-in — quick-metadata popovers + assignee inputs
  priorityPopoverOpen: () => boolean;
  duePopoverOpen: () => boolean;
  dueInputVal: () => string;
  priorityBusy: () => boolean;
  dueBusy: () => boolean;
  assigneeInputName: () => string;
  assigneeInputType: () => "human" | "agent";
  assigneeBusy: () => boolean;
  // state-out — quick-metadata popovers + assignee inputs. The two popover
  // flags OWNED by the operational bar (status/owner, landed with detail) are
  // written through these setters so the four-popover mutex stays intact.
  setPriorityPopoverOpen: (v: boolean) => void;
  setDuePopoverOpen: (v: boolean) => void;
  setDueInputVal: (v: string) => void;
  setPriorityBusy: (v: boolean) => void;
  setDueBusy: (v: boolean) => void;
  setOwnerPopoverOpen: (v: boolean) => void;
  setStatusMenuOpen: (v: boolean) => void;
  setAssigneeInputName: (v: string) => void;
  setAssigneeInputType: (v: "human" | "agent") => void;
  setAssigneeBusy: (v: boolean) => void;
  // hooks — root-owned orchestration that stays outside this module
  toast: (msg: string, kind?: "error" | "info") => number;
  actor: () => ActorInput;
  confirmDiscard: (message: string) => boolean;
  refreshDetail: (force?: boolean) => Promise<unknown>;
  loadBoard: (force?: boolean) => Promise<unknown>;
  /** Re-land a freshly fetched task on the drawer state (409-retry path). */
  applyDetail: (t: TaskDetail) => void;
}

export function createTaskEditModule(deps: TaskEditDeps) {
  function startEditing(): void {
    const t = deps.detail();
    if (!t) return;
    deps.setEditDraft({
      title: t.title ?? "",
      description: t.description ?? "",
      priority: t.priority ?? 0,
      // Calendar day via the shared helper — always equals what the card
      // shows, and re-saving it round-trips to the same stored day.
      due: t.due_at ? dueCalendarDate(t.due_at) : "",
      assigneeName: t.assignee?.name ?? "",
      assigneeType: (t.assignee?.type as "human" | "agent") || "human",
    });
    // Snapshot FIRST (server truth), then layer the local draft on top — see below.
    deps.setEditDraftOriginal({ ...deps.editDraft() });
    const savedDesc = safeStorage.getItem(descriptionDraftKey(t.id));
    if (savedDesc !== null && savedDesc.trim() !== "") {
      // Draft auto-save restore (AC 2): the user's unsaved local draft wins
      // over the server value, while editDraftOriginal keeps the SERVER truth
      // so dirty-detection and the discard guard stay correct.
      const d = deps.editDraft();
      d.description = savedDesc;
    }
    // A fresh edit session always starts in Write mode (AC 1).
    deps.setDescShowPreview(false);
    deps.setEditingTask(true);
  }

  function cancelEditing(): void {
    deps.setEditingTask(false);
    // The Cancel button is an explicit discard of the in-flight edit — drop
    // the local description draft with it (AC 3). Idempotent if the draft was
    // already cleared by a confirmed-discard path.
    clearDescriptionDraft();
  }

  /** True when the in-flight task edit differs from the values loaded when
   *  edit mode started. Gated on editingTask so a stale snapshot can never
   *  fire once save/cancel has exited edit mode. */
  function editDraftDirty(): boolean {
    if (!deps.editingTask()) return false;
    const d = deps.editDraft();
    const o = deps.editDraftOriginal();
    return (
      d.title !== o.title ||
        d.description !== o.description ||
        d.priority !== o.priority ||
        d.due !== o.due ||
        d.assigneeName !== o.assigneeName ||
        d.assigneeType !== o.assigneeType
    );
  }

  /** Ask before throwing away an in-flight task edit (shared by the drawer's
   *  close path and Escape). True = safe to proceed with the discard. */
  function discardEditDraftIfConfirmed(): boolean {
    if (!editDraftDirty()) return true;
    const ok = deps.confirmDiscard("Discard unsaved task edits? Changes to this task will be lost.");
    // An explicitly CONFIRMED discard is exactly when the local description
    // draft stops existing (AC 3): it lives in storage, so leaving it would
    // resurrect itself on the next startEditing().
    if (ok) clearDescriptionDraft();
    return ok;
  }

  /** Debounced textarea-input handler (@input.debounce.400ms): persists the
   *  CURRENT description draft under the loaded task's id (AC 2). No task
   *  loaded → no-op. Blank value → removes the key so nothing stale lingers. */
  function saveDescriptionDraft(): void {
    const id = deps.detail()?.id;
    if (!id) return;
    const raw = deps.editDraft().description ?? "";
    if (raw.trim() !== "") safeStorage.setItem(descriptionDraftKey(id), raw);
    else safeStorage.removeItem(descriptionDraftKey(id));
  }

  /** Drop the loaded task's description draft from storage (AC 3). No-op when
   *  no task is loaded; safe to call repeatedly. */
  function clearDescriptionDraft(): void {
    const id = deps.detail()?.id;
    if (!id) return;
    safeStorage.removeItem(descriptionDraftKey(id));
  }

  async function saveTaskEdit(): Promise<void> {
    const t = deps.detail();
    const title = deps.editDraft().title.trim();
    if (!t || !title || deps.savingEdit()) return;

    // Captured BEFORE any await: the draft that gets cleared on success is
    // the one for THIS task, even if detail moves during the flight (AC 3).
    const descKey = descriptionDraftKey(t.id);
    deps.setSavingEdit(true);
    const req: UpdateTaskReq = {
      actor: deps.actor(),
      version: t.version,
      title,
      description: deps.editDraft().description.trim(),
      priority: deps.editDraft().priority,
    };

    const dueIso = dateInputToIso(deps.editDraft().due);
    if (dueIso) {
      req.due_at = dueIso;
    } else if (t.due_at) {
      req.clear_due = true;
    }

    const assigneeName = deps.editDraft().assigneeName.trim();
    if (assigneeName) {
      req.assignee = {
        name: assigneeName,
        type: deps.editDraft().assigneeType || "human",
      };
    } else if (t.assignee) {
      req.clear_assignee = true;
    }

    try {
      await api.updateTask(t.id, req);
      deps.setEditingTask(false);
      // Save succeeded → the description is server truth now; the local draft
      // must not survive (AC 3).
      safeStorage.removeItem(descKey);
      await Promise.all([deps.refreshDetail(true), deps.loadBoard(true)]);
    } catch (e) {
      const r = await handleVersionConflict(
        {
          fetchFresh: () => api.getTask(t.id, { commentLimit: 50 }),
          onFresh: (fresh) => deps.applyDetail(fresh),
          // Re-apply once using fresh version while preserving user's editDraft
          rebuild: (fresh) => ({
            ...req,
            version: fresh.version,
            assignee: assigneeName
              ? { name: assigneeName, type: deps.editDraft().assigneeType || "human" }
              : undefined,
            clear_assignee: !assigneeName && !!fresh.assignee,
          }),
          save: (retryReq) => api.updateTask(t.id, retryReq),
        },
        e,
      );
      if (r.outcome === "retried-once") {
        try {
          deps.setEditingTask(false);
          // 409-retry also landed the save → clear the draft exactly once.
          safeStorage.removeItem(descKey);
          await Promise.all([deps.refreshDetail(true), deps.loadBoard(true)]);
          deps.toast("Changed elsewhere — retried with the fresh version.", "info");
        } catch (e2) {
          await deps.refreshDetail(true).catch(() => undefined);
          deps.toast(errMsg(e2), "error");
        }
      } else if (r.outcome === "still-conflicting") {
        // Stay in edit mode with editDraft preserved across conflict.
        await deps.refreshDetail(true).catch(() => undefined);
        deps.toast("Changed elsewhere — refreshed (your edit was not applied).", "info");
      } else if (r.outcome === "failed") {
        // a non-version error (phase "input") owes no refresh; any failure that
        // broke INSIDE the rebase does (original parity).
        if (r.phase !== "input") await deps.refreshDetail(true).catch(() => undefined);
        deps.toast(errMsg(r.error), "error");
      }
      // "saved" is unreachable here: no alreadyApplied callback is given.
    } finally {
      deps.setSavingEdit(false);
    }
  }

  function togglePriorityPopover(): void {
    deps.setPriorityPopoverOpen(!deps.priorityPopoverOpen());
    deps.setDuePopoverOpen(false);
    deps.setStatusMenuOpen(false);
    deps.setOwnerPopoverOpen(false);
  }

  function toggleDuePopover(): void {
    deps.setDuePopoverOpen(!deps.duePopoverOpen());
    deps.setPriorityPopoverOpen(false);
    deps.setStatusMenuOpen(false);
    deps.setOwnerPopoverOpen(false);
    if (deps.duePopoverOpen() && deps.detail()) {
      const d = deps.detail();
      deps.setDueInputVal(d?.due_at ? dueCalendarDate(d.due_at) : "");
    }
  }

  async function updatePriority(priority: number): Promise<void> {
    deps.setPriorityPopoverOpen(false);
    const d = deps.detail();
    if (!d || deps.priorityBusy() || d.priority === priority) return;
    deps.setPriorityBusy(true);
    const req: UpdateTaskReq = {
      actor: deps.actor(),
      version: d.version,
      priority,
    };
    // In-place patch of the open task's row fields (same object reference),
    // shared by the first-attempt success and the 409-retry success.
    const syncRow = (updated: TaskSummary): void => {
      const cur = deps.detail();
      if (cur && cur.id === d.id) {
        cur.priority = updated.priority;
        cur.version = updated.version;
        cur.updated_at = updated.updated_at;
      }
    };
    try {
      const updated = await api.updateTask(d.id, req);
      syncRow(updated);
      await Promise.all([deps.refreshDetail(true), deps.loadBoard(true)]);
      deps.toast(`Priority set to P${priority}`);
    } catch (e) {
      const r = await handleVersionConflict(
        {
          fetchFresh: () => api.getTask(d.id),
          onFresh: (fresh) => deps.applyDetail(fresh),
          rebuild: (fresh) => ({ actor: deps.actor(), version: fresh.version, priority }),
          save: (retryReq) => api.updateTask(d.id, retryReq),
        },
        e,
      );
      if (r.outcome === "retried-once") {
        try {
          syncRow(r.saved);
          await Promise.all([deps.refreshDetail(true), deps.loadBoard(true)]);
          deps.toast(`Priority set to P${priority}`);
        } catch (e2) {
          deps.toast(errMsg(e2), "error");
        }
      } else if (r.outcome === "still-conflicting" || r.outcome === "failed") {
        // retry ALSO conflicted / the rebase broke / not a version conflict —
        // one error toast either way, nothing refreshed here.
        deps.toast(errMsg(r.error), "error");
      }
    } finally {
      deps.setPriorityBusy(false);
    }
  }

  async function saveDueDate(): Promise<void> {
    deps.setDuePopoverOpen(false);
    const d = deps.detail();
    if (!d || deps.dueBusy()) return;
    const dueIso = dateInputToIso(deps.dueInputVal());
    await updateDueDate(dueIso);
  }

  async function clearDueDate(): Promise<void> {
    deps.setDuePopoverOpen(false);
    deps.setDueInputVal("");
    await updateDueDate(null);
  }

  async function updateDueDate(dueIso?: string | null): Promise<void> {
    const d = deps.detail();
    if (!d || deps.dueBusy()) return;
    deps.setDueBusy(true);
    const req: UpdateTaskReq = {
      actor: deps.actor(),
      version: d.version,
    };
    if (dueIso) {
      req.due_at = dueIso;
    } else {
      req.clear_due = true;
    }
    // Row-field sync (due value + the popover input), shared by the first-
    // attempt success and the 409-retry success.
    const syncRow = (updated: TaskSummary): void => {
      const cur = deps.detail();
      if (cur && cur.id === d.id) {
        cur.due_at = updated.due_at;
        cur.version = updated.version;
        cur.updated_at = updated.updated_at;
        deps.setDueInputVal(updated.due_at ? dueCalendarDate(updated.due_at) : "");
      }
    };
    try {
      const updated = await api.updateTask(d.id, req);
      syncRow(updated);
      await Promise.all([deps.refreshDetail(true), deps.loadBoard(true)]);
      deps.toast(dueIso ? "Due date updated" : "Due date cleared");
    } catch (e) {
      const r = await handleVersionConflict(
        {
          fetchFresh: () => api.getTask(d.id),
          onFresh: (fresh) => deps.applyDetail(fresh),
          // The retry carries the SAME set-or-clear intent as the first attempt.
          rebuild: (fresh) => ({
            actor: deps.actor(),
            version: fresh.version,
            due_at: dueIso || undefined,
            clear_due: !dueIso,
          }),
          save: (retryReq) => api.updateTask(d.id, retryReq),
        },
        e,
      );
      if (r.outcome === "retried-once") {
        try {
          syncRow(r.saved);
          await Promise.all([deps.refreshDetail(true), deps.loadBoard(true)]);
          deps.toast(dueIso ? "Due date updated" : "Due date cleared");
        } catch (e2) {
          deps.toast(errMsg(e2), "error");
        }
      } else if (r.outcome === "still-conflicting" || r.outcome === "failed") {
        deps.toast(errMsg(r.error), "error");
      }
    } finally {
      deps.setDueBusy(false);
    }
  }

  async function saveAssignee(): Promise<void> {
    deps.setOwnerPopoverOpen(false);
    const d = deps.detail();
    if (!d || deps.assigneeBusy()) return;
    const name = deps.assigneeInputName().trim();
    const type = deps.assigneeInputType() || "human";
    await updateAssignee(name, type);
  }

  async function clearAssignee(): Promise<void> {
    deps.setOwnerPopoverOpen(false);
    deps.setAssigneeInputName("");
    await updateAssignee("", "human");
  }

  async function updateAssignee(name: string, type: "human" | "agent" = "human"): Promise<void> {
    const d = deps.detail();
    if (!d || deps.assigneeBusy()) return;
    deps.setAssigneeBusy(true);
    const trimmed = name.trim();
    const req: UpdateTaskReq = {
      actor: deps.actor(),
      version: d.version,
    };
    if (trimmed) {
      req.assignee = { name: trimmed, type };
    } else {
      req.clear_assignee = true;
    }
    // Row-field + popover-input sync, shared by the first-attempt success and
    // the 409-retry success.
    const syncRow = (updated: TaskSummary): void => {
      const cur = deps.detail();
      if (cur && cur.id === d.id) {
        cur.assignee = updated.assignee;
        cur.version = updated.version;
        cur.updated_at = updated.updated_at;
        deps.setAssigneeInputName(updated.assignee?.name ?? "");
        deps.setAssigneeInputType((updated.assignee?.type as "human" | "agent") || "human");
      }
    };
    try {
      const updated = await api.updateTask(d.id, req);
      syncRow(updated);
      await Promise.all([deps.refreshDetail(true), deps.loadBoard(true)]);
      deps.toast(trimmed ? `Assigned to ${trimmed}` : "Assignee cleared");
    } catch (e) {
      const r = await handleVersionConflict(
        {
          fetchFresh: () => api.getTask(d.id),
          onFresh: (fresh) => deps.applyDetail(fresh),
          // The retry carries the SAME set-or-clear intent as the first attempt.
          rebuild: (fresh) => ({
            actor: deps.actor(),
            version: fresh.version,
            assignee: trimmed ? { name: trimmed, type } : undefined,
            clear_assignee: !trimmed,
          }),
          save: (retryReq) => api.updateTask(d.id, retryReq),
        },
        e,
      );
      if (r.outcome === "retried-once") {
        try {
          syncRow(r.saved);
          await Promise.all([deps.refreshDetail(true), deps.loadBoard(true)]);
          deps.toast(trimmed ? `Assigned to ${trimmed}` : "Assignee cleared");
        } catch (e2) {
          deps.toast(errMsg(e2), "error");
        }
      } else if (r.outcome === "still-conflicting" || r.outcome === "failed") {
        deps.toast(errMsg(r.error), "error");
      }
    } finally {
      deps.setAssigneeBusy(false);
    }
  }

  return {
    startEditing,
    cancelEditing,
    editDraftDirty,
    discardEditDraftIfConfirmed,
    saveDescriptionDraft,
    clearDescriptionDraft,
    saveTaskEdit,
    togglePriorityPopover,
    toggleDuePopover,
    updatePriority,
    saveDueDate,
    clearDueDate,
    updateDueDate,
    saveAssignee,
    clearAssignee,
    updateAssignee,
  };
}

export type TaskEditModule = ReturnType<typeof createTaskEditModule>;
