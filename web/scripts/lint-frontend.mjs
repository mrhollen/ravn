#!/usr/bin/env node
// lint-frontend.mjs — dependency-light architecture lint for web/src.
//
// The frontend mirror of scripts/ci/lint.sh (the Go depguard step): a
// stdlib-only static scan that enforces the architecture rules in
// docs/FRONTEND_ARCHITECTURE.md §1–§4, §7 WITHOUT any new dependency
// (no eslint/prettier — the web stack is dependency-light by design,
// docs/TESTING.md §3).
//
// Rules:
//   A. Module architecture — scanned in web/src/modules/**/*.ts and
//      web/src/ui/**/*.ts (the "modules never reach the root" boundary):
//        A1  no import of the composition root (any relative specifier whose
//            final segment is `app` / `app.ts`). Dependency direction is
//            strictly outward: index.html → main.ts → app.ts → modules/*.
//        A2  no x-* Alpine directive string literals ("x-text", "x-show", …).
//            Modules know nothing about the template (FRONTEND_ARCHITECTURE
//            §1 "What a module is" rule c; §7 rule "no x-* anywhere"). Known
//            deviations (DOM selectors that target an element BY its Alpine
//            attribute) are allowlisted in KNOWN_XLIT_DEVIATIONS, same rules
//            as A3/B: only ever shrinks, stale entries fail.
//        A3  no data-testid string literals — the 229 testid anchors are
//            owned by index.html + E2E locators. (Known deviations are
//            allowlisted below, exactly like B — new ones always fail.)
//        A4  at most ONE top-level factory export per modules/*.ts file:
//            a single `export function createXxx` / `export const createXxx`.
//            Exporting other things (types, constants, pure helpers) is fine.
//   B. any-escape allowlist — scanned in EVERY web/src/**/*.ts (incl. the
//      root app.ts and flat cores): occurrences of `as any` / `: any` / `<any>`
//      outside ANY_ALLOWLIST fail the scan. The list only ever SHRINKS:
//        - a new escape = violation (add nothing — fix it, or if genuinely
//          unavoidable, document a file:line entry here with justification);
//        - an allowlisted line that no longer contains an escape = STALE
//          violation, so the list can never rot; deleting a line above an
//          entry shifts its number and flags both sides for reconciliation.
//      Comments and string contents are masked out before scanning (they are
//      not code), so prose like "has anything" or "(a as any)" in a docstring
//      is ignored while real escapes are caught.
//   C. Flat-namespace glue — parses web/index.html for every x-* attribute,
//      extracts the identifiers each expression references (bare scope lookups
//      only: property accesses after `.`, string contents, `$`-prefixed Alpine
//      magics, x-for loop locals and arrow parameters are excluded), and
//      asserts each one resolves against Object.keys(ravnApp()). Over-
//      approximation known & accepted: property keys of inline object literals
//      (`x-on="fn({k: v})"`) count as scope refs — no such pattern exists in
//      index.html today; if one lands, refine extractScopeRefs before it pings.
//      Runs in Node WITHOUT a browser: it imports src/app.ts the same way the
//      unit tests do (register-ts.mjs extensionless resolver + native type
//      stripping).
//      This is §3 constraint 2 ("extraction keeps ONE flat Alpine root
//      namespace") and §5 step 4 ("flat-namespace verification") as a gate:
//      a rename/drop of a bound name in ravnApp() that index.html still binds
//      fails here before it can break the template silently.
//
// Usage:
//   node --experimental-strip-types --import ./test/register-ts.mjs \
//        scripts/lint-frontend.mjs            # full scan (A + B + C) of web/src
//   … scripts/lint-frontend.mjs --root <dir>  # A + B against a fixture src dir
//                                             # (C needs the real app.ts — skipped)
// Exit codes: 0 = clean; 1 = violations found; 2 = tooling/usage error.
// Budget: < 5 s on the real repo (static scan ~0.1 s, rule C import ~0.3 s).

