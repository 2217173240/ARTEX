import { act, createElement } from "react";

import { mount } from "../../test/render.mjs";
import { loadWebModule } from "../../test/web-module.mjs";
import assert from "node:assert/strict";
import test from "node:test";

const helper = loadWebModule("./mcp-approval.ts", import.meta.url);
const { mockHandle } = loadWebModule("./mock/handler.ts", import.meta.url);
const { api } = loadWebModule("./api.ts", import.meta.url);
const { toast } = loadWebModule("sonner", import.meta.url);
const { default: MCPPage } = loadWebModule("../app/(main)/system/mcp/page.tsx", import.meta.url);

const click = (el) => act(async () => el.click());
const button = (root, text) => [...root.querySelectorAll("button")].find((el) => el.textContent.trim() === text);
const dialog = () => document.querySelector("[role='alertdialog']");
const sheet = () => document.querySelector("[role='dialog']");
async function openPage(t, approved = false) {
  const { container, render } = mount(t);
  const server = {
    id: 9,
    revision: 4,
    name: "Test fixture",
    transport: "stdio",
    command: "synthetic",
    args: ["two words", ""],
    env_keys: ["KEY"],
    approved,
    enabled: approved,
  };
  t.mock.method(api, "mcpServers", async () => [server]);
  t.mock.method(api, "agents", async () => []);
  t.mock.method(api, "resourceVisibility", async () => []);
  t.mock.method(api, "mcpTools", async () => []);
  await render(createElement(MCPPage));
  return container;
}
async function cancelApproval() {
  await click(button(dialog(), "取消"));
  // Radix restores focus on the next task after unmounting its focus scope.
  await act(async () => {
    await new Promise((resolve) => setTimeout(resolve, 0));
  });
}

const call = (method, path, body) => mockHandle(method, path, body == null ? undefined : JSON.stringify(body));
test("argv retains spaces and rejects ambiguous argument text", () => {
  assert.equal(JSON.stringify(helper.parseMcpArgs('["--name", "two words", ""]')), '["--name","two words",""]');
  assert.throws(() => helper.parseMcpArgs("--name two words"));
  assert.throws(() => helper.parseMcpArgs("[1]"));
});
test("approval destination hides URL credential values", () => {
  const summary = helper.mcpApprovalDestination({
    transport: "http",
    url: "https://user:secret@example.test:9443/mcp?token=secret&other=private#secret",
  });
  assert.match(summary, /example.test:9443\/mcp/);
  assert.match(summary, /token=/);
  assert.doesNotMatch(summary, /secret|private|user/);
});
test("mock saves drafts, enforces revisions and gates live discovery", async () => {
  const draft = await call("POST", "/mcp", {
    name: "approval-test",
    transport: "stdio",
    command: "synthetic",
    args: ["two words"],
    env: { TEST_SECRET: "synthetic-value" },
    enabled: true,
    approved: true,
  });
  assert.equal(draft.approved, false);
  assert.equal(draft.enabled, false);
  await assert.rejects(call("POST", `/mcp/${draft.id}/refresh`, {}));
  const approved = await call("POST", `/mcp/${draft.id}/approve`, { revision: draft.revision });
  assert.equal(approved.enabled, true);
  await call("POST", `/mcp/${draft.id}/refresh`, {});
  await assert.rejects(call("POST", `/mcp/${draft.id}/approve`, { revision: draft.revision }), { status: 409 });
  const listed = (await call("GET", "/mcp")).servers.find((row) => row.id === draft.id);
  assert.equal(listed.env, undefined);
  assert.equal(JSON.stringify(listed.env_keys), '["TEST_SECRET"]');
  const retained = await call("POST", "/mcp", { ...listed });
  assert.equal(retained.approved, true);
  assert.equal(retained.revision, approved.revision);
  const changed = await call("POST", "/mcp", {
    ...listed,
    revision: retained.revision,
    env: { NEW_KEY: "other-synthetic" },
  });
  assert.equal(changed.approved, false);
  assert.equal(changed.enabled, false);
  const reapproved = await call("POST", `/mcp/${draft.id}/approve`, { revision: changed.revision });
  const disabled = await call("POST", `/mcp/${draft.id}/disable`, { revision: reapproved.revision });
  assert.equal(disabled.approved, false);
  await assert.rejects(call("POST", `/mcp/${draft.id}/refresh`, {}));
});
test("ScopeSentry saves only a draft and retains credentials on URL-only save", async () => {
  const draft = await call("POST", "/sync/scopesentry/datasource", {
    url: "https://example.test/mcp",
    api_key: "synthetic",
  });
  const status = await call("GET", "/sync/scopesentry/status");
  assert.equal(status.id, draft.id);
  assert.equal(status.approved, false);
  assert.equal(status.configured, true);
  await assert.rejects(call("GET", "/sync/scopesentry/projects"));
  await call("POST", "/sync/scopesentry/datasource", { url: status.url, revision: status.revision });
  assert.equal((await call("GET", "/sync/scopesentry/status")).configured, true);
});

