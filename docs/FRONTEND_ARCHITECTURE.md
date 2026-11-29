# Frontend Architecture (Phase 0 of the modularization epic)

Audited 2026-11-11 against `web/` at main (`app.ts` = 6,448 lines,
`index.html` = 3,654 lines, 816 `x-*` attribute occurrences, 229
`data-testid` anchors). **Re-measured 2026-11-29** (main `0ad910b`) via the
reproducible script `scripts/measure-frontend.mjs`: `app.ts` = 3,610 lines,
`index.html` = 4,633 lines, 640 valued `x-*` attributes (+121 bare `x-cloak`),
318 `data-testid` anchors (308 distinct values), and the flat root namespace
(`ravnApp()`) exposes 565 entries. Where a number below carries an older
measurement date it is a historical snapshot from that phase's landing commit;
re-run the script whenever the numbers drift.

This document is the planning contract for extracting
the `web/src/app.ts` monolith into modules. **No code moves in Phase 0** —
this file plus the coverage baselines in `docs/TESTING.md` and the file-size
guardrail (§6) are the only deliverables.

## 1. Current state & target layout

`web/src/` at audit start (measured 2026-11-11 — pre-modularization baseline;
current numbers are in the "Current state" paragraph below and in
`scripts/measure-frontend.mjs` output):

| File | Lines | Role |
|---|---:|---|
| `app.ts` | 6,448 | **the monolith** — one Alpine root factory `ravnApp()` (~205 state+method entries) owning all UI state and behavior; also hosts ~30 top-level pure exports (query-param parse/build, route helpers, sort/theme/density readers) that live outside the factory but still in this file |
| `api.ts` | 567 | fetch client + wire types pass-through |
| `types.ts` | 486 | wire contracts (DO NOT touch — see §3 hard rules) |
| `util.ts` | 359 | pure display/format helpers |
| `focus.ts` | 195 | focus-trap + dialog focus core (already a module) |
| `realtime.ts` | 160 | SSE event dispatch core (pure, hook-injected) |
| `refresh.ts` | 159 | debounce / sequence-guard / in-flight coalescing cores |
| `md.ts` | 153 | markdown rendering wrapper |
| `members.ts` | 120 | roster normalization + permission rules (pure) |
| `moves.ts` | 117 | move legality + per-task lock + request timeout (pure) |
| `identity.ts` | 84 | session client + display-name rules |
| `drafts.ts` | 73 | draft serialize/deserialize keys (pure) |
| `board-scope.ts` | 27 | scoped task-list → Board reshape (pure) |
| `main.ts` / `alpinejs.d.ts` / `vite-env.d.ts` | ≤11 | bootstrap + ambient types |

**After Phase 1 (main `ab1644d`, measured 2026-11-11):** `app.ts` shrank to
**6,154** lines and seven pure cores now sit beside the existing flat modules:
`theme.ts` (48), `sort.ts` (170), `routes.ts` (162), `filters.ts` (159),
`columns.ts` (86), `keyboard.ts` (133) and `ac-math.ts` (53); `moves.ts` grew
 117 → 180 to host the drag/swipe gesture decisions. Nothing has moved into
`modules/` yet — Phase 2 starts from this state.

**After Phase 2 batches A+B (main `44b0228`, measured 2026-11-12):** `app.ts`
is **5,807** lines and `web/src/modules/` holds its first five feature
modules — `auth.ts` (265), `projects.ts` (196), `menus.ts` (137),
`board.ts` (474) and `board-view.ts` (458) — plus their unit tests under
`web/test/`.

**After the final-sweep bootstrap hatch (main `796aa3d`, measured 2026-11-17):**
`app.ts` is **3,886** lines and `modules/` gains `bootstrap.ts` (288) — the
boot wiring moved out of the root through the designated escape hatch (§2 boot
row). The only remaining planned extraction in this phase is the batch bar
(`modules/batch.ts`, §2 batch row, final-sweep classification (d)).

**After Phase 2 complete (main `82569db`, measured 2026-11-17):** `app.ts` is
**3,708** lines and `modules/` gains the last planned extraction — `batch.ts`
(366) for the multi-select + batch action bar. Every §2 region row is now
landed or classified permanent root (keyboard dispatch, template glue); no
further Phase 2 extractions remain on the plan.

**After Phases 3–5 (main `1901f53`, measured 2026-11-17):** `app.ts` is
**3,626** lines. `modules/` holds all twenty-two feature modules — the Phase 2
set plus `acs.ts`, `archive.ts`, `artifacts.ts`, `claims.ts`, `comments.ts`,
`dashboard.ts`, `dashboard-charts.ts`, `detail.ts`, `drag.ts`, `new-task.ts`,
`opencode.ts`, `project-settings.ts`, `relations.ts`, `sse.ts`, `task-edit.ts` —
and `ui/` holds the seven extracted primitives (`button`, `card`, `dialog`,
`empty`, `menu`, `toast`, `tokens`). Carry-overs settled in Phase 5: **F3**
landed (board-scope persistence — `readStoredTaskScope`/`readStoredMyProjects`
+ localStorage keys + the `TaskScope` type — now lives in `filters.ts`, with
`app.ts` importing and re-exporting, same pattern as the Phase 2
`formatEventDetail` move); **F6** landed (unit suite runs on Node's native TS
type stripping via `web/test/register-ts.mjs`, giving exact coverage line
mapping — see `docs/TESTING.md` §2 "Coverage mechanism"); **F5** landed (the
leaked 30s SSE disconnect timers are captured test-side, restoring the ≤15s
unit budget). **F4** is satisfied by measurement (`modules/menus.ts` at
96.35% lines; its only residual is the empty-panel `open()` early return).
**F2 "next extraction"** landed (the popstate deep-link task fetch — the
dashboard-close guard, the `api.getTask` adoption IIFE and the forward-nav
re-arm — now lives in `modules/detail.ts` as `restorePopStateTask(id)`, with
`onPopState` reduced to a route parse plus a fire-and-forget delegation
through the existing `_detailModule()` seam; two hooks — `closeDashboardNav`,
`resetBlockedCache` — joined `DetailDeps`). It is deliberately distinct from
the first-load `openDeepLinkedTask` (always-reload + new-project-recovery
semantics) and the two were kept apart. Every Phase 5 carry-over is now settled;
no candidate extraction remains.

**Current state (main `0ad910b`, re-measured 2026-11-29 via
`scripts/measure-frontend.mjs` — run that script before quoting any of these
numbers).** `app.ts` is **3,610** lines; the flat root exposes **565** entries.
`modules/` holds **24** `.ts` files (8,304 lines) — the feature modules above
plus two later arrivals: `projects-overview.ts` (the `/projects` overview page
module) and `version-guard.ts` (the pure shared 409 rebase/retry-once engine);
`dashboard-charts.ts` remains a pure chart-math core living in the directory.
`ui/` holds the same seven primitives (458 lines). Flat cores today:
`api.ts` 625, `types.ts` 581, `util.ts` 406, `realtime.ts` 326, `focus.ts` 221,
`routes.ts` 220, `filters.ts` 213, `sort.ts` 198, `keyboard.ts` 158, `md.ts`
153, `refresh.ts` 159, `members.ts` 120, `moves.ts` 180, `identity.ts` 84,
`columns.ts` 86, `drafts.ts` 73, `theme.ts` 61, `ac-math.ts` 55,
`board-scope.ts` 27, `main.ts` 7. Whole tree: **54** `.ts` files /
**16,337** lines under `web/src/`. `index.html` is **4,633** lines: 640 valued
`x-*` attributes (x-text 249, x-show 175, x-model 69, x-if 69, x-for 62,
x-html 8, x-transition 6, x-data/x-init 1 each; plus 121 bare boolean
`x-cloak` and 336 `@`-event / 438 `:`-bind shorthand attributes outside the
long form), **318** `data-testid` anchors over 308 distinct values (9 names
duplicated deliberately — board-search-input, board-scope-select, the four sort
controls, card-density-toggle, show-archived-toggle ×2 each and
copy-artifact-btn ×3), and 24 `<section>` opens vs 23 closes: the task-detail
Comments panel (`index.html` ~line 4072) has no explicit `</section>` — the
parser implicitly closes it at the left-column div, E2E is green, but it is a
known latent quirk.

**Target layout:**

```
web/src/
  app.ts              # composition root ONLY: instantiates modules, exposes the
                      # flat Alpine namespace, boot/init wiring. Shrinks over time.
  main.ts             # unchanged (Alpine.data("app", ravnApp))
  types.ts            # unchanged (wire contracts)
  api.ts util.ts md.ts focus.ts …   # existing pure cores — stay flat, not moved
   theme.ts sort.ts routes.ts filters.ts columns.ts   # NEW in Phase 1 (landed): pure cores (flat, like the rest)
   keyboard.ts ac-math.ts               # NEW in Phase 1 (landed): pure cores; moves.ts extended with gesture decisions
   modules/                    # NEW directory — Phase 2 feature modules live here
    board.ts sse.ts detail.ts task-edit.ts acs.ts comments.ts artifacts.ts …
```

Decisions, and why:

- **Pure cores stay flat in `web/src/`** (no new `lib/` directory). The 12
  existing modules are flat; moving them would be cosmetic churn with zero
  benefit (every import in `app.ts`, `main.ts` and `web/test/*.ts` already
  uses `../src/<name>` / `./<name>`). New pure cores land beside them.
- **Feature-scoped state+handler modules go in `web/src/modules/`.** One
  directory = one rule: "files here own UI state for one concern and are
  instantiated by the composition root." Phase 2 starts empty; the first
  `git mv` into it is deliberate and visible.
- **Dependency direction is strictly outward:**
  `index.html → main.ts → app.ts → modules/* / flat src/*`. No module ever
  imports `app.ts`; nothing outside `app.ts` imports from `modules/`.