import fs from "node:fs";
import path from "node:path";
import process from "node:process";
import { fileURLToPath } from "node:url";

const __filename = fileURLToPath(import.meta.url);
const WEB_ROOT = path.resolve(path.dirname(__filename), ".."); // web/
const DEFAULT_SRC = path.join(WEB_ROOT, "src");

// ---------------------------------------------------------------------------
// Source transform: length-preserving comment/string masking.
//
// A stack scanner (code / line-comment / block-comment / 'string' / "string" /
// template-literal with ${} interpolation / regex literal) that emits the
// input verbatim or as spaces, one output char per input char, so every match
// position in the transformed text maps 1:1 back to file offsets and line
// numbers. String SPANS (quote-inclusive, code-state literals) are recorded so
// the module rules can inspect literal contents. Regex literals get their own
// state because this codebase has quote-bearing patterns like
// `.replace(/'/g, ...)` — without it, every later offset desyncs (`/` is
// classified via the standard previous-significant-token heuristic).
// ---------------------------------------------------------------------------

// `/` ambiguity: after these tokens a `/` starts a regex literal (standard
// "previous significant token" heuristic); after an identifier/number/closing
// bracket it is division. Regexes matter because this codebase has patterns
// like `.replace(/'/g, ...)` — their quote chars must not look like string
// starts or every later offset desyncs.
const REGEX_PRECEDING_CHARS = new Set(["(", ",", "=", ":", "[", "!", "&", "|", "?", "{", "}", ";", "~", "^", "%"]);
const REGEX_PRECEDING_WORDS = new Set([
  "return", "typeof", "instanceof", "in", "of", "new", "delete", "void",
  "do", "else", "case", "throw", "yield", "await", "extends",
]);

/** transform(src, { maskComments, maskStrings }) -> { text, spans } */
export function transformSource(src, { maskComments = true, maskStrings = false } = {}) {
  const out = new Array(src.length);
  const spans = [];
  // stack entries: { type, depth? } — top is the current context.
  const stack = [{ type: "code" }];
  let spanStart = -1;
  let lastSig = ""; // last significant char emitted in code state
  let lastWord = ""; // last completed identifier/keyword token in code state

  const blank = (i) => { out[i] = i < src.length && src[i] === "\n" ? "\n" : " "; };

  for (let i = 0; i < src.length; i++) {
    const c = src[i];
    const top = stack[stack.length - 1];

    if (top.type === "linecomment") {
      blank(i); // keeps the terminating \n so offsets/lines map 1:1
      if (c === "\n") stack.pop();
      continue;
    }
    if (top.type === "blockcomment") {
      if (c === "*" && src[i + 1] === "/") { blank(i); blank(i + 1); i++; stack.pop(); }
      else blank(i);
      continue;
    }
    if (top.type === "regex") {
      // regex literal body: [..] classes don't terminate it, \ escapes.
      if (c === "\\") { blank(i); if (src[i + 1] !== undefined) { blank(i + 1); i++; } continue; }
      if (c === "[") top.inClass = true;
      else if (c === "]" && top.inClass) top.inClass = false;
      else if (c === "/" && !top.inClass) {
        blank(i); stack.pop(); lastSig = "/"; lastWord = ""; // regex = value token
        while (i + 1 < src.length && /[gimsuy]/.test(src[i + 1])) { i++; out[i] = " "; } // flags: length-preserving blanks
        continue;
      }
      blank(i);
      continue;
    }
    if (top.type === "sq" || top.type === "dq" || top.type === "tpl") {
      if (maskStrings) blank(i);
      else out[i] = c;
      if (c === "\\" && src[i + 1] !== undefined) { if (maskStrings) blank(i + 1); else out[i + 1] = src[i + 1]; i++; continue; }
      const closes = top.type === "sq" ? "'" : top.type === "dq" ? '"' : "`";
      if (c === closes) {
        stack.pop(); spans.push({ start: spanStart, end: i + 1 }); spanStart = -1;
        lastSig = c; lastWord = ""; // a string is a value token for `/` class
        continue;
      }
      if (top.type === "tpl" && c === "$" && src[i + 1] === "{") {
        // interpolation is code: its own strings/comments are handled there.
        // Both `$` and `{` must be emitted or the output loses one char per
        // interpolation and every later offset desyncs.
        out[i] = maskStrings ? " " : c;
        out[i + 1] = maskStrings ? " " : "{"; i++;
        stack.push({ type: "interp", depth: 1 });
        continue;
      }
      continue;
    }
    if (top.type === "interp") {
      if (c === "{") top.depth++;
      else if (c === "}") { top.depth--; if (top.depth === 0) { stack.pop(); out[i] = c; lastSig = "}"; continue; } }
      // fall through: interpolation content is scanned as code below.
    }

    // code / interp content:
    if (c === "/" && src[i + 1] === "/") { blank(i); blank(i + 1); i++; stack.push({ type: "linecomment" }); continue; }
    if (c === "/" && src[i + 1] === "*") { blank(i); blank(i + 1); i++; stack.push({ type: "blockcomment" }); continue; }
    if (c === "/") {
      const looksLikeRegex = lastSig === "" || REGEX_PRECEDING_CHARS.has(lastSig) || REGEX_PRECEDING_WORDS.has(lastWord);
      if (looksLikeRegex) { blank(i); stack.push({ type: "regex" }); continue; }
    }
    if (c === "'" || c === '"' || c === "`") {
      spanStart = i;
      out[i] = maskStrings ? " " : c;
      stack.push({ type: c === "'" ? "sq" : c === '"' ? "dq" : "tpl" });
      continue;
    }
    out[i] = c;
    // Track the previous significant token for `/` classification in code and
    // interp state alike (top-level words can't leak into a later decision).
    if (top.type === "code" || top.type === "interp") {
      if (/[A-Za-z0-9_$]/.test(c)) lastWord += c;
      else { lastWord = ""; lastSig = c; }
    }
  }
  return { text: out.join(""), spans };
}

