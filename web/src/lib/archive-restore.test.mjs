import { loadWebModule } from "../../test/web-module.mjs";
import assert from "node:assert/strict";
import test from "node:test";

const { ApiError } = loadWebModule("./api.ts", import.meta.url);
const { isArchiveRestoreMissingError } = loadWebModule("./archive-restore.ts", import.meta.url);
const { mockHandle } = loadWebModule("./mock/handler.ts", import.meta.url);

test("isArchiveRestoreMissingError detects HTTP 404 regardless of error message locale", () => {
  assert.equal(isArchiveRestoreMissingError(new ApiError(404, "归档不存在")), true);
  assert.equal(isArchiveRestoreMissingError(new ApiError(404, "archive not found")), true);
  assert.equal(isArchiveRestoreMissingError(new ApiError(500, "internal error")), false);
  assert.equal(isArchiveRestoreMissingError(new Error("network failed")), false);
  assert.equal(isArchiveRestoreMissingError(null), false);
  assert.equal(isArchiveRestoreMissingError({ status: 404 }), false);
});

test("mock GET /task-archives/:id 404 is recognized by isArchiveRestoreMissingError", async () => {
  await assert.rejects(
    mockHandle("GET", "/task-archives/999999"),
    (error) => isArchiveRestoreMissingError(error) === true && error.status === 404,
  );
});
