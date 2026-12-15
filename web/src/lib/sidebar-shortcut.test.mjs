import { createElement } from "react";

import { mount } from "../../test/render.mjs";
import { loadWebModule } from "../../test/web-module.mjs";
import assert from "node:assert/strict";
import test from "node:test";

const { SidebarProvider, useSidebar } = loadWebModule("../components/ui/sidebar.tsx", import.meta.url);

function Probe() {
  const { open } = useSidebar();
  return createElement(
    "div",
    null,
    createElement("span", { "data-testid": "state" }, open ? "open" : "closed"),
    createElement("input", { "data-testid": "editor", type: "text" }),
    createElement("textarea", { "data-testid": "area" }),
    createElement("div", { "data-testid": "rich", contentEditable: "true" }),
  );
}

test("Ctrl/Cmd+B toggles sidebar on neutral target but leaves shortcut to focused editable elements and IME", async (t) => {
  const { container, render } = mount(t);
  let toggleCount = 0;
  await render(
    createElement(
      SidebarProvider,
      {
        defaultOpen: true,
        onOpenChange: () => {
          toggleCount++;
        },
      },
      createElement(Probe),
    ),
  );

  const pressCtrlB = (target, extra = {}) => {
    const ev = new window.KeyboardEvent("keydown", {
      key: "b",
      ctrlKey: true,
      bubbles: true,
      cancelable: true,
      ...extra,
    });
    target.dispatchEvent(ev);
    return ev;
  };

  // Focused input must NOT toggle the sidebar.
  const input = container.querySelector('[data-testid="editor"]');
  const inputEv = pressCtrlB(input);
  assert.equal(toggleCount, 0);
  assert.equal(inputEv.defaultPrevented, false);

  // Focused textarea must NOT toggle the sidebar.
  const textarea = container.querySelector('[data-testid="area"]');
  pressCtrlB(textarea);
  assert.equal(toggleCount, 0);

  // Focused contentEditable element must NOT toggle the sidebar.
  const rich = container.querySelector('[data-testid="rich"]');
  // JSDOM does not compute isContentEditable automatically unless explicitly set.
  Object.defineProperty(rich, "isContentEditable", { value: true, configurable: true });
  pressCtrlB(rich);
  assert.equal(toggleCount, 0);

  // Neutral target during IME composition or repeat must NOT toggle.
  const stateSpan = container.querySelector('[data-testid="state"]');
  pressCtrlB(stateSpan, { isComposing: true });
  pressCtrlB(stateSpan, { repeat: true });
  assert.equal(toggleCount, 0);

  // Neutral target with Ctrl+B MUST toggle.
  const okEv = pressCtrlB(stateSpan);
  assert.equal(toggleCount, 1);
  assert.equal(okEv.defaultPrevented, true);
});
