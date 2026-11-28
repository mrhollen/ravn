// File-size guardrail for web/src (Phase 0 of the frontend modularization epic).
//
// Enforces that no TypeScript source under web/src/ (at ANY depth — including
// src/modules/ and src/ui/) exceeds a 800-line cap.
// The design, the allowlist rules, and what happens when app.ts plateaus
// above the cap are documented in docs/FRONTEND_ARCHITECTURE.md §6 — keep this
// file and that section in sync when either changes.
//
// Why a unit test instead of a lint rule: the web stack is dependency-light by
// design (docs/TESTING.md §3), and `npm run test:unit` already runs every
// web/test/*.test.ts locally AND in both CI workflows, so this guardrail needs
// no new deps and no workflow edits.
//
// Allowlist rules (the list only ever shrinks):
//   - An entry is deleted the moment its file drops to <= CAP — test 2 fails on
//     stale entries, so nobody has to remember to clean up.
//   - Entries are never added silently: adding one requires justification in the
//     commit message naming the extraction that will remove it. The expectation
//     is that ALLOWLIST becomes empty as the Phase 1/2 extractions land.
//   - CAP is never raised. A concern that needs more than 800 lines is split
//     along surface lines (docs/FRONTEND_ARCHITECTURE.md §2), not capped up.

import test from "node:test";
import assert from "node:assert/strict";
import fs from "node:fs";
import os from "node:os";
import path from "node:path";
import { fileURLToPath } from "node:url";

const CAP = 800;

/** Relative web/src paths (slash-separated, any depth) allowed to exceed CAP
 *  until extraction brings them under it. Currently only the app.ts monolith —
 *  see module ownership map in docs/FRONTEND_ARCHITECTURE.md §2 for the shrink
 *  plan. */
const ALLOWLIST: ReadonlySet<string> = new Set(["app.ts"]);

/** Newline-separated segment count; a trailing final newline does not add an
 *  extra blank line (matches `wc -l` and editor line numbers). */
function countLines(text: string): number {
  if (text.length === 0) return 0;
  const lines = text.split(/\r\n|\n/);
  if (lines[lines.length - 1] === "") lines.pop();
  return lines.length;
}

const __dirname = path.dirname(fileURLToPath(import.meta.url));
const SRC_DIR = path.resolve(__dirname, "../src");

/** Recursively measure every .ts file under `dir` (any depth) into a map of
 *  slash-separated relative path → line count. This is the guardrail's walker:
 *  it must descend into src/modules/ and src/ui/, not just scan the flat top
 *  level. */
function measureSrcDir(dir: string): Map<string, number> {
  const out = new Map<string, number>();
  const walk = (d: string) => {
    for (const e of fs.readdirSync(d, { withFileTypes: true })) {
      const full = path.join(d, e.name);
      if (e.isDirectory()) walk(full);
      else if (e.isFile() && e.name.endsWith(".ts")) {
        out.set(
          path.relative(dir, full).split(path.sep).join("/"),
          countLines(fs.readFileSync(full, "utf-8")),
        );
      }
    }
  };
  walk(dir);
  return out;
}

/** Offenders: every measured file over CAP that lacks an allowlist entry. */
function findOverCap(files: Map<string, number>): string[] {
  const offenders: string[] = [];
  for (const [f, lines] of [...files.entries()].sort((a, b) => a[0].localeCompare(b[0]))) {
    if (lines > CAP && !ALLOWLIST.has(f)) {
      offenders.push(`  web/src/${f}: ${lines} lines > cap ${CAP}`);
    }
  }
  return offenders;
}

/** Stale entries: allowlisted files that have now measured to <= CAP. */
function findStale(files: Map<string, number>): string[] {
  const stale: string[] = [];
  for (const f of [...ALLOWLIST].sort()) {
    if (!files.has(f)) continue; // phantom entries are checked by test 2
    const lines = files.get(f)!;
    if (lines <= CAP) {
      stale.push(`  web/src/${f}: now ${lines} lines (<= cap ${CAP}) — remove it from ALLOWLIST`);
    }
  }
  return stale;
}