**What a "module" is.** A TypeScript file that (a) owns exactly one UI
concern's logic and/or scoped state; (b) talks to the rest of the app only
through explicit typed interfaces (§4) — no `any` at module boundaries;
(c) knows nothing about Alpine: it contains no `x-*` directive knowledge, no
`data-testid` strings, no reference to `index.html`; (d) is instantiated by
the composition root (`ravnApp()` in `app.ts`) or imported as pure functions.
Phase 1 modules are pure-function files (like `moves.ts`). Phase 2 modules
add a stateful factory (`createXxx(deps)`), but the same file may host both —
a concern's pure core and its later stateful adapter share one module file so
the ownership map (§2) stays one row per concern.

## 2. Module ownership map

Every concern in `app.ts` (section line numbers verified against main on
2026-11-11). **Phase**: P1 = pure core extractable now (behavior-preserving
move, no state); P2 = feature-scoped state+handlers that move as a unit in a
later phase; root = deliberately stays in the composition root.

| Concern | `app.ts` location | Target module file | Phase |
|---|---:|---|---|
| Theme types, stored-reader, dark resolution, apply/persist | top :239–256; state :650–735 | `src/theme.ts` | P1 (pure core + LS helpers); thin root adapters keep binding names until P2 |
| Client-side sort: keys/dirs/options/reader (:257–310), sort state+handlers (:1891–1946), hoist-parents comparator logic (:1897–1909, applied inside `columns()`) | :257–310, :1891–1946, inline in `columns()` | `src/sort.ts` | P1 (comparator + LS round-trip pure); state fields stay at root until the board module (P2) |
 | Card density (reader :311–327; state/toggle :1948–1963) | :311–327, :1948–1963 | `modules/board.ts` | **P2 landed (batch B)** — toggle + LS round-trip in the module; the bound `cardDensity` field stays at root |
| Task-route deep-link helpers `taskRouteIdFromPath`/`taskRoutePath` (:328–349); mobile detail viewport check (`isMobileDetailViewport`, :467–483) | :328–349, :467–483 | `src/routes.ts` | P1 (already pure top-level exports — move + re-export) |
| Board query param parse/build (:350–466); `readStoredTaskScope`/`TaskScope` (:81–109) | :350–466, :81–109 | `src/routes.ts` (query params), `src/filters.ts` (task scope is a board filter) | P1 |
| Clipboard helper `copyTextToClipboard` (:484+) | :484+ | `src/util.ts` (append) | P1 (DOM glue, no state) |
| SSE event-detail formatting `formatEventDetail` (:110–219) | :110–219 | `src/realtime.ts` (append) | **P1 landed (`81e5871`, close-out F1, 2026-11-17)** — the pure diff formatter was appended verbatim beside the dispatch core in `src/realtime.ts`; the root keeps a local import (the shorthand template bind) plus a re-export, so both the index.html bindings and the legacy `app.formatEventDetail` import surface are byte-identical. Non-DOM coverage: `web/test/realtime.test.ts` |
| Actor name + `actor()` (:634–649) | :634–649 | **root** | stays: every mutating handler builds the `ActorInput` from it — shared infra in the same class as toasts; revisit only if a module needs it independently |
| Document title composition (`TITLE_SEPARATOR` :224; `updateDocumentTitle` :675–730) | :675–730 | **root** | stays: 5-line join over `projects`/`detail`; not worth an interface boundary |
| Toasts (interface :600–619; methods :715–779) | :600–619, :715–779 | **root** | stays: cross-cutting service every module emits into — extracting it creates a bus that all modules depend on. Revisit in P2 if two or more modules need richer toast behavior |
| Auth token + session modal + boot-401 continuation (:780–996) | :780–996 | `modules/auth.ts` | **P2 landed (batch A)** — behavior + typed access interface; the 10 bound fields remain root fields (see Phase 2 status note). Pure session client already in `src/identity.ts` |
| Focus session bookkeeping (:997–1016) | :997–1016 | `src/focus.ts` (existing — fold residual state into its factory) | P2 |
| Projects list, selection, counts, create-project dialog (:1017–1099, :1336–1380) | :1017–1099, :1336–1380 | `modules/projects.ts` | **P2 landed (batch A)** — list lifecycle (sequence guard + in-flight coalescing now module-owned internals), option/select labels and the create-project dialog moved behind the typed `ProjectsDeps`; `LS_PROJECT` moved here too. The bound fields remain root fields (see Phase 2 status note). `selectProject`'s selection cascade stayed at root until the board slice and now lands there (batch B): it calls both board modules through their root seams (`resetBlockedCache`, `invalidatePendingLoads`, `cancelFullTextSearch`) plus the SSE/URL wiring. The dropdown's menu machinery is in `modules/menus.ts` (batch A) |
| Projects dropdown — custom menu (:1100–1232) ("project menu" ~:1103 in the audit) | :1100–1232 | `modules/menus.ts` | **P2 landed (batch A)** — open/close, roving arrow/Home/End focus and the capture-phase outside-click listener live in the shared controller; per-menu state (`projectMenuOpen`) stays a root field, and `pickProject`'s close-then-select cascade landed with the board slice (batch B): close via the controller, then the root's selection cascade. Non-DOM coverage: `web/test/menus-module.test.ts` |
| Header settings menu (:1233–1335) ("header menu" ~:1240 in the audit) | :1233–1335 | `modules/menus.ts` (controller); its *contents* belong to their own owners (theme → `src/theme.ts`, auth entry → `modules/auth.ts`, auto-refresh → board/live) | **P2 landed (batch A)** — same shared controller; the "at most one header menu" mutual exclusion (opening the settings menu collapses the project dropdown) stays at root because both flags are root fields. Non-DOM coverage: `web/test/menus-module.test.ts` |
| OpenCode options list (:1381–1439) + drawer run panel (:3924–4027) | :1381–1439, :3924–4027 | `modules/opencode.ts` | **P2 landed (batch B)** — the options cache read surface (agents/models/variant derivation) and `fetchOpenCodeOptions` (id gate, no-server-URL gate with the open-modal unsaved-URL exception, per-project cache + force, silent catch) live in the module behind typed `OpenCodeDeps`; all three cache fields remain plain root state. The drawer run panel (`taskOpenCodeConfig` + its defaults) rode at root until the detail slice — **landed with the detail row (`04f1822`)**: `initTaskOpenCodeConfig` / `toggleOpenCodeConfig` / `taskOpenCodeDirty` / `startTaskInOpenCode` now live in `modules/detail.ts`; the form + baseline fields stay root via shims |
| Project settings modal (:1440–1468) + members panel T9 (:1469–1790) | :1440–1468, :1469–1790 | `modules/project-settings.ts` | **P2 landed (batch B)** — form lifecycle with the pristine baseline re-based on the authoritative fetch, the discard guard, the archive-confirm flow + save/restore, and the T9 members panel live in the module closure behind typed `ProjectSettingsDeps`; the roster pure core was already in `src/members.ts` (`normalizeRoster`, `canManageRoster`, error copy). The ten bound fields stay root fields; the baseline copy and the focus session are module-internal. Non-DOM coverage: `web/test/project-settings-module.test.ts` |
 | Board state: snapshot, blocked-state cache + derive/sync/reset (:1791–1890), `loadBoard` sequencing | :1791–1890 | `modules/board.ts` (cache + prefs, P2) / `modules/board-view.ts` (`loadBoard` lifecycle) | **P2 landed (batch B)** — scope-guarded blocked cache (board-snapshot sync is in-module, no standalone pure sliver), detail learning seam and reset; the sequence-guarded fetch lifecycle lives with the view pipeline (see status note for the core/view split rationale) |
 | **Board/columns derivation** `columns()` (:2941–3070): filter → sort → done-pagination pipeline; visible/hidden counts + filtered-empty banner (:2906–2921) ("board/columns" ~:2946 in the audit) | :2890–3070 (inside URL-sync section) | `src/filters.ts` + `src/sort.ts` — P1 pure pipeline over plain args; `modules/board-view.ts` owns the state it composes | **P2 landed (batch B)** — composition (filter predicates, sort+hoist, FTS id union, done-cap bypass) in the view module; the flat pure cores are untouched and still imported by it |
 | Archive management: single-task archive/restore w/ version guard + retry-once (:1964–2195); bulk "Archive all Done" (:2196–2256) | :1964–2256 (now `modules/archive.ts`) | `modules/archive.ts` (`createArchiveModule`, typed `ArchiveDeps`) | **P2 landed (batch D, `abc719d`)** — all seven archive behaviors (columns derivation, show-toggle AC3, resync, single-task set/unarchive AC1 with version-guard + retry-once, bulk "Archive all Done" AC2 with per-task error accounting, confirm open/cancel) live in the module closure; the sequence guard is module-internal (`archivedSeq`). The four bound fields (`showArchived`, `archivedBoardTasks`, `archiveAllDoneConfirmOpen`, `archiveAllDoneBusy`) stay flat root state; seven delegation shims at :1513–1544 keep every index.html binding and existing root-level test byte-identical (internal refresh calls route back through the root shim via a self-delegating `deps.refreshArchivedView` hook, so test stubs still intercept them). `selectProject` delegates to `resetForProjectSwitch()`. Non-DOM coverage: `web/test/archive-module.test.ts` (31 tests) |
 | Done-column pagination (`DEFAULT_DONE_LIMIT` :221; :2257–2271) | :2257–2271 | `modules/board-view.ts` (cap + bypass logic) / P1 slice inside the `columns()` pipeline | **P2 landed (batch B)** — the 20-card cut, its count pills and the full-text-search bypass live in the view module; the bound `doneLimit` field stays at root |
