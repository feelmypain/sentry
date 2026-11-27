import assert from "node:assert/strict";
import test from "node:test";

import { cacheHitPercent, fmtCacheHitRate, fmtUsd } from "./format.ts";

test("fmtUsd formats unset/zero, sub-cent, sub-dime, and dollar amounts", () => {
  assert.equal(fmtUsd(undefined), "—");
  assert.equal(fmtUsd(null), "—");
  assert.equal(fmtUsd(0), "—");
  assert.equal(fmtUsd(-1), "—");
  assert.equal(fmtUsd(Number.NaN), "—");
  assert.equal(fmtUsd(0.00004), "<$0.0001");
  assert.equal(fmtUsd(0.0042), "$0.0042");
  assert.equal(fmtUsd(0.0999), "$0.0999");
  assert.equal(fmtUsd(0.1), "$0.10");
  assert.equal(fmtUsd(1.24), "$1.24");
});

test("fmtCacheHitRate handles 0..1 ratios, 0..100 percentages, and raw token fallback", () => {
  assert.equal(fmtCacheHitRate(0.713), "71%");
  assert.equal(fmtCacheHitRate(71.3), "71%");
  assert.equal(fmtCacheHitRate(0), "0%");
  assert.equal(fmtCacheHitRate(1, 1000, 1000), "100%");
  assert.equal(fmtCacheHitRate(0.5, 50, 10000), "1%");
  assert.equal(fmtCacheHitRate(undefined, 6000, 8421), "71%");
  assert.equal(fmtCacheHitRate(undefined), "—");
  assert.equal(cacheHitPercent(undefined, 0, 0), null);
});
