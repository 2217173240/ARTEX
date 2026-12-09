import { loadWebModule } from "../../test/web-module.mjs";
import assert from "node:assert/strict";
import test from "node:test";

const { ApiError, conversationTailRetryDelay } = loadWebModule("./api.ts", import.meta.url);

test("conversation tail retries transient errors within a bounded delay budget", () => {
  for (const error of [
    new TypeError("network unavailable"),
    new ApiError(408, "timeout"),
    new ApiError(429, "retry later"),
    new ApiError(503, "unavailable"),
  ]) {
    assert.deepEqual(
      [1, 2, 3, 4].map((failures) => conversationTailRetryDelay(error, failures)),
      [1000, 2000, 4000, null],
    );
  }
});

test("conversation tail pauses permanent client errors for explicit retry", () => {
  for (const status of [400, 401, 403, 404, 422]) {
    assert.equal(conversationTailRetryDelay(new ApiError(status, "request rejected"), 1), null);
  }
});
