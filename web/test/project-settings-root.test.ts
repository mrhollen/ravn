// Project settings root glue (split from app.test.ts): settings gear open/populate,
// archive-project two-step confirmation (input validation, Escape cascade), and the
// settings form loading/dirty/save cycle on the root. The module itself is covered by
// project-settings-module.test.ts.

import test from "node:test";
import assert from "node:assert/strict";
import fs from "node:fs";
import path from "node:path";
import { fileURLToPath } from "node:url";
import { ravnApp } from "../src/app.ts";
import { api } from "../src/api.ts";

const __filename = fileURLToPath(import.meta.url);
const __dirname = path.dirname(__filename);

test("ProjectSettingsGear: index.html wires the gear into the project-dropdown split control", () => {
  const html = fs.readFileSync(path.resolve(__dirname, "../index.html"), "utf-8");

  // AC1 — the old spelled-out button is gone from the DESKTOP HEADER. (The
  // mobile slide-down panel below </header> intentionally carries a labeled
  // Settings row for touch — see that panel's comment in index.html.)
  const headerHtml = html.slice(html.indexOf("<header"), html.indexOf("</header>") + "</header>".length);
  assert.ok(
    !/<button[^>]*>\s*Settings\s*<\/button>/.test(headerHtml),
    'spelled-out "Settings" ghost button must be removed from the header',
  );

  // The gear lives INSIDE the project-dropdown wrapper (so it is visually
  // attached) and keeps a stable testid + accessible name.
  const ddStart = html.indexOf('data-testid="project-dropdown"');
  assert.ok(ddStart !== -1, "project-dropdown wrapper must exist");
  const unit = html.slice(ddStart, html.indexOf("</header>", ddStart));
  const selectIdx = unit.indexOf('data-testid="project-select"');
  const gearIdx = unit.indexOf('data-testid="project-settings-btn"');
  assert.ok(selectIdx !== -1 && gearIdx !== -1, "trigger and gear must both live in the split control");
  assert.ok(gearIdx > selectIdx, "gear sits to the RIGHT of the select trigger");

  const gearTag = unit.slice(Math.max(0, gearIdx - 300), gearIdx + 500);
  assert.match(gearTag, /aria-label="Project settings"/, "gear needs an accessible name");
  assert.match(
    gearTag,
    /@click="closeProjectMenu\(\);\s*openProjectSettings\(\)"/,
    "gear opens the EXISTING settings modal (closing any open dropdown first)",
  );
  // Gating: disabled while !appBooted (same boot gate as the adjacent trigger —
  // the whole unit stays inert during startup) OR when no project is selected.
  assert.match(gearTag, /:disabled="!appBooted \|\| !selectedProjectId"/);

  // Split-control shape: the select drops its right corner + border, the gear
  // takes the right corner and supplies the hairline divider as its own left
  // border; both halves share .field for identical height/border.
  const selectTag = unit.slice(Math.max(0, selectIdx - 300), selectIdx + 700);
  assert.match(selectTag, /rounded-r-none border-r-0/, "select keeps only its LEFT corners");
  assert.match(gearTag, /rounded-l-none/, "gear takes only the RIGHT corner");
});
test("ProjectSettingsGear: openProjectSettings() no-ops without a selection; opens + populates with one", async () => {
  const app = ravnApp() as any;

  // No project selected → the guard bails before touching the DOM (in the UI the
  // gear is disabled in this state, so the click can't even fire).
  app.selectedProjectId = "";
  await app.openProjectSettings();
  assert.equal(app.showProjectSettings, false, "no project selected → modal must not open");

  // With a selection it populates the form from the list row and opens the
  // modal. (In Node, openDialog() returns null and the getProject() refetch
  // rejects harmlessly — the timeout guard is cleaned up in its finally.)
  app.selectedProjectId = "p1";
  app.projects = [
    { id: "p1", name: "Gear Project", description: "d", opencode_server_url: "", opencode_directory: "", opencode_model: "" },
  ];
  await app.openProjectSettings();
  assert.equal(app.showProjectSettings, true, "selection present → modal opens");
  assert.equal(app.projectSettingsForm.name, "Gear Project", "form seeded from the list row");

  // Single close path resets the flag (UI Escape / × / Cancel all call this).
  app.closeProjectSettings();
  assert.equal(app.showProjectSettings, false);
});
test("ArchiveProject: index.html wires archive button, confirmation box, input, and cancel/archive buttons", () => {
  const html = fs.readFileSync(path.resolve(__dirname, "../index.html"), "utf-8");

  // AC1 — Archive project button exists
  assert.match(html, /data-testid="archive-project-btn"[^>]*>\s*Archive Project\s*<\/button>/);

  // AC2 — input box opens instructing the user to type the project name
  assert.match(html, /data-testid="archive-confirm-box"/);
  assert.match(html, /data-testid="archive-confirm-input"/);
  assert.match(html, /To archive this project, please type/);

  // AC4 — archive button exists with validation guard
  assert.match(html, /data-testid="confirm-archive-btn"/);
  assert.match(html, /:disabled="!isArchiveInputValid\(\) \|\| projectSettingsBusy"/);

  // AC5 — cancel button exists to dismiss the confirmation
  assert.match(html, /data-testid="cancel-archive-btn"/);
});
test("ArchiveProject: isArchiveInputValid validates project name with whitespace trimming", () => {
  const app = ravnApp() as any;
  app.selectedProjectId = "p1";
  app.projects = [{ id: "p1", name: "Alpha Project" }];
  app.projectSettingsForm = { name: "Alpha Project" };

  // Empty input -> invalid
  app.archiveConfirmInput = "";
  assert.equal(app.isArchiveInputValid(), false);

  // Partial or mismatch -> invalid
  app.archiveConfirmInput = "Alpha";
  assert.equal(app.isArchiveInputValid(), false);
  app.archiveConfirmInput = "alpha project";
  assert.equal(app.isArchiveInputValid(), false);

  // Exact match -> valid
  app.archiveConfirmInput = "Alpha Project";
  assert.equal(app.isArchiveInputValid(), true);

  // Whitespace trimmed match -> valid
  app.archiveConfirmInput = "   Alpha Project   ";
  assert.equal(app.isArchiveInputValid(), true);
  app.archiveConfirmInput = "\tAlpha Project\n";
  assert.equal(app.isArchiveInputValid(), true);
});
test("ArchiveProject: open/cancel confirmation and Escape handling", () => {
  const app = ravnApp() as any;
  app.selectedProjectId = "p1";
  app.projects = [{ id: "p1", name: "Alpha Project" }];
  app.showProjectSettings = true;

  // Open confirmation
  app.openArchiveConfirm();
  assert.equal(app.showArchiveConfirm, true);
  assert.equal(app.archiveConfirmInput, "");

  // Cancel confirmation
  app.archiveConfirmInput = "partially typed";
  app.cancelArchiveConfirm();
  assert.equal(app.showArchiveConfirm, false);
  assert.equal(app.archiveConfirmInput, "");
  assert.equal(app.showProjectSettings, true); // settings modal still open

  // Escape cancels confirmation first before closing settings
  app.openArchiveConfirm();
  assert.equal(app.showArchiveConfirm, true);
  app.dismissTop(); // first Escape
  assert.equal(app.showArchiveConfirm, false, "first Escape dismisses archive confirmation");
  assert.equal(app.showProjectSettings, true, "settings modal remains open");
  app.dismissTop(); // second Escape
  assert.equal(app.showProjectSettings, false, "second Escape closes settings modal");
});
test("ProjectSettings: form loading, dirty tracking, and saving opencode_agent and opencode_variant", async () => {
  const origUpdateProject = api.updateProject;
  const origGetProject = api.getProject;
  const origGetOptions = api.getOpenCodeOptions;
  try {
    const app = ravnApp() as any;
    app.selectedProjectId = "proj-1";
    app.projects = [
      {
        id: "proj-1",
        name: "Test Project",
        description: "Desc",
        opencode_server_url: "http://localhost:4444",
        opencode_directory: "/dir",
        opencode_model: "llama.cpp/Qwen",
        opencode_agent: "plan",
        opencode_variant: "high",
      },
    ];

    (api as any).getProject = async () => app.projects[0];
    (api as any).getOpenCodeOptions = async () => ({
      reachable: true,
      resolved_agent: "build",
      resolved_model: "",
      resolved_variant: "",
      agents: [],
      models: [],
    });

    await app.openProjectSettings();
    assert.equal(app.projectSettingsForm.opencode_agent, "plan");
    assert.equal(app.projectSettingsForm.opencode_variant, "high");
    assert.equal(app.projectSettingsDirty(), false, "clean on initial open");

    // Modify agent -> dirty
    app.projectSettingsForm.opencode_agent = "build";
    assert.equal(app.projectSettingsDirty(), true, "agent modification marks form dirty");

    // Revert agent -> clean
    app.projectSettingsForm.opencode_agent = "plan";
    assert.equal(app.projectSettingsDirty(), false, "reverted agent marks form clean");

    // Modify variant -> dirty
    app.projectSettingsForm.opencode_variant = "low";
    assert.equal(app.projectSettingsDirty(), true, "variant modification marks form dirty");

    // Save project settings passes opencode_agent and opencode_variant
    let sentReq: any = null;
    (api as any).updateProject = async (_id: string, req: any) => {
      sentReq = req;
      return { ...app.projects[0], ...req };
    };

    await app.saveProjectSettings();
    assert.equal(sentReq.opencode_agent, "plan");
    assert.equal(sentReq.opencode_variant, "low");

    // Now test clearing: if baseline had "plan" and "high", setting to "" sends "" to clear.
    // (Phase 2 batch B: the pristine baseline is internal to modules/project-settings.ts —
    // re-base it by re-opening against the authoritative fetch, then clear the fields.)
    await app.openProjectSettings();
    assert.equal(app.projectSettingsForm.opencode_agent, "plan");
    assert.equal(app.projectSettingsDirty(), false, "re-open re-bases the form");
    app.projectSettingsForm.opencode_agent = "";
    app.projectSettingsForm.opencode_variant = "";

    await app.saveProjectSettings();
    assert.equal(sentReq.opencode_agent, "");
    assert.equal(sentReq.opencode_variant, "");
  } finally {
    (api as any).updateProject = origUpdateProject;
    (api as any).getProject = origGetProject;
    (api as any).getOpenCodeOptions = origGetOptions;
  }
});
