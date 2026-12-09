import { act, createElement } from "react";

import { mount } from "../../test/render.mjs";
import { loadWebModule } from "../../test/web-module.mjs";
import assert from "node:assert/strict";
import test from "node:test";

const { DeleteConfirmation } = loadWebModule("../components/delete-confirmation.tsx", import.meta.url);
const { toast } = loadWebModule("sonner", import.meta.url);

async function open(t, onConfirm) {
  const { container, render } = mount(t);
  await render(
    createElement(
      DeleteConfirmation,
      { name: "raw target", description: "impact", onConfirm },
      createElement("button", { type: "button" }, "Delete"),
    ),
  );
  await act(async () => container.querySelector("button").click());
  const dialog = () => document.querySelector("[role='alertdialog']");
  assert.ok(dialog());
  const button = (name) => [...dialog().querySelectorAll("button")].find((el) => el.textContent.trim() === name);
  return {
    dialog,
    button,
    async escape() {
      const event = new window.KeyboardEvent("keydown", { key: "Escape", bubbles: true, cancelable: true });
      await act(async () => document.dispatchEvent(event));
      return event;
    },
  };
}

test("opening and closing without confirmation never delete", async (t) => {
  const confirm = t.mock.fn(async () => true);
  const view = await open(t, confirm);
  await view.escape();
  assert.equal(view.dialog(), null);
  assert.equal(confirm.mock.callCount(), 0);
});

test("pending blocks duplicate submission and closing, then success closes", async (t) => {
  const pending = Promise.withResolvers();
  const confirm = t.mock.fn(() => pending.promise);
  const view = await open(t, confirm);
  const action = view.button("确认删除");
  await act(async () => {
    action.click();
    action.click();
  });
  assert.equal(confirm.mock.callCount(), 1);
  assert.equal(action.disabled, true);
  assert.equal(view.button("取消").disabled, true);
  assert.equal((await view.escape()).defaultPrevented, true);
  await act(async () => view.button("取消").click());
  assert.ok(view.dialog());
  await act(async () => pending.resolve(true));
  assert.equal(view.dialog(), null);
});

for (const throws of [false, true]) {
  test(`${throws ? "unexpected rejection" : "reported failure"} keeps confirmation retryable`, async (t) => {
    const errors = t.mock.method(toast, "error", () => undefined);
    let requests = 0;
    const view = await open(t, async () => {
      if (++requests > 1) return true;
      if (throws) throw new Error("fixture");
      return false;
    });
    await act(async () => view.button("确认删除").click());
    assert.ok(view.dialog());
    assert.equal(view.button("确认删除").disabled, false);
    assert.equal(errors.mock.callCount(), throws ? 1 : 0);
    await act(async () => view.button("确认删除").click());
    assert.equal(requests, 2);
    assert.equal(view.dialog(), null);
  });
}
