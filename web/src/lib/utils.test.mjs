import "../../test/dom.mjs";

import { copyText, preventDismissUnlessOverlayClick } from "./utils.ts";
import assert from "node:assert/strict";
import test from "node:test";

function blocked(present, { onOverlay = true, slot = "sheet-overlay" } = {}) {
  const overlay = document.createElement("div");
  if (onOverlay) overlay.dataset.slot = slot;
  document.body.replaceChildren(overlay);
  for (const attrs of present) {
    const popup = document.createElement("div");
    for (const [key, value] of Object.entries(attrs)) popup.setAttribute(key, value);
    document.body.appendChild(popup);
  }
  const pointer = new window.MouseEvent("pointerdown", { bubbles: true });
  overlay.dispatchEvent(pointer);
  const outside = new window.CustomEvent("interactOutside", { cancelable: true, detail: { originalEvent: pointer } });
  preventDismissUnlessOverlayClick(outside, slot);
  return outside.defaultPrevented;
}

const sheetTrigger = {
  "aria-haspopup": "dialog",
  "aria-expanded": "true",
  "data-state": "open",
  "data-slot": "button",
};

test("overlay click with nothing open closes sheet and dialog", () => {
  assert.equal(blocked([]), false);
  assert.equal(blocked([], { slot: "dialog-overlay" }), false);
});

test("outside click not on the overlay never closes", () => {
  assert.equal(blocked([], { onOverlay: false }), true);
});

test("overlay click with open Radix Select/listbox only closes the Select", () => {
  assert.equal(blocked([{ "data-slot": "select-content", "data-state": "open" }]), true);
  assert.equal(blocked([{ role: "listbox", "data-state": "open" }]), true);
});

test("overlay click with open Radix popper only closes it", () => {
  assert.equal(blocked([{ "data-radix-popper-content-wrapper": "" }]), true);
});

test("overlay click with open Base UI Combobox only closes the Combobox", () => {
  assert.equal(blocked([{ "data-slot": "combobox-content", "data-open": "" }]), true);
  assert.equal(blocked([{ "data-slot": "combobox-content", "data-closed": "" }]), false);
});

test("open menu trigger counts as an open popup", () => {
  assert.equal(blocked([{ "aria-haspopup": "menu", "aria-expanded": "true", "data-state": "open" }]), true);
});

test("trigger of open sheet/dialog does not block its own overlay close", () => {
  assert.equal(blocked([sheetTrigger]), false);
  assert.equal(blocked([sheetTrigger], { slot: "dialog-overlay" }), false);
});

test("expanded Collapsible does not block overlay close", () => {
  assert.equal(blocked([{ "aria-expanded": "true", "data-state": "open", "data-slot": "collapsible-trigger" }]), false);
});

test("copyText fallback preserves CRLF and CR line endings and restores focus", async (t) => {
  const text = "GET / HTTP/1.1\r\nHost: example.test\r\rbody\n";
  const button = document.createElement("button");
  document.body.replaceChildren(button);
  button.focus();

  const clipboard = {};
  let textarea = null;
  document.execCommand = (command) => {
    assert.equal(command, "copy");
    textarea = document.activeElement;
    assert.equal(textarea?.tagName, "TEXTAREA");
    const event = new window.Event("copy", { bubbles: true, cancelable: true });
    Object.defineProperty(event, "clipboardData", {
      value: {
        setData: (type, data) => {
          clipboard[type] = data;
        },
      },
    });
    textarea.dispatchEvent(event);
    // Without a copy handler the browser copies textarea.value, which normalizes CRLF/CR to LF.
    if (!event.defaultPrevented) {
      clipboard["text/plain"] = textarea.value.replace(/\r\n?/g, "\n");
    }
    return true;
  };
  t.after(() => {
    delete document.execCommand;
    button.remove();
  });

  assert.equal(await copyText(text), true);
  assert.equal(clipboard["text/plain"], text);
  assert.equal(textarea?.isConnected, false);
  assert.equal(document.activeElement, button);
});
