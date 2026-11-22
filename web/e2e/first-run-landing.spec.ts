// First-run landing experience — end-to-end against the REAL ravn-server binary.
//
// A first-time visitor's boot lands on one of three branded states, all driven
// by boot state (NO new route):
//
//   A — TOKEN-REQUIRED server, no stored credential: the boot projects fetch 401s;
//       the branded SIGN-IN LANDING (data-testid=landing-auth) renders IN PLACE of
//       the generic Retry card and hides the board shell behind it. Its two buttons
//       open the EXISTING auth modal on the login / token tab respectively; saving
//       the token resumes boot through the unchanged auth.ts flow into the empty state.
//   B — Auth OFF, genuinely empty server: the branded ZERO-PROJECTS state
//       (data-testid=landing-empty) renders with a "Create your first project" CTA
//       that opens the EXISTING new-project bar below the header.
//   C — Transient network failure (no 401): the EXISTING boot-error Retry card
//       must keep working exactly as before — the sign-in landing must NOT appear.
//
// Isolation: every test needs a FRESH database (an empty first-run is global
// state), so each opts into the fixtures' test-scoped `isolatedServer` (a
// dedicated ravn-server + temp DB, torn down after the test). Scenario A adds
// RAVN_TOKEN via `test.use({ isolatedServerEnv })`; B and C run it with auth OFF.
// Browser-side isolation comes for free from Playwright's default per-test
// context (no stored ravn_token). Project names use randomUUID() — never assume
// shared DB state.
import { randomUUID } from 'node:crypto';
import { test, expect } from './fixtures';
import type { Page } from '@playwright/test';
import { expectProjectSelected } from './helpers';

/** Track console errors / unhandled page errors for the afterEach assertion.
 *  `allow401` whitelists the resource error Chrome logs for the deliberate
 *  boot-401 (token-required first visit); `allowAbortedProjectsFetch` whitelists
 *  the net::ERR_FAILED from the deliberately aborted fetch in scenario C. */
function trackErrors(
  page: Page,
  errors: string[],
  opts: { allow401?: boolean; allowAbortedProjectsFetch?: boolean } = {},
): void {
  page.on('console', (msg) => {
    if (msg.type() !== 'error') return;
    const t = msg.text();
    if (opts.allow401 && t.includes('status of 401')) return;
    if (opts.allowAbortedProjectsFetch && t.includes('net::ERR_FAILED')) return;
    errors.push(`[console.error] ${t}`);
  });
  page.on('pageerror', (err) => {
    errors.push(`[uncaught pageerror] ${err.message}`);
  });
}

// --------------------------------------------------------------------------- Scenario A — token-required boot 401
const TOKEN = 'first-run-landing-e2e-token';

test.describe('First-run sign-in landing (token required)', () => {
  // Dedicated per-test server in TOKEN-REQUIRED mode: a fresh visitor's boot
  // fetch gets 401 and the app answers with the branded sign-in landing.
  test.use({ isolatedServerEnv: { RAVN_TOKEN: TOKEN } });

  let uncaught: string[] = [];

  test.beforeEach(async ({ page }) => {
    uncaught = [];
    trackErrors(page, uncaught, { allow401: true });
  });

  test.afterEach(async () => {
    expect(uncaught).toEqual([]); // dedicated server + temp DB torn down by the fixture
  });

  test('landing-auth replaces the Retry card; buttons open the modal tabs; token save boots into the empty state and creates the first project', async ({
    page,
    isolatedServer,
  }) => {
    const base = isolatedServer.url; // dedicated per-test token-required server (fresh DB)

    await page.goto(base);
    await expect(page).toHaveTitle('Rävn');

    // State A — the branded sign-in landing is up and the board shell is hidden.
    const landing = page.getByTestId('landing-auth');
    await expect(landing).toBeVisible();
    await expect(landing.getByRole('heading', { name: 'Rävn', exact: true })).toBeVisible(); // wordmark
    await expect(landing.getByText('Sign in to your Rävn board.', { exact: true })).toBeVisible();
    await expect(page.getByTestId('project-select')).not.toBeVisible(); // header hidden behind it
    // The generic Retry card must be SUPERSEDED, not stacked on.
    await expect(page.getByTestId('boot-error')).not.toBeVisible();

    // The existing boot-401 flow still auto-opens the auth modal (on the token
    // tab) on top of the landing; close it to expose the landing's buttons.
    const authModal = page.locator('#cb-auth-modal');
    await expect(authModal).toBeVisible(); // auto-opened by the boot 401 (no stored credential)
    await authModal.locator('button[aria-label="Close"]').click();
    await expect(authModal).toBeHidden();

    // "Sign in" opens the EXISTING modal on the LOGIN tab.
    await page.getByTestId('landing-auth-signin-btn').click();
    await expect(authModal).toBeVisible();
    await expect(page.getByTestId('auth-tab-login')).toHaveAttribute('aria-selected', 'true');
    await authModal.locator('button[aria-label="Close"]').click();
    await expect(authModal).toBeHidden();

    // "Use API token" opens it on the TOKEN tab; saving a valid token resumes boot.
    await page.getByTestId('landing-auth-token-btn').click();
    await expect(authModal).toBeVisible();
    await expect(page.getByTestId('auth-tab-token')).toHaveAttribute('aria-selected', 'true');
    await authModal.locator('input[type="password"]').fill(TOKEN);
    await authModal.getByRole('button', { name: 'Save token' }).click();
    await expect(authModal).toBeHidden();

    // Boot continued with a valid credential: the landing cleared (BOTH flags),
    // and with zero projects the branded empty state is up — board shell restored.
    await expect(page.getByTestId('landing-auth')).not.toBeVisible();
    await expect(page.getByTestId('boot-error')).not.toBeVisible();
    await expect(page.getByTestId('project-select')).toBeEnabled(); // header back
    const empty = page.getByTestId('landing-empty');
    await expect(empty).toBeVisible();
    await expect(page.getByText('No projects yet.', { exact: true })).toBeVisible();

    // The empty-boot continuation auto-opens the new-project bar (pre-existing);
    // dismiss it, then prove the CTA re-opens the SAME existing bar.
    const nameInput = page.locator('#cb-new-project-name-input');
    await expect(nameInput).toBeVisible();
    await page.getByRole('button', { name: 'Cancel' }).click();
    await expect(nameInput).toBeHidden();

    await page.getByTestId('landing-empty-create-btn').click();
    await expect(nameInput).toBeVisible();
    await expect(nameInput).toBeFocused(); // openNewProject focuses the name field

    // Create a uniquely-named project through the existing form.
    const projectName = `Landing Project ${randomUUID()}`;
    await nameInput.fill(projectName);
    await page.getByRole('button', { name: 'Create project' }).click();

    // The board renders with the new project selected — first run complete.
    await expectProjectSelected(page, projectName);
    await expect(page.getByTestId('landing-empty')).not.toBeVisible(); // a project exists now
    const todoCol = page.locator('section', { has: page.getByRole('heading', { name: 'To Do' }) });
    await expect(todoCol).toBeVisible();
  });
});

