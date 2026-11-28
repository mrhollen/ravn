// Guardrail tests for web/scripts/lint-frontend.mjs (the dependency-light
// frontend architecture lint — docs/FRONTEND_ARCHITECTURE.md §4–§7).
//
// Split of responsibility with the live scan: `npm run lint:frontend` (wired
// into test:unit and both CI workflows) proves the REAL web/src + index.html
// pass right now. This file covers what could silently rot WITHOUT flipping
// that scan's exit code — the scanner mechanics on throwaway fixture trees
// (mkdtemp, no committed fixtures, same style as file-size.test.ts):
//   - transformSource masking: comments, strings, quote-bearing regex
//     literals, and 1:1 offset/line preservation;
//   - rule A: each of A1/A2/A3/A4 fires on a violating fixture; a clean
//     fixture passes; stale known-deviation entries are flagged;
//   - rule B: new escapes fail, allowlist entries can be satisfied by a
//     matching fixture line, moved escapes go STALE, and entries whose file
//     is absent from the tree are phantoms (not violations in fixture mode);
//   - rule C helpers + an end-to-end checkFlatNamespace against a fixture
//     index.html (the real src/app.ts import is module-cached after test 1).

import test from "node:test";
import assert from "node:assert/strict";
import fs from "node:fs";
import os from "node:os";
import path from "node:path";

import {
  transformSource,
  checkModuleArch,
  checkAnyEscapes,
  extractScopeRefs,
  collectXAttributes,
  checkFlatNamespace,
  run,
} from "../scripts/lint-frontend.mjs";
import { ravnApp } from "../src/app.ts";

/** lineOf parity: first 1-based line on which `re` matches `text`. */
function matchLines(text: string, re: RegExp): number[] {
  re.lastIndex = 0;
  const out = [];
  let m;
  while ((m = re.exec(text))) out.push(text.slice(0, m.index).split("\n").length);
  return out;
}

/** Build a throwaway src tree from a { "rel/path.ts": content } map. */
function fixtureTree(files: Record<string, string>): string {
  const tmp = fs.mkdtempSync(path.join(os.tmpdir(), "lint-frontend-"));
  for (const [rel, content] of Object.entries(files)) {
    const full = path.join(tmp, ...rel.split("/"));
    fs.mkdirSync(path.dirname(full), { recursive: true });
    fs.writeFileSync(full, content);
  }
  return tmp;
}

/** Exactly `at` comment lines with the given content replacing line `at`. */
function paddedLine(at: number, content: string): string {
  const lines = Array.from({ length: at }, (_, i) => `// pad ${i + 1}`);
  lines.splice(at - 1, 1, content); // index at-1 == line at
  return lines.join("\n") + "\n";
}

// ---------------------------------------------------------------------------
// transformSource — masking semantics and offset preservation.
// ---------------------------------------------------------------------------

test("transformSource: length-preserving; comments masked, escapes in code kept", () => {
  const src = [
    "const a = 1;", // line 1
    "// const x: any = 1", // line 2 — comment containing an escape
    "/* block : any */ const b = 2;", // line 3 — block comment
    'const s = ": any";', // line 4 — string literal CONTAINING the pattern
    "let z: any = null;", // line 5 — real escape
    "const t = `x ${z.toFixed(2)}`;", // line 6 — template interpolation (code inside)
  ].join("\n");

  for (const maskStrings of [true, false]) {
    const { text } = transformSource(src, { maskComments: true, maskStrings });
    assert.equal(text.length, src.length, "output is 1:1 with the input (incl. ${} — no char dropped)");
    // \n positions must survive or every line number below drifts.
    for (let i = 0; i < src.length; i++) if (src[i] === "\n") assert.equal(text[i], "\n");

    const lines = matchLines(text, /:\s*any\b/g);
    if (maskStrings) {
      assert.deepEqual(lines, [5], "only the real code escape remains");
    } else {
      assert.deepEqual(lines, [4, 5], "string contents visible when not masked");
    }
  }
});

test("transformSource: quote-bearing regex literals do not desync later strings", () => {
  // The real-world trigger (escapeSvgText & friends): .replace(/"/g, ...) and
  // .replace(/'/g, ...). Without a regex-literal state the inner quotes open
  // phantom string states and every later span/offset shifts.
  const src = [
    "const esc = (s) => s",
    '  .replace(/&/g, "&amp;")',
    '  .replace(/</g, "&lt;")',
    '  .replace(/>/g, "&gt;")',
    '  .replace(/"/g, "&quot;")',
    "  .replace(/'/g, \"&#39;\");",
    "const y: any = null;",
  ].join("\n");

  const { text } = transformSource(src, { maskComments: true, maskStrings: true });
  assert.equal(text.length, src.length);
  assert.deepEqual(matchLines(text, /:\s*any\b/g), [7], "the escape on line 7 is the ONLY one seen");

  // Division must NOT be treated as a regex start (previous-token heuristic).
  const div = "const q = total / count / 2;\nlet w: any = 1;";
  const { text: tdiv } = transformSource(div, { maskStrings: true });
  assert.deepEqual(matchLines(tdiv, /:\s*any\b/g), [2]);
});

