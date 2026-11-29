// Card density storage core (moved from app.test.ts): the LS_CARD_DENSITY key,
// isCardDensity validation and readStoredCardDensity defaults. Flat core in
// src/modules/board.ts — pure, no DOM required.

import test from "node:test";
import assert from "node:assert/strict";

import { LS_CARD_DENSITY, isCardDensity, readStoredCardDensity } from "../src/modules/board.ts";
import { safeStorage } from "../src/util.ts";

test("CardDensity: readStoredCardDensity defaults to comfortable and validates values", () => {
  safeStorage.clear();
  assert.equal(isCardDensity("comfortable"), true);
  assert.equal(isCardDensity("compact"), true);
  assert.equal(isCardDensity("spacious"), false);
  assert.equal(isCardDensity(null), false);

  assert.equal(readStoredCardDensity(), "comfortable");
  safeStorage.setItem(LS_CARD_DENSITY, "compact");
  assert.equal(readStoredCardDensity(), "compact");
  safeStorage.setItem(LS_CARD_DENSITY, "invalid");
  assert.equal(readStoredCardDensity(), "comfortable");
});
