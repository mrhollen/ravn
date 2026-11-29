#!/usr/bin/env node
/**
 * measure-frontend.mjs — reproducible size/shape measurements for the Rävn web
 * frontend. Stdlib-only (node:fs / node:path / node:url), no dependencies,
 * idempotent, read-only, fast (< 2 s).
 *
 * Run from the repo root WITH the same loader flags the unit tests use, so the
 * flat-namespace import of web/src/app.ts works exactly like in CI:
 *
 *   node --experimental-strip-types --import ./web/test/register-ts.mjs \
 *     scripts/measure-frontend.mjs
 *
 * Plain `node scripts/measure-frontend.mjs` still works for everything except
 * the flat-namespace key count (that line is reported as "n/a" with this hint).
 *
 * What it prints:
 *   [1] web/src/app.ts line count.
 *   [2] flat namespace key count — Object.keys(ravnApp()).length, imported
 *       exactly like the unit tests / lint rule C do.
 *   [3] per-file line counts for the .ts files in web/src/modules and
 *       web/src/ui plus each directory total; then the full recursive
 *       web/src tree listing with the grand total (matches what
 *       file-size.test.ts walks).
 *   [4] web/index.html: line count, x-* attributes per directive kind (same
 *       collector as lint-frontend.mjs rule C), @/: shorthand attribute
 *       counts, data-testid occurrences + distinct values (+ duplicated names),
 *       <section> open/close balance.
 *   [5] web/test/*.test.ts: per-file line count + test-declaration count
 *       (statement-level `test(`/`it(` — excludes regex `.test()` calls) with
 *       totals. Static declaration counts; files that generate tests from
 *       loops under-count vs the runtime suite total (node:test "ℹ tests").
 *   [6] web/e2e/*.spec.ts: spec file count + per-spec line count and
 *       test-declaration count with totals.
 *
 * The docs (docs/FRONTEND_ARCHITECTURE.md, docs/TESTING.md) quote these
 * numbers with a measurement date — re-run this script when they drift.
 */

import fs from "node:fs";
import path from "node:path";
import { fileURLToPath, pathToFileURL } from "node:url";

const SCRIPT_DIR = path.dirname(fileURLToPath(import.meta.url));
const REPO_ROOT = path.resolve(SCRIPT_DIR, "..");
const WEB = path.join(REPO_ROOT, "web");
const SRC = path.join(WEB, "src");
const INDEX_HTML = path.join(WEB, "index.html");

/** Count lines like `wc -l` does, plus one when the file lacks a final
 *  newline (so an unterminated last line still counts). */
function countLines(text) {
  if (text.length === 0) return 0;
  let n = 0;
  for (let i = 0; i < text.length; i++) if (text[i] === "\n") n++;
  return text[text.length - 1] === "\n" ? n : n + 1;
}

function readText(p) {
  return fs.readFileSync(p, "utf-8");
}

function listTs(dir) {
  return fs
    .readdirSync(dir, { withFileTypes: true })
    .filter((e) => e.isFile() && e.name.endsWith(".ts"))
    .map((e) => e.name)
    .sort();
}

/** Recursive *.ts walk of web/src (any depth) — the same tree the file-size
 *  guardrail test walks. Returns [{ rel, lines }] sorted by path. */
function walkTsTree(root) {
  const out = [];
  (function rec(d) {
    for (const e of fs.readdirSync(d, { withFileTypes: true }).sort((a, b) => a.name.localeCompare(b.name))) {
      if (e.isDirectory()) rec(path.join(d, e.name));
      else if (e.isFile() && e.name.endsWith(".ts"))
        out.push({ rel: path.relative(SRC, path.join(d, e.name)), lines: countLines(readText(path.join(d, e.name))) });
    }
  })(root);
  return out.sort((a, b) => a.rel.localeCompare(b.rel));
}

/** Statement-level test declarations: `test(` / `it(` at line start (any
 *  indentation) — the multiline flag keeps `^` per-line, and matching literal
 *  word+paren after whitespace can never hit regex `.test()` calls. */
