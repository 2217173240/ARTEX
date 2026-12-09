import { act, createElement } from "react";

import { click } from "../../test/interaction.mjs";
import { mount } from "../../test/render.mjs";
import { loadWebModule } from "../../test/web-module.mjs";
import assert from "node:assert/strict";
import test from "node:test";

const approvalQueue = loadWebModule("./approval-queue.ts", import.meta.url);
const { ApprovalRecords } = loadWebModule("../components/approval-records.tsx", import.meta.url);
const { api } = loadWebModule("./api.ts", import.meta.url);
const { approvalRemainingSeconds, isRowDeciding, addDecidingId, removeDecidingId } = approvalQueue;

test("approvalRemainingSeconds computes active, approaching, expired, disabled, and invalid timestamps", () => {
  const createdAt = "2026-11-27T10:00:00.000Z";
  const createdMs = Date.parse(createdAt);

  // Active countdown
  assert.equal(
    approvalRemainingSeconds({ created_at: createdAt, timeout_enabled: true, timeout_seconds: 60 }, createdMs + 15_000),
    45,
  );
  // Approaching expiry rounds up partial remaining second
  assert.equal(
    approvalRemainingSeconds({ created_at: createdAt, timeout_enabled: true, timeout_seconds: 60 }, createdMs + 59_250),
    1,
  );
  // Expired clamps to 0
  assert.equal(
    approvalRemainingSeconds({ created_at: createdAt, timeout_enabled: true, timeout_seconds: 60 }, createdMs + 60_000),
    0,
  );
  assert.equal(
    approvalRemainingSeconds({ created_at: createdAt, timeout_enabled: true, timeout_seconds: 60 }, createdMs + 95_000),
    0,
  );
  // Disabled or invalid timeout config returns null
  assert.equal(
    approvalRemainingSeconds({ created_at: createdAt, timeout_enabled: false, timeout_seconds: 60 }, createdMs + 1_000),
    null,
  );
  assert.equal(
    approvalRemainingSeconds({ created_at: createdAt, timeout_enabled: true, timeout_seconds: 0 }, createdMs + 1_000),
    null,
  );
  assert.equal(
    approvalRemainingSeconds({ created_at: createdAt, timeout_enabled: true, timeout_seconds: -5 }, createdMs + 1_000),
    null,
  );
  // Invalid or missing created_at returns null
  assert.equal(
    approvalRemainingSeconds({ created_at: "not-a-date", timeout_enabled: true, timeout_seconds: 60 }, createdMs),
    null,
  );
  assert.equal(approvalRemainingSeconds({ timeout_enabled: true, timeout_seconds: 60 }, createdMs), null);
});

test("per-row deciding lock helpers track individual row IDs immutably", () => {
  const initial = new Set();
  assert.equal(isRowDeciding(initial, 1), false);

  const withOne = addDecidingId(initial, 1);
  assert.equal(isRowDeciding(initial, 1), false);
  assert.equal(isRowDeciding(withOne, 1), true);
  assert.equal(isRowDeciding(withOne, 2), false);

  // Adding an existing ID returns the same Set reference
  assert.equal(addDecidingId(withOne, 1), withOne);

  const withTwo = addDecidingId(withOne, 2);
  assert.equal(isRowDeciding(withTwo, 1), true);
  assert.equal(isRowDeciding(withTwo, 2), true);

  const withoutOne = removeDecidingId(withTwo, 1);
  assert.equal(isRowDeciding(withoutOne, 1), false);
  assert.equal(isRowDeciding(withoutOne, 2), true);

  // Removing an absent ID returns the same Set reference
  assert.equal(removeDecidingId(withoutOne, 99), withoutOne);
});

function pending(id, seconds) {
  return {
    id,
    agent_name: "worker",
    tool_name: "example",
    tool_input: {},
    status: "pending",
    reason: "manual review",
    created_at: new Date().toISOString(),
    timeout_enabled: Boolean(seconds),
    timeout_seconds: seconds,
  };
}