| Multi-select + batch bar (:2272–2406), robust per-task batch execution engine AC3 (:2407–2489), batch actions AC2/AC3 (:2489–2568) | :2272–2568 | `modules/batch.ts` — P1-pure: the per-task execute/retry-once/skip-already-applied engine (`runBatch(tasks, exec)` with an injected executor); P2: selection state + shift-range anchor | **P2 landed (`82569db`, final sweep 2026-11-17)** — the last planned extraction. All six bound fields (`selectedTaskIds`, `_selectionAnchorId` — poked directly by `app.test.ts`, so it cannot go module-internal, `batchBusy`, three menu flags, `batchCustomOwner` — x-model only) stay flat root state; selection methods + the per-task engine moved behind typed `BatchDeps`. Cross-concern hooks: columns/availableAssignees/actor/toast/loadBoard. Fifteen delegation shims at :1602–1660 — incl. `_closeBatchMenus`, which the final sweep initially classified module-internal (tsc caught the Escape cascade's `"close-batch-menus"` step, which must close the open dropdown WITHOUT touching the selection — a deliberately different behavior from `clearSelection`). `runBatch` + `assigneeTypeFor` stay internal (no template binding, no root test reference). Non-DOM coverage: `web/test/batch-module.test.ts` (16 tests) |
 | Filters state + predicate application (:2569–2746): priority/assignee/unblocked/stalled/needs-attention/due-window/search predicates | :2569–2746 (+ inline in `columns()`) | `src/filters.ts` — P1: every predicate as a pure fn `(task, ctx) => boolean` + composition helper; the `filter*` state lives behind typed accessors owned by both board modules | **P2 landed (batch B)** — `hasActiveFilters`, `clearFilters` and `availableAssignees` live in `modules/board.ts`; the local title/search predicate, server-side mapping (`listTasksParams`) and visible/hidden counts compose in `modules/board-view.ts`. The bound `filter*` fields stay at root |
 | Full-text (desc/notes) remote search (:2587–2746; constants :228/:232) | :2587–2746 | `src/filters.ts` — P1: result merge/dedupe against live board rows; debounce+in-flight state in `modules/board.ts` (debounce core already in `src/refresh.ts`) | **P2 landed (batch B)** — the 250ms debounce, sequence guard and match-id set are module-internal state; `SEARCH_DEBOUNCE_MS` / `FULLTEXT_SEARCH_LIMIT` moved to `modules/board.ts` and are re-exported from the root unchanged |
 | URL query sync handlers (`syncUrlState`, popstate/deep-link adoption) (:2747–3165) | :2747–3165 | parse/build pure core → `src/routes.ts` (P1); the handlers themselves → `modules/board-view.ts` (board/filter URL parts, P2); boot-time task-route adoption stays composition-root wiring (§5 step 4) | **P2 landed (batch B)** — `syncUrlState` (immediate + 150ms debounced, task-route guard), `applyQueryParams` (popstate full-restore vs partial initial restore) and `initFromUrl` live in the view module; land-target deviates from the originally planned single `board.ts` (see status note) |
| Realtime SSE: connect/backoff/replay cursor/disconnect (:3166–3418) + polling fallback (:3419–3462); `sseTelemetry` test-support counters (:585–598) | :585–598, :3166–3462 | `modules/sse.ts` (P2 state; pure dispatch already in `src/realtime.ts`, coalescing in `src/refresh.ts`; the thin adapter pattern at app.ts:3310–3360 is the model) | **P2 landed (batch B)** — stream lifecycle, backoff, replay cursor, disconnect toast + polling fallback live in the module closure behind typed `SseDeps` (state-in/out via lambdas; toast/dismiss/reload/refresh hooks). `POLL_MS`, `LEGACY_NAMED_SSE_EVENT_KINDS` (doc + const) and the `sseTelemetry` counters moved here and are re-exported from the root unchanged. The bound `sseStatus` / `polling` fields stay root fields; the EventSource handle, timers, backoff and cursor are module-internal. The root's `dismissToast` clears the disconnect-toast guard through the module seam (`clearSseDisconnectNotificationIf`). Test support: `backoffMs()` / `pollTimerId()` read-only accessors on the returned surface (same pattern as `sseTelemetry`) plus pure helpers `nextBackoffMs` / `shouldSendReplayCursor` / `buildSseUrl`. Non-DOM coverage: `web/test/sse-module.test.ts` |
| New-task form + create flow (:3463–3621) | :3463–3621 | `modules/new-task.ts` | **P2 landed (batch B)** — dialog lifecycle, dirty-draft guard and the whole create flow behind typed `NewTaskDeps`; every bound field (incl. `newTaskTarget`, which the modal header renders) stays plain root state; only the focus session is module-internal. Keyboard dispatch (`n` / Escape cascade) keeps calling the flat surface at root |
| Task detail drawer state/lifecycle (:3622–3646) + full-page `/tasks/<id>` view (:3647–3923) ("routes" ~:3650 / "detail+AC" in the audit) | :3622–3923 | `modules/detail.ts` (P2 state; `canApplyDetail` ownership guard already pure in `src/refresh.ts`; route helpers P1 in `src/routes.ts`) | **P2 landed (batch D)** — the promised LAST slice: open/close lifecycle, full-page history sync, opencode start panel + session lookup, copy-ID, refresh/retry/apply guards, the operational-bar popovers + `moveStatus`, and the notes scratchpad with its unsaved-notes focus sessions. All bound state stays flat root fields behind 22 delegation shims; non-DOM coverage: `web/test/detail-module.test.ts` (81 tests) |
| Copy-ID toolbar action (:4028–4181) | :4028–4181 | `modules/detail.ts` (drawer toolbar behavior; clipboard core P1 → `src/util.ts`) | **landed with the detail row (`04f1822`)** — `copyTaskId` + its confirmation timer live in the module behind `DetailDeps`; clipboard core already in `src/util.ts` since the artifacts slice |
| Quick metadata (priority & due popovers, :4182–4321) + assignee popover (:4322–4398) + title/description edit with dirty drafts (:4399–4584) + notes scratchpad (:4994–5097) | :4182–4584, :4994–5097 | `modules/task-edit.ts` (P2; draft serialize keys already in `src/drafts.ts`) — all "edit a field on the open task" behavior, one module | **PARTIAL (batch B)** — core edit session AND quick-metadata popovers + assignee update flows landed (the four-popover mutex writes the status/owner flags through typed setters; `toggleStatusMenu`/`toggleOwnerPopover` stay with the operational bar → detail); **completions: both landed** — the popover pair moved with the operational bar in the detail row (`04f1822`) and the notes scratchpad with the same slice (it was the last root rider of this row) |
| Acceptance criteria (:5098–5359) ("detail+AC" ~:5115 in the audit) | :5098–5359 | `modules/acs.ts` | **P2 landed (batch C)** — toggle/add/paste-add/move/drop reorder, the inline edit session and delete, plus the four display helpers over `src/ac-math.ts`. All nine state fields are template-bound → stay root; detail patches are whole-object reassignments through `setDetail`. Non-DOM coverage: `web/test/acs-module.test.ts` (34 tests) |
| Comments (:5360–5481) | :5360–5481 | `modules/comments.ts` | **P2 landed (batch C)** — draft reset-then-restore + debounced persistence, older-comment pagination and postComment. All five state fields template-bound → root; `detail.comments` / `commentForm.body` are property writes through the state-IN getter, whole-field writes via setters. Non-DOM coverage: `web/test/comments-module.test.ts` (21 tests) |
| Artifacts (:5482–5728) + copy-ref toolbar action | :5482–5728, copy-ref at its original spot | `modules/artifacts.ts` | **P2 landed (batch C)** — 17 methods behind typed `ArtifactsDeps` (13 state-in / 12 state-out incl. `setDetail` / 4 hooks: toast, actor, isWebHref, confirmDiscard): file-selection kind inference, upload/drop/paste flows, attach (file vs ref), preview modal, the `isStored*` media predicates, text-preview toggle + fetch lifecycle, delete with same-task guard + cache cleanup, copy-ref with confirmation timer. All bound state fields stay root; in-place writes (form.file/.kind, modal.open) via state-IN getters, whole-field writes via setters; detail artifacts patch via `setDetail` under the same-task guard. `copyTextToClipboard`/`copyViaExecCommand` moved to `src/util.ts` (no external importers — verified). Non-DOM coverage: `web/test/artifacts-module.test.ts` (32 tests) |
| Claims: display helpers + claim/release handlers (:5729–5825). **Exception:** the 1s `nowTick` ticker lives here but is consumed by BOTH claims display and the board stalled filter → `nowTick` stays **root** (shared clock); pure countdown/expiry logic already in `src/util.ts` | :5729–5825 | `modules/claims.ts` (P2) + **root** (`nowTick`) | **P2 landed (batch C)** — claim/release/heartbeat flows + the two display helpers behind typed `ClaimsDeps`; all three state fields stay root (`claimBusy` template-bound; `nowTick`/`_tickerId` shared clock, started in `_runBoot`); the `claimTask`/`releaseTask`/`heartbeatTask` alias surface stays at root. Non-DOM coverage: `web/test/claims-module.test.ts` (16 tests) |
| Global keyboard: bare-key dispatch `handleGlobalKeydown` + the Escape cascade `dismissTop` (:6129–6204; absent from the Phase 0 audit — the cascade's priority order is the part that breaks silently when a surface is inserted) | :6129–6204 | `src/keyboard.ts` (P1 decisions, LANDED) + **root** (the imperative close steps ride with their P2 surface owners: menus/detail/new-task) | **final-sweep (2026-11-17): closed — category (c).** The pure dispatch table (`globalKeyAction`/`escapeAction`) already landed in `src/keyboard.ts` in Phase 1; the residual root `dismissTop`/`handleGlobalKeydown` is imperative composition wiring whose close steps deliberately call each surface's OWN module through its root shim, so extracting them would only relocate one-line cascade steps |
| Relations (:5826–6208; `RelationView` interface :621–630) | :5826–6208 | `modules/relations.ts` — P1-pure: `RelationRow → RelationView` shaping | **P2 landed (batch D)** — combobox nav + filtered candidate list, target selection, the kind-mapped add/remove mutation flows (busy guard + toasts) and the three subtask progress counters behind typed `RelationsDeps`. All bound names stay flat plain root fields via delegation shims; `relationForm` is template-bound state-IN (in-place writes through the getter); the shared `taskTitle(id)` board-row lookup stays at root and is injected as a hook; the `relationForm` resets inside the detail cascade ride with their owners. `RelationView` moved into the module. Pinned quirks: unknown combobox search text passes verbatim to the API (no client-side validation); form kinds `parent`/`child` map to wire kinds `child`/`parent`. Non-DOM coverage: `web/test/relations-module.test.ts` (52 tests) |
 | Drag & drop (:4585–4696) + touch swipe-to-status + per-card move menu (:4697–4960) | :4585–4960 | `modules/drag.ts` (P2 gesture state; pure move core already in `src/moves.ts`: `canMove`, `beginMove/endMove`, `withTimeout` — **extended in Phase 1** with the drag/swipe *decision* helpers: drop legality copy, swipe constants, direction/target/activation/commit) | **P2 landed (batch D, `2704b9b`)** — all three card-repositioning behaviors moved behind typed `DragDeps`: the HTML5 drag/drop lifecycle (archived-view read-only guard, per-task busy lock, illegal-transition grey-out via `dragTargetLegal`, drop guards that never send an illegal move), the touch swipe-to-status gesture state machine (slop + dominance activation, 96px DISPLAYED-dx clamp, commit on raw dx, the one adjacent pair the domain rejects — done→doing left-swipe — refused with feedback), the ⋮ "Move to" menu (`toggleCardMenu`/`moveCardTo`), and the shared optimistic `moveTaskStatus` engine: per-task in-flight lock through the **shared** `busyTaskIds` Set (same object identity as the archive flow, mutated in place via the state-IN getter), timeout-guarded PATCH, 409 re-read + retry-once, rollback of the optimistic board/detail move. All bound fields stay flat root state behind 16 delegation shims; `MAX_SWIPE_PX` became module-local and `SwipeState`/`idleSwipeState()` live in the module (no types.ts change); internal flows (onDrop/onCardTouchEnd/moveCardTo) call the local closure — no self-delegating hook needed because no root test stubs `moveTaskStatus`, which keeps its root shim only for the detail.ts dep. Non-DOM coverage: `web/test/drag-module.test.ts` (44 tests) |
| Operational bar: drawer popovers + version-guarded `moveStatus` from the drawer (:4961–4993) | :4961–4993 | `modules/detail.ts` (popover state) delegating to the moves core | **landed with the detail row (`04f1822`)** — `toggleStatusMenu` / `toggleOwnerPopover` / `moveStatus` moved with the slice (the task-edit row's deferred riders); popover open-state fields stay root via shims |
| Template glue (:6209–6248) — binds module methods into the flat namespace | :6209–6248 | **root** (this is what a composition root IS; never extracted) | stays |
| `init()`/boot (:6249–6448): module instantiation, deep-link adoption, boot fetches, global listeners | :6249–6448 | **root** — if Phase 2 leaves the root still above the §6 cap, extract boot wiring into `modules/bootstrap.ts` as the designated escape hatch (team-lead decision with evidence) | **P2 landed (`796aa3d`, final sweep 2026-11-17)** — `_runBoot` + the double-init memo + `continueBoot` moved to `modules/bootstrap.ts`; see status note below |

**Phase 1 status (completed on main `ab1644d`, 2026-11-11).** Landed, in slice
order — every commit is behavior-parity-only with its own unit tests (post-
Phase 1 coverage table: `docs/TESTING.md` §2):

- `src/theme.ts` (b171a3d) — theme row.
- `src/sort.ts` (faecaad) — sort row, incl. the hoist-parents comparator and LS round-trip.
- `src/routes.ts` (ac5b621) — deep-link helpers + board query-param parse/build rows.
- `src/filters.ts` + `src/columns.ts` (82ff441) — filter predicate family, full-text merge and the column assembly / done-cap pipeline; the `filter*` state fields and their `$watch` wiring stay at the root until the P2 board module owns them, as planned.
- `src/moves.ts` extended + `src/ac-math.ts` (5b00a40) — drag/swipe decision helpers and AC display math (done counts, progress label, ring geometry).
- `src/keyboard.ts` (ab1644d) — the keyboard row above.

Remaining P1 slivers **not** landed this phase (they ride with their P2
modules or a follow-up pass): clipboard helper → `util.ts`,
`formatEventDetail` → `realtime.ts`, the `blockedIdsFromBoard` set derivation,
and the `RelationRow → RelationView` shaping.

**Phase 2 status (complete — every §2 row landed or classified permanent root).** Landed:

- `modules/auth.ts` — auth row, a **behavior-only extraction**: all eight
  handlers moved verbatim behind the typed `AuthDeps` access interface,
  instantiated lazily by the root's `_authModule()` so every accessor closes
  over Alpine's reactive proxy (a method call's `this`).

  **State-ownership deviation from §3.3's `{ state, methods }` example —
  deliberate:** the ten auth fields bound by `index.html` remain plain root
  fields with verbatim initializers; the module never owns them. Rationale:
  (a) constraint #2 requires every bound name to stay a top-level entry of
  `ravnApp()`'s object — nesting state would force ten new forwarding
  getter/setter pairs on the root for zero gain; (b) Alpine 3.x wraps the
  x-data object in Vue's reactive proxy, which observes mutations made
  THROUGH the proxy only — a nested state object captured raw from its own
  closures is unsafe to mutate. The typed accessor lambdas (root implements
  each as `this.x = v`) give the module §4's "no reference to the root"
  guarantee while keeping every binding name, initial value and template
  attribute byte-identical. Non-DOM coverage: `web/test/auth-module.test.ts`.

- `modules/projects.ts` — projects row, same behavior-only pattern (lazy
  `_projectsModule()`, typed `ProjectsDeps`): the list lifecycle
  (`loadProjects` + core), the option/select label derivations, and the
  create-project dialog. The sequence guard and in-flight coalescer are now
  module-internal state — they were never rendered, so moving them out of the
  flat namespace is safe. `LS_PROJECT` moved with its main consumer and is
  re-exported from the root unchanged. Deliberately left at root (for now):
  `selectProject`'s cross-cutting selection cascade (board/search/SSE/URL —
  lands with the board slice) and `onMyProjectsToggle` (shares `LS_MY_PROJECTS`
  with its reader + field initializer). Non-DOM coverage:
  `web/test/projects-module.test.ts`.

- `modules/menus.ts` — the shared custom-dropdown controller batch A
  finished: both header menus (project dropdown + settings menu) now run on
  one `createMenuController(deps, config)` factory — open/close idempotency,
  the capture-phase outside-click listener (module-owned state), roving
  arrow/Home/End focus and the "first/last/selected" initial-focus strategy.
  The bound `projectMenuOpen` / `headerMenuOpen` flags stay root fields (same
  Alpine state-ownership rationale as above), each menu's testid lookups ride
  on injected seam lambdas, and the "at most one header menu" mutual
   exclusion stays at root because it touches both flags. The legacy
   `crowbanApp` alias export (zero references) was removed in the same slice.
   Non-DOM coverage: `web/test/menus-module.test.ts`.

**Batch B (main `44b0228`, 2026-11-12)** — the board concern, split into TWO
stateful modules rather than one:

- `modules/board.ts` (474) — board CORE: the scope-guarded blocked-state
  cache (board-snapshot sync, detail learning seam, reset), subtask meta,
  sort/hoist/density prefs, and the filter surface (`hasActiveFilters`,
  `clearFilters`, `availableAssignees`) plus the debounced full-text search
  (250ms debounce + sequence guard + match-id set are module-internal; the
  `SEARCH_DEBOUNCE_MS` / `FULLTEXT_SEARCH_LIMIT` / `LS_CARD_DENSITY` constants
  and `CardDensity` type moved here, re-exported from the root unchanged).

- `modules/board-view.ts` (458) — board VIEW pipeline: stalled/attention
  helpers, URL query build/parse/sync (`syncUrlState` incl. the task-route
  guard and popstate full-restore), `listTasksParams` mapping, counts +
  `columns()` composition over the flat P1 pure cores (FTS id union, done-cap
  bypass) and the `loadBoard` lifecycle (sequence guard, mine-scope reshape,
  401/403 handling).

  **Why two files (deviation from §1's one-module-per-concern):** the board
  concern's state has two lifecycles — long-lived caches/prefs that survive
  every render (core) and render-driven derivation plus the fetch lifecycle
  (view) — and a single file carrying both was trending past the §6 line cap.
  Both are still "the board module" to the root, which builds them lazily via
  `_boardModule()` / `_boardViewModule()` and wires their cross-seams
  (`syncUrlState`, `isBlocked`, `fullTextMatchIds`, `syncBlocked`,
  `hasActiveFilters`) with setter/getter lambdas in the same style as batch A.
  Every bound field (snapshot, filters, sort, counts) remains a plain root
  field; `selectProject`/`pickProject`/`applyDetail` keep their cascades at
  root and now call both modules through those seams. Non-DOM coverage:
  `web/test/board-module.test.ts` + `web/test/board-view-module.test.ts` over
  the shared fake-deps harness (`web/test/board-harness.ts`); app.test.ts shed
  its 13 internal-poking BlockedCache/FullTextSearch tests for 2 root-wiring
  regression tests (applyDetail seam; pickProject retire/re-arm). `app.ts`
  shrank 6,083 → **5,807** (still over the §6 cap — the remaining batches are
  the plan's reduction path).

- `modules/sse.ts` (433) — realtime SSE + polling fallback: EventSource
  lifecycle with the single-stream guarantee, exponential reconnect backoff
  (2s→16s), the Last-Event-ID replay cursor, the one-time disconnect toast
  (30s arm, root-to-module guard clearing via `clearSseDisconnectNotificationIf`)
  and the ~15s polling fallback. Pure decision helpers extracted for non-DOM
  tests: `nextBackoffMs`, `shouldSendReplayCursor` (cursor project-match gate),
  `buildSseUrl`. The root keeps the bound `sseStatus` / `polling` fields, a
  `_sse` cache + lazy `_sseModule()` builder, and delegation shims for the
  public surface (`connectSse`, `disconnectSse`, `startPolling`,
  `pollingChanged`, `sseStatusWord`); boot wiring (beforeunload teardown,
  post-boot `startPolling`, `continueBoot` connect) is unchanged. The one
  root→module coupling outside the seams: `dismissToast` clears the
  disconnect-toast guard on a manual × of that toast. E2E specs that drove
  internals now route through `app._sseModule()`; app.test.ts shed its
  internal-poking disconnect-notification test (covered in
   `web/test/sse-module.test.ts`). `app.ts` shrank 5,807 → **5,554**.

- `modules/project-settings.ts` (436) — the project settings modal AND its
  in-dialog T9 members panel: the form lifecycle (seeded from the list row on
  open, re-based on the authoritative `getProject` fetch), baseline-relative
  dirty tracking + the confirm-first guarded close, the type-the-name
  archive-confirm flow with its reselection fallback (next project / new-project
  prompt when the list empties), `saveProjectSettings`'s baseline-relative
  empty-string-or-undefined clearing semantics for the opencode fields,
  `restoreProject`, and the members panel (roster load that short-circuits in
  zero-config mode, manage decision, add / role-change / remove with their
  never-throw refetch loops). All ten bound names stay plain root fields; the
  pristine baseline copy and the dialog focus session are INTERNAL to the
  module closure (never rendered — safe to leave the flat namespace). DOM focus
  steps now go through the `focusByTestid` hook so the guard + query stay on the
  root. The lazy `_projectSettingsModule()` builder wires state-in getters,
  state-out setters and the 11 orchestration hooks (toast/actor/dialogs/
  loadProjects/loadBoard/SSE/fetchOpenCodeOptions); sixteen delegation shims
  keep the public surface byte-identical for index.html. app.test.ts's
  baseline-poking discard-guard test moved to
  `web/test/project-settings-module.test.ts` (22 tests, stub deps + patched
  api), and its agent/variant save test now re-bases by re-opening against a
   stubbed `getProject` instead of poking the internal baseline. `app.ts` shrank
   5,554 → **5,353**.

- `modules/opencode.ts` (113) — the OpenCode options cache + fetch: the
  `availableOpenCodeAgents` / `availableOpenCodeModels` read surface and the
  variant derivation (exact ref or model_id match, resolved_model fallback,
  deduplicated union across all models otherwise — exported as the pure helper
  `variantsForModels`) plus `fetchOpenCodeOptions` (id gate, no-server-URL gate
  where an unsaved URL in the open settings modal still counts, per-project
  cache + force, silent error catch). Unlike its batch B siblings this module
  owns NO closure-internal state — all three cache fields stay plain root
  state; the lazy `_opencodeModule()` builder wires six state-in getters and
  three state-out setters, no hooks. Four delegation shims keep the bound names
  byte-identical; the project-settings module's `fetchOpenCodeOptions` hook now
  repoints at this module instead of the root shim. The drawer run panel
  (`taskOpenCodeConfig` + defaults) stays at root — it rides with the detail
  slice. Non-DOM coverage: `web/test/opencode-module.test.ts` (20 tests, stub
  state + patched api); app.test.ts's two OpenCode surface tests are unchanged.
  `app.ts` shrank 5,353 → **5,341** — a small net because nothing moved into a
  closure and the cache fields stayed at root.

- `modules/new-task.ts` (224) — the new-task dialog: lifecycle
  (`openNewTask(status)` / `openNewSubtask(parent)` / single close path
  `closeNewTask()`), the draft-dirty derivation + confirm-first guarded close,
  and the whole create flow — payload assembly, the version-guarded non-todo
  follow-up move (a 409 conflict is advisory; any other failure falls to the
  outer catch), the optional subtask `child` relation link with its failure
  toast, the `possible_duplicates` advisory and the post-POST refresh fan-out.
  Typed `NewTaskDeps`: 6 state-in getters, 7 state-out setters, 8 hooks. Every
  template-bound name stays a plain root field — including `newTaskTarget`,
  which the modal header renders via `statusLabel()` and which therefore could
  NOT be module-internal (learned the hard way: an E2E run caught the missing
  binding before commit); only the dialog focus session is closure-internal.
  Eight delegation shims keep the surface byte-identical; the global keyboard
  dispatch (bare-key open + the Escape cascade) keeps calling those shims at
  root. Non-DOM coverage: `web/test/new-task-module.test.ts` (18 tests, stub
  state + patched api); app.test.ts's CreateTask guard/subtask tests are
  unchanged (they only drive the flat surface and poke the still-root
  `newTaskParentId`). `app.ts` shrank 5,341 → **5,273**.

- `modules/task-edit.ts` (238) — **partial landing of the task-edit row**: the
  core drawer edit session moved verbatim — startEditing (draft seed + pristine
  snapshot + saved-draft restore), cancelEditing, the discard guard pair
  (editDraftDirty / discardEditDraftIfConfirmed), the description draft
  persistence pair and saveTaskEdit with its due/assignee set-or-clear payload
  assembly and version-conflict retry (applyDetail hook). All five fields —
  incl. the `editDraftOriginal` snapshot, never rendered but poked by
  `drafts.test.ts`, so it stays root per the bound-name precedent — remain
  plain root state; the module owns NO closure-internal state (no dialog focus
  session to own). Seven delegation shims keep the surface byte-identical;
  index.html untouched. `descriptionDraftKey` import dropped from app.ts
  (module-only now). Non-DOM coverage: `web/test/task-edit-module.test.ts`.
  `app.ts` shrank 5,273 → **5,176** (−97).

  **Continued in `80b2feb`:** the row's quick-metadata popovers
  (togglePriorityPopover/toggleDuePopover + updatePriority/saveDueDate/
  clearDueDate/updateDueDate) and assignee update flows (saveAssignee/
  clearAssignee/updateAssignee) moved into the same module — 9 more shims,
  suite now at 55 tests (+25; documents the retry's explicit
  `clear_assignee: false` parity quirk). All eight state fields are
  template-bound so they stay root; TaskEditDeps grows to 13 state-in /
  15 state-out / 6 hooks. Only the notes scratchpad remains at root in this
  row (it rides with the detail cascade — `toggleStatusMenu`/`toggleOwnerPopover`
  likewise stay for modules/detail.ts). `app.ts` shrank 5,176 → **5,032**
  (−144; cumulative −241 vs the ≈−298 full-row price — the remainder is the
  notes scratchpad region).

  **`acs` row landed in `60ee932`:** the whole acceptance-criteria section
  moved to `modules/acs.ts` (Phase 2 batch C) — toggleAc (server-row merge +
  failed-toggle checkbox revert), addAc / handleAcPaste multi-line fan-out,
  moveAc / dropAc reorders, the inline edit session, delete with
  editing-session cleanup, and the four display helpers over `src/ac-math.ts`.
  All nine state fields are template-bound → stay root; AcsDeps = 10 state-in
  / 10 state-out / 2 hooks (detail patches via `setDetail` as whole-object
  reassignments). 13 shims; ac-math alias + parseChecklistText imports dropped
  from app.ts. Gates: unit **579/579** (+34), build+tsc clean, E2E 189/189
  (47.8s), index.html identical. `app.ts` shrank 5,032 → **4,901** (−131;
  first sub-5,000 crossing of the burn-down).

  **`comments` row landed in `4efc7ad`:** the comments section moved to
  `modules/comments.ts` (Phase 2 batch C) — draft reset-then-restore +
  debounced persistence, older-comment pagination math/load and postComment
  with its draft-key removal. All five state fields are template-bound → stay
  root; CommentsDeps = 6 state-in / 5 state-out / 2 hooks. `detail.comments`
  reassignment (mergeComments) and `commentForm.body` clear happen as property
  writes through the state-IN getter — only whole-field writes use setters.
  8 shims; commentDraftKey/serialize/deserializeCommentDraft imports dropped
  from app.ts (notes still own notesDraftKey). Gates: unit **600/600** (+21),
  build+tsc clean, E2E 189/189 (46.8s), index.html identical. `app.ts` shrank
  4,901 → **4,856** (−45). Test suite documents two parity quirks:
  `olderCommentsRemaining` is unclamped without a detail, and the postComment
  total double-ratchets (merge + explicit +1).

  **`artifacts` row landed in `2e7e931`:** the artifact section (17 methods)
  moved to `modules/artifacts.ts` (Phase 2 batch C) — file-selection kind
  inference, upload/drop/paste flows, attach (file vs ref), preview modal, the
  `isStored*` media predicates, text-preview toggle + fetch lifecycle, delete
  with same-task guard + cache cleanup, and copy-ref. All bound state fields
  stay root; in-place writes via state-IN getters, whole-field writes and the
  detail-artifacts patch via setters (`setDetail`). `copyTextToClipboard` /
  `copyViaExecCommand` moved from app.ts into `src/util.ts` (no external
  importers — verified). Gates: unit **632/632** (+32), build+tsc clean, E2E
  189/189 (47.9s), index.html identical. `app.ts` shrank 4,856 → **4,679**
  (−177).

  **`claims` row landed in `a5d41d6`:** the claim/release/heartbeat flows and
  both display helpers moved to `modules/claims.ts` (Phase 2 batch C) behind
  typed `ClaimsDeps`. All three state fields stay root: `claimBusy` is
  template-bound, and `nowTick`/`_tickerId` are the shared 1s ticker ALSO
  consumed by the board stalled filter (started in `_runBoot`) — the docs row's
  recorded exception. The `claimTask`/`releaseTask`/`heartbeatTask` alias
  surface stays at root pointing at the `*CurrentTask` shims (`heartbeatTask()`
  is deliberately unbound in index.html). Gates: unit **648/648** (+16),
  build+tsc clean, E2E 189/189 (47.4s), index.html identical. `app.ts` shrank
  4,679 → **4,649** (−30).

  (The three external dashboard commits between batches C and D grew
  `app.ts` back up, 4,649 → 4,982 — hence the batch D below numbers.)

  **`relations` row landed in `53a10fe`:** the relations section (nine
  methods) moved to `modules/relations.ts` (Phase 2 batch D) behind typed
  `RelationsDeps` — combobox navigation + the filtered candidate list, target
  selection, the kind-mapped add/remove mutation flows (busy guard + toasts,
  in-place form writes through the state-IN getter) and the three subtask
  progress counters. All bound names stay flat plain root fields via
  delegation shims; the shared `taskTitle(id)` board-row lookup stays at root
  and is injected as a hook; the `relationForm` resets inside the detail
  cascade ride with their owners; the `RelationView` interface moved into the
  module. Test suite pins two parity quirks: unknown combobox search text
   passes verbatim to the API (no client-side validation), and form kinds
   `parent`/`child` map to wire kinds `child`/`parent`. Gates: unit
   **724/724** (+52), build+tsc clean, E2E 204/204 (49.0s), index.html
   identical. `app.ts` shrank 4,982 → **4,772** (−210).

   **`detail` row landed in `04f1822`:** the task-detail lifecycle — the
   reorder's promised LAST slice — moved to `modules/detail.ts` behind typed
   `DetailDeps` (state-in/out lambdas + hooks for toasts, actor, board/SSE
   seams and refresh guards). Moved: `openTask` / `requestCloseDetail` /
   `closeDetail`, the full-page history sync in `openFullPage` /
   `openDeepLinkedTask`, the opencode start panel
   (`initTaskOpenCodeConfig` … `startTaskInOpenCode`) + `activeOpenCodeSession`,
   `copyTaskId`, `refreshDetail` / `retryDetailLoad` / `applyDetail`, the
   operational-bar popovers + version-guarded `moveStatus` (the task-edit row's
   deferred riders), and the notes scratchpad with its unsaved-notes focus
   sessions (`notesDraftKey` import follows into the module). The two-shape
   history parity is pinned: a PUSHED full page closes with `history.back()`;
   an ADOPTED deep link has its URL replaced by the board URL and never calls
   `back()`. All bound state stays flat root fields behind 22 delegation
   shims; `resetNotesDraft` / `clearNotesDraft` have no root twin (now purely
   module-internal). Test suite pins three quirks: `applyDetail`'s same-task
   comment merge carries the existing comments forward (the server payload
   would include them anyway) and `totalComments` only grows relative to the
   merged set; `activeOpenCodeSession` falls back to the full ref as id when a
   matching artifact has no `/session/` segment; a deferred OPEN confirm drops
   the stale draft and re-owns the scratchpad to the reopened task. Gates:
    unit **798/798** (+74), build+tsc clean, E2E 204/204 (48.0s), index.html
    identical. `app.ts` shrank 4,772 → **4,435** (−337).

   **`archive` row landed in `abc719d`:** the archived-view feature moved to
   `modules/archive.ts` behind typed `ArchiveDeps`. Moved: `archivedColumns`,
   `toggleShowArchived` (AC3), `refreshArchivedView`, `setTaskArchived` (AC1)
   with its version-guard + retry-once, the bulk "Archive all Done" confirm
   flow (`openArchiveAllDoneConfirm` / `cancelArchiveAllDoneConfirm` /
   `confirmArchiveAllDone`) with per-task error accounting (non-409 → failed;
   conflict → re-read via getTask → retry once → still-failing counts
   failed), and the project-switch reset. The sequence guard is now
   module-internal (`archivedSeq`, was root `_archivedSeq`). The four bound
   fields stay flat root state behind seven delegation shims (:1513–1544);
   internal refreshes route back through the root shim via a self-delegating
    `deps.refreshArchivedView` hook so existing root-level test stubs still
    intercept them (`selectProject` now calls
    `resetForProjectSwitch()`). Gates: unit **829/829** (+31), build+tsc clean,
    E2E 204/204 (48.9s), index.html identical. `app.ts` shrank 4,435 →
    **4,239** (−196).

    **`drag` row landed in `2704b9b`:** the board-card repositioning family moved to
    `modules/drag.ts` behind typed `DragDeps` — the HTML5 drag/drop lifecycle
    (archived-view read-only guard, per-task busy lock, illegal-transition
    grey-out via `dragTargetLegal`, drop guards that never send an illegal move),
    the touch swipe-to-status gesture state machine (slop + dominance activation,
    96px displayed-dx clamp, commit on raw dx, done→doing left-swipe refused with
    feedback — the only adjacent pair the domain rejects), the ⋮ "Move to" menu
    (`toggleCardMenu`/`moveCardTo`), and the shared optimistic `moveTaskStatus`
    engine: per-task in-flight lock through the **shared** busyTaskIds Set (same
    object identity as the archive flow, mutated in place via the state-IN getter),
    PATCH under `withTimeout(MOVE_TIMEOUT_MS)`, 409 re-read + retry-once, rollback
    of the optimistic board/detail move. All bound fields stay flat root state
    behind 16 delegation shims (the root `moveTaskStatus` shim survives for the
    detail.ts hook; internal flows call the local closure — no self-delegating hook
    since no root test stubs it); `MAX_SWIPE_PX` is module-local, `SwipeState`/
    `idleSwipeState()` live in the module (no types.ts change). The pure move core
    (`src/moves.ts`) is untouched; the root's import drops to `canMove` alone
     (template glue). Gates: unit **873/873** (+44), build+tsc clean, E2E 204/204
     (48.5s), index.html identical. `app.ts` shrank 4,239 → **4,020** (−219).

   **`bootstrap` row landed in `796aa3d` (final sweep, 2026-11-17):** the
   designated escape hatch was used — the boot wiring moved to
   `modules/bootstrap.ts` (288 lines) behind typed `BootstrapDeps`. Moved:
   `_runBoot` in full (ticker + beforeunload parity, theme/mq listeners, the
   mobile-breakpoint mq flag, popstate, `initFromUrl`, and all twelve `$watch`
   registrations), selection validation, deep-link adoption and
   `continueBoot`, plus `retryBoot`. The double-init memo (ticket
   01M3VJ5PQEAJ60B0QGPNZT8NKP) became module-closure state — the root field
   `_bootPromise` is GONE (no test pokes it); `_tickerId` / `sseReloadDebounce`
   are mirrored back onto the root via setters because `app.test.ts` asserts on
   both. Root keeps a lazy `_bootstrapModule()` builder + one-line
   `init()`/`continueBoot()`/`retryBoot()` shims; the `$watch` registration is a
   deps seam that no-ops under node:test, and the returned surface exposes a
   test-support `bootPromise()` accessor (same read-only pattern as sse.ts's
   `backoffMs`). Gates: unit **884/884** (+11), build+tsc clean, E2E 203/204 —
   the single failure being the pre-existing dashboard lease-expiry race (the
   spec-only fix lands in a follow-up commit; unrelated to this extraction),
   index.html byte-identical. `app.ts` shrank 4,020 → **3,886** (−134).

   **`batch` row landed in `82569db` (final sweep, 2026-11-17) — the last
   planned extraction.** The multi-select + batch bar moved to
   `modules/batch.ts` (366 lines) behind typed `BatchDeps`: seven state-in
   getters (the six bound fields incl. `_selectionAnchorId`, plus `board` — the
   same live object, mutated in place so optimistic moves stay Alpine-visible),
   six state-out setters and five hooks (`columns`, `availableAssignees`,
   `actor`, `toast`, `loadBoard`). Moved: the selection family (toggle with
   Set REPLACEMENT — Alpine's proxy never sees in-place mutations —, shift-range
   from an anchor with additive-only spans + cross-column degrade, select-all-VISIBLE over `columns()` output so the done-cap holds, clear), the three-menu
   mutual exclusion, `batchAssigneeOptions`, and the AC3 engine `runBatch` —
   per-task version-guarded PATCH, 409 → re-read ONE task via `getTask(id)` +
   retry-once, already-applied skip (fresh row shows the effect), optimistic
   board move + count deltas, keep-ONLY-the-failed-ids selection policy and the
   consolidated success/error toast over the settling silent
   `loadBoard(true)`. `runBatch`/`assigneeTypeFor` are module-internal (no
   binding, no root-test reference); `closeBatchMenus` is exposed as the root
   `_closeBatchMenus` because the Escape cascade's `"close-batch-menus"` step
   must close the open dropdown WITHOUT clearing the selection — a behavior
   distinct from `clearSelection` (the initial internal-only classification was
   overturned by tsc, which caught the call in `dismissTop`). Fifteen delegation
   shims keep every index.html binding and root-level test byte-identical;
   `UpdateTaskReq` dropped from app.ts's imports. Gates: unit **900/900** (+16),
   build+tsc clean, E2E 204/204 (48.2s — the full suite with the dashboard
   lease-expiry spec fix in the tree; that fix ships in its own commit),
   index.html byte-identical. `app.ts` shrank 3,886 → **3,708** (−178).

Suggested P2 ordering (dependency-driven): ~~board~~ → ~~sse~~ → ~~projects~~ →
~~auth~~ → `task-edit` (landed; only the notes scratchpad rides with the
detail cascade) → ~~acs~~ → ~~comments~~ → ~~artifacts~~ →
~~claims~~/~~relations~~ (drawer surfaces) → ~~detail~~ **last** —
REORDERED from its original second position: `openTask`/`closeDetail` are
cross-cutting cascades writing ~20 flat fields across the not-yet-modularized
sub-concerns above, so extracted last each cascade write converges to ONE hook
into an already-landed module (same pattern as `selectProject` before the
 board slice) → ~~archive~~ (landed, `abc719d`)/~~drag~~ (landed,
 `2704b9b`)/~~batch~~ (landed, `82569db`) (board actions) →
 ~~menus~~/~~project-settings~~/~~opencode~~/~~new-task~~ (remaining chrome).
 Final sweep (2026-11-17) closes every other row: `bootstrap` landed
 (`796aa3d`), keyboard and template glue classified as permanent root, and the
 batch bar landed last (`82569db`) — every §2 region is now either a module or
 classified; no planned Phase 2 extraction remains.

## 3. The driving constraint (why extraction looks the way it does)

1. **The UI surface stays declarative Alpine template in `index.html`, and it
   STAYS there.** No migration to components/framework. Every one of the 640
   valued `x-*` attributes (re-measured 2026-11-29 via
   `scripts/measure-frontend.mjs`; their expressions carry 796 scope
   references, all resolved against the root — lint rule C) resolves against
   ONE flat namespace: the object returned by `ravnApp()` at
   `x-data="app()"`. Nested Alpine subcomponents are
   explicitly REJECTED — they would sever those bindings, the 318 `data-testid`
   anchors (308 distinct values) that the E2E suite locates with, and
   `web/test/app.test.ts`, which drives a real bare-object component.
2. **Extraction keeps ONE flat Alpine root namespace.** Moving code out of
   `app.ts` changes *where logic lives*, never *what name the template binds*.
   Every bound name remains a top-level entry of `ravnApp()`'s returned object
   (a plain field, or an explicit getter/setter pair delegating to a module —
   no hidden spreads into the reactive proxy). No `data-testid` attribute and
   no wire contract in `types.ts` may ever change as a side effect.
3. **Modules are plain TS.** Pure cores = stateless functions/factories.
   Feature modules = `createXxx(deps)` factories returning `{ state, methods }`
   that the root instantiates in `init()` and delegates to through thin
   adapters — exactly the "pure core + thin adapter" pattern already running
   at `app.ts:3310–3312` (`handleSseEvent` → `dispatchRealtimeEvent`).

## 4. Typed contract conventions for modules

`alpinejs.d.ts` gives us nothing (its `AlpineApi.data` takes
`definition: unknown`), so the interfaces below are our own and are the ONLY
type safety at module boundaries. Rules:

1. **One factory per file.** P2 files export exactly one `createXxx(deps)`
   plus its interface(s). P1 files export named pure functions/constants.
   Module-level mutable singletons are forbidden except test-support counters
   (precedent: `sseTelemetry`).
2. **State-in = typed accessor functions, never the root object.** The module
   receives getters that read live state (`selectedProjectId: () => string`),
   closing over `this` at the adapter — the hook pattern from
   `app.ts:3315–3349`. Never pass a reference to the component; never type a
   dependency as `any` or an index signature.
3. **Methods-out = an explicit hooks interface.** Everything the module needs
   to call back (reload scheduling, detail refresh, toasts) is a named method
   on the deps interface. A module that wants something its interface doesn't
   have must grow the interface — not reach into the root.
4. **Allowed imports:** P1 cores: `./types`, `./util` + other flat cores
   (never `app.ts`). P2 modules additionally: `./api` and DOM access only
   through narrow injected seams where testability demands it (precedent:
   `focus.ts` exports its selector; `refresh.ts` injects `TimerApi`).
5. **Timers are cancellable.** Any module owning a timer exposes
   `cancel()`/`destroy()`, is idempotent, and must clear on teardown — the
   boot-idempotency test in `web/test/app.test.ts` asserts zero leaked
   intervals and exactly one SSE stream; new modules keep it green.
6. **Re-export compatibility shim.** Whenever a symbol previously exported by
   `app.ts` moves to a module, `app.ts` re-exports it (`export { x } from
   "./module"`). `web/test/app.test.ts` imports ~18 names directly from
   `../src/app.ts` (see its import list) and that import surface must not
   break — bare-object fakes depend on the `ravnApp()` factory shape staying
   intact.

Concrete examples, in the style of `realtime.ts`/`refresh.ts`:

```ts
// web/src/filters.ts  (P1 pure core — no DOM, no fetch, timer-free)
import type { Status, TaskSummary } from "./types";

/** State-in snapshot the column pipeline needs. Plain data in: the module
 *  must not import app state or take component references. */
export interface BoardFilterState {
  priority: string;            // raw select value; "" = off
  assignee: string;            // "unassigned" | exact name (lc) | ""
  unblockedOnly: boolean;
  stalled: boolean;
  needsAttention: boolean;
  search: string;              // local title/id substring, already lowercased
  nowTick: number;             // ms epoch — the shared root ticker value
  isBlocked: (id: string) => boolean; // state-in accessor (root-owned cache)
}

export interface ColumnView {
  status: Status;
  tasks: TaskSummary[];        // filtered + sorted, done-cap applied
  totalCount: number;          // pre-filter count for the header pill
}

/** Pure pipeline over PLAIN args: filter → sort → done pagination. The root's
 *  `columns()` becomes a one-line delegation to this. */
export function visibleColumns(
  rows: Record<Status, TaskSummary[]>,
  state: BoardFilterState,
  opts: { hoistParents: boolean; sortKey: SortKey; sortDir: SortDir; doneLimit: number },
): ColumnView[] { /* …moved logic, verbatim… */ }
```

```ts
// web/src/modules/sse.ts  (P2 feature module — state + handlers)
import type { SseConnectionStatus } from "../types";

/** State-in / methods-out contract. The composition root passes lambdas that
 *  close over `this` (same shape as the hooks at app.ts:3315–3349). */
export interface SseDeps {
  // state-in — live accessors, not copies:
  selectedProjectId(): string;
  isDetailOpenFor(taskId: string): boolean;
  // methods-out — everything the module may call back into the root:
  scheduleReload(): void;                       // coalesced silent reload
  refreshDetail(taskId?: string): Promise<boolean>;
  toast(msg: string, kind?: "error" | "info"): void;
}

export interface SseModule {
  state: { sseStatus: SseConnectionStatus; reconnecting: boolean };
  connect(projectId: string): void;             // exponential backoff 2s..16s inside
  disconnect(reason?: "switch" | "logout"): void;
  destroy(): void;                              // idempotent teardown, clears all timers
}

export function createSseModule(deps: SseDeps): SseModule { /* … */ }
```

Root delegation (what `app.ts` grows per module — this keeps the flat
namespace auditable and the bare-object fakes working):

```ts
// app.ts — thin adapter, names unchanged for index.html:
_sse: null as ReturnType<typeof createSseModule> | null,

// Bound names that live in a module are exposed as explicit getter/setter
// pairs (Alpine's reactive proxy tracks accessors; tests can still do
// `app.sseStatus = "closed"` and hit the setter):
get sseStatus() { return this._sse?.state.sseStatus ?? "closed"; },
set sseStatus(v: SseConnectionStatus) { if (this._sse) this._sse.state.sseStatus = v; },

connectSse(): void {
  const m = createSseModule({
    selectedProjectId: () => this.selectedProjectId,
    isDetailOpenFor: (id) => Boolean(this.detailOpen && this.detail?.id === id),
    scheduleReload: () => this.sseReloadDebounce?.schedule(),
    refreshDetail: (id) => this.refreshDetail(true, id),
    toast: (msg, kind) => this.toast(msg, kind),
  });
  this._sse = m;
  m.connect(this.selectedProjectId);
},
```

## 5. Extraction checklist (do it exactly like this, every time)

Two developers extracting the same concern in isolation must land on the same
result. Steps for moving concern **X**:

1. **Inventory before touching.** Read X's section(s) in `app.ts` and list:
   every state field it owns, every method (bound or not), every top-level
   export it defines, every cross-concern call it makes (`this.otherThing()`).
   Grep `web/test/app.test.ts` for each exported symbol (its import list at
   the top names everything tests depend on) and grep `index.html` for each
   bound method name. Write the inventory in the PR description.
2. **Contract first, move second.** In the target file (`src/<x>.ts` for P1,
   `src/modules/<x>.ts` for P2), write the interfaces from §4 first — state-in
   accessors and methods-out hooks derived from the inventory. Only then
   cut-and-paste the logic. **Rename-only refactor rule:** extraction commits
   move code verbatim; if a line's behavior changes, that is a separate commit
   (and a separate review) so `git diff` of the move is provably behavior-
   preserving.
3. **Wire the thin adapter in `app.ts`.** Import from the module; replace the
   moved bodies with delegating methods whose names are byte-identical to the
   old ones (index.html binds by name). Instantiate stateful modules in
   `init()`/`connect` paths exactly once; teardown on every existing close
   path. Re-export any symbol that previously came from `app.ts` (§4 rule 6).
4. **Flat-namespace verification.** Diff the key list of `ravnApp()`'s
   returned object before vs after — a throwaway node script (native TS type
   stripping via `--experimental-strip-types --import ./test/register-ts.mjs`,
   fake window like `bootIdempotencyHarness`) that prints `Object.keys(ravnApp())`
   sorted; commit nothing from it. Every name must still be present and
   writable (field or setter-backed). `git diff -- index.html` must be EMPTY;
   if the template needed a change to make behavior work, the extraction is
   wrong — stop and fix the adapter instead.
5. **Tests: move assertions, don't duplicate them.** Create/extend
   `web/test/<x>.test.ts` (node:test on Node's native TS type stripping —
   `--experimental-strip-types --import ./test/register-ts.mjs`; module-prefixed
   titles per `docs/TESTING.md` §3) covering the extracted logic by calling the module
   directly. In `app.test.ts`, convert component-mediated tests of moved
   logic to call the new function; keep only true adapter/integration
   assertions on the root. Never weaken an existing assertion during a move.
6. **Run, in this order:**
   ```bash
   cd web && npm run test:unit      # ≤15s budget — includes the §6 guardrail
   cd web && npm run build          # tsc catches contract/type drift
    cd web && npm run test:e2e       # ~52s for 220 tests (re-measured 2026-11-29);
                                     # run on EVERY extraction (the data-testid
                                     # locators are the contract proof)
   ```
7. **Coverage & baselines.** `npm run test:unit:coverage`: the new file must
    be ≥90% lines at birth for P1 pure cores (precedent: `board-scope.ts`
    100%, `moves.ts` 100% post-Phase 1) and ≥80% for P2 modules; total web line coverage
     may not drop. (Historical note: under the former jiti loader, type-heavy
     files could print a line % below 90 even though raw V8 hit data showed full
     execution — `columns.ts`/`keyboard.ts` were the Phase 1 instances. Since P5 F6's
     switch to Node's native type stripping (2026-11-17) the printed numbers are
     the exact on-disk line truth, so a discrepancy now signals a real coverage
     gap or a new mapping bug to investigate — not an accepted artifact; see
     `docs/TESTING.md` §2 "Coverage mechanism".)
    Re-measure the per-file table in `docs/TESTING.md` §2 when a
   phase lands and update it with the date. If `app.ts` crosses below the §6
   cap, remove its allowlist entry in the same commit that made it happen.
8. **Commit shape.** One concern = one PR: `[move] <concern> → <target>` (the
   move + adapter + re-exports), plus optionally a follow-up `[test]` commit
   for new direct tests of the pure core. The guardrail allowlist entry, if it
   changed, lands in the same commit as the line-count change that justified
   it.

## 6. File-size guardrail (design; implementation: `web/test/file-size.test.ts`)

**Mechanism.** A dependency-free `node:test` unit test — NOT a linter rule —
asserts that no TypeScript source **anywhere in the recursive `web/src/**`
tree (flat roots, `modules/`, `ui/`, at any depth)** exceeds **800 lines**.
Chosen over adding a lint tool because the repo's web stack is deliberately
dependency-light (`docs/TESTING.md` §3) and `npm run test:unit`
(`node --experimental-strip-types --import ./test/register-ts.mjs --test
test/*.test.ts`, preceded by the `lint:frontend` step) already runs every file
matching `web/test/*.test.ts`, so the guardrail lands in **both** local runs
and both CI workflows (GitHub + Forgejo invoke the same npm script — see
`docs/TESTING.md` §1) with zero workflow edits.

**Scope.** `web/src/**/*.ts` only, walked **recursively at any depth** — a new
subdirectory under `web/src/` is in scope from day one (this is what keeps the
cap honest as modules grow). `index.html` (template — exempt by design, it is
not a monolith risk in the same sense), `style.css`, `web/e2e/` and
`web/test/` are out of scope. Line count = newline-separated segments with a
trailing final newline not counted as an extra blank line (matches `wc -l`).

**Cap: 800 lines.** Rationale: the largest *healthy* file today is `api.ts`
at 625 (re-measured 2026-11-29); 800 leaves ~28% headroom above it and far
more above every other existing non-monolith file, so no legitimate module hits
it while a concern that does should be split along surface lines (§2 shows the
splits are already known) rather than the cap being raised. **The cap is never
raised.**

**Allowlist (the shrinking part).** An explicit in-test set of relative paths
allowed to exceed the cap. Today it contains exactly one entry:

```
app.ts  — 3,610 lines (main `0ad910b`, measured 2026-11-29)
```

Rules that keep the allowlist honest and monotonically shrinking:

- An entry is removed the moment its file drops to ≤800 lines. The test also
  **fails on stale entries**: an allowlisted file that now measures ≤800 is a
  violation — so the list can only shrink, never rot.
- Files are never added silently. Adding an entry requires (a) justification
  in the commit message and (b) it must name the extraction path that will
  remove it. The expectation is that the allowlist becomes **empty** as the
  Phase 2 extractions complete (§2's module split makes every concern <800 by
  construction).
- If, after all planned extractions land, the composition root residue
  (boot/init + template glue + adapters) legitimately still exceeds 800 lines,
  that is a **signal to split further** — the designated escape hatch is
  extracting boot wiring into `src/modules/bootstrap.ts` (§2) — or, failing
  that evidence-backed decision made by the team lead. Not a quiet cap bump.

**Failure output.** On violation the test prints every offending file with its
measured line count vs the cap, plus each allowlisted-but-now-under-cap file
with an instruction to delete its entry — so the fix is always one-line-able.

 ## 7. Component layer & class-token convention (Phase 3)

Sections 1–6 cover *logic* extraction (pure cores + `createXxx` modules). Phase 3
adds a third, orthogonal axis: **visual**. The reusable unit is an Alpine
component's *payload* — typed pure helpers under `web/src/ui/` that take props
in and return class strings. No DOM nodes, no state, no `x-*` anywhere in the
layer; because a primitive holds nothing, the flat-root invariant (§3) holds by
construction. The template still binds one flat namespace — only *where a class
value is defined* moves.

**Files.**

| File | Exports | Consumed at |
|---|---|---|
| `tokens.ts` | single-sourced values: `BUTTON_CLASS`, `FOCUS_RING_CLASS`, status tints (`STATUS_DOT_CLASS` / `_BAR_` / `_PILL_` / `_BADGE_CLASS` per status), card chrome (`CARD_DRAGGING/SELECTED/BUSY/GRAB_CLASS`, `CARD_BORDER`, `CARD_BG`, `CARD_COMPACT_CLASS`, `CARD_ACCENT_DONE_CLASS`), chart SVG paints (`CHART_*`, `CUMULATIVE_*`, `THROUGHPUT_BAR_FILL`), AC-ring strokes | modules import directly: `board-view.ts` (dot + count pill), `dashboard.ts` (bar + badge), `dashboard-charts.ts` (strokes/fills), `ac-math.ts` (ring) |
| `button.ts` | `btnClass(variant)` over `BUTTON_CLASS` | root glue → new-project create/cancel, sign-out buttons |
| `menu.ts` | `MENU_PANEL_CLASS`, `menuItemClass({emphasized?, mutedDisabled?})` | root glue → project dropdown panel + option/restore/new-item rows |
| `empty.ts` | `EMPTY_STATE.{rowHint,text}` (+ raw class constants) | root glue → column "No tasks" hint, projects empty-state `<p>` |
| `card.ts` | `boardCardClasses(state)` composing selection/drag/claimed/blocked/busy/done-accent with shipped precedence; `CARD_DENSITY_PARTS` + `cardDensityClass(part)` for the three density-dependent sub-part paddings | root glue → board-card article `:class`, claim-capsule / subtask-progress / meta-row parts |
| `toast.ts` | `Toast` item type (moved from the `app.ts` root, re-exported), `TOAST_BASE_CLASS`, `toastClassList(t)` (kind tint + border override), `toastErrorPrefix(t)` | root glue → toast row `:class` + bold prefix; stack stays root-owned |
| `dialog.ts` | `createDialogController(deps)` — wraps the `focus.ts` focus session with `open` / `close` / `isOpen` plus onOpen/onClose events; idempotent close; no DOM, no close semantics | **not yet consumed** (below) |

Template call sites reach the primitives through **flat-root glue entries**
(fields of `ravnApp()`: `btnClass`, `menuPanelClass`, `menuItemClass`,
`EMPTY_STATE`, `toastBaseClass`, `toastClassList`, `toastErrorPrefix`,
`boardCardClass(task, status)`, `cardDensityClass(part)`). That is the same
adapter pattern as every module surface — the template never imports.

**Rules.**

1. **Pure in / pure out.** Props → string(s). State is resolved on the flat
   root *before* the call: e.g. `boardCardClass` computes claimed (via
   `claimExpired`), dragging (`draggedTaskId`), selected, blocked and busy at
   the root and passes a plain `BoardCardState` in. A primitive that needs live
   state has been written wrong.
2. **Values lift verbatim from shipped markup; token cutover commits render
   byte-identically.** Verified per commit by unit tests + E2E, with pixel
   comparison against pre-change screenshots for the visual surfaces. Where two
   literals differ *on purpose*, they stay separate tokens — e.g. board count
   pill `todo: text-zinc-600` vs dashboard badge `todo: text-zinc-700`, and the
   status dot has no dark variants while the status bar does. Do not "fix" a
   divergence you don't understand; that is a visual change, out of scope for a
   cutover.
3. **Drift is test-locked.** Each primitive has unit tests (`test/ui-*.test.ts`);
   `test/ui-tokens.test.ts` additionally asserts the tokens are still real
   (referenced by `style.css`, no orphaned `.btn-*` variants) and locks their
   literal values. Where a token feeds `index.html` directly, a usage guard
   asserts the template actually references it (today: `EMPTY_STATE.*`).
4. **No HTML comments inside start tags.** An inter-attribute comment is parsed
   by system Chromium as garbage attributes (observed: `<!--="" toast="" …`
   landing on the element). Template comments go between elements only.

**Why not Alpine components.** Nested subcomponents would introduce a second
template namespace, a second target for `app.test.ts`, and re-homing of the
`data-testid` anchors — to buy class-string reuse. The flat-root helper gets
the same reuse with none of that (§3, rules 1–2).

**Deferred: dialog.ts cutover.** `createDialogController` is shipped and
unit-tested but consumed nowhere yet. The root already centralizes the session
mechanics (`openDialog(id, initialSelector?, autoFocus)` / `closeDialog(session)`)
and every modal module re-implements the same one-line
`let session: DialogFocus | null` bookkeeping — so the *mechanism* is not
duplicated. Moving every dialog surface onto a controller object would change
where open/close event ownership lives; that is a behavior-bearing refactor
(draft-discard guards, Escape chaining) deserving its own ticket and E2E pass,
not part of a byte-identical visual cutover. The primitive exists so that
ticket is a mechanical swap when it lands.