test("actual save callback sends CAS, exact argv and omitted credentials without approval", async (t) => {
  const container = await openPage(t, true);
  const save = t.mock.method(api, "saveMcpServer", async () => ({ id: 9, revision: 5, approved: true, enabled: true }));
  await click(container.querySelector("[data-slot='card']"));
  await click(button(sheet(), "保存配置"));
  assert.equal(save.mock.callCount(), 1);
  const [payload] = save.mock.calls[0].arguments;
  assert.equal(payload.revision, 4);
  assert.deepEqual(payload.args, ["two words", ""]);
  assert.equal("env" in payload, false);
  assert.equal("approved" in payload, false);
  assert.equal("enabled" in payload, false);
  await click(document.getElementById("m-clear-env"));
  await click(button(sheet(), "保存配置"));
  assert.deepEqual(save.mock.calls[1].arguments[0].env, {});
});

test("mock ignores env object key order but treats argv order as a config change", async () => {
  const config = {
    name: "key-order-test",
    transport: "stdio",
    command: "synthetic",
    args: ["one", "two"],
    env: { FIRST: "synthetic-a", SECOND: "synthetic-b" },
  };
  const saved = await call("POST", "/mcp", config);
  const approved = await call("POST", `/mcp/${saved.id}/approve`, { revision: saved.revision });
  const reordered = await call("POST", "/mcp", {
    ...config,
    id: saved.id,
    revision: approved.revision,
    env: { SECOND: "synthetic-b", FIRST: "synthetic-a" },
  });
  assert.equal(reordered.revision, approved.revision);
  assert.equal(reordered.approved, true);
  assert.equal(reordered.enabled, true);
  const changed = await call("POST", "/mcp", {
    ...config,
    id: saved.id,
    revision: reordered.revision,
    args: ["two", "one"],
  });
  assert.equal(changed.revision, reordered.revision + 1);
  assert.equal(changed.approved, false);
  assert.equal(changed.enabled, false);
});

test("actual approval dialog ignores pending close and Escape requests; failure remains retryable", async (t) => {
  const container = await openPage(t);
  const pending = Promise.withResolvers();
  t.mock.method(api, "approveMcpServer", () => pending.promise);
  const errors = t.mock.method(toast, "error", () => undefined);
  await click(container.querySelector("[role='switch']"));
  await click(button(dialog(), "授权并启用"));
  const esc = new window.KeyboardEvent("keydown", { key: "Escape", bubbles: true, cancelable: true });
  await act(async () => document.dispatchEvent(esc));
  assert.equal(esc.defaultPrevented, true);
  await click(button(dialog(), "取消"));
  assert.ok(dialog());
  await act(async () => pending.reject(new Error("unavailable")));
  assert.ok(dialog());
  assert.equal(errors.mock.callCount(), 1);
  assert.equal(button(dialog(), "授权并启用").disabled, false);
  await cancelApproval();
  assert.equal(dialog(), null);
});

test("actual approval callbacks restore the connected card or sheet launcher on close", async (t) => {
  for (const origin of ["card", "sheet"]) {
    await t.test(origin, async (t) => {
      const container = await openPage(t);
      if (origin === "sheet") await click(container.querySelector("[data-slot='card']"));
      const launcher = origin === "sheet" ? button(sheet(), "授权并启用") : container.querySelector("[role='switch']");
      launcher.focus();
      const focus = t.mock.method(launcher, "focus");
      await click(launcher);
      await cancelApproval();
      assert.equal(document.activeElement, launcher);
      assert.deepEqual(
        focus.mock.calls.map((call) => call.arguments),
        [[{ preventScroll: true }]],
      );

      await click(launcher);
      const parent = launcher.parentNode;
      const next = launcher.nextSibling;
      launcher.remove();
      try {
        await cancelApproval();
        assert.equal(focus.mock.callCount(), 1);
      } finally {
        parent.insertBefore(launcher, next);
      }
    });
  }
  await t.test("body is excluded as a launcher", async (t) => {
    const container = await openPage(t);
    document.activeElement.blur();
    assert.equal(document.activeElement, document.body);
    const focus = t.mock.method(document.body, "focus");
    await click(container.querySelector("[role='switch']"));
    await cancelApproval();
    assert.equal(focus.mock.callCount(), 0);
  });
});
