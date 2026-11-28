// Theme core (Phase 1 extraction from app.ts — frontend modularization epic):
// UI theme choice, persisted reader/writer, and light/dark/system resolution.
// Pure + LS helpers only — no DOM; the `.dark` class toggle on <html> and the
// prefers-color-scheme listener stay in the composition root (thin adapters).

import { safeStorage } from "./util";

/** localStorage key for the persisted UI theme choice (newest — always wins). */
export const LS_THEME = "ravn_theme";
/** Legacy key written/read alongside LS_THEME so pre-rename choices keep working. */
const LEGACY_LS_THEME = "ravn.theme";
/** Oldest legacy key (the app's original "crowban" project name). Read last as a
 *  fallback only: users whose ONLY persisted choice lives under this key must get
 *  the same resolved theme at boot as the index.html pre-paint script applies. */
export const CROWBAN_LEGACY_LS_THEME = "crowban.theme";

/** The full LS key set read in precedence order (newest first). This list MUST stay
 *  identical — keys AND order — to the inline pre-paint script in web/index.html;
 *  test/theme-consistency.test.ts enforces that. */
export const THEME_LS_KEYS: readonly string[] = [LS_THEME, LEGACY_LS_THEME, CROWBAN_LEGACY_LS_THEME];

/** UI theme choice. "system" (default) follows the OS prefers-color-scheme. */
export type ThemeMode = "light" | "dark" | "system";

export function isThemeMode(v: unknown): v is ThemeMode {
  return v === "light" || v === "dark" || v === "system";
}

/** Read the persisted theme choice in THEME_LS_KEYS precedence order (newest key
 *  wins); anything malformed or absent falls back to system. MUST read exactly the
 *  same keys, in the same order, as the inline pre-paint script in web/index.html —
 *  otherwise a legacy-only stored choice could resolve differently at boot than at
 *  first paint (flicker + wrong theme). Enforced by test/theme-consistency.test.ts. */
export function readStoredTheme(): ThemeMode {
  try {
    const raw = THEME_LS_KEYS.map((key) => safeStorage.getItem(key)).find((v) => v !== null);
    return isThemeMode(raw) ? raw : "system";
  } catch {
    return "system";
  }
}

/** Persist the theme choice under ALL current + legacy keys (so no surface that
 *  reads only an older key ever sees a stale value); storage failures (private
 *  mode) are non-fatal. */
export function persistTheme(mode: ThemeMode): void {
  try {
    for (const key of THEME_LS_KEYS) safeStorage.setItem(key, mode);
  } catch {
    /* private mode — non-fatal */
  }
}

/** Resolve whether the theme renders dark right now: explicit light/dark pin it;
 *  system follows the injected OS preference (the root reads it from
 *  window.matchMedia and passes `prefersSystemDark` in). */
export function resolveDark(mode: ThemeMode, prefersSystemDark: boolean): boolean {
  if (mode === "light") return false;
  if (mode === "dark") return true;
  return prefersSystemDark;
}