/** Line number (1-based) of an offset in a length-preserved transform. */
function lineOf(text, pos) {
  let line = 1;
  for (let i = 0; i < pos && i < text.length; i++) if (text[i] === "\n") line++;
  return line;
}

/** Recursively list every .ts file under dir as slash-separated relative paths. */
export function walkTsFiles(dir) {
  const out = [];
  const walk = (d, rel) => {
    for (const e of fs.readdirSync(d, { withFileTypes: true })) {
      const sub = rel ? `${rel}/${e.name}` : e.name;
      if (e.isDirectory()) walk(path.join(d, e.name), sub);
      else if (e.isFile() && e.name.endsWith(".ts")) out.push(sub);
    }
  };
  if (fs.existsSync(dir)) walk(dir, "");
  return out.sort();
}

// ---------------------------------------------------------------------------
// Rule A — module architecture (web/src/modules/**/*.ts + web/src/ui/**/*.ts).
// ---------------------------------------------------------------------------

/** Known data-testid literals in modules/ (rule A3) — same allowlist rules as
 *  ANY_ALLOWLIST below: only ever shrinks; a stale entry fails. These are DOM
 *  focus selectors (query / openDialog initialSelector), not template anchors,
 *  and they predate this guardrail; each should move to an injected seam
 *  (precedent: modules/menus.ts testid lambdas). NEW data-testid literals
 *  elsewhere always fail. */
export const KNOWN_TESTID_DEVIATIONS = [
  { file: "modules/bootstrap.ts", line: 213, why: "boot-retry-btn focus selector after boot failure — module owns retryBoot; should be an injected seam" },
  { file: "modules/detail.ts", line: 227, why: "detail-close-btn as openDialog() initialSelector — dialog focus hook; should ride a DetailDeps seam" },
  { file: "modules/detail.ts", line: 239, why: "detail-retry-btn querySelector after load failure — same; seam pending" },
];

