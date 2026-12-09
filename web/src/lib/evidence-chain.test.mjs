import { evidenceObservationIds, evidencePayload } from "./evidence-chain.ts";
import assert from "node:assert/strict";
import test from "node:test";

test("evidence payload accepts structured objects while keeping legacy or malformed content out of typed fields", () => {
  assert.equal(evidencePayload({ payload: "legacy evidence text" }), null);
  assert.equal(evidencePayload({ payload: "null" }), null);
  assert.equal(evidencePayload({ payload: "[]" }), null);
  assert.equal(
    evidencePayload({ payload: '{"summary":"raw evidence","source_snapshot":{"request":"GET /"}}' }).source_snapshot
      .request,
    "GET /",
  );
});

test("observation references retain identifiers and ignore malformed values", () => {
  assert.deepEqual(Array.from(evidenceObservationIds({ observation_ids: [12, "13", 12, null, { id: 14 }] })), [
    "12",
    "13",
  ]);
  assert.deepEqual(Array.from(evidenceObservationIds({ observation_ids: "12" })), []);
});