test("FileSizeGuard: no web/src .ts file exceeds the cap without an allowlist entry", () => {
  const files = measureSrcDir(SRC_DIR);
  assert.ok(files.size > 0, "web/src exists and contains TypeScript sources");

  // The guardrail must see nested directories too (src/modules/, src/ui/), not
  // just the flat top level.
  const hasNested = [...files.keys()].some((f) => f.includes("/"));
  assert.ok(hasNested, "recursion reached files below web/src/ (modules/, ui/)");

  const offenders = findOverCap(files);

  assert.deepEqual(
    offenders,
    [],
    `Files over the ${CAP}-line cap need an allowlist entry (justified in the commit) ` +
      `or a split along surface lines (docs/FRONTEND_ARCHITECTURE.md §2):\n${offenders.join("\n")}`,
  );
});

test("FileSizeGuard: allowlist has no stale or phantom entries", () => {
  const files = measureSrcDir(SRC_DIR);

  // Every listed entry must exist — a typo would otherwise rot silently.
  for (const f of [...ALLOWLIST].sort()) {
    assert.ok(
      files.has(f),
      `allowlist entry "${f}" does not exist in web/src — delete it`,
    );
  }

  // An allowlisted file that has shrunk under the cap is a violation: the whole
  // point is that the list only ever shrinks.
  const stale = findStale(files);

  assert.deepEqual(
    stale,
    [],
    `Stale allowlist entries:\n${stale.join("\n")}`,
  );
});

test("FileSizeGuard: an over-cap offender nested in a subdirectory is reported with its full path", () => {
  const tmp = fs.mkdtempSync(path.join(os.tmpdir(), "file-size-guard-"));
  try {
    // Fixture tree: one top-level and one nested offender, one healthy file,
    // and the allowlisted monolith (allowed over the cap).
    const write = (rel: string, lines: number) => {
      const full = path.join(tmp, ...rel.split("/"));
      fs.mkdirSync(path.dirname(full), { recursive: true });
      fs.writeFileSync(
        full,
        Array.from({ length: lines }, (_, i) => `// line ${i + 1}`).join("\n") + "\n",
      );
    };
    write("big.ts", CAP + 50);
    write("modules/detail.ts", CAP + 1);
    write("ui/tokens.ts", 40);
    write("app.ts", CAP + 100);

    assert.deepEqual(
      findOverCap(measureSrcDir(tmp)),
      [
        `  web/src/big.ts: ${CAP + 50} lines > cap ${CAP}`,
        `  web/src/modules/detail.ts: ${CAP + 1} lines > cap ${CAP}`,
      ],
    );
  } finally {
    fs.rmSync(tmp, { recursive: true, force: true });
  }
});

test("FileSizeGuard: a shrunken allowlisted file is flagged as a stale entry", () => {
  const tmp = fs.mkdtempSync(path.join(os.tmpdir(), "file-size-guard-"));
  try {
    // Fixture tree: app.ts has been split down under the cap — its allowlist
    // entry must now be rejected.
    const write = (rel: string, lines: number) => {
      const full = path.join(tmp, ...rel.split("/"));
      fs.mkdirSync(path.dirname(full), { recursive: true });
      fs.writeFileSync(
        full,
        Array.from({ length: lines }, (_, i) => `// line ${i + 1}`).join("\n") + "\n",
      );
    };
    write("app.ts", CAP - 100);
    write("modules/detail.ts", CAP - 8);

    assert.deepEqual(
      findStale(measureSrcDir(tmp)),
      [`  web/src/app.ts: now ${CAP - 100} lines (<= cap ${CAP}) — remove it from ALLOWLIST`],
    );
  } finally {
    fs.rmSync(tmp, { recursive: true, force: true });
  }
});
