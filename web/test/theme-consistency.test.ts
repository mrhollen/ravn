// Consistency guard: the inline PRE-PAINT theme script in web/index.html and the
// boot reader in web/src/theme.ts must read the EXACT same localStorage key set —
// same keys AND same precedence order (newest first). Drift between them is the
// crowban.theme bug class: a user whose only persisted choice lives under an old
// key gets the dark class at first paint but a different resolved theme once boot
// code runs (first-paint flicker + wrong theme). This test reads index.html from
// disk, extracts every localStorage.getItem(...) key from the pre-paint script in
// source order, and asserts deep equality with THEME_LS_KEYS from src/theme.ts.

import test from "node:test";
import assert from "node:assert/strict";
import fs from "node:fs";
import path from "node:path";
import { fileURLToPath } from "node:url";

import { CROWBAN_LEGACY_LS_THEME, LS_THEME, THEME_LS_KEYS } from "../src/theme.ts";

const __dirname = path.dirname(fileURLToPath(import.meta.url));
const INDEX_HTML = fs.readFileSync(path.resolve(__dirname, "../index.html"), "utf-8");

/** Keys the inline pre-paint <script> (bare tag, runs before first paint) reads,
 *  in source order. Only the bare `<script>` block matches — the module entry is
 *  loaded via `<script type="module" src=…>` and carries no inline theme logic. */
function prePaintScriptKeys(): string[] {
  const block = /<script>([\s\S]*?)<\/script>/.exec(INDEX_HTML);
  assert.ok(block, "pre-paint inline <script> block found in web/index.html");
  const src = block[1];
  assert.ok(
    src.includes("documentElement.classList.toggle"),
    "the pre-paint script is the one that toggles the dark class",
  );
  const keys: string[] = [];
  const re = /localStorage\.getItem\(\s*"([^"]+)"\s*\)/g;
  let m: RegExpExecArray | null;
  while ((m = re.exec(src)) !== null) keys.push(m[1]);
  return keys;
}

test("theme: pre-paint script and theme.ts read the identical key list (order included)", () => {
  const htmlKeys = prePaintScriptKeys();
  // The set must not silently shrink: pin every key that matters. If a future
  // migration drops a legacy key, it must be removed from BOTH sides AND from this
  // list — never left drifting on one side only.
  assert.ok(htmlKeys.length >= 3, `pre-paint script reads at least 3 keys, got: ${JSON.stringify(htmlKeys)}`);
  for (const key of [LS_THEME, "ravn.theme", CROWBAN_LEGACY_LS_THEME]) {
    assert.ok(
      htmlKeys.includes(key),
      `web/index.html pre-paint script must read "${key}" (reads ${JSON.stringify(htmlKeys)})`,
    );
  }
  // theme.ts side: the exported list covers exactly those keys…
  const tsKeys = [...THEME_LS_KEYS];
  for (const key of [LS_THEME, "ravn.theme", CROWBAN_LEGACY_LS_THEME]) {
    assert.ok(
      tsKeys.includes(key),
      `theme.ts THEME_LS_KEYS must include "${key}" (has ${JSON.stringify(tsKeys)})`,
    );
  }
  // …and both lists are IDENTICAL: same keys, same precedence order.
  assert.deepEqual(
    htmlKeys,
    tsKeys,
    `pre-paint script key list ${JSON.stringify(htmlKeys)} != theme.ts THEME_LS_KEYS ${JSON.stringify(tsKeys)}`,
  );
});