function countTestDeclarations(src) {
  return [...src.matchAll(/^[ \t]*(?:test|it)\(/gm)].length;
}

let failures = 0;
const line = (s = "") => console.log(s);

line("== [1] composition root ==");
const appTs = readText(path.join(SRC, "app.ts"));
line(`web/src/app.ts: ${countLines(appTs)} lines`);

line("");
line("== [2] flat namespace (ravnApp) ==");
let rootKeys = null;
try {
  const mod = await import(pathToFileURL(path.join(SRC, "app.ts")).href);
  rootKeys = Object.keys(mod.ravnApp());
  line(`flat keys: ${rootKeys.length}`);
} catch (err) {
  line(
    "flat keys: n/a — app.ts import failed " +
      `(${String(err.message || err).split("\n")[0]})`,
  );
  line("hint: run with  node --experimental-strip-types --import ./web/test/register-ts.mjs scripts/measure-frontend.mjs");
}

line("");
line("== [3] module / ui / tree line counts ==");
for (const sub of ["modules", "ui"]) {
  let total = 0;
  line(`web/src/${sub}/:`);
  for (const name of listTs(path.join(SRC, sub))) {
    const lines = countLines(readText(path.join(SRC, sub, name)));
    total += lines;
    line(`  ${name.padEnd(28)} ${String(lines).padStart(5)}`);
  }
  line(`  TOTAL ${sub}.ts files: ${listTs(path.join(SRC, sub)).length}, lines: ${total}`);
}
const tree = walkTsTree(SRC);
let grand = 0;
line("web/src/**/*.ts (recursive, file-size guardrail scope):");
for (const f of tree) {
  grand += f.lines;
  line(`  ${f.rel.padEnd(36)} ${String(f.lines).padStart(5)}`);
}
line(`TOTAL: ${tree.length} files, ${grand} lines`);

line("");
line("== [4] index.html ==");
const html = readText(INDEX_HTML);
line(`web/index.html: ${countLines(html)} lines`);

// Reuse lint-frontend.mjs's collectors so these numbers match rule C exactly.
let collectXAttributes = null;
try {
  collectXAttributes = (await import(pathToFileURL(path.join(WEB, "scripts", "lint-frontend.mjs")).href)).collectXAttributes;
} catch {
  /* reported below */
}
if (!collectXAttributes) {
  line("x-* attribute counts: n/a (could not import web/scripts/lint-frontend.mjs)");
  failures++;
} else {
  const attrs = collectXAttributes(html);
  const byKind = {};
  for (const a of attrs) {
    const k = a.name.split(":")[0];
    byKind[k] = (byKind[k] || 0) + 1;
  }
  line(`x-* attributes with values (lint rule C collector): ${attrs.length}`);
  for (const [k, v] of Object.entries(byKind).sort()) line(`  ${k.padEnd(14)} ${v}`);
  // Bare boolean x-cloak (no value) is invisible to the value collector.
  const bareCloak = (html.match(/\sx-cloak(?=[\s>])/g) || []).length;
  if (bareCloak > 0) line(`  (plus ${bareCloak} bare boolean x-cloak attributes, not counted above)`);

  // Shorthand bindings live outside the long-form x-* family.
  const noComments = html.replace(/<!--[\s\S]*?-->/g, "");
  const evShorthand = (noComments.match(/\s@[\w.-]+(?==)/g) || []).length;
  const bindShorthand = (noComments.match(/\s:[\w.-]+(?==)/g) || []).length;
  line(`shorthand attributes (outside x-* long form): @events ${evShorthand}, :binds ${bindShorthand}`);

  const testids = [...html.matchAll(/data-testid="([^"]*)"/g)].map((m) => m[1]);
  const uniq = new Set(testids);
  line(`data-testid: ${testids.length} occurrences, ${uniq.size} distinct values`);
  if (uniq.size < testids.length) {
    const dupes = {};
    for (const t of testids) dupes[t] = (dupes[t] || 0) + 1;
    const d = Object.entries(dupes).filter(([, n]) => n > 1).sort((a, b) => a[0].localeCompare(b[0]));
    line(`  duplicated values (${d.length}): ${d.map(([t, n]) => `${t}×${n}`).join(", ")}`);
  }

  const openSections = [...noComments.matchAll(/<section\b(?=[\s>])/g)].length;
  const closeSections = [...noComments.matchAll(/<\/section\s*>/g)].length;
  line(`<section>: ${openSections} opens, ${closeSections} closes` + (openSections === closeSections ? "" : "  <-- UNBALANCED"));
}

line("");
line("== [5] web/test unit tests ==");
const testDir = path.join(WEB, "test");
let tLines = 0,
  tDecls = 0;
for (const name of listTs(testDir).filter((n) => n.endsWith(".test.ts"))) {
  const src = readText(path.join(testDir, name));
  const lines = countLines(src);
  const decls = countTestDeclarations(src);
  tLines += lines;
  tDecls += decls;
  line(`  ${name.padEnd(36)} lines=${String(lines).padStart(5)} tests=${decls}`);
}
line(`TOTAL: ${listTs(testDir).filter((n) => n.endsWith(".test.ts")).length} test files, ${tLines} lines, ${tDecls} static test declarations`);
line("note: declarations counted statically; tests generated inside loops under-count");
line("      vs the runtime suite total (node:test prints \"ℹ tests N\" — that is authoritative).");

line("");
line("== [6] web/e2e specs ==");
const e2eDir = path.join(WEB, "e2e");
const specs = listTs(e2eDir).filter((n) => n.endsWith(".spec.ts"));
let eLines = 0,
  eDecls = 0;
for (const name of specs) {
  const src = readText(path.join(e2eDir, name));
  const lines = countLines(src);
  const decls = countTestDeclarations(src);
  eLines += lines;
  eDecls += decls;
  line(`  ${name.padEnd(40)} lines=${String(lines).padStart(5)} tests=${decls}`);
}
line(`TOTAL: ${specs.length} spec files, ${eLines} lines, ${eDecls} static test declarations`);

if (failures > 0) process.exitCode = 1;
