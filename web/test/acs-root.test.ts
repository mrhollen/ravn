// Acceptance criteria root glue (split from app.test.ts): toggleAc DOM revert on server
// failure/success and handleAcPaste/moveAc batch paste + reordering. The module itself is
// covered by acs-module.test.ts.

import test from "node:test";
import assert from "node:assert/strict";
import { ravnApp } from "../src/app.ts";
import { ApiError, api } from "../src/api.ts";

function acToggleDetailFixture(): any {
  return {
    id: "task-ac-toggle",
    acceptance_criteria: [
      { seq: 1, text: "First criterion", done: false },
      { seq: 2, text: "Second criterion", done: true },
    ],
  };
}

test("toggleAc: failed server toggle leaves the model untouched and reverts the DOM checkbox", async () => {
  const origToggleAc = api.toggleAc;
  try {
    (api as any).toggleAc = async () => {
      throw new ApiError(500, { error: "internal", message: "simulated server failure" });
    };

    const app = ravnApp() as any;
    app.detail = acToggleDetailFixture();
    const ac = app.detail.acceptance_criteria[0]; // done: false
    // Simulate the browser: the user's click has already flipped .checked on.
    const fakeInput: any = { checked: true };

    await app.toggleAc(ac, { target: fakeInput } as any);

    assert.equal(app.detail.acceptance_criteria[0].done, false, "AC1: model stays false after a failed toggle");
    assert.equal(fakeInput.checked, false, "AC1: the DOM checkbox reverts to the model value");
    const errors = app.toasts.filter((t: any) => t.kind === "error");
    assert.equal(errors.length, 1, "AC2: exactly one error toast");
    assert.match(String(errors[0].msg), /simulated server failure/);
    assert.equal(app.acBusySeq, 0, "busy guard released on failure");
  } finally {
    (api as any).toggleAc = origToggleAc;
  }
});
test("toggleAc: a failing UNCHECK also reverts the DOM checkbox to the model", async () => {
  const origToggleAc = api.toggleAc;
  try {
    (api as any).toggleAc = async () => {
      throw new ApiError(409, { error: "version_conflict", current_version: 2, message: "stale" });
    };

    const app = ravnApp() as any;
    app.detail = acToggleDetailFixture();
    const ac = app.detail.acceptance_criteria[1]; // done: true
    // The click visually UNchecked the box.
    const fakeInput: any = { checked: false };

    await app.toggleAc(ac, { target: fakeInput } as any);

    assert.equal(app.detail.acceptance_criteria[1].done, true, "model stays true after a failed uncheck");
    assert.equal(fakeInput.checked, true, "DOM checkbox reverts to the (still-done) model value");
    assert.ok(app.toasts.some((t: any) => t.kind === "error"), "error toast raised");
  } finally {
    (api as any).toggleAc = origToggleAc;
  }
});
test("toggleAc: successful toggle merges the server's row back into detail state", async () => {
  const origToggleAc = api.toggleAc;
  try {
    let requestedDone: unknown;
    (api as any).toggleAc = async (_id: string, _seq: number, _actor: any, done: boolean) => {
      requestedDone = done;
      // The server row is authoritative — completed_by/at come back populated.
      return {
        seq: 1,
        text: "First criterion",
        done: true,
        completed_by: { name: "qa-bot", type: "agent" },
        completed_at: "2026-10-12T00:00:00Z",
      };
    };

    const app = ravnApp() as any;
    app.detail = acToggleDetailFixture();

    await app.toggleAc(app.detail.acceptance_criteria[0]);

    assert.equal(requestedDone, true, "requests the negated current value");
    const row1 = app.detail.acceptance_criteria[0];
    assert.equal(row1.done, true, "server's done is applied to state");
    assert.deepEqual(row1.completed_by, { name: "qa-bot", type: "agent" });
    assert.equal(row1.completed_at, "2026-10-12T00:00:00Z");
    // Only the toggled seq is patched — sibling rows are left untouched.
    assert.deepEqual(app.detail.acceptance_criteria[1], { seq: 2, text: "Second criterion", done: true });
    assert.ok(!app.toasts.some((t: any) => t.kind === "error"), "no error toast on success");
  } finally {
    (api as any).toggleAc = origToggleAc;
  }
});
test("AC: handleAcPaste and moveAc support batch paste and reordering", async () => {
  const app = ravnApp();
  app.detail = {
    id: "01TEST_TASK",
    acceptance_criteria: [
      { seq: 1, text: "AC One", done: false },
      { seq: 2, text: "AC Two", done: true },
    ],
  } as any;

  const addedAcs: string[] = [];
  const origAddAc = api.addAc;
  const origReorderAcs = api.reorderAcs;

  try {
    api.addAc = (async (_id: string, text: string) => {
      addedAcs.push(text);
      return { seq: 3 + addedAcs.length, text, done: false } as any;
    }) as any;

    let reorderedSeqs: number[] = [];
    api.reorderAcs = (async (_id: string, seqs: number[]) => {
      reorderedSeqs = seqs;
      return seqs.map((s, idx) => ({ seq: idx + 1, text: `AC ${s}`, done: false })) as any;
    }) as any;

    // 1. handleAcPaste with multiline markdown
    let defaultPrevented = false;
    await app.handleAcPaste({
      preventDefault: () => { defaultPrevented = true; },
      clipboardData: {
        getData: (format: string) => format === "text" ? "- [ ] Batch 1\n- [ ] Batch 2\n* Batch 3" : "",
      },
    } as any);

    assert.ok(defaultPrevented, "multiline paste prevented default");
    assert.deepEqual(addedAcs, ["Batch 1", "Batch 2", "Batch 3"]);
    assert.equal(app.detail.acceptance_criteria.length, 5);

    // 2. moveAc down (seq 1 swaps with seq 2)
    await app.moveAc(1, "down");
    assert.deepEqual(reorderedSeqs, [2, 1, 4, 5, 6]);

    // 3. moveAc up on the item now at index 1 (which has seq: 2 in the updated criteria)
    await app.moveAc(2, "up");
    assert.deepEqual(reorderedSeqs, [2, 1, 3, 4, 5]);
  } finally {
    api.addAc = origAddAc;
    api.reorderAcs = origReorderAcs;
  }
});