async function queueHarness(t, items = [], hidden = false) {
  const { container, render } = mount(t);
  let pendingItems = items;
  const hiddenState = t.mock.getter(document, "hidden", () => hidden);
  t.mock.timers.enable({ apis: ["setTimeout", "setInterval"] });
  const interval = t.mock.method(globalThis, "setInterval");
  const cleared = t.mock.method(globalThis, "clearInterval");
  const history = t.mock.method(api, "interceptHistoryPage", async () => ({ items, total: items.length }));
  const loads = t.mock.method(api, "interceptPending", async () => pendingItems);
  const decisions = [];
  t.mock.method(api, "interceptDecide", (id, decision) => {
    const request = Promise.withResolvers();
    decisions.push({ id, decision, ...request });
    return request.promise;
  });
  await render(createElement(ApprovalRecords));
  const table = () => container.querySelector('table[aria-label="待处理审批"]');
  const action = (label) => table()?.querySelector(`button[aria-label="${label}"]`);
  return {
    table,
    action,
    decisions,
    loads,
    history,
    resolve: (index, remaining) =>
      act(async () => {
        pendingItems = remaining;
        decisions[index].resolve({ ok: true });
      }),
    countdowns: () =>
      interval.mock.calls.filter(
        (call) => call.arguments[1] === 1000 && !cleared.mock.calls.some((clear) => clear.arguments[0] === call.result),
      ).length,
    tick: (delay) => act(async () => t.mock.timers.tick(delay)),
    visible: () =>
      act(async () => {
        hiddenState.mock.mockImplementation(() => false);
        document.dispatchEvent(new Event("visibilitychange"));
      }),
  };
}

test("per-row lock allows concurrent approvals on distinct rows and coalesces background refreshes", async (t) => {
  const rows = [pending(11, 60), pending(12, 45)];
  const h = await queueHarness(t, rows);
  const initial = h.loads.mock.callCount();
  const allow = h.action("允许审批 #11");
  await act(async () => {
    allow.click();
    allow.click();
    h.action("拒绝审批 #12").click();
  });
  assert.deepEqual(
    h.decisions.map(({ id, decision }) => [id, decision]),
    [
      [11, "allowed"],
      [12, "denied"],
    ],
  );
  assert.ok(allow.disabled && h.action("拒绝审批 #12").disabled);
  await h.resolve(0, [rows[1]]);
  assert.equal(h.action("允许审批 #11"), null);
  assert.ok(h.action("拒绝审批 #12"));
  await h.resolve(1, []);
  assert.equal(h.table(), null);
  assert.equal(h.loads.mock.callCount(), initial);
  await h.tick(150);
  assert.equal(h.loads.mock.callCount(), initial + 1);
  assert.equal(h.countdowns(), 0);
});

test("pending rows render inline Allow/Deny buttons with stopPropagation and countdown badge", async (t) => {
  const h = await queueHarness(t, [pending(21, 60)]);
  assert.equal(h.countdowns(), 1);
  assert.ok(h.action("拒绝审批 #21"));
  assert.match(h.table().querySelector('[aria-label^="剩余"]').textContent, /^\d+s$/);
  await click(h.action("允许审批 #21"));
  assert.equal(h.action("展开审批 #21").getAttribute("aria-expanded"), "false");
  assert.deepEqual(
    h.decisions.map(({ id, decision }) => [id, decision]),
    [[21, "allowed"]],
  );
  await h.resolve(0, []);
});

test("background polling skips ticks while document.hidden and refreshes once on visibilitychange", async (t) => {
  const h = await queueHarness(t, [], true);
  const initial = h.loads.mock.callCount();
  await h.tick(5000);
  assert.equal(h.loads.mock.callCount(), initial);
  await h.visible();
  assert.equal(h.loads.mock.callCount(), initial + 1);
  await h.tick(5000);
  assert.equal(h.loads.mock.callCount(), initial + 2);
});

test("pending rows without active timeout do not schedule 1Hz countdown re-render timer", async (t) => {
  const h = await queueHarness(t, [pending(31)]);
  assert.ok(h.action("允许审批 #31"));
  assert.equal(h.countdowns(), 0);
});
