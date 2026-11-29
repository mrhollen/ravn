// Header menus (split from app.test.ts): project dropdown, consolidated header menu,
// operational bar, display popover — toggle/escape-chain state machines plus their
// index.html wiring contracts.

import test from "node:test";
import assert from "node:assert/strict";
import fs from "node:fs";
import path from "node:path";
import { fileURLToPath } from "node:url";
import { ravnApp } from "../src/app.ts";
import { safeStorage } from "../src/util.ts";
import { MENU_PANEL_CLASS } from "../src/ui/menu.ts";

const __filename = fileURLToPath(import.meta.url);
const __dirname = path.dirname(__filename);

test("Dropdown: index.html has no standalone New project button and wires the custom control", () => {
  const html = fs.readFileSync(path.resolve(__dirname, "../index.html"), "utf-8");
  // The old standalone buttons are gone from the DESKTOP HEADER (the mobile
  // slide-down panel below </header> intentionally carries labeled
  // "New project" / "Settings" rows for touch — see its comment in index.html).
  const headerHtml = html.slice(html.indexOf("<header"), html.indexOf("</header>") + "</header>".length);
  // The old header ghost button (and its toggle expression) is gone.
  assert.ok(!/@click="showNewProject = !showNewProject"/.test(headerHtml), "standalone toggle handler must be gone from the header");
  assert.ok(!/>New project<\/button>/.test(headerHtml), "no standalone 'New project' <button> remains in the header");
  // Custom trigger + menu panel + in-panel creation action exist.
  assert.match(html, /data-testid="project-select"/);
  assert.match(html, /data-testid="project-menu"/);
  assert.match(html, /data-testid="new-project-item"[\s\S]*?@click="openNewProject\(\)"/);
  // Panel sits above board content but BELOW the detail modal (z-[60]) and
  // toasts (z-50). Phase 3: the class contract moved to ui/menu.ts (MENU_PANEL_CLASS,
  // bound through the flat-root `menuPanelClass` entry) — assert the wiring AND
  // the z-tier on the single source.
  assert.match(
    html,
    /<div data-testid="project-menu"[\s\S]{0,600}?:class="menuPanelClass"/,
    "menu panel binds the menuPanelClass flat-root entry",
  );
  assert.match(MENU_PANEL_CLASS, /z-40/, "menu panel must be z-40 (under modal z-[60] and toasts z-50)");
  // Escape in the panel must be .stop-scoped: with focus inside the panel this
  // handler closes the menu first, then the window-level dismissTop() would
  // re-evaluate the chain (projectMenuOpen already false) and ALSO collapse the
  // layer beneath — e.g. the new-project bar. That double-dismiss was the root
  // cause of the flaky aria-semantics Cancel-click timeout (01M711D7TD18MM3REA6NB5GGDD).
  assert.match(
    html,
    /@keydown\.escape\.stop="closeProjectMenu\(true\)"/,
    "project-menu Escape directive must carry .stop so a single keypress closes only the menu",
  );
});
test("Dropdown: pickProject switches + persists the project and closes the menu", () => {
  const app = ravnApp() as any;
  assert.equal(app.appBooted, false, "trigger gated until init() completes");
  const a = { id: "pa", name: "Alpha", task_counts: { todo: 1, doing: 0, done: 2 } };
  const b = { id: "pb", name: "Beta", task_counts: { todo: 0, doing: 3, done: 0 } };
  app.projects = [a, b];
  app.selectedProjectId = a.id;
  app.board = { project_id: a.id, tasks: {} as any };
  app.projectMenuOpen = true;

  assert.equal(app.projectSelectLabel(), "Alpha  (1·0·2)");
  app.projects = []; // no selection → placeholder label
  app.selectedProjectId = "";
  assert.equal(app.projectSelectLabel(), "Select a project…");
  app.projects = [a, b];

  app.pickProject(b.id);
  assert.equal(app.selectedProjectId, b.id);
  assert.equal(app.projectMenuOpen, false, "menu closes after a pick");
  assert.equal(app.board, null, "previous project's board is dropped for reload");
  assert.equal(safeStorage.getItem("ravn.project"), b.id, "selection persists via safeStorage");

  // Re-picking the CURRENT project just collapses — no reload churn.
  app.board = { project_id: b.id, tasks: {} as any };
  app.pickProject(b.id);
  assert.equal(app.selectedProjectId, b.id);
  assert.notEqual(app.board, null, "same-id pick must not drop the current board");
});
test("Dropdown: openNewProject opens the existing bar WITHOUT resetting the typed draft", () => {
  const app = ravnApp() as any;
  app.newProject = { name: "Keep Me", description: "draft" };
  app.projectMenuOpen = true;

  app.openNewProject();
  assert.equal(app.showNewProject, true, "the existing form bar opens");
  assert.equal(app.projectMenuOpen, false);
  assert.deepEqual(
    app.newProject,
    { name: "Keep Me", description: "draft" },
    "re-opening must not lose typed input (no phantom creation, no data loss)",
  );
});
test("Dropdown: Escape chain closes the dropdown BEFORE the new-project bar", () => {
  const app = ravnApp() as any;
  app.showNewProject = true;
  app.projectMenuOpen = true;

  app.dismissTop(); // first Esc closes the topmost header surface — the menu
  assert.equal(app.projectMenuOpen, false);
  assert.equal(app.showNewProject, true, "bar is below the menu in the chain");

  app.dismissTop(); // second Esc now closes the bar (draft untouched)
  assert.equal(app.showNewProject, false);
});
test("HeaderMenu: index.html wires the consolidated trigger + panel at the dropdown tier", () => {
  const html = fs.readFileSync(path.resolve(__dirname, "../index.html"), "utf-8");

  // Avatar-style trigger (deliberately NOT a gear glyph) + its panel exist.
  assert.match(html, /data-testid="header-menu-trigger"/, "menu trigger must exist");
  assert.match(html, /data-testid="header-menu-anchor"/, "anchor wrapper for positioning/outside-clicks");
  assert.match(html, /<div id="header-menu-panel" data-testid="header-menu"/, "panel with stable id + testid");
  // The trigger mirrors the Projects dropdown's keyboard wiring.
  assert.match(
    html,
    /data-testid="header-menu-trigger"[\s\S]{0,900}?@keydown\.down\.prevent="openHeaderMenu\('first'\)"/,
    "ArrowDown on the closed trigger must open the menu",
  );
  // All four consolidated controls live INSIDE the panel…
  const panelStart = html.indexOf('data-testid="header-menu"');
  assert.ok(panelStart !== -1);
  const panel = html.slice(panelStart, html.indexOf("</header>", panelStart));
  for (const needle of [
    'data-testid="theme-toggle"',
    'data-testid="theme-light"',
    'data-testid="theme-dark"',
    'data-testid="theme-system"',
    'data-testid="actor-name-input"',
    'x-model="actorName"',
    '@change="saveActor()"',
    'data-testid="auto-refresh-toggle"',
    'x-model="polling"',
    '@change="pollingChanged()"',
    'data-testid="token-item"',
    "@click=\"openTokenFromMenu()\"",
  ]) {
    assert.ok(panel.includes(needle), `panel must contain ${needle}`);
  }
  // …and the old inline widgets are gone from the strip (unique fragments of
  // the pre-consolidation markup).
  assert.ok(!/class="field w-32"/.test(html), "old 128px inline actor input must be gone");
  assert.ok(
    !/Auth token configured\. Click to edit\./.test(html),
    "old inline token button title must be gone",
  );
  // The live indicator is removed from the header (task 01M5K1HDAHCNRCJA322P1YF8HR).
  assert.ok(!html.includes('data-testid="live-indicator"'), "live indicator must be removed from the markup");
  // Panel sits at the dropdown tier: above header/board content, BELOW toasts
  // (z-50) and the detail modal (z-[60]).
  const panelClass = html.match(/<div id="header-menu-panel"[\s\S]{0,2000}?class="([^"]*)"/)?.[1];
  assert.ok(panelClass, "panel div found");
  assert.match(panelClass, /z-40/, "menu panel must be z-40 (under modal z-[60] and toasts z-50)");
  // Same single-layer Escape contract as the Projects dropdown: without .stop,
  // an Escape with focus inside this panel would also run dismissTop() and
  // collapse whatever layer sits beneath (bar, detail, mobile strip).
  assert.match(
    html,
    /@keydown\.escape\.stop="closeHeaderMenu\(true\)"/,
    "header-menu Escape directive must carry .stop so a single keypress closes only the menu",
  );
});
test("HeaderMenu: actorGlyph maps the actor name to its initial (or You)", () => {
  const app = ravnApp() as any;
  app.actorName = "";
  assert.equal(app.actorGlyph(), "You", "empty name → You");
  app.actorName = "   ";
  assert.equal(app.actorGlyph(), "You", "whitespace-only name → You");
  app.actorName = "ada";
  assert.equal(app.actorGlyph(), "A", "lowercase initial is uppercased");
  app.actorName = " Ada Lovelace ";
  assert.equal(app.actorGlyph(), "A", "leading whitespace trimmed, first word used");
});
test("HeaderMenu: toggle opens/closes; Escape chain and mutual exclusion with the project menu", () => {
  const app = ravnApp() as any;

  // Plain toggle cycle (no document in Node — state machine only).
  assert.equal(app.headerMenuOpen, false);
  app.toggleHeaderMenu();
  assert.equal(app.headerMenuOpen, true, "toggle opens");
  app.toggleHeaderMenu();
  assert.equal(app.headerMenuOpen, false, "toggle closes again");

  // Escape chain: the settings menu is a topmost header surface — it closes
  // BEFORE the new-project bar and the mobile strip collapse.
  app.headerMenuOpen = true;
  app.showNewProject = true;
  app.showMobileMenu = true;
  app.dismissTop();
  assert.equal(app.headerMenuOpen, false, "first Esc closes the settings menu");
  assert.equal(app.showNewProject, true, "bar is below the menu in the chain");
  app.dismissTop();
  assert.equal(app.showNewProject, false, "second Esc closes the bar");
  app.dismissTop();
  assert.equal(app.showMobileMenu, false, "third Esc collapses the mobile strip");

  // At most one header menu is live: opening the settings menu collapses the
  // Projects dropdown first (document-dependent path skipped in Node — the
  // menu controllers own their outside-click listeners and never install one
  // without a document).
  app.projectMenuOpen = true;
  app.openHeaderMenu("first");
  assert.equal(app.headerMenuOpen, true);
  assert.equal(app.projectMenuOpen, false, "opening the settings menu closes the project menu");

  // The token item closes the menu and hands off to the auth modal.
  app.closeHeaderMenu(true);
  assert.equal(app.showAuthModal, false);
  app.openTokenFromMenu();
  assert.equal(app.headerMenuOpen, false, "menu closes on the token entry");
  assert.equal(app.showAuthModal, true, "auth modal opens");
});
test("OperationalBar: status menu and owner popover toggle and mutual exclusion", () => {
  const app = ravnApp() as any;
  assert.equal(app.statusMenuOpen, false);
  assert.equal(app.ownerPopoverOpen, false);

  // Open status menu
  app.toggleStatusMenu();
  assert.equal(app.statusMenuOpen, true);
  assert.equal(app.ownerPopoverOpen, false);

  // Toggling owner popover closes status menu
  app.detail = { id: "task-1", assignee: { name: "alice", type: "agent" } };
  app.toggleOwnerPopover();
  assert.equal(app.statusMenuOpen, false);
  assert.equal(app.ownerPopoverOpen, true);
  assert.equal(app.assigneeInputName, "alice");
  assert.equal(app.assigneeInputType, "agent");

  // Escape key via dismissTop closes topmost popover
  app.dismissTop();
  assert.equal(app.ownerPopoverOpen, false);
  assert.equal(app.statusMenuOpen, false);
});
test("OperationalBar: index.html markup contains unified card, split-capsules, and removes heartbeat", () => {
  const html = fs.readFileSync(path.resolve(__dirname, "../index.html"), "utf-8");

  // Unified card container
  assert.match(html, /divide-y divide-zinc-200 rounded-lg border border-zinc-200 bg-zinc-50\/70 text-xs/);

  // Status dropdown trigger and menu
  assert.match(html, /data-testid="status-dropdown-trigger"/);
  assert.match(html, /role="group" aria-label="Status"/);

  // Owner popover trigger — accessible name is a dynamic sr-only prefix
  // ("Durable owner: <name>") rather than a static aria-label.
  assert.match(html, /data-testid="owner-popover-trigger"/);
  assert.match(html, /<span class="sr-only">Durable owner:<\/span>/);
  // A static aria-label would clobber the dynamic owner word — it must be gone.
  assert.doesNotMatch(html, /aria-label="Durable Owner"/);

  // Claim controls
  assert.match(html, /role="group" aria-label="Claim Controls"/);
  assert.match(html, /claimCountdown\(detail\)/);
  assert.match(html, /class="live-countdown/);

  // Heartbeat button MUST NOT be present in index.html
  assert.doesNotMatch(html, /heartbeatTask\(\)/);
  assert.doesNotMatch(html, />\s*Heartbeat\s*</);
});
test("HeaderMenu: trigger markup hides initial on desktop (md:hidden) and uses initial on mobile", () => {
  const html = fs.readFileSync(path.resolve(__dirname, "../index.html"), "utf-8");
  assert.match(
    html,
    /<span class="md:hidden" data-testid="header-menu-initial" x-text="actorGlyph\(\)" aria-hidden="true"><\/span>/,
    "initial span must have md:hidden class",
  );
  assert.match(
    html,
    /<span class="hidden max-w-\[8rem\] truncate md:inline" data-testid="header-menu-name"/,
    "name span must be revealed on desktop via md:inline",
  );
});

// SSE disconnect-notification lifecycle (arm/fire/persist/clear/manual-dismiss)
// moved to web/src/modules/sse.ts with Phase 2 batch B — covered in
// test/sse-module.test.ts against createSseModule() with stub deps.
test("DisplayPopover: toggle, Escape cascade, mutual exclusion, activeDisplayOptionCount, and index.html wiring", () => {
  const app = ravnApp() as any;

  assert.equal(app.displayMenuOpen, false);
  app.toggleDisplayMenu();
  assert.equal(app.displayMenuOpen, true);
  app.toggleDisplayMenu();
  assert.equal(app.displayMenuOpen, false);

  // Escape closes displayMenuOpen before new-project / mobile strip
  app.displayMenuOpen = true;
  app.showNewProject = true;
  app.dismissTop();
  assert.equal(app.displayMenuOpen, false);
  assert.equal(app.showNewProject, true);

  // Mutual exclusion with project and header menus
  app.projectMenuOpen = true;
  app.openDisplayMenu("first");
  assert.equal(app.displayMenuOpen, true);
  assert.equal(app.projectMenuOpen, false);
  app.openHeaderMenu("first");
  assert.equal(app.headerMenuOpen, true);
  assert.equal(app.displayMenuOpen, false);
  app.openDisplayMenu("last");
  assert.equal(app.displayMenuOpen, true);
  assert.equal(app.headerMenuOpen, false);
  app.openProjectMenu("first");
  assert.equal(app.projectMenuOpen, true);
  assert.equal(app.displayMenuOpen, false);

  // activeDisplayOptionCount tracks sortKey, hoistParents, cardDensity, showArchived
  app.sortKey = "";
  app.hoistParents = true;
  app.cardDensity = "comfortable";
  app.showArchived = false;
  assert.equal(app.activeDisplayOptionCount(), 0);
  app.sortKey = "priority";
  assert.equal(app.activeDisplayOptionCount(), 1);
  app.hoistParents = false;
  assert.equal(app.activeDisplayOptionCount(), 2);
  app.cardDensity = "compact";
  assert.equal(app.activeDisplayOptionCount(), 3);
  app.showArchived = true;
  assert.equal(app.activeDisplayOptionCount(), 4);

  const html = fs.readFileSync(path.resolve(__dirname, "../index.html"), "utf-8");
  assert.match(html, /data-testid="display-popover-anchor"/);
  assert.match(html, /data-testid="display-popover-btn"/);
  assert.match(html, /data-testid="display-popover"/);
  assert.match(html, /data-testid="display-active-indicator"/);
  assert.ok(!/max-w-\[8rem\][^>]*data-testid="sort-key"|data-testid="sort-key"[^>]*max-w-\[8rem\]/.test(html));
});
