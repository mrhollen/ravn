// Claim countdown root glue (split from app.test.ts): ravnApp.claimCountdown /
// claimExpired reactivity off nowTick.

import test from "node:test";
import assert from "node:assert/strict";
import { ravnApp } from "../src/app.ts";

test("Countdown: ravnApp.claimCountdown references reactive nowTick", () => {
  const app = ravnApp() as any;
  const baseNow = 1700000000000;
  app.nowTick = baseNow;

  const expiry = new Date(baseNow + 90000).toISOString(); // 1m 30s
  assert.equal(app.claimCountdown({ claim_expires_at: expiry }), "1:30");

  // Fast forward nowTick by 10s
  app.nowTick += 10000;
  assert.equal(app.claimCountdown({ claim_expires_at: expiry }), "1:20");

  // Missing or expired
  assert.equal(app.claimCountdown(null), "");
  assert.equal(app.claimCountdown({}), "");
  app.nowTick += 100000;
  assert.equal(app.claimCountdown({ claim_expires_at: expiry }), "0:00");
});
test("Countdown: ravnApp.claimExpired flips live with nowTick", () => {
  const app = ravnApp() as any;
  const baseNow = 1700000000000;
  app.nowTick = baseNow;
  const actor = { name: "runner-2", type: "agent" };
  const t = { claimed_by: actor, claim_expires_at: new Date(baseNow + 90_000).toISOString() }; // 1m30s lease

  assert.equal(app.claimExpired(t), false); // 1m30s of lease left — active
  app.nowTick += 60_000;
  assert.equal(app.claimExpired(t), false); // 30s left — still active
  app.nowTick += 30_000;
  assert.equal(app.claimExpired(t), true); // crossed expiry → flips live, no reload needed
  assert.equal(app.claimExpired({}), false); // unclaimed never flips
  assert.equal(app.claimExpired({ claimed_by: actor }), false); // claimed without expiry never flips
});
