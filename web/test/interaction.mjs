import { act } from "react";

import assert from "node:assert/strict";

export function byText(root, selector, text) {
  const item = [...root.querySelectorAll(selector)].find((node) => node.textContent.trim() === text);
  assert.ok(item, `missing ${selector} with text ${text}`);
  return item;
}

export function click(node) {
  assert.ok(node, "missing click target");
  return act(async () => node.click());
}

export function key(node, value) {
  return act(async () =>
    node.dispatchEvent(
      new window.KeyboardEvent("keydown", {
        key: value,
        bubbles: true,
        cancelable: true,
      }),
    ),
  );
}

export async function choose(trigger, text) {
  await key(trigger, "ArrowDown");
  await key(byText(document, '[role="option"]', text), "Enter");
}

export function inputValue(input, value) {
  return act(async () => {
    Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, "value").set.call(input, value);
    input.dispatchEvent(new Event("input", { bubbles: true }));
    input.dispatchEvent(new Event("change", { bubbles: true }));
  });
}