test("transformSource: line comments keep their terminating newline (line offsets)", () => {
  const src = "// a: any\n// b: any\nlet z: any = 1;";
  const { text } = transformSource(src, { maskStrings: true });
  assert.equal(text.length, src.length);
  assert.deepEqual(matchLines(text, /:\s*any\b/g), [3], "escape reported on its real line, not shifted");
});

test("transformSource: string spans are quote-inclusive code-state literals", () => {
  const src = 'const a = "one";\nconst b = `tpl ${1 + 1}`;\n// "not a span"';
  const { spans } = transformSource(src, { maskComments: true, maskStrings: false });
  assert.equal(spans.length, 2, "the two code-state literals only");
  for (const sp of spans) {
    const lit = src.slice(sp.start, sp.end);
    assert.ok(
      (lit.startsWith('"') && lit.endsWith('"')) || (lit.startsWith("`") && lit.endsWith("`")),
      `span is quote-inclusive: ${JSON.stringify(lit)}`,
    );
  }
});

// ---------------------------------------------------------------------------
// Rule A — module architecture on fixture trees.
// ---------------------------------------------------------------------------

test("RuleA: a violating module fires A1, A2, A3 and A4", () => {
  const tmp = fixtureTree({
    "modules/bad.ts": [
      'import { ravnApp } from "../app";',
      "",
      "export function createBad(d) {",
      '  const sel = \'[data-testid="zzz"]\';',
      '  return { q: document.querySelector(sel), tag: (el) => el.setAttribute("x-text", "1") };',
      "}",
      "export const createOther = (d) => ({ ravnApp, d });",
    ].join("\n"),
  });
  try {
    const rules = checkModuleArch(tmp).map((v) => v.rule).sort();
    assert.deepEqual(rules, ["A1", "A2", "A3", "A4"], "all four sub-rules fire on one bad file");
  } finally {
    fs.rmSync(tmp, { recursive: true, force: true });
  }
});

test("RuleA: a clean modules/ + ui/ tree passes with zero violations", () => {
  const tmp = fixtureTree({
    "modules/good.ts": [
      'import { api } from "../api";',
      "",
      "export function createGood(d) {",
      '  return { open: () => d.openDialog("cb-greet", "[data-cb=\'1\']", true), api };',
      "}",
    ].join("\n"),
    "ui/helpers.ts": "export const BTN = 'btn';\nexport function btnClass(extra) { return [BTN, extra].filter(Boolean).join(' '); }\n",
  });
  try {
    assert.deepEqual(checkModuleArch(tmp), [], "clean fixture must not trip any sub-rule (incl. phantom deviation entries)");
  } finally {
    fs.rmSync(tmp, { recursive: true, force: true });
  }
});

test("RuleA: a stale KNOWN_XLIT_DEVIATIONS entry fails", () => {
  // modules/new-task.ts exists but line 93 no longer carries the selector.
  const tmp = fixtureTree({ "modules/new-task.ts": paddedLine(93, "export function createNewTask(d) { return d; }") });
  try {
    const v = checkModuleArch(tmp);
    assert.equal(v.length, 1, JSON.stringify(v));
    assert.equal(v[0].rule, "A2");
    assert.equal(v[0].file, "modules/new-task.ts");
    assert.ok(v[0].detail.includes("STALE"), v[0].detail);
  } finally {
    fs.rmSync(tmp, { recursive: true, force: true });
  }
});

test("RuleA: a stale KNOWN_TESTID_DEVIATIONS entry fails while a live one does not", () => {
  // detail.ts:228 still carries its allowlisted selector; :240 no longer does.
  const detail = Array.from(
    { length: 240 },
    (_, i) => (i + 1 === 228 ? "const sel = '[data-testid=\"detail-close-btn\"]';" : `// pad ${i + 1}`),
  ).join("\n") + "\n";
  const tmp = fixtureTree({ "modules/detail.ts": detail });
  try {
    const v = checkModuleArch(tmp);
    assert.equal(v.length, 1, JSON.stringify(v));
    assert.equal(v[0].rule, "A3");
    assert.deepEqual([v[0].file, v[0].line], ["modules/detail.ts", 240]);
    assert.ok(v[0].detail.includes("STALE"), v[0].detail);
  } finally {
    fs.rmSync(tmp, { recursive: true, force: true });
  }
});