/** Known x-* directive literals in modules/ (rule A2) — same allowlist rules
 *  as below: only ever shrinks; a stale entry fails. These are DOM focus
 *  selectors that target an element BY its Alpine attribute; each should move
 *  to an injected seam. NEW x-* literals anywhere else always fail. */
export const KNOWN_XLIT_DEVIATIONS = [
  { file: "modules/new-task.ts", line: 93, why: "input[x-model=\"newTask.title\"] — CSS attribute-selector focus target for the first form field; should ride an injected seam like the testid selectors" },
];

/** Stale check for a known-deviation list: entries whose file exists in the
 *  scanned tree but no longer carries the literal on that line. */
function staleDeviationViolations(list, matched, filesPresent, rule) {
  const out = [];
  for (const e of [...list].sort((a, b) => (a.file + a.line).localeCompare(b.file + b.line))) {
    if (!filesPresent.has(e.file)) continue; // phantom entries: nothing to reconcile
    if (!matched.some((m) => m.file === e.file && m.line === e.line)) {
      out.push({ rule, file: e.file, line: e.line, detail: `STALE known-deviation entry — the literal is gone from this line; delete the entry` });
    }
  }
  return out;
}

/** Rule A over one src root. Returns [{ rule, file, line, detail }]. */
export function checkModuleArch(srcDir) {
  const violations = [];
  const xlitMatches = []; // { file, line } — every x-* literal actually found
  const testidMatches = []; // { file, line } — every data-testid literal found
  const filesPresent = new Set();

  for (const rel of walkTsFiles(srcDir)) {
    if (!rel.startsWith("modules/") && !rel.startsWith("ui/")) continue;
    filesPresent.add(rel);
    const full = path.join(srcDir, rel.split("/").join(path.sep));
    const { text, spans } = transformSource(fs.readFileSync(full, "utf-8"), { maskComments: true, maskStrings: false });

    for (const sp of spans) {
      const content = text.slice(sp.start + 1, sp.end - 1); // strip quotes
      const line = lineOf(text, sp.start);

      // A1 — no import of the composition root from modules/ui.
      if (/^\.{1,2}(\/|$)/.test(content)) {
        const lastSeg = content.split("/").pop();
        if (lastSeg === "app" || lastSeg === "app.ts") {
          violations.push({ rule: "A1", file: rel, line, detail: `imports composition root "${content}" — dependency direction is outward only (app.ts → modules/*, never back)` });
          continue;
        }
      }

      // A2 — no x-* Alpine directive string literals.
      for (const m of content.matchAll(/\bx-[a-z][a-zA-Z0-9-]*/g)) {
        xlitMatches.push({ file: rel, line });
        const known = KNOWN_XLIT_DEVIATIONS.some((e) => e.file === rel && e.line === line);
        if (!known) violations.push({ rule: "A2", file: rel, line, detail: `x-* directive literal "${m[0]}" — modules/ui must not reference template directives` });
      }

      // A3 — no data-testid literals (unless known-deviation allowlisted).
      if (/data-testid/.test(content)) {
        testidMatches.push({ file: rel, line });
        const known = KNOWN_TESTID_DEVIATIONS.some((e) => e.file === rel && e.line === line);
        if (!known) violations.push({ rule: "A3", file: rel, line, detail: `data-testid literal — testid anchors are owned by index.html + E2E; use an injected seam` });
      }
    }

    // A4 — at most one top-level createXxx factory export per modules/*.ts.
    if (rel.startsWith("modules/")) {
      const factories = [...text.matchAll(/(?:^|\n)\s*export\s+(?:function|const)\s+(create[A-Za-z0-9_$]+)/g)].map((m) => m[1]);
      if (factories.length > 1) {
        violations.push({ rule: "A4", file: rel, line: 0, detail: `${factories.length} top-level factory exports (${factories.join(", ")}) — one createXxx per modules/*.ts file; split the file or demote the extras` });
      }
    }
  }

  violations.push(...staleDeviationViolations(KNOWN_XLIT_DEVIATIONS, xlitMatches, filesPresent, "A2"));
  violations.push(...staleDeviationViolations(KNOWN_TESTID_DEVIATIONS, testidMatches, filesPresent, "A3"));
  return violations;
}