// --------------------------------------------------------------------------- Scenarios B + C — auth off, fresh DB
test.describe('First-run empty state and transient-failure Retry (auth off)', () => {
  let uncaught: string[] = [];

  test.beforeEach(async ({ page }) => {
    uncaught = [];
    // C's test title carries "transient network failure" so the console
    // whitelisting below can be scoped to it (mirrors board.spec.ts).
    const t = test.info().title;
    trackErrors(page, uncaught, { allowAbortedProjectsFetch: t.includes('transient network failure') });
  });

  test.afterEach(async () => {
    expect(uncaught).toEqual([]); // dedicated server + temp DB torn down by the fixture
  });

  test('empty first-run boots straight to the branded empty state and the CTA opens the new-project bar', async ({
    page,
    isolatedServer,
  }) => {
    const base = isolatedServer.url; // dedicated per-test server (fresh DB, auth OFF)

    await page.goto(base);
    await expect(page).toHaveTitle('Rävn');

    // No credential needed: NO sign-in landing, NO boot error — the branded
    // zero-project state renders directly with the board shell intact.
    await expect(page.getByTestId('landing-auth')).not.toBeVisible();
    await expect(page.getByTestId('boot-error')).not.toBeVisible();
    const empty = page.getByTestId('landing-empty');
    await expect(empty).toBeVisible();
    // The "Rävn" wordmark is decorative (aria-hidden <p>) — branding only; the
    // page heading stays the header's sr-only h1.
    await expect(empty.locator('p', { hasText: 'Rävn' })).toHaveAttribute('aria-hidden', 'true');
    await expect(page.getByText('No projects yet.', { exact: true })).toBeVisible();
    await expect(page.getByTestId('project-select')).toBeEnabled();

    // The empty-boot continuation auto-opens the new-project bar (pre-existing);
    // dismiss it, then prove the CTA opens it and focuses the name field.
    const nameInput = page.locator('#cb-new-project-name-input');
    await expect(nameInput).toBeVisible();
    await page.getByRole('button', { name: 'Cancel' }).click();
    await expect(nameInput).toBeHidden();

    await page.getByTestId('landing-empty-create-btn').click();
    await expect(nameInput).toBeVisible();
    await expect(nameInput).toBeFocused();
  });

  test('transient network failure keeps the generic Retry card and never shows the sign-in landing', async ({
    page,
    isolatedServer,
  }) => {
    const base = isolatedServer.url; // dedicated per-test server (fresh DB, auth OFF)

    // Deliberately abort the projects fetch to simulate a network glitch — NOT
    // a 401, so the sign-in landing must stay out of the picture.
    await page.route(`${base}/api/v1/projects`, (route) => route.abort());
    await page.goto(base);
    await expect(page).toHaveTitle('Rävn');

    // The EXISTING boot-error Retry card is up, unchanged…
    await expect(page.getByTestId('boot-error')).toBeVisible();
    await expect(page.getByTestId('boot-retry-btn')).toBeVisible();
    // …and the sign-in landing must NOT appear for a non-401 failure.
    await expect(page.getByTestId('landing-auth')).not.toBeVisible();

    // Recovery: unroute, Retry → boot succeeds against the empty DB.
    await page.unroute(`${base}/api/v1/projects`);
    await page.getByTestId('boot-retry-btn').click();
    await expect(page.getByTestId('boot-error')).not.toBeVisible();
    await expect(page.getByTestId('landing-auth')).not.toBeVisible();
    await expect(page.getByTestId('landing-empty')).toBeVisible(); // empty DB → branded empty state
  });
});