// ---------------------------------------------------------------------------
// Rule B — any-escape allowlist on fixture trees.
//
// The live ANY_ALLOWLIST is empty (the any-elimination pass removed every
// site), so the satisfied/stale/phantom mechanics are exercised against an
// explicit SYNTHETIC pin list mirroring its historical shape: 10 entries in 6
// files, with the sort.ts pair pinned at the lines the fixtures recreate.
// ---------------------------------------------------------------------------

const SYNTHETIC_ANY_ALLOWLIST = [
  { file: "sort.ts", line: 130, why: "synthetic pin — fixture recreation of the historical cmpDone read" },
  { file: "sort.ts", line: 131, why: "synthetic pin — same as sort.ts:130, for operand b" },
  { file: "realtime.ts", line: 181, why: "synthetic pin — absent fixture file (phantom)" },
  { file: "realtime.ts", line: 182, why: "synthetic pin — same as realtime.ts:181" },
  { file: "app.ts", line: 3590, why: "synthetic pin — absent fixture file (phantom)" },
  { file: "app.ts", line: 4071, why: "synthetic pin — same as app.ts:3590" },
  { file: "modules/bootstrap.ts", line: 103, why: "synthetic pin — absent fixture file (phantom)" },
  { file: "modules/bootstrap.ts", line: 104, why: "synthetic pin — same as bootstrap.ts:103" },
  { file: "modules/sse.ts", line: 149, why: "synthetic pin — absent fixture file (phantom)" },
  { file: "modules/artifacts.ts", line: 259, why: "synthetic pin — absent fixture file (phantom)" },
];

test("RuleB: a new 'any' escape fails", () => {
  const tmp = fixtureTree({
    "modules/x.ts": "export function createX(d) {\n  const a: any = null;\n  return { d, a };\n}\n",
  });
  try {
    const { violations } = checkAnyEscapes(tmp);
    assert.equal(violations.length, 1, JSON.stringify(violations));
    assert.equal(violations[0].rule, "B");
    assert.deepEqual([violations[0].file, violations[0].line], ["modules/x.ts", 2]);
  } finally {
    fs.rmSync(tmp, { recursive: true, force: true });
  }
});

test("RuleB: allowlist entries satisfied by a matching fixture line are quiet; phantoms stay out of violations", () => {
  // sort.ts with two escapes (lines 130/131) recreated verbatim at the pinned
  // lines. The other nine synthetic pins name files absent from this tree:
  // they must come back as `phantoms`, NOT as stale violations.
  const sort = Array.from({ length: 132 }, (_, i) => {
    const n = i + 1;
    if (n === 130) return "const v = (a as any).completed_at;";
    if (n === 131) return "const w = (b as any).completed_at;";
    return `// pad ${n}`;
  }).join("\n") + "\n";
  const tmp = fixtureTree({ "sort.ts": sort });
  try {
    const { violations, phantoms } = checkAnyEscapes(tmp, SYNTHETIC_ANY_ALLOWLIST);
    assert.deepEqual(violations, [], "no new escapes, no stale entries");
    // 10 synthetic pins total; the sort.ts pair is satisfied here, so all
    // remaining 8 (5 absent files) must surface as phantoms — and nowhere in
    // `violations` (fixture mode must not report them).
    assert.equal(phantoms.length, 8);
    for (const p of phantoms) assert.notEqual(p.file, "sort.ts");
  } finally {
    fs.rmSync(tmp, { recursive: true, force: true });
  }
});

test("RuleB: an allowlisted escape moved to another line is STALE at its old pin", () => {
  // Only line 130 keeps its escape; :131 (pinned in the synthetic list) goes
  // stale — and the satisfied :130 pin stays quiet.
  const sort = Array.from({ length: 132 }, (_, i) => {
    const n = i + 1;
    if (n === 130) return "const v = (a as any).completed_at;";
    return `// pad ${n}`;
  }).join("\n") + "\n";
  const tmp = fixtureTree({ "sort.ts": sort });
  try {
    const { violations } = checkAnyEscapes(tmp, SYNTHETIC_ANY_ALLOWLIST);
    assert.equal(violations.length, 1, JSON.stringify(violations));
    assert.deepEqual([violations[0].file, violations[0].line], ["sort.ts", 131]);
    assert.ok(violations[0].detail.includes("STALE"), violations[0].detail);
  } finally {
    fs.rmSync(tmp, { recursive: true, force: true });
  }
});