// ---------------------------------------------------------------------------
// Rule B — any-escape allowlist (every web/src/**/*.ts).
// ---------------------------------------------------------------------------

/** Documented `as any` / `: any` / `<any>` escape sites. Keyed by file (slash-
 *  relative to the src root) + line in the CURRENT tree. Rules (mirror of
 *  web/test/file-size.test.ts allowlist discipline):
 *   - a NEW unlisted escape fails the scan — fix it; do not grow the list;
 *   - an entry whose line no longer contains an escape is STALE and fails —
 *     delete (or re-pin) it in the same commit that removed/moved the site;
 *   - every entry names WHY the cast exists today, so a future fixer sees
 *     the intended removal path. Several of these are already fixable
 *     (e.g. narrowing `catch (err: any)` to unknown/Error) — they stay here
 *     only because this guardrail must not change web/src code. */
export const ANY_ALLOWLIST = [
  { file: "sort.ts", line: 130, why: "TaskSummary rows carry no completed_at; a detail-shaped row can flow through the Done comparator post-optimistic-move (docstring :126) — typed accessor pending" },
  { file: "sort.ts", line: 131, why: "same as sort.ts:130, for operand b" },
  { file: "realtime.ts", line: 181, why: "formatEventDetail parses untyped server JSON wire blobs (before/after) — shape is server-defined; typed diff walk pending" },
  { file: "realtime.ts", line: 182, why: "same as realtime.ts:181, for the after-blob" },
  { file: "app.ts", line: 3590, why: "copiedArtifactTimer init null over a Timeout|number union — needs a unified timer-id type (cf. refresh.ts TimerApi seam)" },
  { file: "app.ts", line: 4071, why: "Alpine $watch is absent from alpinejs.d.ts (AlpineApi.data takes unknown); SSR-guarded no-op under node:test" },
  { file: "modules/bootstrap.ts", line: 103, why: "setInterval id type is number|Timeout across envs; .unref() only exists on Node timers — guarded cast pending unified TimerId typing" },
  { file: "modules/bootstrap.ts", line: 104, why: "same as modules/bootstrap.ts:103 (the call itself)" },
  { file: "modules/sse.ts", line: 149, why: "sseDisconnectedTimer setTimeout id type is number|object across envs — null init pending TimerId typing" },
  { file: "modules/artifacts.ts", line: 259, why: "catch (err: any) reads err.message off an unknown error — narrow to Error (unknown catch); already fixable" },
];

const ANY_PATTERNS = [
  { re: /\bas\s+any\b/g, name: "as any" },
  { re: /:\s*any\b/g, name: ": any" },
  { re: /<any>/g, name: "<any>" },
];

/** Rule B over one src root. Returns { escapes, files, phantoms, violations }
 *  where escapes is the map file -> sorted lines actually found, files the set
 *  of scanned .ts paths, phantoms the allowlist entries whose file is absent
 *  from the tree (only reportable in full-repo mode — a fixture naturally has
 *  none of the real files), and violations new (unlisted) escapes plus stale
 *  entries (file present, escape gone). */
