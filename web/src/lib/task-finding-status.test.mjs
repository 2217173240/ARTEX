import { act, createElement, useLayoutEffect } from "react";

import { mount } from "../../test/render.mjs";
import { loadWebModule } from "../../test/web-module.mjs";
import assert from "node:assert/strict";
import test from "node:test";

const { useTaskFindings } = loadWebModule("../hooks/use-task-findings.ts", import.meta.url);
const { api } = loadWebModule("./api.ts", import.meta.url);

async function statusHarness(t, initialRows) {
  const requests = [];
  t.mock.method(api, "findings", async () => initialRows);
  t.mock.method(api, "setFindingStatus", (id, status, context) => {
    const request = { id, status, context, ...Promise.withResolvers() };
    requests.push(request);
    return request.promise;
  });
  const { render } = mount(t);
  let view;
  function Probe() {
    const state = useTaskFindings("task-context");
    useLayoutEffect(() => {
      view = state;
    });
    return null;
  }
  await render(createElement(Probe));
  return {
    rows: () => view.findings,
    requests,
    change(row, status) {
      let pending;
      act(() => {
        pending = view.onStatus(row, status);
      });
      return pending;
    },
  };
}

const taskRow = (nodeId, findingId) => ({
  id: nodeId,
  finding_id: findingId,
  task_id: "task-context",
  task_description: "Task row context",
  intent_id: `intent-${nodeId}`,
  param_id: `param-${nodeId}`,
  source_task_id: "source-task",
  inherited: false,
  ts: "2026-10-10T00:00:00Z",
  summary: "Node evidence summary",
  evidence: "Node evidence",
  name: "Old name",
  vulnclass: "old-class",
  severity: "medium",
  status: "pending",
});
const updated = (id, status) => ({
  id,
  finding_id: id,
  task_id: "owner-task",
  task_description: "Finding owner",
  intent_id: "owner-intent",
  name: "Updated name",
  vulnclass: "new-class",
  severity: "high",
  status,
  reviewed_by: "ARTEX (shared admin)",
  reviewed_at: "2026-10-10T01:00:00Z",
  reviewed_status: status,
  ts: "2026-10-10T01:00:00Z",
  summary: "Finding summary",
  evidence: "Finding evidence",
});

test("task status DTO merge preserves node identity and provenance despite a colliding finding ID", async (t) => {
  const first = taskRow("7", "101"),
    second = taskRow("101", "202");
  const h = await statusHarness(t, [first, second]);
  const pending = h.change(first, "confirmed");
  assert.equal(h.requests[0].id, "101");
  assert.equal(h.requests[0].context, "task-context");
  await act(async () => {
    h.requests[0].resolve(updated("101", "confirmed"));
    await pending;
  });
  const row = h.rows()[0];
  for (const key of [
    "id",
    "finding_id",
    "task_id",
    "task_description",
    "intent_id",
    "param_id",
    "source_task_id",
    "inherited",
    "ts",
    "summary",
    "evidence",
  ])
    assert.equal(row[key], first[key], key);
  assert.equal(row.status, "confirmed");
  assert.equal(row.name, "Updated name");
  assert.equal(row.severity, "high");
  assert.equal(row.reviewed_status, "confirmed");
  assert.equal(row.reviewed_at, "2026-10-10T01:00:00Z");
  assert.equal(h.rows()[1], second);

  // Updating node 101 must not match the first row, whose standalone finding ID is also 101.
  const next = h.change(h.rows()[1], "ignored");
  assert.equal(h.requests[1].id, "202");
  assert.equal(h.rows()[0].status, "confirmed");
  await act(async () => {
    h.requests[1].resolve(updated("202", "ignored"));
    await next;
  });
  assert.equal(h.rows()[0].status, "confirmed");
  assert.equal(h.rows()[0].reviewed_status, "confirmed");
  assert.equal(h.rows()[1].id, "101");
  assert.equal(h.rows()[1].status, "ignored");
});