// ---------------------------------------------------------------------------
// Rule C — expression parsing + flat-namespace check on a fixture index.html.
// ---------------------------------------------------------------------------

test("extractScopeRefs: member chains, strings, $magics and arrow params are excluded", () => {
  assert.deepEqual([...extractScopeRefs("task.title || 'untitled'")].sort(), ["task"]);
  assert.deepEqual([...extractScopeRefs("$event.detail.ok && $refs.box")], []);
  assert.deepEqual([...extractScopeRefs("(p, q) => p.id === q.id")], []);
  assert.deepEqual([...extractScopeRefs("count ? visible : hidden")].sort(), ["count", "hidden", "visible"]);
  assert.deepEqual([...extractScopeRefs("items.slice(0, 2)")], ["items"]);
});

test("collectXAttributes: x-* attributes only — never max-w/max-h class noise — with correct lines", () => {
  const html = [
    '<div class="max-w-full max-h-[24rem] overflow-x-hidden" x-show="open">',
    "  <span x-text='task.title'></span>",
    "  <template x-for=\"(t, i) in items()\"></template>",
    "</div>",
  ].join("\n");
  const attrs = collectXAttributes(html);
  assert.deepEqual(attrs.map((a) => a.name), ["x-show", "x-text", "x-for"]);
  assert.deepEqual(attrs.map((a) => a.line), [1, 2, 3]);
  assert.equal(attrs[0].value, "open");
  assert.equal(attrs[1].value, "task.title");
  assert.equal(attrs[2].value, "(t, i) in items()");
});

test("RuleC: fixture index.html — missing binding reported, real root key resolves", async () => {
  const tmp = fs.mkdtempSync(path.join(os.tmpdir(), "lint-frontend-c-"));
  try {
    // Pick a guaranteed-live root key from the real composition root so the
    // positive side never depends on any particular name sticking around.
    const liveKey = Object.keys(ravnApp())[0];
    fs.writeFileSync(
      path.join(tmp, "index.html"),
      `<div x-show="definitelyNotARootKey" x-text="${liveKey}"></div>\n`,
    );
    const { unresolved } = await checkFlatNamespace(tmp);
    assert.equal(unresolved.length, 1, JSON.stringify(unresolved));
    assert.deepEqual([unresolved[0].id, unresolved[0].lines], ["definitelyNotARootKey", [1]]);
    assert.equal(unresolved[0].sample, "x-show");
  } finally {
    fs.rmSync(tmp, { recursive: true, force: true });
  }
});

test("RuleC: x-for heads (single + tuple) resolve their locals; RHS expressions stay in scope", async () => {
  const tmp = fs.mkdtempSync(path.join(os.tmpdir(), "lint-frontend-c2-"));
  try {
    const liveKey = Object.keys(ravnApp())[0];
    fs.writeFileSync(
      path.join(tmp, "index.html"),
      [
        `<template x-for="(t, i) in ${liveKey}()"></template>`, // t/i locals; RHS root key resolves
        `<div x-for="solo in missingForSrc()"></div>`, // solo local OK; RHS fn is the only ref
      ].join("\n") + "\n",
    );
    const { checked, unresolved } = await checkFlatNamespace(tmp);
    assert.ok(checked > 0, "the RHS expressions were actually checked");
    assert.equal(unresolved.length, 1, JSON.stringify(unresolved));
    assert.deepEqual([unresolved[0].id, unresolved[0].lines], ["missingForSrc", [2]]);
    // Loop locals must never surface as unresolved.
    for (const u of unresolved) assert.ok(!["t", "i", "solo"].includes(u.id), JSON.stringify(unresolved));
  } finally {
    fs.rmSync(tmp, { recursive: true, force: true });
  }
});

test("run(): fixture mode exits 1 on violations, 0 when clean; unknown flag is a usage error", async () => {
  const bad = fixtureTree({
    "modules/bad.ts": 'import { ravnApp } from "../app";\nexport function createBad(d) { return { a: null as any }; }\n',
  });
  const clean = fixtureTree({ "modules/good.ts": "export function createGood(d) { return d; }\n" });
  try {
    assert.equal(await run(["--root", bad]), 1, "violating fixture must exit 1");
    assert.equal(await run(["--root", clean]), 0, "clean fixture must exit 0");
    await assert.rejects(run(["--bogus"]), /unknown argument/, "bad flag is a usage error (exit-2 path)");
  } finally {
    fs.rmSync(bad, { recursive: true, force: true });
    fs.rmSync(clean, { recursive: true, force: true });
  }
});