export function checkAnyEscapes(srcDir) {
  const scanned = walkTsFiles(srcDir);
  const escapes = new Map(); // relFile -> sorted lines actually found
  for (const rel of scanned) {
    const full = path.join(srcDir, rel.split("/").join(path.sep));
    // Code-only view: comments AND string contents masked out.
    const { text } = transformSource(fs.readFileSync(full, "utf-8"), { maskComments: true, maskStrings: true });
    const lines = new Set();
    for (const { re } of ANY_PATTERNS) {
      re.lastIndex = 0;
      let m;
      while ((m = re.exec(text))) lines.add(lineOf(text, m.index));
    }
    if (lines.size > 0) escapes.set(rel, [...lines].sort((a, b) => a - b));
  }

  const violations = [];
  for (const [rel, lines] of [...escapes.entries()].sort()) {
    for (const line of lines) {
      if (!ANY_ALLOWLIST.some((e) => e.file === rel && e.line === line)) {
        violations.push({ rule: "B", file: rel, line, detail: `new 'any' escape — type it properly; do NOT grow ANY_ALLOWLIST` });
      }
    }
  }
  const files = new Set(scanned);
  const phantoms = [];
  for (const e of [...ANY_ALLOWLIST].sort((a, b) => (a.file + a.line).localeCompare(b.file + b.line))) {
    if (!files.has(e.file)) { phantoms.push(e); continue; } // reconciled by the caller in full mode only
    if (!escapes.get(e.file)?.includes(e.line)) {
      const actual = (escapes.get(e.file) ?? []).join(", ") || "none";
      violations.push({ rule: "B", file: e.file, line: e.line, detail: `STALE allowlist entry — no escape on this line anymore (actual lines in file: ${actual}); delete or re-pin the entry` });
    }
  }
  return { escapes, files, phantoms, violations };
}

// ---------------------------------------------------------------------------
// Rule C — flat-namespace glue (index.html bindings vs Object.keys(ravnApp())).
// ---------------------------------------------------------------------------

/** Identifiers that can appear in template expressions without being a
 *  ravnApp() key: Alpine $magics, JS keywords/literals/globals, and `app`
 *  itself (the Alpine.data name registered by main.ts, not a root field). */
const FLAT_NS_DENY = new Set([
  "$data", "$event", "$refs", "$store", "$root", "$el", "$nextTick", "$watch", "$forceUpdate", "$id", "$persist", "$bindable", "$anchor",
  "true", "false", "null", "undefined", "typeof", "instanceof", "void", "delete", "new", "in", "of",
  "if", "else", "for", "while", "do", "switch", "case", "break", "continue", "return", "throw", "try", "catch", "finally",
  "const", "let", "var", "function", "class", "extends", "super", "this", "await", "yield", "async", "static", "import", "export",
  "app",
  "Math", "Date", "String", "Number", "Boolean", "Object", "Array", "Set", "Map", "JSON", "Promise", "Error", "RegExp", "Symbol", "BigInt",
  "parseInt", "parseFloat", "isNaN", "encodeURIComponent", "decodeURIComponent", "atob", "btoa",
  "console", "window", "document", "localStorage", "sessionStorage", "navigator", "location", "history",
  "URL", "URLSearchParams", "Event", "CustomEvent", "HTMLElement", "Node", "MutationObserver",
  "requestAnimationFrame", "cancelAnimationFrame", "setTimeout", "clearTimeout", "setInterval", "clearInterval",
  "structuredClone", "alert", "confirm", "prompt", "getComputedStyle", "CSS", "Image",
]);

/** Directives whose attribute value is NOT a JS expression (class lists,
 *  selectors, ref names) — their values are not scope references. */
const NON_EXPR_DIRECTIVES = new Set(["x-transition", "x-ref", "x-teleport", "x-cloak"]);

/** Bare scope references in an Alpine expression: identifier occurrences that
 *  are not property accesses (no preceding `.`), not string contents, not `$`
 *  magics; x-for loop locals and arrow parameters are excluded. */
export function extractScopeRefs(value) {
  const refs = new Set();
  const locals = new Set();
  // Strip arrow-parameter declarations (both `(p, q) =>` and bare `id =>`).
  let v = value.replace(/\(([^()]*)\)\s*=>/g, (_w, params) => {
    for (const p of params.split(",")) if (/^[A-Za-z_$][\w$]*$/.test(p.trim())) locals.add(p.trim());
    return " ";
  });
  v = v.replace(/([A-Za-z_$][\w$]*)\s*=>/g, (_w, id) => { locals.add(id); return " "; });

  for (let i = 0; i < v.length; i++) {
    const c = v[i];
    if (c === '"' || c === "'" || c === "`") {
      i++;
      while (i < v.length && v[i] !== c) { if (v[i] === "\\") i++; i++; }
      continue;
    }
    if (/[A-Za-z_$]/.test(c)) {
      let j = i;
      while (j < v.length && /[\w$]/.test(v[j])) j++;
      const id = v.slice(i, j);
      let k = i - 1;
      while (k >= 0 && /\s/.test(v[k])) k--;
      if (!(k >= 0 && v[k] === ".") && !id.startsWith("$")) refs.add(id);
      i = j;
    }
  }
  for (const t of locals) refs.delete(t);
  return refs;
}

