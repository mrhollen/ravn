# Testing Strategy & Best Practices

Audited 2026-10-30; re-measured post test-quality epic
(`01M6735WRK6XC46HQCSYGAEYVC`) on 2026-10-31, again after the multi-user
epic (T1–T9) on 2026-11-09, then twice on 2026-11-11: a web-unit baseline
refresh for frontend-modularization Phase 0, and again post Phase 1 completion
(main `ab1644d`); corrected once more on 2026-11-12 after the Phase 1 web table
failed an independent re-measurement. Re-measured in full on 2026-11-17 after
frontend-modularization Phases 2–5 (main `1901f53`), including the web-unit
runner's switch from jiti to Node's native TypeScript type stripping (§2,
"coverage mechanism"). Suite sizes (web unit + E2E) re-measured **2026-11-29**
via the reproducible script `scripts/measure-frontend.mjs` — re-run it before
quoting any size number here. This document is the source of
truth for how ravn is tested, the measured baselines, and the conventions new
tests must follow.
Improvements are tracked as tasks on the Ravn board (see
[Findings index](#findings-index-task-traceability)).

## 1. The three suites

| Suite | What it covers | Runner | Size (2026-10-31, post-epic) | Wall time (local, 12-core) | Coverage |
|---|---|---|---|---|---|
| Go unit + integration (`internal/`, `cmd/`) | domain rules, application use-cases, SQLite repos, HTTP handlers, MCP tools | `go test` (+ `-race` in CI) | 137 files, **50,546** LOC (re-measured post-multiuser epic, 2026-11-09; was 91 / 38,080 on 2026-10-31) | **~5.8s** total (no race); `-race` **24.0s**; slowest package `internal/interface/http` ~3.4s wall no-race (re-measured 2026-11-17, main `1901f53`) | **84.7%** statements total (re-measured 2026-11-17) |
| Web unit (`web/test/`) | pure logic of `web/src/*.ts` (theme, sort, routes, filters, columns, keyboard, ac-math, dates, markdown, drafts, API client, board state/scope, identity, members, moves, refresh, realtime + the Phase 2–5 module set: acs, archive, artifacts, auth, batch, board-view, bootstrap, claims, comments, dashboard, dashboard-charts, detail, drag, menus, new-task, opencode, project-settings, projects, projects-overview, relations, sse, task-edit, version-guard) + the file-size and lint-frontend guardrails (§3) | `node:test` on Node's native TS type stripping (`--experimental-strip-types` + `web/test/register-ts.mjs`; `npm run test:unit`; coverage: `npm run test:unit:coverage`) | **66** test files (64 per-module / per-flat-core + the two guardrails) + shared `test-helpers.ts`/`board-harness.ts`, **22,211** lines total for `web/test/*.ts`, **1021** tests (re-measured 2026-11-29 via `scripts/measure-frontend.mjs`; static declarations are 1,011 — the remaining 10 come from one loop-generated block in `relations-module.test.ts`) | **~9s** wall (suite duration 8.49s + the ~0.5s `lint:frontend` pre-step; re-measured 2026-11-29 — was ~31s pre-P5 F5, when a leaked 30s SSE disconnect timer floored the run) | **96.04%** lines / 91.20% branches / 76.71% functions (all-files total now also includes `web/scripts/lint-frontend.mjs`; native type stripping, re-measured 2026-11-28, Node v26.13.1) |
| Playwright E2E (`web/e2e/`) | full UI against a real `ravn-server` + prebuilt `web/dist` | `playwright test` (`npm run test:e2e`) | 47 spec files + shared `fixtures.ts`/`helpers.ts`/`global-setup.ts`/`flake-reporter.ts`/`seed.ts`, **15,876** lines total for `web/e2e/*.ts` (specs alone: 15,184), **220** tests (re-measured 2026-11-29 via `scripts/measure-frontend.mjs`; full run passed the same day) | **~52s** wall (220 passed, local default workers; re-run 2026-11-29); one shared `ravn-server` per worker (+ a few isolated spins); prereqs built once per run by the dedicated `e2e/global-setup.ts` globalSetup — mtime-staleness check, and the server binary is staged via temp copy + atomic rename so a worker can never start a mid-write binary (no ETXTBSY race) | not measured (E2E is the integration proof) |

All three run in CI on every push/PR (`.github/workflows/ci.yml`,
`.forgejo/workflows/ci.yml`): `go test -race ./... -coverprofile=c.out -cover`
(via the shared `scripts/ci/go-test.sh`), `npm run test:unit:coverage`, then the
E2E suite after the web build and server binary are produced. The two
instrumented runs print their coverage reports and feed a shared ratcheting gate
(`scripts/ci/coverage-gate.sh`, floors in §2) that fails the pipeline on breach.

Race-detector caveat: `go-test.sh` keeps `-race` unconditionally EXCEPT on
linux/arm64, where it first probes with a trivial `-race` program and falls back
to a plain instrumented run (with a loud warning) when TSan aborts at process
startup — some ARM kernels/VA layouts reject the shadow-memory layout with
`FATAL: ThreadSanitizer: unsupported VMA range`, in which case NO Go test can
run there at all. amd64 runners never skip `-race`.

### Run them

```bash
make test        # Go tests (CGO off, no race) — fast local loop
go test -race ./...   # what CI runs; needs cgo + gcc/clang
cd web && npm run test:unit
cd web && npm run build && cd ..   # E2E serves web/dist
cd web && npx playwright test      # or: make e2e (builds as needed)
```

## 2. Coverage baselines (re-measured post Phases 2–5 on 2026-11-17, main `1901f53`; latest pass: 2026-11-28 after the lint-frontend guardrail landed — see "Measured totals" below; previous passes: post-multiuser epic 2026-11-09, 2026-10-31, Phase 1 re-measurement 2026-11-11 corrected by independent re-measurement on 2026-11-12, main `e0cfe9f`)

### Go — per package, statements (`go test ./... -cover`)

| Package | Coverage | Notes |
|---|---|---|
| internal/infrastructure/clock, idgen | 100% | |
| internal/domain | 91.8% | state machine + invariants + visibility/authorization policy well covered |
| cmd/ravn-exec | 90.8% | flag/env parse + spawn covered via `parseCLIArgs` seam (C2, f430f84) |
| cmd/ravn-server | 90.9% | wiring/flags/shutdown + multiuser boot-validation matrix on the `run()` seam (`main_multiuser_test.go`, eca9c1f) |
| internal/infrastructure/pubsub | 91.1% | |
| internal/application | 86.3% | batch rollups covered (C1, e5bc919); multiuser identity/tokens/memberships use cases added in the epic |
| internal/infrastructure/apiclient | 85.2% | auth + membership client paths now covered |
| internal/interface/http | 82.4% | handlers + security middleware + tiered auth chain & scoping (T3–T9) |
| internal/mcp | 82.9% | tools/resources/prompts |
| cmd/ravn-mcp | 80.8% | per-agent credential forwarding + strict identity mode (T6) |
| internal/infrastructure/pwhash | 82.7% | new package (epic T3): Argon2id PHC-format hash emit/verify + parameter parsing |
| internal/infrastructure/sqlite | 83.9% | migration 0011 + adversarial identity/member tests lifted it from 77.5% (T1/T9) |

The previously-known **0%-covered production functions** (all confirmed in use,
not dead code) are all at ≥80% now — measured post-epic: `ListWithCounts` 92.6%,
`ProjectReport` (apiclient) 100.0% (+ handler 95.2%), `CountByTask` 100.0%,
`OpenBlockersByTasks` 90.0%, `SubtaskProgressByParents` 88.9%,
`MaxAtByTasks` 85.7%, `OpenTaskCounts` 84.6% (C1, e5bc919).

### Web unit — per file (`npm run test:unit:coverage`)

Re-measured **2026-11-18** on main after the Phase 5 F2 popstate-restore
extraction (47 test files, 959 tests) with
Node's built-in plain coverage reporter on Node v26.13.1 — zero extra deps, and
now under **native TypeScript type stripping** instead of jiti (§2 "coverage
mechanism" below explains why that switch changed every number). Every row is
a fresh measurement, descending by line %.

| File | Lines | Branches | Functions |
|---|---|---|---|
| src/ac-math.ts | 100.00% | 100.00% | 100.00% |
| src/board-scope.ts | 100.00% | 100.00% | 100.00% |
| src/columns.ts | 100.00% | 100.00% | 100.00% |
| src/drafts.ts | 100.00% | 100.00% | 100.00% |
| src/keyboard.ts | 100.00% | 100.00% | 100.00% |
| src/members.ts | 100.00% | 96.72% | 100.00% |
| src/refresh.ts | 100.00% | 100.00% | 100.00% |
| src/routes.ts | 100.00% | 100.00% | 100.00% |
| src/types.ts | 100.00% | 100.00% | 100.00% |
| src/modules/auth.ts | 100.00% | 95.74% | 100.00% |
| src/modules/batch.ts | 100.00% | 89.08% | 97.67% |
| src/modules/claims.ts | 100.00% | 96.67% | 100.00% |
| src/modules/comments.ts | 100.00% | 97.83% | 100.00% |
| src/modules/dashboard-charts.ts | 100.00% | 96.55% | 100.00% |
| src/modules/new-task.ts | 100.00% | 100.00% | 100.00% |
| src/modules/opencode.ts | 100.00% | 95.35% | 100.00% |
| src/modules/projects.ts | 100.00% | 97.22% | 100.00% |
| src/ui/\* (button, card, dialog, empty, menu, toast, tokens) | 100.00% | 100.00% | 100.00% |
| src/modules/detail.ts | 99.87% | 92.92% | 93.55% |
| src/modules/dashboard.ts | 99.74% | 86.86% | 100.00% |
| src/modules/relations.ts | 99.71% | 97.01% | 100.00% |
| src/modules/acs.ts | 99.67% | 96.04% | 100.00% |
| src/modules/archive.ts | 99.19% | 88.19% | 78.57% |
| src/modules/task-edit.ts | 98.77% | 89.78% | 94.44% |
| src/realtime.ts | 98.61% | 92.92% | 100.00% |
| src/moves.ts | 98.33% | 97.67% | 93.33% |
| src/api.ts | 98.01% | 96.72% | 89.83% |
| src/modules/drag.ts | 98.00% | 91.94% | 87.10% |
| src/filters.ts \* | 97.95% | 96.00% | 100.00% |
| src/modules/artifacts.ts | 97.92% | 84.68% | 95.00% |
| src/modules/board-view.ts | 97.84% | 85.71% | 88.89% |
| src/sort.ts | 97.65% | 97.14% | 100.00% |
| src/modules/project-settings.ts | 96.79% | 75.91% | 100.00% |
| src/modules/menus.ts \* | 96.35% | 88.89% | 100.00% |
| src/modules/bootstrap.ts | 96.18% | 93.62% | 52.94% |
| src/theme.ts | 95.83% | 93.33% | 100.00% |
| src/modules/board.ts | 95.78% | 79.46% | 91.43% |
| src/modules/sse.ts | 95.42% | 85.71% | 80.65% |
| src/identity.ts | 92.86% | 91.67% | 100.00% |
| src/focus.ts | 92.76% | 91.76% | 89.47% |
| src/app.ts | 90.05% | 91.07% | 60.81% |
| src/util.ts | 85.47% | 82.73% | 78.38% |
| src/md.ts \*\* | 69.28% | 86.96% | 100.00% |
| **All files (total)** | **95.96%** | **91.56%** | **75.90%** |

\* Residual ranges are small and explained: `filters.ts` 34–35 / 43–44 are the
defensive `catch` blocks of `readStoredTaskScope`/`readStoredMyProjects` —
unreachable because `safeStorage` swallows storage errors itself (the moved-in
board-scope readers, P5 F3). `menus.ts` 108–112 is the `open()` early return
for a panel with zero rendered items (no unit test fakes an empty item list;
real menus always render items) — measured ≥90%, so no follow-up required.

\*\* `md.ts` is a genuine, not artifact, gap: its uncovered ranges are the
`DOMParser`-based sanitize pipeline body (`sanitizeHtml`, `web/src/md.ts:90–134`)
and the `marked.parse` exception fallback (`:144–145`). The sanitizer cannot
execute under node:test without a DOM library (the unit suite is
dependency-light by design) — `renderMarkdown` degrades safely to escaped text
there, and the sanitized path runs only in a real browser, so it is E2E-covered
instead.

**Coverage mechanism (why every number changed on 2026-11-17).** The suite ran
on `node --import jiti/register` until Phase 5 F6: jiti's Babel transform
shortens type-heavy source, so V8's instrumented byte-offset ranges no longer
line up with the on-disk file and the plain reporter zeroed a tail window in
each such file (`columns.ts`, `filters.ts`, `keyboard.ts` read 71–93% line even
though V8-truth was 100%). Node's native type stripping
(`--experimental-strip-types`, since 22.6) erases types **length-preserving**,
so coverage maps to exact on-disk lines; the suite now runs on it through a
tiny resolver hook, `web/test/register-ts.mjs` (maps extensionless relative
imports to `.ts`; throws a clear error if `module.registerHooks` is missing,
i.e. Node < 22.15 — CI's pinned Node 22 satisfies both), and jiti was removed
as a devDependency. Side effects of honest mapping: type-only files like
`types.ts` report 100% (erased declarations are no longer counted as uncovered
runtime lines) and the old artifact rows now measure their true values. The
total rose 72.11% → 95.80% — not because 24 points of tests were added, but
because the measurement stopped lying downward; the new focused tests landed
in Phases 2–5 did add real coverage on top (e.g. `api.ts` 85.89% → 98.01%).

The `web/test/file-size.test.ts` guardrail test adds no covered production
code (it reads the file system only), so it is invisible to this table. The
`web/test/lint-frontend.test.ts` guardrail test IS visible: it imports
`web/scripts/lint-frontend.mjs` (the stdlib-only architecture lint, exercised
at 95.41% lines by those tests), so the all-files total counts
`web/scripts/` alongside `web/src/` since 2026-11-28. The `src/ui/*` row
groups the seven extracted UI primitives, all measured at 100/100/100.

The Phase 2–5 extractions landed covered by construction — every new module is
≥95% line except `sse.ts` (95.42%; its residual ranges are reconnection-timer
teardown and the `new EventSource()` construction-failure branch, which need
teardown orderings only reproducible with real socket objects). `app.ts` read 89.35% line (was 66.59% under jiti):
honest mapping plus a thinner file (6,154 → 3,626 lines across Phases 2–5) —
its low function % is the remaining composition-root surface E2E covers. The
Phase 5 F2 popstate-restore extraction (this table's re-measurement) lands
`modules/detail.ts` at 99.87% lines and `app.ts` at 90.05% — total 95.96%,
still above the ratcheted floor. The
ratcheting baseline is now: web unit total line coverage must stay ≥ **95%**
(ratcheted up from 65% on 2026-11-17 with this measurement; `WEB_FLOOR` in
`scripts/ci/coverage-gate.sh`) and the Go total must stay ≥ **80%** statements.
Both are enforced in CI by `scripts/ci/coverage-gate.sh` — see "How to ratchet
the floors" below.

Notes:

- `web/src/app.ts` is a **3,610-line** composition root (was a 6,448-line
  monolith at the Phase 0 audit; re-measured 2026-11-29 via
  `scripts/measure-frontend.mjs`) holding most UI state; its low *unit* coverage is partly structural — large DOM/init
  sections are only reachable through E2E. Extracting pure logic from app.ts
  (as was done for moves/refresh/realtime/drafts) is the lever that keeps
  raising unit coverage without adding brittle DOM tests; the full extraction
  plan (target layout, per-concern ownership map, contracts, checklist, and
  the §6 file-size guardrail design) lives in
  [`docs/FRONTEND_ARCHITECTURE.md`](./FRONTEND_ARCHITECTURE.md).
- `src/types.ts` is the wire-contract module: mostly `interface`/type
  declarations plus a handful of const tables (`STATUSES`, `COMMENT_KINDS`, …).
  Under native type stripping it measures **100%** — erased type declarations
   are no longer counted as uncovered runtime lines (under jiti they read as
  residue, which is why the old table showed 40.12%). Every runtime line
  executes; nothing to do here.

### Web unit — per-file size & test declarations (re-measured 2026-11-29)

Line counts and static test-declaration counts (`test(`/`it(` at statement
level) for each `web/test/*.test.ts`, as produced by
`scripts/measure-frontend.mjs` from the repo root — re-run it to refresh this
table:

| File | Lines | Tests (static) |
|---|---:|---:|
| detail-module.test.ts | 1,430 | 81 |
| task-edit-module.test.ts | 945 | 55 |
| root-wiring.test.ts | 902 | 19 |
| drag-module.test.ts | 787 | 44 |
| archive-module.test.ts | 694 | 31 |
| project-settings-module.test.ts | 656 | 22 |
| api.test.ts | 637 | 33 |
| relations-module.test.ts | 634 | 42 |
| dashboard-module.test.ts | 614 | 15 |
| artifacts-module.test.ts | 565 | 32 |
| acs-module.test.ts | 564 | 34 |
| auth-module.test.ts | 561 | 22 |
| dashboard-nav.test.ts | 511 | 4 |
| detail-features.test.ts | 505 | 6 |
| board-view-module.test.ts | 468 | 17 |
| board-state.test.ts | 460 | 15 |
| bootstrap-module.test.ts | 454 | 14 |
| projects-module.test.ts | 428 | 24 |
| batch-module.test.ts | 428 | 16 |
| multi-select.test.ts | 423 | 15 |
| sse-module.test.ts | 413 | 17 |
| archive-root.test.ts | 408 | 11 |
| comments-module.test.ts | 386 | 21 |
| board-module.test.ts | 379 | 18 |
| lint-frontend.test.ts | 370 | 16 |
| focus.test.ts | 350 | 17 |
| realtime.test.ts | 340 | 18 |
| new-task-module.test.ts | 331 | 18 |
| header-menus.test.ts | 329 | 11 |
| claims-module.test.ts | 327 | 16 |
| util.test.ts | 312 | 13 |
| opencode-module.test.ts | 300 | 20 |
| filters.test.ts | 296 | 20 |
| projects-overview-module.test.ts | 290 | 8 |
| routes.test.ts | 289 | 20 |
| menus-module.test.ts | 289 | 17 |
| task-drawer.test.ts | 283 | 16 |
| opencode-root.test.ts | 278 | 7 |
| version-guard.test.ts | 246 | 12 |
| sort.test.ts | 243 | 16 |
| discard-guards.test.ts | 227 | 7 |
| project-settings-root.test.ts | 227 | 6 |
| dashboard-charts.test.ts | 219 | 6 |
| file-size.test.ts | 190 | 4 |
| moves.test.ts | 186 | 17 |
| members.test.ts | 167 | 15 |
| refresh.test.ts | 166 | 8 |
| ui-tokens.test.ts | 150 | 8 |
| acs-root.test.ts | 150 | 4 |
| theme.test.ts | 129 | 7 |
| drafts.test.ts | 124 | 7 |
| url-sync.test.ts | 120 | 4 |
| ui-card.test.ts | 118 | 9 |
| columns.test.ts | 112 | 4 |
| identity.test.ts | 109 | 6 |
| keyboard.test.ts | 103 | 5 |
| ui-dialog.test.ts | 93 | 6 |
| ac-math.test.ts | 81 | 7 |
| toasts.test.ts | 68 | 2 |
| md.test.ts | 66 | 8 |
| theme-consistency.test.ts | 65 | 1 |
| board-scope.test.ts | 59 | 4 |
| ui-controls.test.ts | 53 | 6 |
| ui-toast.test.ts | 41 | 4 |
| claims-root.test.ts | 40 | 2 |
| card-density.test.ts | 23 | 1 |
| **Total** | **22,211** | **1,011** |

The runtime suite executes **1,021** tests: `relations-module.test.ts` holds
two table-driven loops, each a single `test(` declaration iterating a 6-case
case table (`exclusionCases()` for relation filtering, `wireMapCases()` for
wire mapping), so it yields 52 runtime tests from 42 static declarations. No
other file generates tests dynamically.

#### Extracting the total for CI gates

The plain reporter writes the table to **stdout** with a stable total line
(exactly as printed, including spacing):

    ℹ all files    |  96.04 |    91.20 |   76.71 |

Pipe-friendly one-liner (POSIX awk; prints `96.04` = total line %; the suite's
own pass/fail exit code is preserved by piping only after the command). The
match is on row *content*, not the prefix, because the prefix differs between
Node versions:

    npm run test:unit:coverage 2>/dev/null \
      | awk -F'|' '$1 ~ /all files/ { gsub(/[[:space:]]/, "", $2); print $2 }'

Caveat (measured on Node 26.12.1): `--test-reporter=json` is currently broken —
Node mis-parses the value and exits 7 with
`ERR_MODULE_NOT_FOUND: Cannot find package 'json'` (`tap`/`spec` work fine).
Parse the plain table instead; revisit if a future Node release fixes it.

Caveat (measured 2026-10-31, Node v22 vs v26): the CI runners pin **Node v22**
(`setup-node` in both `ci.yml` files), whose plain reporter prefixes report
rows with `#` instead of `ℹ` and — as measured pre-P5 (with jiti) — **includes
the test files themselves** (`web/test/*.test.ts`, `test-helpers.ts`) in the
table, so the CI total read higher than a modern local Node (v26 reports
`src/` only). After P5's switch to native type stripping (2026-11-17) the v22
reporter's file set should be re-verified on the first post-P5 CI run — if it
still includes `web/test/*`, the CI total reads ≥ the local one (the test files
are near-fully covered, so including them only raises the number); either way
the 95% floor clears with headroom. The gate matches the total row by content,
so it works on both Node majors and both prefixes. If you bump the runner's
Node major, re-check which file set is reported before ratcheting (see below).

### How to ratchet the floors

CI enforces two floors via `scripts/ci/coverage-gate.sh`, called from an
identical "Coverage gate (ratcheting floors)" step in **both**
`.github/workflows/ci.yml` and `.forgejo/workflows/ci.yml`. The script is the
single source of truth — the workflows only invoke it — so the two pipelines
cannot drift:

- `GO_FLOOR=80` — total Go statement coverage, parsed from
  `go tool cover -func=c.out | tail -1` (profile written by
  `go test -race ./... -coverprofile=c.out -cover`).
 - `WEB_FLOOR=95` — web unit total line coverage, parsed from the "all files"
   row of `npm run test:unit:coverage` (captured to `web-unit-coverage.log`;
   native type stripping since 2026-11-17 — ratcheted up from 65 with P5 F6's
   honest measurement).

Ratchet procedure (only once actual coverage has gone up *and stayed up*):

1. Raise real coverage first — land the new tests and let CI show the new
   totals for a few runs.
2. Bump the matching constant at the top of `scripts/ci/coverage-gate.sh` to
   the new measured total (or slightly under it, so unrelated work isn't
   blocked).
3. Update the baseline note in this section so doc and gate agree, and refresh
   the per-package / per-file tables above with a re-measurement.

Never lower a floor; never bump one without the matching coverage change — the
point is that unrelated work never has to touch coverage, but covered ground is
never re-lost. To verify the gate itself locally without touching real
coverage, override the env floors (e.g. `GO_FLOOR=99 WEB_FLOOR=99 scripts/ci/
coverage-gate.sh c.out web-unit-coverage.log` must FAIL; defaults must PASS).

Measured totals as of 2026-11-17 (post Phases 2–5, main `1901f53`): Go
**84.7%** statements (`go tool cover -func` total line); web unit total lines
**95.80%** on Node v26.13.1 under native type stripping (`npm run
test:unit:coverage` all-files row). Re-measured 2026-11-28 after the
lint-frontend guardrail landed: web unit all-files total lines **96.04%** on
Node v26.13.1 — note the scope now includes `web/scripts/lint-frontend.mjs`
(see "Coverage mechanism" above); floors unchanged (WEB_FLOOR=95, GO_FLOOR=80).
`WEB_FLOOR` was ratcheted up 65 → **95** in
the same change (P5 F6 made the measurement honest, so the old floor no longer
reflected what the pipeline actually sees); `GO_FLOOR` stays at 80 — both
floors now have headroom. Previous pass (2026-11-09, post multi-user epic): Go
84.5% / web 70.58% lines on Node 26. Earlier: 2026-10-31 Go 83.9% / web
69.35%; 2026-11-11 Phase 0 drift to 70.55%.

### How to measure

```bash
# Go: per-package totals
go test ./... -count=1 -cover
# Go: detailed profile
go test ./... -count=1 -coverprofile=/tmp/c.out && go tool cover -func=/tmp/c.out | tail -1

# Web unit (Node >= 22.15 for registerHooks; strip-types since 22.6 — CI pins Node 22) — no extra deps
cd web && node --experimental-strip-types --import ./test/register-ts.mjs --test --experimental-test-coverage test/*.test.ts
# ...or the identical invocation via npm script:
cd web && npm run test:unit:coverage
```

## 3. Conventions

### Go tests

- Table-driven tests with named cases; keep one concern per `func Test...`.
- Adversarial/hostile-input tests live in `*_adversarial_test.go`
  (timestamp boundaries, lease races, auth gating, body limits). Do not use
  milestone-style names like `stress_rN` — the legacy stress/challenger files
  are consolidated into the per-package adversarial test files.
- Shared setup per package: sqlite tests use `openTestDB(t)` from db_test.go;
  http tests use the `newStack`/`doReq` helpers in http_test.go. Reuse these —
  do not re-create pools or clients per test file.
- `t.Parallel()` is fine and used throughout the http package; note that
  parallel tests make `-json` wall-time accounting misleading when profiling.
  To find a slow test, run it standalone: `go test -run '^TestName$'`.
- The SSE handler's per-write deadline is injectable via
  `Deps.SSEWriteDeadline` (`internal/interface/http/app.go`), defaulting to the
  production 10s constant (`DefaultSSEWriteDeadline = 10 * time.Second`; landed
  in 41a6479). Tests that depend on it must inject a short value — the
  stalled-client adversarial test uses 250ms, and `TestEvents_SSE_DefaultWriteDeadline`
  pins the production default — never add `time.Sleep(10 * time.Second)` style waits.

### Web unit tests

- `node:test` + `assert/strict`, run natively on Node's TypeScript type
  stripping (`--experimental-strip-types`) with the `web/test/register-ts.mjs`
  resolver hook (maps extensionless relative imports to `.ts`; hard-fails with a
  clear error if the running Node lacks `module.registerHooks`, i.e. < 22.15);
  no other test framework, DOM library, or transpiler. Keep it that way: the
  suite is dependency-light by design (only `alpinejs` and `marked` are runtime
  deps) — and never reintroduce a transform step for coverage's sake (P5 F6:
  jiti's transform mis-mapped coverage lines; see §2 "Coverage mechanism").
- Tests that exercise code paths scheduling a REAL global timer (the SSE
  disconnect toast in `modules/sse.ts`, toast auto-dismiss) must capture the
  bare `setTimeout` through the test's save/restore helper (see
  `withCapturedGlobalSetTimeout` in `sse-module.test.ts`) — otherwise the
  node:test child stays alive for the timer's full delay. P5 F5: four leaked
  30-second SSE timers floored the whole suite at ~31s wall.
- Test titles carry a module prefix (`"MultiSelect: ..."`, `"Notes: ..."`)
  because the files historically were one blob; keep prefixes when adding tests.
- Browser globals (`window`, `localStorage`) are faked manually per test with
  save/restore in `finally`. If you find yourself copying that scaffolding a
  third time, extract a shared helper in `web/test/`.
- Prefer testing the *extracted* pure functions (util, moves, refresh,
  realtime, drafts) over reaching into app.ts DOM code; E2E covers the DOM.
- File-size guardrail: `web/test/file-size.test.ts` caps every `.ts` anywhere in
  the recursive `web/src/**` tree (flat roots, `modules/`, `ui/`) at **800 lines**, with an explicit allowlist that currently holds
  only `app.ts` (3,610 lines, re-measured 2026-11-29) and can only shrink — a second test fails on
  stale or phantom entries. It runs inside the normal `npm run test:unit`
  glob, so both CI pipelines catch violations automatically. Design and
  rules: [`docs/FRONTEND_ARCHITECTURE.md`](./FRONTEND_ARCHITECTURE.md) §6.
- Architecture lint guardrail: `web/scripts/lint-frontend.mjs` is a stdlib-only
  Node script (NO new dependency — no eslint/prettier) enforcing the frontend
  architecture rules in
  [`docs/FRONTEND_ARCHITECTURE.md`](./FRONTEND_ARCHITECTURE.md) §1–§4, §7:
  module boundary for `web/src/modules/` + `ui/` (no composition-root imports,
  no x-* directive literals, at most one factory per module), a shrinking
  allowlist of `any` escapes across all of `web/src`, and the flat-namespace
  binding check between `index.html` and `Object.keys(ravnApp())`. It runs as
  `npm run lint:frontend` (~0.4s) and is wired as the pre-step of
  `test:unit`, so every local test run catches violations; both CI pipelines
  additionally run it as a dedicated "Check frontend architecture
  (lint:frontend)" step placed right after the Go depguard step (the explicit
  mirror — unlike the file-size guardrail, this one does need a workflow step,
  because CI instruments `test:unit:coverage`, not `test:unit`). Its scanner
  mechanics are unit-tested by `web/test/lint-frontend.test.ts` on throwaway
  fixture trees (`mkdtemp`, no committed fixtures): a full real-repo scan is
  deliberately NOT run inside the test glob, so in-flight refactors don't make
  the suite brittle. The script's own allowlists (any-escapes, known template
  literals) only ever shrink — stale entries fail the scan, exactly like the
  file-size allowlist.

### E2E tests (Playwright)

- Every spec imports `{ test, expect }` from `./fixtures` (not directly from
  `@playwright/test`). The fixture boots **one shared `bin/ravn-server` per
  worker** on a random free port with a temp DB and serves prebuilt `web/dist`
  (never :8080), exposed as the worker-scoped `serverUrl`. Read it by
  destructuring — `test.beforeAll(async ({ serverUrl }) => { … })` for seeding,
  or directly in a test body. No per-spec server scaffolding remains in any spec.
- Need an **empty/untouched** DB, a **global** count, **token-required** mode, or
  disk access to the data dir? Opt that single test into the fixture's
  test-scoped `isolatedServer` (`{ url, dataDir, artifactsDir }`) — it boots a
  private server+DB for just that test. Override its env with
  `test.use({ isolatedServerEnv: { RAVN_TOKEN } })`. Reserve the imported
  `getFreePort()` for non-ravn scratch/mock servers only (used by
  `board.spec.ts` for its mock OpenCode provider).
- **Data isolation contract**: specs must never assume an empty database. Seed,
  then select your own project by the id your seed returned (via
  `selectProjectViaDropdown(page, id)`) or deep-link `?project=<id>`. Any test
  asserting a **global** count, a **first-visit/empty** state, or token-required
  behaviour MUST use `isolatedServer` — do not rely on the shared worker DB being
  pristine. (Fixed project names are fine here because selection is by id and the
  board is scoped to the selected project; duplicates from sibling specs in the
  same worker never leak into your assertions.)
- Screenshot/artifact output dirs may still import `fs`/`path`/`fileURLToPath`
  (e.g. `hero-screenshot`, `claim-expired`, `md-table-overflow`,
  `attention-badges`, `stalled-filter`). These are the only remaining module
  imports in specs — never server scaffolding.
- `use.screenshot: 'on'` captures a screenshot per test (passing included)
  into `web/test-results/` for QA evidence. These artifacts are ephemeral —
  never commit them; attach task-relevant ones to Rävn tasks via
  `attach_artifact` with `data_base64` (see AGENTS.md).
- Prefer auto-retrying `expect()` assertions over `setTimeout` sleeps when
  waiting for UI state. **E2E flake policy** (task 01M66ZGEAXJV3KENXW07CXJVY9):
  `playwright.config.ts` sets `retries: process.env.CI ? 1 : 0` — CI retries a test
  once so a single transient failure does not force a full-suite re-run (the
  most expensive run in the repo after Go); locally retries stay 0 so failures
  surface immediately (run a failed spec twice before assuming regression). A pass
  *via* its retry is NOT silently green: `e2e/flake-reporter.ts` (wired as the
  second reporter) walks the finished suite in `onEnd` and logs every test whose
  final attempt passed after ≥1 failed attempt. Any remaining `setTimeout` in a
   spec must be intentional pacing (simulated API latency, gesture/sample cadence),
   never an assertion wait — audit with
   `rg "setTimeout|new Promise" e2e/*.spec.ts`. Live UI state that reads the app's
   reactive 1s `nowTick` (stalled count/filter, muted capsule styling) is observed
   via bounded ≤3s auto-retrying `expect()s` — no pre-sleep. One exception: a card's
   claim-hint TEXT (`claimHint()` in util.ts) reads `Date.now()` directly and does
   NOT re-render on `nowTick`, so `claim-expired` reaches its KNOWN expiry instant
   with a single bounded sleep before first paint (replacing the old unbounded
   busy-poll), then still guards the flip with a ≤3s timeout.
- Strict locators: exact-match `getByText(..., { exact: true })` or scoping to
  a container/role — Playwright strict-mode violations are a common CI failure.
- The deterministic hero screenshot is `e2e/hero-screenshot.spec.ts`;
  refresh workflow for `docs/assets/hero.png` is in AGENTS.md (do not commit
  it without explicit instruction).

## 4. Performance budgets

Measured on a 12-core / 64GB Linux box, 2026-10-30; "Current" actuals
re-measured fresh post multi-user epic (2026-11-09) and again post Phases 2–5
(2026-11-17); the web unit and E2E rows were re-run on 2026-11-29 alongside the
`scripts/measure-frontend.mjs` refresh. CI targets 2 workers for E2E.

| Budget | Current (measured 2026-11-17) | Target |
|---|---|---|
| Go full suite (no race) | **~5.8s**; slowest package `internal/interface/http` ~3.4s wall | ≤ 30s; `internal/interface/http` ≤ 4s — met via the §3 SSE deadline seam (A1, 41a6479) |
| Go full suite (`-race`, CI) | **24.0s** | ≤ 60s |
| Web unit | **~9s** (1021 tests incl. the ~0.5s `lint:frontend` pre-step; re-measured 2026-11-29 — wall was floored at ~31s pre-P5 F5 by leaked 30s SSE disconnect timers, now captured test-side) | ≤ 15s |
| E2E (local, default workers) | **~52s** (220 passed; re-run 2026-11-29) | ≤ 60s; one shared `ravn-server` per worker (+ a few isolated spins) — realized by the §3 fixture; prereqs built once in the globalSetup hook (§1) |
| E2E memory | ~6GB peak chromium; `ravn-server` count bounded by worker count, not spec count (fixture) | keep total < 8GB on a 16GB runner box |

Rules for keeping the budgets:

- No test may wait longer than 3s for an *injected* timeout; production
  deadlines belong behind configurable seams. The stalled-SSE-client zombie
  check stays end-to-end but runs against a short injected deadline (the
  10s production default is pinned separately — see §3).
- E2E specs must not rebuild `web/dist` or the server binary per test —
  build once in `beforeAll` (existing pattern) or let the fixture handle it.
- Keep the Go test:source LOC ratio near 2:1; large additions need justification
  (adversarial value) and a note in the commit message.

## 5. Findings index (task traceability)

Audit results from 2026-10-30, each mapped to a Ravn board task:

All ten audit findings are **resolved** as of the post-epic verification (2026-10-31):

| # | Finding | Task |
|---|---|---|
| 1 | **Resolved (2026-10-30, 41a6479)**: `TestAdversarial_SSE_StalledClientPipeWriteDeadline` took 10.3s on the hard-coded 10s SSE write deadline; the deadline is now injectable via `Deps.SSEWriteDeadline` (production default stays 10s, pinned by `TestEvents_SSE_DefaultWriteDeadline`), the stalled-client test uses an injected 250ms (10.3s → 0.26s), the http package fell 12.7s → ~3.2s wall and the full Go suite 23s → 3.6s | [Perf/Test] Make SSE per-write deadline configurable (P5) — done; see §3 Go |
| 2 | **Resolved (2026-10-30, 33e1255)**: per-spec scaffolding (~1,000 LOC, 79 hooks, 38 startups/run) replaced by a worker-scoped Playwright server fixture; `web/e2e/` total LOC fell 15,727 → 12,848 (−2,879) despite the shared fixture/helpers being added on top | [E2E] Worker-scoped Playwright server fixture (P5) — done; see §3 E2E |
| 3 | **Resolved (2026-10-31, ad85bb8)**: the 4,965-line monolith was split into 9 per-module files + `test-helpers.ts`; all original test titles byte-identical | [Unit/Web] Split into per-module files (P3) — done; see §3 Web unit |
| 4 | **Resolved (2026-10-31, 7a93084)**: no coverage measurement existed for web unit; `npm run test:unit:coverage` added, per-file baselines re-measured post-split (§2, incl. the stable total line + parse recipe for CI) | [Unit/Web] Coverage script + baselines (P3) — done; unblocks #8 |
| 5 | **Resolved (2026-10-31, e5bc919)**: all seven batch rollup queries that sat at 0% despite production use now measure ≥80% (§2 lists the exact values); Go total rose to 83.9% | [Unit/Go] Cover zero-coverage batch aggregates (P3) — done; see §2 |
| 6 | **Resolved (2026-10-31, f430f84)**: cmd/ravn-exec 45.2% → 90.8%, cmd/ravn-server 62.5% → 90.1%; flag/env/shutdown paths covered via the `parseCLIArgs`/`run()` seams with real end-to-end fakes and full-boot tests | [Unit/Go] Raise cmd package coverage (P3) — done; see §2 |
| 7 | **Resolved (2026-10-31, 44bfcfd)**: api.ts lines 71.37% → 88.21% (funcs 47.92% → 97.92%), focus.ts lines 52.31% → 93.85% (funcs 41.67% → 100%) via mocked-fetch + hand-rolled DOM-fake unit tests | [Unit/Web] Close api.ts/focus.ts gaps (P3) — done; see §2 |
| 8 | **Resolved (2026-10-31, 53e53d3)**: CI now runs both instrumented suites once each, prints per-package (Go) and per-file (web unit) coverage plus totals, and enforces ratcheting floors (Go ≥ 80% statements, web unit ≥ 65% lines) via a shared `scripts/ci/coverage-gate.sh` step present in both workflows — see §2 "How to ratchet the floors" | [CI] Coverage reporting + ratcheting gates (P3; blocked by #4) — done |
| 9 | **Resolved (2026-10-31, 2d9f294)**: E2E flake policy landed — `retries: process.env.CI ? 1 : 0` in `playwright.config.ts`, plus an `e2e/flake-reporter.ts` `onEnd` hook that surfaces pass-via-retry (flaky) tests; the wall-clock expiry waits in `claim-expired`/`stalled-filter` (`ttl_sec=1`) were replaced by bounded ≤3s auto-retrying `expect()s` (the app re-renders expired/stalled state live via a 1s `nowTick`; the one exception is the claim-hint TEXT, which reads `Date.now()` directly — see §3 E2E) | [E2E] Flake policy: bounded retries + timing audit (P3; blocked by #2) — done; see §3 E2E |
| 10 | **Resolved (2026-10-31, 7f976e2 + 2954d06)**: −814 LOC of verified pure duplication removed from the legacy "challenger/stress_rN" files with ZERO coverage regression (per-function diff of before/after coverprofiles: 463 functions, none dropped); Go test LOC 38,894 → 38,080 (net growth vs the pre-epic 37,182 baseline is real added coverage tests, §2). Naming standardized: hostile-input tests live in `*_adversarial_test.go` per package (`cmd/ravn-mcp/adversarial_test.go` kept its descriptive name), no milestone-style names remain repo-wide | [Test] Deduplicate adversarial Go tests (P2) — done; see §3 Go |

Not actioned (deliberate, documented): per-test screenshots on passing tests
(QA evidence workflow, AGENTS.md); `fullyParallel: false` with file-level
parallelism (current wall time is fine); absence of a vitest/jest framework
(node:test on native type stripping is intentionally dependency-light — no
transpiler, no DOM library).

## Post-epic state (2026-10-30)

Epic `01M6735WRK6XC46HQCSYGAEYVC` (test-suite audit remediation, 10 children)
is complete. Final verification pass (fresh full-suite run, 2026-10-31,
12-core / 64GB Linux):

- **Go total statement coverage: 83.9%** (floor ≥80%). All seven former
  zero-coverage batch rollup functions now measure ≥80% (§2). Per-package
  minimum is sqlite at 77.5%.
- **Web unit line coverage: 69.35%** locally on Node 26 (`src/` only); the
  CI-pinned Node 22 reporter reads ~82.35% (it includes `web/test/*.test.ts`)
  — both clear the ≥65% floor. api.ts 88.21% / focus.ts 93.85% lines; app.ts
  (66.54%) is now the largest remaining gap.
- **Go test LOC: 38,080** across 91 `*_test.go` files (pre-epic baseline
  37,182). The dedupe removed −814 lines of verified-safe pure duplication with
  zero coverage regression; the net growth over the baseline is real added
  coverage tests (C1/C2/B1–B3). Naming convention in effect: hostile-input
  tests live in `*_adversarial_test.go`; no `stress_rN`/milestone-style names
  remain (a repo-wide grep finds only a descriptive actor name `"challenger"`
  in fixture data, not milestone naming).
- **CI floors active**: Go ≥80% statements and web unit ≥65% lines are enforced
  in both `.github/workflows/ci.yml` and `.forgejo/workflows/ci.yml` via the
  shared `scripts/ci/coverage-gate.sh` step (E1, 53e53d3). Ratchet procedure:
  §2.
- **E2E flake policy**: `retries: process.env.CI ? 1 : 0` + `e2e/flake-reporter.ts`
  surfacing pass-only-via-retry tests (D2, 2d9f294). Suite: 175 tests green in
  ~43s wall; one shared `ravn-server` per worker with a bounded
  `isolatedServer` opt-out for the few global-state specs.
- All ten child tasks are status=done with linked/attached evidence (commit
  SHAs in the findings index above).

## 6. What "good" looks like for new tests

1. **One behavior per test**, named after the behavior, not the mechanism.
   Reference the AC id when the test exists to verify a task's acceptance
   criterion (pattern already used: `AC1`, `AC2` in E2E titles).
2. **Deterministic**: no reliance on wall-clock except where the production
   behavior *is* time-based — then make the clock/TTL injectable or bound the
   wait with a polling assertion.
3. **Fast path first**: unit-test the pure function; let E2E be the thin
   integration proof. If a DOM interaction needs 50 lines of assertions in two
   places, extract it into `web/e2e/helpers.ts`.
4. **No sleep-for-UI**. Poll with `expect()`, or drive state through the API.
5. **Leave evidence**: E2E screenshots are automatic; attach what proves the
   AC to the Rävn task before closing it.
6. **Keep budgets**: if your change adds > 5s to any suite, fix the wait or
   split the test — don't raise the budget silently.