/** Parse an x-for value into its loop locals + the in-scope RHS expression.
 *  Alpine forms: `item in expr`, `item as alias in expr` (rare), and the
 *  two-variable tuple `(item, index) in expr`. Returns null when no head is
 *  recognized (then the whole value stays an expression). */
function parseXFor(value) {
  const im = value.match(/^\s*(?:\(([^()]+)\)|([A-Za-z_$][\w$]*))\s+(?:as\s+|in\b)/);
  if (!im) return null;
  const names = (im[1] ?? im[2]).split(",").map((s) => s.trim()).filter(Boolean);
  return { locals: new Set(names), rhs: value.slice(im[0].length) };
}

/** Collect every x-* attribute with a value in an HTML document:
 *  [{ name, value, line }] — attribute-name-level matching only (class strings
 *  like `max-w-full` never match because `\bx-…=` requires a word boundary and
 *  an immediate `=`). */
export function collectXAttributes(html) {
  const attrs = [];
  const re = /(^|\s)x-([a-zA-Z]+)((?::[\w.-]+)*)\s*=\s*(["'])([\s\S]*?)\4/g;
  let m;
  while ((m = re.exec(html))) {
    attrs.push({ name: `x-${m[2]}${m[3] || ""}`, value: m[5], line: html.slice(0, m.index).split("\n").length });
  }
  return attrs;
}

/** Rule C. Returns { checked, unresolved } — unresolved entries are
 *  [{ id, lines:[…], sample }] for identifiers no root key provides. */
export async function checkFlatNamespace(webRoot = WEB_ROOT) {
  const html = fs.readFileSync(path.join(webRoot, "index.html"), "utf-8");
  // Import the composition root exactly like the unit tests do (native type
  // stripping + test/register-ts.mjs resolver are already active under npm).
  let mod;
  try {
    mod = await import(new URL("../src/app.ts", import.meta.url).href);
  } catch (err) {
    throw new Error(
      `rule C cannot import web/src/app.ts (${err.message}) — run via "npm run lint:frontend"` +
        ` so type stripping is enabled`,
    );
  }
  const rootKeys = new Set(Object.keys(mod.ravnApp()));

  // x-for loop locals, collected over the whole document (scope is an
  // over-approximation — a local declared anywhere may shadow in its branch).
  const forLocals = new Set();
  const attrs = collectXAttributes(html);
  for (const a of attrs) {
    if (!a.name.startsWith("x-for")) continue;
    const xf = parseXFor(a.value);
    if (xf) for (const n of xf.locals) forLocals.add(n);
  }

  const unresolved = new Map(); // id -> { lines:Set, sample }
  let checked = 0;
  for (const a of attrs) {
    const base = a.name.split(":")[0];
    if (NON_EXPR_DIRECTIVES.has(base)) continue;
    let v = a.value;
    if (base === "x-for") {
      const xf = parseXFor(v);
      if (xf) v = xf.rhs; // only the RHS expression is in scope
    }
    for (const id of extractScopeRefs(v)) {
      checked++;
      if (!rootKeys.has(id) && !FLAT_NS_DENY.has(id) && !forLocals.has(id)) {
        if (!unresolved.has(id)) unresolved.set(id, { lines: new Set(), sample: a.name });
        const u = unresolved.get(id);
        u.lines.add(a.line);
      }
    }
  }

  const out = [...unresolved.entries()].sort((a, b) => a[0].localeCompare(b[0])).map(([id, u]) => ({
    id, lines: [...u.lines].sort((x, y) => x - y), sample: u.sample,
  }));
  return { checked, attrs: attrs.length, unresolved: out };
}

// ---------------------------------------------------------------------------
// CLI.
// ---------------------------------------------------------------------------

function parseArgs(argv) {
  const args = { root: null };
  for (let i = 0; i < argv.length; i++) {
    if (argv[i] === "--root") { args.root = argv[++i]; }
    else throw new Error(`unknown argument "${argv[i]}" (supported: --root <dir>)`);
  }
  return args;
}

export async function run(argv = process.argv.slice(2)) {
  const args = parseArgs(argv);
  const srcDir = args.root ? path.resolve(args.root) : DEFAULT_SRC;
  if (!fs.existsSync(srcDir)) { console.error(`lint-frontend: src root not found: ${srcDir}`); return 2; }

  let failures = [];
  const t0 = Date.now();

  // A — module architecture.
  const archViolations = checkModuleArch(srcDir);
  failures.push(...archViolations);
  const moduleFiles = walkTsFiles(srcDir).filter((f) => f.startsWith("modules/") || f.startsWith("ui/"));
  console.log(`[A] module architecture: ${moduleFiles.length} files under modules/ + ui/ — ${archViolations.length} violation(s)`);

  // B — any-escape allowlist.
  const { escapes, phantoms, violations: anyViolations } = checkAnyEscapes(srcDir);
  failures.push(...anyViolations);
  // Phantom entries (allowlisted file absent from the tree) are only a real
  // error when scanning the actual web/src — a fixture tree legitimately has
  // none of those files.
  if (!args.root) {
    for (const e of phantoms) {
      failures.push({ rule: "B", file: e.file, line: e.line, detail: `allowlist entry for nonexistent file "${e.file}" — typo or deleted file; delete the entry` });
    }
  }
  const escLines = [...escapes.values()].reduce((n, l) => n + l.length, 0);
  console.log(`[B] any-escapes: ${escLines} site(s) in ${escapes.size} file(s), ${ANY_ALLOWLIST.length} allowlisted — ${anyViolations.length + (args.root ? 0 : phantoms.length)} violation(s)`);

  // C — flat namespace (real repo only; fixtures have no index.html/app.ts).
  let flatSummary = "skipped (fixture mode via --root)";
  if (!args.root) {
    try {
      const { checked, attrs, unresolved } = await checkFlatNamespace();
      flatSummary = `${checked} scope reference(s) across ${attrs} x-* attribute(s)`;
      for (const u of unresolved) {
        failures.push({ rule: "C", file: "index.html", line: u.lines[0], detail: `binding "${u.id}" (first at ${u.sample}, index.html:${u.lines.join(", ")}) does not resolve against Object.keys(ravnApp()) — re-add the key or fix the template` });
      }
    } catch (err) {
      console.error(`[C] flat-namespace check failed to run: ${err.message}`);
      return 2;
    }
  }
  console.log(`[C] flat namespace: ${flatSummary}${args.root ? "" : ` — ${failures.filter((f) => f.rule === "C").length} violation(s)`}`);

  if (failures.length > 0) {
    console.error(`\nlint-frontend: FAIL — ${failures.length} violation(s):`);
    for (const f of failures) console.error(`  [${f.rule}] web/src/${f.file}${f.line ? `:${f.line}` : ""} — ${f.detail}`);
    return 1;
  }
  console.log(`\nlint-frontend: PASS (${srcDir === DEFAULT_SRC ? "web/src" : srcDir}, ${((Date.now() - t0) / 1000).toFixed(2)}s)`);
  return 0;
}

const isMain = (() => {
  try {
    return process.argv[1] && path.resolve(process.argv[1]) === __filename;
  } catch {
    return false;
  }
})();

if (isMain) {
  run().then((code) => { process.exitCode = code; }).catch((err) => {
    console.error(`lint-frontend: ${err.message}`);
    process.exitCode = 2;
  });
}
